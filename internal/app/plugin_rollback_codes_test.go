package app

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func stagePlugin(t *testing.T, a *App, id, ver string, approve bool) string {
	t.Helper()
	d := t.TempDir()
	y := "id: " + id + "\nname: P\nversion: " + ver + "\npermissions:\n  host_api: [kv]\n"
	if err := os.WriteFile(filepath.Join(d, "plugin.yaml"), []byte(y), 0o644); err != nil {
		t.Fatal(err)
	}
	v, err := a.Plugins.Stage(context.Background(), d, "")
	if err != nil {
		t.Fatal(err)
	}
	if approve {
		if err := a.Plugins.Approve(context.Background(), v.ID, v.Requested); err != nil {
			t.Fatal(err)
		}
	}
	return v.ID
}

// plugins.rollback answers a refused switch with a status and code the extension drawer
// can explain (before: all 500 with an English string).
func TestPluginsRollbackCodes(t *testing.T) {
	a := newTestApp(t)
	ctx := context.Background()
	v1 := stagePlugin(t, a, "rb-one", "1.0.0", true)
	v2 := stagePlugin(t, a, "rb-one", "1.1.0", true)
	pending := stagePlugin(t, a, "rb-one", "1.2.0", false)
	other := stagePlugin(t, a, "rb-two", "1.0.0", true)
	rb := func(id, ver string) error {
		raw, _ := json.Marshal(map[string]string{"id": id, "version_id": ver})
		_, err := a.CallExt(ctx, "plugins.rollback", raw)
		return err
	}
	wantCode(t, rb("", v1), 400, "bad_request")
	wantCode(t, rb("rb-one", ""), 400, "bad_request")
	wantCode(t, rb("rb-nope", v1), 404, "not_found")
	wantCode(t, rb("rb-one", "pver_nope"), 404, "version_not_found")
	wantCode(t, rb("rb-one", other), 400, "version_mismatch")
	wantCode(t, rb("rb-one", pending), 409, "not_approved")
	in, _ := a.Plugins.Get(ctx, "rb-one")
	if in.Current == nil || in.Current.ID != v2 {
		t.Fatalf("refused rollback moved the pointer: %+v", in.Current)
	}
	if err := rb("rb-one", v1); err != nil {
		t.Fatal(err)
	}
	if in, _ = a.Plugins.Get(ctx, "rb-one"); in.Current.ID != v1 {
		t.Fatal("rollback did not switch")
	}
}
