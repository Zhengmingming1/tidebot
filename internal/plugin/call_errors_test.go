package plugin

import (
	"context"
	"errors"
	"testing"
)

// The config / permission / secret calls tell an unknown plugin, a staged-but-never-
// approved one and a database failure apart (before: all three were the same untyped
// "plugin not installed"), and a config write that finds the plugin gone reports it
// instead of a silent success.
func TestCallTypedErrors(t *testing.T) {
	ctx := context.Background()
	s := newStore(t)
	if _, err := s.GetConfig(ctx, "nope"); !errors.Is(err, ErrPluginNotFound) {
		t.Fatalf("GetConfig unknown: %v", err)
	}
	if err := s.SetConfig(ctx, "nope", nil); !errors.Is(err, ErrPluginNotFound) {
		t.Fatalf("SetConfig unknown: %v", err)
	}
	if err := s.SetSecret(ctx, "nope", "token", "x"); !errors.Is(err, ErrPluginNotFound) {
		t.Fatalf("SetSecret unknown: %v", err)
	}
	if err := s.Uninstall(ctx, "nope", false); !errors.Is(err, ErrPluginNotFound) {
		t.Fatalf("Uninstall unknown: %v", err)
	}
	v, err := s.Stage(ctx, writePlugin(t, "1.0.0", "kv", false), "")
	if err != nil {
		t.Fatal(err)
	}
	pid := v.Manifest.ID
	if err := s.SetPermission(ctx, pid, "host_api.kv", true); !errors.Is(err, ErrNotInstalled) {
		t.Fatalf("SetPermission staged: %v", err)
	}
	if err := s.SetSecret(ctx, pid, "token", "x"); !errors.Is(err, ErrNotInstalled) {
		t.Fatalf("SetSecret staged: %v", err)
	}
	if err := s.Grant(ctx, v.ID, []string{"host_api.notify.send"}); !errors.Is(err, ErrPermissionNotRequested) {
		t.Fatalf("Grant extra: %v", err)
	}
	if err := s.Grant(ctx, v.ID, v.Requested); err != nil {
		t.Fatal(err)
	}
	if err := s.SetPermission(ctx, pid, "host_api.notify.send", true); !errors.Is(err, ErrPermissionNotRequested) {
		t.Fatalf("SetPermission undeclared: %v", err)
	}
	if err := s.SetSecret(ctx, pid, "other", "x"); !errors.Is(err, ErrSecretNotDeclared) {
		t.Fatalf("SetSecret undeclared: %v", err)
	}
	// a database failure is not "not installed"
	s.DB.Close()
	if _, err := s.GetConfig(ctx, pid); err == nil || errors.Is(err, ErrNotInstalled) || errors.Is(err, ErrPluginNotFound) {
		t.Fatalf("closed DB reported as %v", err)
	}
}
