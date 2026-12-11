package webui

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
)

// Settings › Data showed "agentctl backup restore <file>", a command that does
// not exist; restore is "agentd restore" with agentd stopped. The passphrase
// and rollback notes go in a tooltip on the row.
func TestSettingsRestoreCommand(t *testing.T) {
	for _, f := range []string{"src/settings-security.js", "static/app.js"} {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		s := string(b)
		if strings.Contains(s, "agentctl backup restore") {
			t.Errorf("%s still shows agentctl backup restore", f)
		}
		if !strings.Contains(s, `"agentd restore <file.agentbak>"`) || !strings.Contains(s, `T("set.restore_tip")`) {
			t.Errorf("%s: restore row not pointing at agentd restore with a tip", f)
		}
	}
	src, _ := os.ReadFile("src/settings-security.js")
	if !strings.Contains(string(src), `' tabindex="0" data-tip="' + esc(tip) + '"'`) {
		t.Error("row tip must be escaped and keyboard reachable")
	}
	for _, lang := range []string{"zh-CN", "en"} {
		b, err := os.ReadFile("static/i18n/" + lang + ".json")
		if err != nil {
			t.Fatal(err)
		}
		var m map[string]string
		if err := json.Unmarshal(b, &m); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(m["set.restore_sub"], "{cmd}") || !strings.Contains(m["set.restore_tip"], "TIDEBOT_BACKUP_PASSPHRASE") || !strings.Contains(m["set.restore_tip"], "pre-restore") {
			t.Errorf("%s: restore texts %q / %q", lang, m["set.restore_sub"], m["set.restore_tip"])
		}
	}
}
