// Command tidebot-desktop is the desktop shell (final-plan D5/D8): the Go core runs
// in-process, the embedded WebUI is served to a native webview without opening a TCP
// port, and a tray icon keeps the scheduler running when the window is closed.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"github.com/Zhengmingming1/tidebot/internal/plugin"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	_ "embed"

	"github.com/Zhengmingming1/tidebot/internal/app"
	"github.com/Zhengmingming1/tidebot/internal/config"
	"github.com/Zhengmingming1/tidebot/internal/desktophelper"
	"github.com/Zhengmingming1/tidebot/internal/i18n"
	"github.com/Zhengmingming1/tidebot/internal/ipc"
	"github.com/Zhengmingming1/tidebot/internal/notify"
	"github.com/Zhengmingming1/tidebot/internal/osopen"
	"github.com/Zhengmingming1/tidebot/internal/updater"
	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/events"
	"github.com/wailsapp/wails/v3/pkg/services/notifications"
)

//go:embed assets/icon.png
var icon []byte

//go:embed assets/tray-normal.png
var trayIdle []byte

//go:embed assets/tray-running.png
var iconRunning []byte

//go:embed assets/tray-error.png
var iconError []byte

//go:embed assets/tray-normal-template.png
var trayIdleTpl []byte

//go:embed assets/tray-running-template.png
var trayRunningTpl []byte

//go:embed assets/tray-error-template.png
var trayErrorTpl []byte

// setTrayIcon uses monochrome template images in the macOS menu bar (they
// follow light/dark mode) and the colored mark elsewhere.
func (s *shell) setTrayIcon(colored, template []byte) {
	if runtime.GOOS == "darwin" {
		s.tray.SetTemplateIcon(template)
		return
	}
	s.tray.SetIcon(colored)
}

