package main

import (
	"strings"
	"testing"

	"github.com/Zhengmingming1/tidebot/internal/i18n"
)

// Settings › Data used to show "agentctl backup restore <file>", which did not
// exist (usage: ls|create|delete, or "cannot connect" with agentd stopped as
// restore requires). It now points at the real command, before dialing agentd.
func TestBackupRestorePointsAtAgentdRestore(t *testing.T) {
	t.Cleanup(func() { i18n.SetLang("") })
	for _, lang := range []string{"en", "zh-CN"} {
		i18n.SetLang(lang)
		err := validateArgs("backup", []string{"restore", "/b/x.agentbak"})
		if err == nil || !strings.Contains(err.Error(), "agentd restore /b/x.agentbak") || !strings.Contains(err.Error(), "TIDEBOT_BACKUP_PASSPHRASE") {
			t.Errorf("%s: validateArgs = %v", lang, err)
		}
		if err := validateArgs("backups", []string{"restore"}); err == nil || !strings.Contains(err.Error(), "agentd restore <file.agentbak>") {
			t.Errorf("%s: no file: %v", lang, err)
		}
		f := &fakeCaller{}
		if err := backupCmd(f, []string{"restore", "--x", "b.agentbak"}, &strings.Builder{}, func(string) string { return "" }); err == nil || !strings.Contains(err.Error(), "agentd restore b.agentbak") {
			t.Errorf("%s: backupCmd = %v", lang, err)
		}
		if len(f.calls) != 0 {
			t.Errorf("restore reached the daemon: %+v", f.calls)
		}
	}
}
