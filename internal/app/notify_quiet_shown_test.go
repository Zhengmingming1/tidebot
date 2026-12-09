package app

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/Zhengmingming1/tidebot/internal/notify"
)

// TestNotifyOverviewFlagsBadQuiet: notify.overview shows a stored quiet-hours window
// tidied when it applies, and flags one that never applies (saved before the server
// checked windows) with the reason. Before, "24:00-08:00" came back as typed with no
// flag: the box looked set while quiet hours were off all day.
func TestNotifyOverviewFlagsBadQuiet(t *testing.T) {
	a := newTestApp(t)
	ctx := context.Background()
	day := time.Date(2026, 12, 9, 0, 0, 0, 0, time.UTC)
	applies := func(spec string) bool {
		for m := 0; m < 24*60; m++ {
			if notify.InQuiet(spec, day.Add(time.Duration(m)*time.Minute)) {
				return true
			}
		}
		return false
	}
	for _, c := range []struct{ stored, shown, bad string }{
		{"", "", ""},
		{"22:00-08:00", "22:00-08:00", ""},
		{"9:00-17:00", "09:00-17:00", ""},
		{"22：00～08：00", "22:00-08:00", ""},
		{"24:00-08:00", "24:00-08:00", "quiet_format"},
		{"22:60-08:00", "22:60-08:00", "quiet_format"},
		{"later", "later", "quiet_format"},
		{"22:00-22:00", "22:00-22:00", "quiet_same"},
	} {
		b, _ := json.Marshal(c.stored)
		if err := a.Auth.SetSetting(ctx, "notify.quiet", string(b)); err != nil {
			t.Fatal(err)
		}
		out, err := a.CallExt(ctx, "notify.overview", json.RawMessage(`{}`))
		if err != nil {
			t.Fatal(err)
		}
		m := out.(map[string]any)
		bad, flagged := m["quiet_error"]
		if m["quiet"] != c.shown || (c.bad == "") == flagged || (flagged && bad != c.bad) {
			t.Errorf("stored %q: quiet %v quiet_error %v, want %q %q", c.stored, m["quiet"], bad, c.shown, c.bad)
		}
		// the flag tells the truth: a flagged window never holds anything, an
		// unflagged non-empty one does
		if c.stored != "" && applies(c.stored) == (c.bad != "") {
			t.Errorf("stored %q: applies=%v but flag %q", c.stored, applies(c.stored), c.bad)
		}
	}
}
