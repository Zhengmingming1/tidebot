package main

import (
	"strings"
	"testing"

	"github.com/Zhengmingming1/tidebot/internal/i18n"
)

func TestValidateArgsAcceptsDocumentedCommands(t *testing.T) {
	i18n.SetLang("en")
	t.Cleanup(func() { i18n.SetLang("") })
	ok := [][]string{
		{"status"}, {"providers"}, {"providers", "list"}, {"version"},
		{"call", "context.policy.get", "{}"}, {"run"},
		{"update", "check"}, {"update", "apply"},
		{"tasks", "ls"}, {"tasks", "get", "t1"}, {"tasks", "get", "--id", "t1"},
		{"tasks", "create", "--name", "N", "--prompt", "-starts with a dash", "--cron", "0 9 * * *", "--workspace", "/w", "--mode", "edit", "--effort=high", "--skill", "s", "--skill-version", "v"},
		{"tasks", "pause", "t1"}, {"tasks", "resume", "--id", "t1"}, {"tasks", "run", "t1"}, {"tasks", "versions", "--id=t1"},
		{"tasks", "rollback", "--id", "t", "--version", "v", "--reason", "r"},
		{"tasks", "tag", "--id", "t", "--tag", "prod", "--version", "v"},
		{"runs"}, {"runs", "--task", "t1"}, {"runs", "stop", "--id", "r1"}, {"runs", "stop", "r1"},
		{"amend", "propose", "--task", "t", "--text", "x"}, {"amend", "list", "--task", "t", "--status", "pending"},
		{"amend", "confirm", "--batch", "b", "--only", "a,b"}, {"amend", "reject", "--id", "a"},
		{"amend", "resolve", "--id", "a", "--resolution", "keep"},
		{"skills", "import", "--name", "n", "--dir", "/d", "--confirm-risk"}, {"skills", "ls"},
		{"skills", "rollback", "--id", "s", "--version", "v"}, {"skills", "pin", "--task", "t", "--skill", "s", "--version", "v"},
		{"spend"}, {"spend", "--day", "2026-12-01"}, {"spend", "summary", "--day=2026-12-01"},
		{"spend", "set-budget", "--scope", "global", "--max-usd", "5.5", "--max-tokens", "0"},
		{"webui"}, {"webui", "on"}, {"webui", "off"}, {"webui", "status"},
		{"auth", "set-password"}, {"auth", "set-password", "--password-env", "PW"}, {"auth", "set-password", "--password", "x"},
		{"auth", "totp-setup", "--secret", "S", "--code", "123456"}, {"auth", "totp-disable"},
		{"backup"}, {"backup", "--json"}, {"backups", "ls", "--json"}, {"backup", "delete", "bak_1"}, {"backup", "rm", "--id", "bak_1"},
		{"backup", "create", "--out", "/x.agentbak", "--with-secrets", "--passphrase-env", "P"},
		// unknown subcommands keep their own usage error
		{"tasks", "frobnicate"}, {"amend"},
	}
	for _, a := range ok {
		if err := validateArgs(a[0], a[1:]); err != nil {
			t.Errorf("%q: %v", a, err)
		}
	}
}

func TestValidateArgsRejects(t *testing.T) {
	i18n.SetLang("en")
	t.Cleanup(func() { i18n.SetLang("") })
	bad := []struct {
		args []string
		want string
	}{
		{[]string{"runs", "--taks", "t1"}, "unknown flag --taks for runs"},
		{[]string{"runs", "t1"}, `unexpected argument "t1"`},
		{[]string{"tasks", "create", "--name", "N", "--prompt", "p", "--max-usd", "1"}, "unknown flag --max-usd for tasks create"},
		{[]string{"tasks", "create", "--name"}, "--name needs a value"},
		{[]string{"tasks", "pause", "a", "b"}, `unexpected argument "b"`},
		{[]string{"tasks", "ls", "--all"}, "unknown flag --all for tasks ls"},
		{[]string{"spend", "set-budget", "--max_usd", "5"}, "unknown flag --max_usd"},
		{[]string{"spend", "set-budget", "--max-usd", "5usd"}, `--max-usd needs a number >= 0, got "5usd"`},
		{[]string{"spend", "set-budget", "--max-usd", "-1"}, "needs a number >= 0"},
		{[]string{"spend", "set-budget", "--max-usd=NaN"}, "needs a number >= 0"},
		{[]string{"spend", "set-budget", "--max-usd", "Inf"}, "needs a number >= 0"},
		{[]string{"spend", "set-budget", "--max-tokens", "1.5"}, `--max-tokens needs a whole number >= 0, got "1.5"`},
		{[]string{"skills", "import", "--dir", "/d", "--confirm-risk=1"}, "unknown flag --confirm-risk=1"},
		{[]string{"webui", "on", "--port", "1"}, "unknown flag --port for webui on"},
		{[]string{"status", "--verbose"}, "unknown flag --verbose for status"},
		{[]string{"auth", "set-password", "--pasword", "x"}, "unknown flag --pasword"},
		{[]string{"backup", "--jsno"}, "unknown flag --jsno for backup ls"},
		{[]string{"backup", "create", "--passphrase", "x"}, "--with-secrets"},
	}
	for _, c := range bad {
		err := validateArgs(c.args[0], c.args[1:])
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%q: got %v, want %q", c.args, err, c.want)
		}
	}
}

func TestSplitSubDefaultsWhenFirstArgIsAFlag(t *testing.T) {
	for _, c := range []struct {
		cmd  string
		args []string
		sub  string
		rest int
	}{
		{"spend", nil, "summary", 0},
		{"spend", []string{"--day", "d"}, "summary", 2},
		{"spend", []string{"set-budget", "--max-usd", "1"}, "set-budget", 2},
		{"backup", []string{"--json"}, "ls", 1},
		{"backup", []string{"create"}, "create", 0},
		{"tasks", []string{"--id", "x"}, "", 2},
	} {
		sub, rest := splitSub(c.cmd, c.args)
		if sub != c.sub || len(rest) != c.rest {
			t.Errorf("%s %q: got %q %q", c.cmd, c.args, sub, rest)
		}
	}
}

func TestBareBackupJSONLists(t *testing.T) {
	f := &fakeCaller{answers: map[string]string{"backups.list": `[]`}}
	out, err := run(t, f, nil, "--json")
	if err != nil || strings.TrimSpace(out) != "[]" || f.calls[0].method != "backups.list" {
		t.Fatalf("out %q err %v calls %v", out, err, f.calls)
	}
}

func TestRunsCellUnwrapsNullable(t *testing.T) {
	for _, c := range []struct {
		in   any
		want string
	}{
		{map[string]any{"String": "kimi-coding", "Valid": true}, "kimi-coding"},
		{map[string]any{"String": "", "Valid": false}, "-"},
		{nil, "-"},
		{"succeeded", "succeeded"},
	} {
		if got := cell(c.in); got != c.want {
			t.Errorf("cell(%v) = %q, want %q", c.in, got, c.want)
		}
	}
}
