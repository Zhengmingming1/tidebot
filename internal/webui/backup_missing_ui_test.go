package webui

import (
	"encoding/json"
	"strings"
	"testing"
)

// TestBackupListMissingPill: a backup whose file is gone shows an escaped
// "File missing" pill with the explanation in its tooltip, in both languages.
func TestBackupListMissingPill(t *testing.T) {
	src := strings.ReplaceAll(appJSSource(t), "\r\n", "\n")
	want := `(x.missing ? ' <span class="pill sm warn" data-tip="' + esc(T("set.bk_missing_tip")) + '">' + esc(T("set.bk_missing")) + "</span>" : "")`
	if !strings.Contains(src, want) {
		t.Fatalf("backup list does not mark missing files: %s", want)
	}
	for _, lang := range []string{"zh-CN", "en"} {
		raw, _ := Static.ReadFile("static/i18n/" + lang + ".json")
		var m map[string]string
		if err := json.Unmarshal(raw, &m); err != nil {
			t.Fatal(err)
		}
		for _, k := range []string{"set.bk_missing", "set.bk_missing_tip"} {
			if strings.TrimSpace(m[k]) == "" {
				t.Errorf("%s: %s empty", lang, k)
			}
		}
	}
}