func main() {
	if code, handled := desktophelper.Dispatch(os.Args[1:]); handled {
		os.Exit(code)
	}
	configPath := flag.String("config", "", "path to config.yaml/json")
	hidden := flag.Bool("hidden", false, "start minimized to tray (used by autostart)")
	bridge := flag.String("bridge", defaultBridge(), "webview bridge: inproc (no port) | loopback (127.0.0.1 random port + one-time token)")
	autostart := flag.String("autostart", "", "enable|disable launch on login, then exit")
	flag.Parse()

	if *autostart != "" {
		if err := setAutostart(*autostart == "enable", *hidden); err != nil {
			fmt.Fprintln(os.Stderr, "autostart:", err)
			os.Exit(1)
		}
		fmt.Println("autostart", *autostart+"d")
		return
	}

	cfg, err := config.Load(*configPath)
	if err != nil {
		fmt.Fprintln(os.Stderr, "config:", err)
		os.Exit(1)
	}
	// D8: desktop default is no TCP listener; the tray toggle opens LAN access explicitly.
	cfg.WebUIEnabled = false

	// application.New runs the single-instance check (a second launch focuses the first
	// window and exits here), so it must happen before the core binds the IPC socket.
	var handler atomic.Pointer[http.Handler]
	sh := &shell{notifier: notifications.New()}
	sh.app = application.New(application.Options{
		Name:        "Tidebot",
		Description: "Local scheduler for Claude Code tasks",
		Icon:        icon,
		Services:    []application.Service{application.NewService(sh.notifier)},
		Mac:         application.MacOptions{ActivationPolicy: application.ActivationPolicyAccessory, ApplicationShouldTerminateAfterLastWindowClosed: false},
		Linux:       application.LinuxOptions{ProgramName: "tidebot"},
		// macOS ends the process inside [NSApp terminate:], so Run() never returns
		// there and code after it doesn't run. PostShutdown runs on every platform
		// after the windows, tray and single-instance lock are gone.
		PostShutdown: func() { sh.shutdownCore() },
		// Runs before the windows close: record the window's last frame.
		OnShutdown: func() {
			if s := sh.winState.Load(); s != nil {
				s.flush()
				s.stop()
			}
		},
		Assets: application.AssetOptions{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if h := handler.Load(); h != nil {
				(*h).ServeHTTP(w, r)
				return
			}
			http.Error(w, "starting", http.StatusServiceUnavailable)
		})},
		SingleInstance: &application.SingleInstanceOptions{
			UniqueID: "com.github.zhengmingming1.tidebot",
			OnSecondInstanceLaunch: func(application.SecondInstanceData) {
				if sh.win != nil {
					sh.open()
				}
			},
		},
	})

	// Pending self-update: count this start; after too many failed starts the
	// previous build is restored and we hand over to it.
	if bs := updater.Boot(cfg.HomeDir); bs.RolledBack {
		relaunchSelf()
		return
	}

	// Resolve before opening the core: plugin initialization captures its worker.
	exe, err := os.Executable()
	if err != nil {
		fmt.Fprintln(os.Stderr, "desktop executable:", err)
		os.Exit(1)
	}
	helper, err := desktophelper.Executable(exe, runtime.GOOS)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	plugin.BuiltinExe = helper
	core, err := app.Open(cfg)
	if err != nil {
		fmt.Fprintln(os.Stderr, "open core:", err)
		os.Exit(1)
	}
	defer core.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	sh.core, sh.ctx = core, ctx

	// Setting `language` (JSON string, shared with the WebUI); "auto"/unset → OS locale.
	var lang string
	if raw, _ := core.Auth.GetSetting(ctx, "language"); raw != "" {
		_ = json.Unmarshal([]byte(raw), &lang)
	}
	i18n.SetLang(lang)
	sh.lastLang = lang

	core.Sched.Gate = powerGate(core.Log)
	core.SetUpdateProduct("desktop")
	core.WebUI.PickFile = func(title string) (string, error) {
		return sh.app.Dialog.OpenFile().SetTitle(title).CanChooseFiles(true).ShowHiddenFiles(true).PromptForSingleSelection()
	}
	core.WebUI.PickFolder = func(start string) (string, error) {
		dlg := sh.app.Dialog.OpenFile().SetTitle(i18n.T("desktop.pick_folder")).CanChooseFiles(false).
			CanChooseDirectories(true).CanCreateDirectories(true).ShowHiddenFiles(true)
		if start != "" {
			dlg = dlg.SetDirectory(start)
		}
		p, err := dlg.PromptForSingleSelection()
		if err != nil && strings.Contains(strings.ToLower(err.Error()), "cancel") {
			return "", nil // Windows reports Cancel as an error ("cancelled by user")
		}
		return p, err
	}
	core.WebUI.SaveFile = func(name string) (string, error) {
		dlg := sh.app.Dialog.SaveFile().SetFilename(name).CanCreateDirectories(true)
		if dir := downloadsDir(); dir != "" {
			dlg = dlg.SetDirectory(dir)
		}
		return dlg.PromptForSingleSelection()
	}
	core.WebUI.OpenPath = osopen.Open
	d, err := core.StartDaemon(ctx)
	if err != nil {
		fmt.Fprintln(os.Stderr, "start core (is agentd already running?):", err)
		// Another core already serving (agentd) is not this build's fault: no rollback.
		if !errors.Is(err, ipc.ErrInUse) && updater.RollbackNow(cfg.HomeDir, "start: "+err.Error()) == nil {
			relaunchSelf()
		}
		os.Exit(1)
	}
	var restartAfterQuit atomic.Bool
	core.SetRestartFunc(func() { restartAfterQuit.Store(true); sh.app.Quit() })
	sh.setShutdown(func() {
		// Running runs get a few seconds to finish, then are recorded as stopped.
		d.Stop()
		core.Close()
		if restartAfterQuit.Load() {
			relaunchSelf()
		}
	})
	defer sh.shutdownCore()

	startURL := "/"
	if *bridge == "loopback" {
		b, err := core.WebUI.StartLoopbackBridge(ctx)
		if err != nil {
			fmt.Fprintln(os.Stderr, "bridge:", err)
			os.Exit(1)
		}
		defer b.Close()
		startURL = b.URL
	} else {
		core.WebUI.OSLanguage = i18n.Detect()
		h, err := core.WebUI.DesktopHandler(ctx)
		if err != nil {
			fmt.Fprintln(os.Stderr, "bridge:", err)
			os.Exit(1)
		}
		handler.Store(&h)
	}
	// Paint the window in the saved theme's background so it doesn't flash white (or dark)
	// before the page's first frame.
	bgR, bgG, bgB := core.WebUI.WindowBackground(ctx, sh.app.Env.IsDarkMode())
	// Add without running yet: native display information is only available once
	// the app starts. Keep the window hidden until its initial size fits that display.
	sh.win = application.NewWindow(application.WebviewWindowOptions{
		Name: "main", Title: "Tidebot", Width: defaultWindowWidth, Height: defaultWindowHeight, URL: startURL, Hidden: true,
		BackgroundColour: application.NewRGB(bgR, bgG, bgB),
	})
	sh.app.Window.Add(sh.win)
	startWindow := initialWindowStart(*hidden, sh.win.Run, func() {
		// The OS light/dark setting is only readable once the app runs: repaint for "system".
		if r, g, b := core.WebUI.WindowBackground(ctx, sh.app.Env.IsDarkMode()); r != bgR || g != bgG || b != bgB {
			sh.win.SetBackgroundColour(application.NewRGB(r, g, b))
		}
		statePath := filepath.Join(cfg.DataDir, windowStateFile)
		saved, haveSaved := loadWindowState(statePath)
		sh.maxOnShow.Store(placeInitialWindow(sh.win, sh.app.Screen.GetAll(), saved, haveSaved))
		saver := newWindowStateSaver(statePath, sh.win, saved, haveSaved)
		sh.winState.Store(saver)
		for _, ev := range []events.WindowEventType{events.Common.WindowDidMove, events.Common.WindowDidResize,
			events.Common.WindowMaximise, events.Common.WindowUnMaximise, events.Common.WindowRestore} {
			sh.win.OnWindowEvent(ev, func(*application.WindowEvent) { saver.changed() })
		}
	}, sh.open)
	sh.app.Event.OnApplicationEvent(events.Common.ApplicationStarted, func(*application.ApplicationEvent) {
		startWindow()
	})
	sh.win.RegisterHook(events.Common.WindowClosing, func(e *application.WindowEvent) {
		e.Cancel() // close = hide; scheduler keeps running
		if s := sh.winState.Load(); s != nil {
			s.flush() // the frame it reopens with, even if the app is later killed
		}
		sh.win.Hide()
		sh.hintOnce.Do(func() { sh.notify("hint", i18n.T("desktop.n.still_running"), "") })
	})
	sh.daemonErrs = d.Errs
	sh.buildTray()
	go sh.watchEvents(core.Events.Subscribe(32))
	go sh.pollTray(ctx)
	// Health check for a fresh update: core up and the UI loop alive for 20s.
	go func() {
		select {
		case <-ctx.Done():
		case <-time.After(20 * time.Second):
			updater.Confirm(cfg.HomeDir)
		}
	}()
	if err := sh.app.Run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
	}
	sh.shutdownCore() // no-op if PostShutdown already ran
}

