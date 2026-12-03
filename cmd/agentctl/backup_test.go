package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Zhengmingming1/tidebot/internal/i18n"
)

type fakeCall struct {
	method string
	params map[string]any
}

type fakeCaller struct {
	calls   []fakeCall
	answers map[string]string
	err     error
}

func (f *fakeCaller) Call(method string, params any, out any) error {
	b, _ := json.Marshal(params)
	var p map[string]any
	_ = json.Unmarshal(b, &p)
	f.calls = append(f.calls, fakeCall{method, p})
	if f.err != nil {
		return f.err
	}
	if a, ok := f.answers[method]; ok && out != nil {
		return json.Unmarshal([]byte(a), out)
	}
	return nil
}

func run(t *testing.T, f *fakeCaller, env map[string]string, args ...string) (string, error) {
	t.Helper()
	var w bytes.Buffer
	err := backupCmd(f, args, &w, func(k string) string { return env[k] })
	return w.String(), err
}

func TestBackupList(t *testing.T) {
	i18n.SetLang("en")
	t.Cleanup(func() { i18n.SetLang("") })
	f := &fakeCaller{answers: map[string]string{"backups.list": `[
		{"id":"bak_a","kind":"auto","created_at":"2026-12-01T00:00:00Z","size_bytes":5242880,"path":"/h/backups/a.agentbak","in_folder":true},
		{"id":"bak_b","kind":"manual","created_at":"2026-11-30T00:00:00Z","size_bytes":900,"path":"/mnt/usb/b.agentbak"},
		{"id":"bak_c","kind":"manual","created_at":"2026-11-29T00:00:00Z","size_bytes":2048,"path":"/gone/c.agentbak","missing":true}]`}}
	out, err := run(t, f, nil) // bare "agentctl backup" lists
	if err != nil {
		t.Fatal(err)
	}
	if f.calls[0].method != "backups.list" {
		t.Fatalf("calls %v", f.calls)
	}
	lines := strings.Split(strings.TrimSpace(out), "\n")
	for i, l := range lines[1:] {
		if !strings.HasSuffix(l, []string{"backups folder", "elsewhere", "file missing"}[i]) {
			t.Fatalf("WHERE must be the last column: %q", l)
		}
	}
	if len(lines) != 4 || !strings.HasPrefix(lines[0], "ID") {
		t.Fatalf("out:\n%s", out)
	}
	for i, want := range [][]string{{"bak_a", "5.0 MB", "backups folder"}, {"bak_b", "900 B", "elsewhere"}, {"bak_c", "2.0 KB", "file missing"}} {
		for _, s := range want {
			if !strings.Contains(lines[i+1], s) {
				t.Fatalf("line %d lacks %q: %s", i+1, s, lines[i+1])
			}
		}
	}

	f = &fakeCaller{answers: map[string]string{"backups.list": `[]`}}
	if out, _ := run(t, f, nil, "ls"); !strings.Contains(out, "No backups yet") {
		t.Fatalf("empty: %q", out)
	}
	f = &fakeCaller{answers: map[string]string{"backups.list": `null`}}
	if out, _ := run(t, f, nil, "ls", "--json"); strings.TrimSpace(out) != "[]" {
		t.Fatalf("json empty: %q", out)
	}
}

func TestBackupCreate(t *testing.T) {
	i18n.SetLang("en")
	t.Cleanup(func() { i18n.SetLang("") })
	f := &fakeCaller{answers: map[string]string{"backup.create": `{"path":"/h/backups/x.agentbak"}`}}
	out, err := run(t, f, nil, "create")
	if err != nil || !strings.Contains(out, "/h/backups/x.agentbak") {
		t.Fatalf("%q %v", out, err)
	}
	p := f.calls[0].params
	if f.calls[0].method != "backup.create" || p["out"] != nil || p["passphrase"] != nil || p["include_artifacts"] != false {
		t.Fatalf("plain create params %v", p)
	}

	// --out is made absolute here: the daemon's working directory is not ours.
	wd, _ := os.Getwd()
	f = &fakeCaller{}
	if _, err := run(t, f, nil, "create", "--out", "rel.agentbak", "--include-artifacts"); err != nil {
		t.Fatal(err)
	}
	p = f.calls[0].params
	if p["out"] != filepath.Join(wd, "rel.agentbak") || p["include_artifacts"] != true {
		t.Fatalf("out params %v", p)
	}

	// Secrets only on request, and the passphrase only from the environment.
	f = &fakeCaller{}
	_, err = run(t, f, nil, "create", "--with-secrets")
	if err == nil || !strings.Contains(err.Error(), "TIDEBOT_BACKUP_PASSPHRASE") || len(f.calls) != 0 {
		t.Fatalf("missing passphrase: %v %v", err, f.calls)
	}
	f = &fakeCaller{}
	if _, err := run(t, f, map[string]string{"MY_PW": "s3"}, "create", "--with-secrets", "--passphrase-env", "MY_PW"); err != nil {
		t.Fatal(err)
	}
	if f.calls[0].params["passphrase"] != "s3" {
		t.Fatalf("passphrase params %v", f.calls[0].params)
	}
	f = &fakeCaller{}
	if _, err := run(t, f, map[string]string{"TIDEBOT_BACKUP_PASSPHRASE": "pw"}, "create"); err != nil || f.calls[0].params["passphrase"] != nil {
		t.Fatalf("env alone must not add secrets: %v", f.calls[0].params)
	}
}

