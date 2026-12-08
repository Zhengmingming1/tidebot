package webui

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
)

// TestNotifyDigestSelectUI: the daily digest picker lists only real hours. It used to
// start with an "Off" option that was shown while the digest still went out at 20:00 and
// that could not be saved (the change handler returned early); the server now reports
// the effective hour, so the matching option is selected.
func TestNotifyDigestSelectUI(t *testing.T) {
	b, err := os.ReadFile("src/settings-security.js")
	if err != nil {
		t.Fatal(err)
	}
	src := string(b)
	i := strings.Index(src, `id="nt-digest"`)
	if i < 0 {
		t.Fatal("digest select missing")
	}
	line := src[i : i+strings.Index(src[i:], "\n")]
	if strings.Contains(line, `<option value="">`) || strings.Contains(line, `"set.off"`) {
		t.Fatalf("digest select still offers an unsaveable Off: %s", line)
	}
	if strings.Contains(src, `if (e.target.value === "") return;`) {
		t.Fatal("digest change handler still drops a choice")
	}
	// the hints say what really happens: quiet hours send when the window ends,
	// urgent notices go out anyway, the digest is for success notices
	for _, lang := range []string{"zh-CN", "en"} {
		raw, err := os.ReadFile("static/i18n/" + lang + ".json")
		if err != nil {
			t.Fatal(err)
		}
		var m map[string]string
		if err := json.Unmarshal(raw, &m); err != nil {
			t.Fatal(err)
		}
		want := map[string][2]string{"zh-CN": {"结束时汇总发出", "紧急"}, "en": {"when it ends", "urgent"}}[lang]
		if q := m["set.quiet_sub"]; !strings.Contains(q, want[0]) || !strings.Contains(q, want[1]) {
			t.Fatalf("%s set.quiet_sub: %q", lang, q)
		}
	}
}