// relaunchSelf starts whatever is now installed at our path (for an AppImage,
// the AppImage file; for macOS, the .app via open) and exits.
func relaunchSelf() {
	exe := updater.Executable()
	in := updater.Detect("desktop", exe)
	var err error
	switch in.Kind {
	case "appimage":
		err = updater.Relaunch(in.Target, os.Args[1:])
	case "app":
		err = updater.Relaunch("/usr/bin/open", []string{"-n", in.Target})
	default:
		err = updater.Relaunch(exe, os.Args[1:])
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "restart:", err)
	}
	os.Exit(0)
}

func defaultBridge() string {
	// WebView2's custom-scheme handler can't stream bodies, which the run-live SSE view needs.
	if runtime.GOOS == "windows" {
		return "loopback"
	}
	return "inproc"
}

type shell struct {
	core     *app.App
	ctx      context.Context
	app      *application.App
	win      *application.WebviewWindow
	winState atomic.Pointer[windowStateSaver]
	// maxOnShow: the restored window was maximised; maximise at its first show.
	maxOnShow atomic.Bool
	tray      *application.SystemTray
	menu      *application.Menu
	notifier  *notifications.NotificationService
	hintOnce  sync.Once
	mu        sync.Mutex

	stopMu     sync.Mutex // own lock: Quit can fire while s.mu is held (menu rebuild)
	stopCore   func()     // set once the core is up; run by shutdownCore
	daemonErrs <-chan error
	daemonDead error
	status     app.TrayStatus
	lastSig    string
	lastLang   string
	lastIcon   string
}

// setShutdown installs the one-time core shutdown (drain runs, close, maybe relaunch).
func (s *shell) setShutdown(f func()) {
	s.stopMu.Lock()
	s.stopCore = f
	s.stopMu.Unlock()
}

// shutdownCore runs the installed shutdown once; later calls do nothing.
func (s *shell) shutdownCore() {
	s.stopMu.Lock()
	f := s.stopCore
	s.stopCore = nil
	s.stopMu.Unlock()
	if f != nil {
		f()
	}
}

