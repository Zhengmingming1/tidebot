package plugin

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

// SetCurrent (the rollback / upgrade switch) answers with typed errors so the RPC layer
// can map them to 404 / 400 / 409, and a refused switch never moves the pointer or
// reports a change (before: an unknown version and another plugin's version were the
// same untyped "does not belong" string, and an unknown plugin id was not checked).
func TestSetCurrentTypedErrors(t *testing.T) {
	ctx := context.Background()
	s := newStore(t)
	changes := 0
	s.OnChange = func(context.Context, string) { changes++ }
	v1, err := s.Stage(ctx, writePlugin(t, "1.0.0", "kv", false), "")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Approve(ctx, v1.ID, v1.Requested); err != nil {
		t.Fatal(err)
	}
	v2, err := s.Stage(ctx, writePlugin(t, "1.1.0", "kv, notify.send", false), "") // never approved
	if err != nil {
		t.Fatal(err)
	}
	od := t.TempDir()
	if err := os.WriteFile(filepath.Join(od, "plugin.yaml"), []byte("id: other-plugin\nname: Other\nversion: 1.0.0\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	ov, err := s.Stage(ctx, od, "")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Approve(ctx, ov.ID, ov.Requested); err != nil {
		t.Fatal(err)
	}
	base := changes
	for _, c := range []struct {
		plugin, version string
		want            error
	}{
		{"missing-plugin", v1.ID, ErrPluginNotFound},
		{"demo-plugin", "pver_nope", ErrVersionNotFound},
		{"demo-plugin", ov.ID, ErrVersionNotOfPlugin},
		{"demo-plugin", v2.ID, ErrVersionNotApproved},
	} {
		if err := s.SetCurrent(ctx, c.plugin, c.version); !errors.Is(err, c.want) {
			t.Errorf("SetCurrent(%s, %s) = %v, want %v", c.plugin, c.version, err, c.want)
		}
	}
	if changes != base {
		t.Fatalf("refused switches reported %d changes", changes-base)
	}
	in, err := s.Get(ctx, "demo-plugin")
	if err != nil || in.Current == nil || in.Current.ID != v1.ID {
		t.Fatalf("pointer moved: %+v %v", in, err)
	}
	if _, err := s.Get(ctx, "missing-plugin"); !errors.Is(err, ErrPluginNotFound) {
		t.Fatalf("Get unknown: %v", err)
	}
	if err := s.SetEnabled(ctx, "missing-plugin", true); !errors.Is(err, ErrPluginNotFound) {
		t.Fatalf("SetEnabled unknown: %v", err)
	}
}
