package webui

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
)

// TestNotifyQuietStoredBadUI: the notifications page marks a stored quiet-hours window
// that never applied (quiet_error from notify.overview): red box, the reason in its
// tooltip and one line under the hint; a successful save clears all three.
func TestNotifyQuietStoredBadUI(t *testing.T) {
	b, err := os.ReadFile("src/settings-security.js")
	if err != nil {
		t.Fatal(err)
	}
	src := string(b)
	for _, want := range []string{
		`ntQuietBadAttrs(o.quiet_error)`,
		`' aria-invalid="true" title="' + esc(T("set.quiet_stored_bad_tip", { why: T("set." + code) }))`,
		`'<span class="nt-quiet-bad">' + esc(T("set.quiet_stored_bad"))`,
		`inp.removeAttribute("title");`,
		`if (bad) bad.remove();`,
	} {
		if !strings.Contains(src, want) {
			t.Errorf("settings-security.js lacks %s", want)
		}
	}
	css, _ := os.ReadFile("src/styles.css")
	if !strings.Contains(string(css), ".nt-quiet-bad { display: block; color: var(--danger); }") {
		t.Error("no .nt-quiet-bad style")
	}
	for lang, want := range map[string]string{"zh-CN": "没有生效", "en": "never applied"} {
		raw, err := os.ReadFile("static/i18n/" + lang + ".json")
		if err != nil {
			t.Fatal(err)
		}
		var m map[string]string
		if err := json.Unmarshal(raw, &m); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(m["set.quiet_stored_bad"], want) {
			t.Errorf("%s set.quiet_stored_bad = %q", lang, m["set.quiet_stored_bad"])
		}
		if tip := m["set.quiet_stored_bad_tip"]; !strings.Contains(tip, want) || !strings.Contains(tip, "{why}") {
			t.Errorf("%s set.quiet_stored_bad_tip = %q", lang, tip)
		}
	}
}