func (s *shell) open() {
	s.win.Show()
	if s.maxOnShow.Swap(false) {
		s.win.Maximise()
	}
	s.win.Focus()
}

func (s *shell) buildTray() {
	s.tray = s.app.SystemTray.New()
	s.setTrayIcon(trayIdle, trayIdleTpl)
	s.lastIcon = app.TrayIdle
	s.tray.SetTooltip(i18n.T("desktop.tooltip"))
	s.status = s.core.TrayStatus(s.ctx, nil)
	s.lastSig = s.status.Signature()
	s.refreshMenu()
	s.tray.OnClick(s.open)
}

// pollTray re-checks health every 2s: the core must answer on its IPC socket within
// 1s, so a dead daemon shows up as a problem in under 5s. The tray model (and the
// language setting) is only re-read when app.TrayRev moved: nothing written, same
// minute, same liveness / pause / disk means the menu would look the same. The menu
// is rebuilt only when something visible changed.
func (s *shell) pollTray(ctx context.Context) {
	var gate app.TrayGate
	t := time.NewTicker(2 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		select {
		case err := <-s.daemonErrs:
			if err == nil {
				err = fmt.Errorf("ipc server stopped")
			}
			s.daemonDead = err
		default:
		}
		alive := s.daemonDead
		if alive == nil {
			alive = s.core.PingIPC(time.Second)
		}
		if !gate.Changed(s.core.TrayRev(ctx, alive, time.Now())) {
			continue
		}
		lang := s.languageSetting()
		st := s.core.TrayStatus(ctx, alive)
		sig := st.Signature()
		if sig == s.lastSig && lang == s.lastLang {
			continue
		}
		langChanged := lang != s.lastLang
		s.lastSig, s.lastLang, s.status = sig, lang, st
		if langChanged {
			i18n.SetLang(lang)
		}
		application.InvokeSync(func() {
			s.applyIcon(st.Icon)
			s.refreshMenu()
		})
	}
}

func (s *shell) languageSetting() string {
	var lang string
	if raw, _ := s.core.Auth.GetSetting(s.ctx, "language"); raw != "" {
		_ = json.Unmarshal([]byte(raw), &lang)
	}
	return lang
}

func (s *shell) applyIcon(state string) {
	if s.tray == nil || state == s.lastIcon {
		return
	}
	s.lastIcon = state
	switch state {
	case app.TrayRunning:
		s.setTrayIcon(iconRunning, trayRunningTpl)
	case app.TrayError:
		s.setTrayIcon(iconError, trayErrorTpl)
	default:
		s.setTrayIcon(trayIdle, trayIdleTpl)
	}
}

func (s *shell) tooltip() string {
	switch {
	case len(s.status.Problems) > 0:
		return i18n.T("desktop.tooltip_problem")
	case s.status.Paused && s.status.Until != "":
		return i18n.T("desktop.tooltip_paused_until", s.status.Until)
	case s.core.Sched.Paused():
		return i18n.T("desktop.tooltip_paused")
	case s.status.Running > 0:
		return i18n.T("desktop.n.running", s.status.Running)
	}
	return i18n.T("desktop.tooltip")
}

