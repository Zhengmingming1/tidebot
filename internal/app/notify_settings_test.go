package app

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/Zhengmingming1/tidebot/internal/webui"
)

// TestNotifySettingsValidatesQuiet: notify.settings refuses a quiet-hours window it can't
// apply (coded 400, nothing saved) and stores a valid one tidied. Before, "24:00-08:00"
// and "22:00-22:00" were saved as typed and quiet hours silently never applied; a bad
// digest hour after a valid window left the window saved and the call failing.
func TestNotifySettingsValidatesQuiet(t *testing.T) {
	a := newTestApp(t)
	ctx := context.Background()
	call := func(p any) (map[string]string, error) {
		raw, _ := json.Marshal(p)
		out, err := a.CallExt(ctx, "notify.settings", raw)
		if err != nil {
			return nil, err
		}
		m, _ := out.(map[string]string)
		return m, nil
	}
	stored := func() string { q, _ := a.settingString(ctx, "notify.quiet"); return q }
	code := func(err error) string {
		var ce *webui.CapabilityError
		if errors.As(err, &ce) && ce.Status == 400 {
			return ce.Code
		}
		return ""
	}

	if m, err := call(map[string]any{"quiet": "22：00～08：00"}); err != nil || m["quiet"] != "22:00-08:00" || stored() != "22:00-08:00" {
		t.Fatalf("full-width window = %v, %v, stored %q", m, err, stored())
	}
	for in, want := range map[string]string{"24:00-08:00": "quiet_format", "22-8": "quiet_format", "22:00-22:00": "quiet_same"} {
		if _, err := call(map[string]any{"quiet": in}); code(err) != want {
			t.Errorf("quiet %q: err %v, want code %s", in, err, want)
		}
		if stored() != "22:00-08:00" {
			t.Fatalf("quiet %q overwrote the saved window: %q", in, stored())
		}
	}
	if _, err := call(map[string]any{"quiet": "9:00-17:00", "digest_hour": 24}); code(err) != "digest_hour_range" || stored() != "22:00-08:00" {
		t.Fatalf("bad digest hour: err %v, stored %q", err, stored())
	}
	if m, err := call(map[string]any{"quiet": "9:00-17:00"}); err != nil || m["quiet"] != "09:00-17:00" {
		t.Fatalf("9:00-17:00 = %v, %v", m, err)
	}
	if m, err := call(map[string]any{"quiet": " "}); err != nil || m["quiet"] != "" || stored() != "" {
		t.Fatalf("clearing = %v, %v, stored %q", m, err, stored())
	}
	if _, err := a.CallExt(ctx, "notify.settings", json.RawMessage(`{"quiet": 5}`)); err == nil {
		t.Fatal("non-string quiet accepted")
	}
}
