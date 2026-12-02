package webui

import (
	"context"
	"errors"
	"net/http"
	"testing"
)

type fakeMissingCaps struct {
	list  []MissingCapability
	calls int
}

func (f *fakeMissingCaps) CapabilityRequest(_ context.Context, action string, _ CapabilityRequest) (any, error) {
	if action != "missing_files" {
		return nil, errors.New("unexpected action " + action)
	}
	f.calls++
	return f.list, nil
}

// TestMissingWorkspacesListsExtensionsWithoutFiles: after a restore, the same
// one-time notice lists extensions whose current files are missing, even when
// every working folder exists; extensions are only checked while the notice is
// pending; once they are reinstalled the notice clears itself.
func TestMissingWorkspacesListsExtensionsWithoutFiles(t *testing.T) {
	c := login(t)
	ctx := context.Background()
	f := &fakeMissingCaps{list: []MissingCapability{{ID: "git-cap", Title: "Docs", SourceKind: "git", Refetchable: true}, {ID: "pkg", Title: "Pkg", SourceKind: "bundle"}}}
	c.s.deps.Capabilities = f

	code, out := c.json(http.MethodGet, "/api/tasks/missing-workspaces", nil)
	if code != 200 || out["pending"] != false || f.calls != 0 {
		t.Fatalf("not pending: %d %v calls=%d", code, out, f.calls)
	}
	if caps, ok := out["capabilities"].([]any); !ok || len(caps) != 0 {
		t.Fatalf("capabilities should be an empty array: %v", out["capabilities"])
	}
	if err := MarkMissingWorkspaceNotice(ctx, c.s.deps.DB); err != nil {
		t.Fatal(err)
	}
	code, out = c.json(http.MethodGet, "/api/tasks/missing-workspaces", nil)
	if code != 200 || out["pending"] != true {
		t.Fatalf("pending with missing extensions: %d %v", code, out)
	}
	caps, _ := out["capabilities"].([]any)
	if len(caps) != 2 {
		t.Fatalf("capabilities %v", out["capabilities"])
	}
	first := caps[0].(map[string]any)
	second := caps[1].(map[string]any)
	if first["id"] != "git-cap" || first["refetchable"] != true || second["refetchable"] != false || second["source_kind"] != "bundle" {
		t.Fatalf("rows %v %v", first, second)
	}

	f.list = nil
	code, out = c.json(http.MethodGet, "/api/tasks/missing-workspaces", nil)
	if code != 200 || out["pending"] != false {
		t.Fatalf("auto-dismiss after reinstall: %d %v", code, out)
	}
	if pending, err := missingWorkspaceNoticePending(ctx, c.s.deps.DB); err != nil || pending {
		t.Fatalf("flag still pending: %v %v", pending, err)
	}
}