func TestBackupDelete(t *testing.T) {
	i18n.SetLang("en")
	t.Cleanup(func() { i18n.SetLang("") })
	for ans, want := range map[string]string{
		`{"file_removed":true}`: "and its file",
		`{"file_kept":true}`:    "file was left where it is",
		`{}`:                    "already gone",
	} {
		f := &fakeCaller{answers: map[string]string{"backups.delete": ans}}
		out, err := run(t, f, nil, "delete", "bak_x")
		if err != nil || !strings.Contains(out, want) || !strings.Contains(out, "bak_x") {
			t.Fatalf("%s: %q %v", ans, out, err)
		}
		if f.calls[0].method != "backups.delete" || f.calls[0].params["id"] != "bak_x" {
			t.Fatalf("calls %v", f.calls)
		}
	}
	f := &fakeCaller{}
	if _, err := run(t, f, nil, "rm", "--id", "bak_y"); err != nil || f.calls[0].params["id"] != "bak_y" {
		t.Fatalf("--id: %v %v", err, f.calls)
	}
	f = &fakeCaller{}
	if _, err := run(t, f, nil, "delete"); err == nil || len(f.calls) != 0 {
		t.Fatal("delete without id must fail before calling")
	}
	f = &fakeCaller{err: errors.New("rpc backups.delete: backup not found")}
	if _, err := run(t, f, nil, "delete", "bak_z"); err == nil {
		t.Fatal("daemon error must surface")
	}
	if _, err := run(t, &fakeCaller{}, nil, "bogus"); err == nil || !strings.Contains(err.Error(), "backup ls|create|delete") {
		t.Fatalf("unknown sub: %v", err)
	}
}

// Both languages list the backup command in the usage text, and the update
// line sits with the other commands rather than after the footer.
func TestUsageMentionsBackup(t *testing.T) {
	t.Cleanup(func() { i18n.SetLang("") })
	for _, l := range []string{"en", "zh-CN"} {
		i18n.SetLang(l)
		u := i18n.T("cli.usage")
		if !strings.Contains(u, "agentctl backup") {
			t.Fatalf("%s usage lacks backup", l)
		}
		if strings.Index(u, "agentctl update") > strings.Index(u, "TIDEBOT_LANG") {
			t.Fatalf("%s: update line after the footer", l)
		}
	}
}

// Before: create ignored flags it did not know, so "--passphrase" (once shown
// in Settings) silently made a backup without secrets.
func TestBackupCreateRejectsUnknownFlags(t *testing.T) {
	i18n.SetLang("en")
	t.Cleanup(func() { i18n.SetLang("") })
	for _, args := range [][]string{
		{"create", "--passphrase"},
		{"create", "--passphrase=hunter2"},
		{"create", "--password", "x"},
		{"create", "--with-secret"},
		{"create", "--include-artifacts=false"},
		{"create", "extra"},
	} {
		f := &fakeCaller{}
		_, err := run(t, f, map[string]string{"TIDEBOT_BACKUP_PASSPHRASE": "pw"}, args...)
		if err == nil || len(f.calls) != 0 {
			t.Fatalf("%v: err %v calls %v", args, err, f.calls)
		}
		if strings.Contains(args[1], "pass") && !strings.Contains(err.Error(), "--with-secrets") {
			t.Fatalf("%v: should point at --with-secrets: %v", args, err)
		}
	}
	// Known flags, with values in both spellings, still go through.
	out := filepath.Join(t.TempDir(), "new.agentbak")
	f := &fakeCaller{answers: map[string]string{"backup.create": `{"path":"x"}`}}
	if _, err := run(t, f, map[string]string{"PW": "pw"}, "create", "--out", out, "--include-artifacts", "--with-secrets", "--passphrase-env=PW"); err != nil {
		t.Fatal(err)
	}
	if len(f.calls) != 1 || f.calls[0].params["passphrase"] != "pw" {
		t.Fatalf("calls %v", f.calls)
	}
}

func TestBackupCreateOutExists(t *testing.T) {
	i18n.SetLang("zh-CN")
	t.Cleanup(func() { i18n.SetLang("") })
	out := filepath.Join(t.TempDir(), "old.agentbak")
	os.WriteFile(out, []byte("x"), 0o600)
	f := &fakeCaller{}
	_, err := run(t, f, nil, "create", "--out", out)
	if err == nil || !strings.Contains(err.Error(), "已存在") || !strings.Contains(err.Error(), out) || len(f.calls) != 0 {
		t.Fatalf("err %v calls %v", err, f.calls)
	}
}
