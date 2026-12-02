package app

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Zhengmingming1/tidebot/internal/ipc"
)

// listLike: methods whose answer is a list of rows (reads only, safe to call with any params).
func listLike(m string) bool {
	return strings.HasSuffix(m, ".list") || strings.HasSuffix(m, ".proposals")
}

// On a fresh install the list methods answered null over IPC: `agentctl tasks ls`,
// `skills ls` and `amend list` printed "null", so `jq '.[]'` failed until the first
// task existed. Now every list method answers [], over IPC and over /api/rpc/.
func TestRPCEmptyListsAreArrays(t *testing.T) {
	a := newTestApp(t)
	srv := ipc.NewServer(a.Log)
	a.RegisterRPC(srv)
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
	call := func(m string, p any) (string, error) {
		var out json.RawMessage
		err := cli.Call(m, p, &out)
		return string(out), err
	}

	// the methods agentctl prints, on an empty install
	for _, m := range []string{"tasks.list", "skills.list", "runs.list", "skills.proposals"} {
		got, err := call(m, map[string]any{})
		if err != nil || got != "[]" {
			t.Fatalf("%s = %q, %v; want []", m, got, err)
		}
	}
	tid := mkTask(t, a, "empty lists")
	for _, m := range []string{"amendments.list", "runs.list"} {
		got, err := call(m, map[string]any{"task_id": tid})
		if err != nil || got != "[]" {
			t.Fatalf("%s(task) = %q, %v; want []", m, got, err)
		}
	}
	if got, _ := call("tasks.list", nil); !strings.HasPrefix(got, "[{") {
		t.Fatalf("tasks.list with a task = %s", got)
	}

	// every list method, present and future: never null (an error is fine, e.g. missing params)
	n := 0
	for _, m := range srv.Methods() {
		if !listLike(m) {
			continue
		}
		n++
		if got, err := call(m, map[string]any{"task_id": tid}); err == nil && got == "null" {
			t.Errorf("IPC %s answered null", m)
		}
	}
	if n < 8 {
		t.Fatalf("only %d list methods registered: %v", n, srv.Methods())
	}
	// the WebUI path (/api/rpc/<method>) goes through CallExt, not the IPC server
	for m := range a.extRPC() {
		if !listLike(m) {
			continue
		}
		out, err := a.CallExt(ctx, m, json.RawMessage(`{}`))
		if b, _ := json.Marshal(out); err == nil && string(b) == "null" {
			t.Errorf("/api/rpc/%s answered null", m)
		}
	}
}
