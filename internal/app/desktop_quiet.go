package app

import (
	"context"
	"strings"
	"sync"
	"time"

	"github.com/Zhengmingming1/tidebot/internal/i18n"
	"github.com/Zhengmingming1/tidebot/internal/notify"
)

// desktopHeldShown is how many held titles the end-of-window summary lists by name.
const desktopHeldShown = 3

// desktopHeld counts the desktop system notices quiet hours held back and keeps the
// first few titles for the summary shown when the window ends.
type desktopHeld struct {
	mu     sync.Mutex
	n      int
	titles []string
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
	h := &a.deskHeld
	h.mu.Lock()
	h.n++
	if len(h.titles) < desktopHeldShown {
		h.titles = append(h.titles, title)
	}
	h.mu.Unlock()
	return "", "", false
}

// DesktopHeldDue returns the one summary notice for what quiet hours held, once the
// window is over (or the setting was cleared), and forgets them; ok is false while
// nothing is held or the window is still on. The bell keeps every notice in full.
func (a *App) DesktopHeldDue() (title, body string, ok bool) {
	h := &a.deskHeld
	h.mu.Lock()
	n := h.n
	h.mu.Unlock()
	if n == 0 || a.desktopQuiet(context.Background()) {
		return "", "", false
	}
	h.mu.Lock()
	n, titles := h.n, h.titles
	h.n, h.titles = 0, nil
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
// whether a quiet window has ended. It returns when ch closes or ctx is done.
func (a *App) WatchDesktop(ctx context.Context, ch <-chan Event, tick time.Duration, show func(id, title, body string)) {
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
