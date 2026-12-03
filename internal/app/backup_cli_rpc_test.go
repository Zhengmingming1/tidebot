package app

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/Zhengmingming1/tidebot/internal/ipc"
)

// agentctl backup ls|create|delete calls these three methods over IPC; keep
// them registered and keep the shapes it decodes.
func TestBackupCLIMethodsOverIPC(t *testing.T) {
	a := newTestApp(t)
	srv := ipc.NewServer(a.Log)
	a.RegisterRPC(srv)
	have := map[string]bool{}
	for _, m := range srv.Methods() {
		have[m] = true
	}
	for _, m := range []string{"backup.create", "backups.list", "backups.delete"} {
		if !have[m] {
			t.Fatalf("%s not registered", m)
		}
	}
	dir, err := os.MkdirTemp("", "tbipc") // short: macOS caps socket paths at 104 bytes
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	sock := filepath.Join(dir, "s")
	ln, err := ipc.Listen(sock)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go func() { _ = srv.Serve(ctx, ln) }()
	cli, err := ipc.DialClient(sock)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cli.Close() })

	away := filepath.Join(t.TempDir(), "mine.agentbak")
	var made struct{ Path string }
	if err := cli.Call("backup.create", map[string]any{"out": away, "include_artifacts": false}, &made); err != nil || made.Path != away {
		t.Fatalf("create: %+v %v", made, err)
	}
	var inFolder struct{ Path string }
	if err := cli.Call("backup.create", map[string]any{"include_artifacts": false}, &inFolder); err != nil {
		t.Fatal(err)
	}
	var rows []map[string]any
	if err := cli.Call("backups.list", nil, &rows); err != nil || len(rows) != 2 {
		t.Fatalf("list: %v %v", rows, err)
	}
	ids := map[string]string{}
	for _, r := range rows {
		for _, k := range []string{"id", "kind", "created_at", "size_bytes", "path"} {
			if r[k] == nil {
				t.Fatalf("row lacks %s: %v", k, r)
			}
		}
		ids[r["path"].(string)] = r["id"].(string)
	}
	var del struct {
		FileRemoved bool `json:"file_removed"`
		FileKept    bool `json:"file_kept"`
	}
	if err := cli.Call("backups.delete", map[string]string{"id": ids[away]}, &del); err != nil || del.FileRemoved || !del.FileKept {
		t.Fatalf("delete elsewhere: %+v %v", del, err)
	}
	if _, err := os.Stat(away); err != nil {
		t.Fatal("a backup saved elsewhere must stay on disk")
	}
	del.FileKept = false
	if err := cli.Call("backups.delete", map[string]string{"id": ids[inFolder.Path]}, &del); err != nil || !del.FileRemoved {
		t.Fatalf("delete in folder: %+v %v", del, err)
	}
	if _, err := os.Stat(inFolder.Path); !os.IsNotExist(err) {
		t.Fatal("the archive in the backups folder should be gone")
	}
	if err := cli.Call("backups.delete", map[string]string{"id": "bak_nope"}, nil); err == nil {
		t.Fatal("unknown id must fail")
	}
}

// A relative out path used to be resolved against agentd's working directory
// and stored relative, so the row could not be checked or deleted later.
func TestCreateBackupRejectsRelativeOut(t *testing.T) {
	a := newTestApp(t)
	wd := t.TempDir()
	old, _ := os.Getwd()
	if err := os.Chdir(wd); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chdir(old) })
	_, err := a.CreateBackup(context.Background(), BackupOptions{Out: "rel.agentbak"})
	wantCode(t, err, 400, "invalid_out")
	if ents, _ := os.ReadDir(wd); len(ents) != 0 {
		t.Fatalf("nothing should be written: %v", ents)
	}
	if n := len(backupRows(t, a)); n != 0 {
		t.Fatalf("rows %d", n)
	}
}
