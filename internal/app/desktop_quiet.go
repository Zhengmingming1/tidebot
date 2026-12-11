package app

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"time"

	"github.com/Zhengmingming1/tidebot/internal/i18n"
	"github.com/Zhengmingming1/tidebot/internal/notify"
)

// desktopHeldShown is how many held titles the end-of-window summary lists by name.
const desktopHeldShown = 3

// desktopHeld counts the desktop system notices quiet hours held back and keeps the
// first few titles for the summary shown when the window ends. The count is also kept
// in the settings table (desktopHeldKey), so quitting or restarting the desktop app
// during the window (or a crash, an OS update reboot) no longer drops the summary.
type desktopHeld struct {
	mu     sync.Mutex
	loaded bool
	n      int
	titles []string
}

// desktopHeldKey stores what quiet hours held for the desktop: {"n":…,"titles":[…]}.
// Not a user setting; written only by the desktop shell's loop, removed (set to
// "null") once the summary is shown.
const desktopHeldKey = "desktop.quiet_held"

type desktopHeldState struct {
	N      int      `json:"n"`
	Titles []string `json:"titles"`
}

// deskHeldLoadLocked reads what an earlier run of the desktop app held, once per process.
// h.mu must be held.
func (a *App) deskHeldLoadLocked(ctx context.Context) {
	h := &a.deskHeld
	if h.loaded || a.Auth == nil {
		return
	}
	raw, err := a.Auth.GetSetting(ctx, desktopHeldKey)
	if err != nil {
		return // try again on the next call
	}
	h.loaded = true
	var st desktopHeldState
	if raw == "" || json.Unmarshal([]byte(raw), &st) != nil || st.N <= 0 {
		return
	}
	if len(st.Titles) > desktopHeldShown {
		st.Titles = st.Titles[:desktopHeldShown]
	}
	h.n += st.N
	for _, t := range st.Titles {
		if len(h.titles) < desktopHeldShown {
			h.titles = append(h.titles, t)
		}
	}
}

// deskHeldSaveLocked writes the current count (n 0 clears it). h.mu must be held.
func (a *App) deskHeldSaveLocked(ctx context.Context) {
	h := &a.deskHeld
	if a.Auth == nil {
		return
	}
	v := "null"
	if h.n > 0 {
		b, err := json.Marshal(desktopHeldState{N: h.n, Titles: h.titles})
		if err != nil {
			return
		}
		v = string(b)
	}
	if err := a.Auth.SetSetting(ctx, desktopHeldKey, v); err != nil && a.Log != nil {
		a.Log.Warn("desktop quiet hours: save held notices", "error", err)
	}
}

// notifyNow is the clock the quiet-hours check uses (the notify service's, for tests).
func (a *App) notifyNow() time.Time {
	if a.Notify != nil && a.Notify.Now != nil {
		return a.Notify.Now()
	}
	return time.Now()
}

// desktopQuiet: the "Quiet hours" setting (Settings › Notifications) is on right now.
func (a *App) desktopQuiet(ctx context.Context) bool {
	if a.Auth == nil {
		return false
	}
	q, _ := a.settingString(ctx, "notify.quiet")
	return q != "" && notify.InQuiet(q, a.notifyNow().In(a.Loc()))
}

// desktopHoldable: a notice quiet hours may hold. Urgent events (over budget, paused
// after failures / missing skill, agent config changed) are shown at once, like on the
// channels; so is a run the owner started by hand (they are at the computer, waiting).
func desktopHoldable(e Event) bool {
	if urgentEvents[e.Kind] {
		return false
	}
	if (e.Kind == EventRunFinished || e.Kind == EventRunFailed) && handTriggers[e.Trigger] {
		return false
	}
	return true
}

// DesktopDeliver is the system notification to show now for a bus event: DesktopNotice,
// except that non-urgent notices of scheduled / triggered runs, approvals and channel
// health are held while quiet hours are on and summed up by DesktopHeldDue when the
// window ends. Before, the desktop ignored quiet hours (only chat channels and email
// held their messages), so a 22:00-08:00 window still lit up the screen and played the
// system sound for every failed run at night while the setting said "held during the
// window and sent together when it ends".
func (a *App) DesktopDeliver(e Event) (title, body string, ok bool) {
	title, body, ok = a.DesktopNotice(e)
	if !ok || !desktopHoldable(e) || !a.desktopQuiet(context.Background()) {
		return title, body, ok
	}
	ctx := context.Background()
	h := &a.deskHeld
	h.mu.Lock()
	a.deskHeldLoadLocked(ctx)
	h.n++
	if len(h.titles) < desktopHeldShown {
		h.titles = append(h.titles, title)
	}
	a.deskHeldSaveLocked(ctx)
	h.mu.Unlock()
	return "", "", false
}

// DesktopHeldDue returns the one summary notice for what quiet hours held, once the
// window is over (or the setting was cleared), and forgets them; ok is false while
// nothing is held or the window is still on. The bell keeps every notice in full.
func (a *App) DesktopHeldDue() (title, body string, ok bool) {
	ctx := context.Background()
	h := &a.deskHeld
	h.mu.Lock()
	a.deskHeldLoadLocked(ctx)
	n := h.n
	h.mu.Unlock()
	if n == 0 || a.desktopQuiet(ctx) {
		return "", "", false
	}
	h.mu.Lock()
	n, titles := h.n, h.titles
	h.n, h.titles = 0, nil
	if n > 0 {
		a.deskHeldSaveLocked(ctx)
	}
	h.mu.Unlock()
	if n == 0 {
		return "", "", false
	}
	a.syncLang(context.Background())
	lines := append([]string(nil), titles...)
	if n > len(titles) {
		lines = append(lines, i18n.T("desktop.n.held_more", n-len(titles)))
	}
	return i18n.T("notify.held_title", n), strings.Join(lines, "\n"), true
}

// WatchDesktop shows a system notification (via show) for each bus event the desktop
// speaks about, holding non-urgent ones during quiet hours, and checks every tick
// whether a quiet window has ended. A summary still owed from before the desktop app
// last quit is shown at once when the window is already over. It returns when ch
// closes or ctx is done.
func (a *App) WatchDesktop(ctx context.Context, ch <-chan Event, tick time.Duration, show func(id, title, body string)) {
	if title, body, ok := a.DesktopHeldDue(); ok {
		show("held", title, body)
	}
	t := time.NewTicker(tick)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case e, open := <-ch:
			if !open {
				return
			}
			if title, body, ok := a.DesktopDeliver(e); ok {
				show(e.Kind, title, body)
			}
		case <-t.C:
			if title, body, ok := a.DesktopHeldDue(); ok {
				show("held", title, body)
			}
		}
	}
}