// refreshMenu rebuilds the tray menu. Order: problems (only when there are any) →
// running count → first 5 buttons → pause-all checkbox → LAN → open → quit.
func (s *shell) refreshMenu() {
	s.mu.Lock()
	defer s.mu.Unlock()
	// A fresh Menu each time: the Linux DBus menu caches items by ID, so Clear()+re-add
	// on the same menu leaves stale labels in the tray host.
	m := application.NewMenu()
	s.menu = m
	if len(s.status.Problems) > 0 {
		m.Add(i18n.T("desktop.p.header")).SetEnabled(false)
		for _, p := range s.status.Problems {
			label := i18n.T(p.Key)
			if p.N > 0 {
				label = i18n.T(p.Key, p.N)
			}
			m.Add("⚠ " + label).OnClick(func(*application.Context) { s.open() })
		}
		m.AddSeparator()
	}
	if s.status.Running > 0 {
		m.Add(i18n.T("desktop.n.running", s.status.Running)).SetEnabled(false)
	} else {
		m.Add(i18n.T("desktop.idle")).SetEnabled(false)
	}
	m.AddSeparator()
	// Buttons inline (the first 5); Linux's DBus tray menu shows submenus empty anyway.
	m.Add(i18n.T("desktop.run")).SetEnabled(false)
	btns := s.core.WebUI.Buttons(s.ctx)
	if len(btns) == 0 {
		m.Add("    " + i18n.T("desktop.no_presets")).SetEnabled(false)
	}
	if len(btns) > 5 {
		btns = btns[:5]
	}
	for _, b := range btns {
		id := b.ID
		m.Add("    " + b.Label).OnClick(func(*application.Context) {
			label, err := s.core.WebUI.RunButton(s.ctx, id)
			if err != nil {
				s.notify("btn", i18n.T("desktop.n.failed", label), err.Error())
				return
			}
			s.notify("btn", i18n.T("desktop.n.started", label), "")
		})
	}
	m.AddSeparator()
	m.AddCheckbox(i18n.T("desktop.pause_all"), s.core.Sched.Paused()).OnClick(func(*application.Context) {
		p := !s.core.Sched.Paused()
		if _, err := s.core.SetSchedPause(s.ctx, p, "manual"); err != nil {
			s.core.Log.Warn("tray pause", "error", err)
		}
		s.status.Paused, s.status.Until = p, ""
		s.tray.SetTooltip(s.tooltip())
		s.refreshMenu()
	})
	m.AddCheckbox(i18n.T("desktop.lan"), s.core.WebUI.LANEnabled()).OnClick(func(c *application.Context) {
		on := !s.core.WebUI.LANEnabled()
		addr, err := s.core.WebUI.SetLAN(s.ctx, on)
		if err != nil {
			s.notify("lan", i18n.T("desktop.n.lan_fail", err.Error()), "")
		} else if on {
			s.notify("lan", i18n.T("desktop.n.lan_on", addr), "")
		}
		s.refreshMenu()
	})
	m.AddSeparator()
	m.Add(i18n.T("desktop.open")).OnClick(func(*application.Context) { s.open() })
	m.Add(i18n.T("desktop.quit")).OnClick(func(*application.Context) { s.app.Quit() })
	m.Update()
	if s.tray != nil {
		s.tray.SetMenu(m) // Linux DBus menu only re-exports the layout on SetMenu
		s.tray.SetTooltip(s.tooltip())
	}
}

func (s *shell) notify(id, title, body string) {
	if s.notifier == nil {
		return
	}
	err := s.notifier.SendNotification(notifications.NotificationOptions{
		ID: fmt.Sprintf("%s-%d", id, time.Now().UnixNano()), Title: title, Body: body,
	})
	if err != nil {
		s.core.Log.Warn("notification", "error", err)
	}
}

func (s *shell) watchEvents(ch <-chan app.Event) {
	for e := range ch {
		name := e.TaskName
		if name == "" {
			name = i18n.T("desktop.quick_task")
		}
		switch e.Kind {
		case app.EventRunFinished:
			if e.Unchanged { // same answer as last time, the task only wants news
				continue
			}
			body := i18n.T("desktop.n.finished_body", e.CostUSD)
			if ex, _ := notify.AnswerExcerpt(e.Answer); ex != "" { // the answer's opening line(s)
				body += "\n" + truncate(strings.Join(strings.Fields(ex), " "), 120)
			}
			s.notify(e.Kind, i18n.T("desktop.n.finished", name), body)
		case app.EventRunFailed:
			s.notify(e.Kind, i18n.T("desktop.n.failed", name), truncate(e.Detail, 160))
		case app.EventApprovalNeeded:
			s.notify(e.Kind, i18n.T("desktop.n.approval", name), i18n.T("desktop.n.approval_body", e.Count))
		case app.EventBudgetBreached:
			detail := strings.ReplaceAll(e.Detail, "task/"+e.TaskID, name)
			s.notify(e.Kind, i18n.T("desktop.n.budget", name), truncate(detail, 160))
		case app.EventChannelDown:
			s.notify(e.Kind, i18n.T("notify.channel_down", e.TaskName, e.Count), truncate(e.Detail, 160))
		case app.EventChannelUp:
			s.notify(e.Kind, i18n.T("notify.channel_up", e.TaskName), i18n.T("notify.channel_up_body"))
		}
	}
}

func truncate(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}

// downloadsDir is where the save dialog starts: ~/Downloads when it exists, else home.
func downloadsDir() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	if st, err := os.Stat(filepath.Join(home, "Downloads")); err == nil && st.IsDir() {
		return filepath.Join(home, "Downloads")
	}
	return home
}
