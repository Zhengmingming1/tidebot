package app

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/Zhengmingming1/tidebot/internal/plugin"
	"github.com/Zhengmingming1/tidebot/internal/webui"
)

// The other plugins.* calls answer a refused request with a status and code the
// Extensions page can explain (before: every refusal was a 500 with an English string,
// a missing id reached the store, and a database failure was called "not installed").
func TestPluginCallCodes(t *testing.T) {
	a := newTestApp(t)
	ctx := context.Background()
	d := t.TempDir()
	y := "id: cfg-one\nname: C\nversion: 1.0.0\npermissions:\n  host_api: [kv]\n  secrets: [token]\nconfig_schema:\n  type: object\n  required: [region]\n  properties:\n    region: {type: string, title: Region, enum: [eu, us]}\n"
	if err := os.WriteFile(filepath.Join(d, "plugin.yaml"), []byte(y), 0o644); err != nil {
		t.Fatal(err)
	}
	v, err := a.Plugins.Stage(ctx, d, "")
	if err != nil {
		t.Fatal(err)
	}
	stagePlugin(t, a, "cfg-pending", "1.0.0", false) // staged, never approved
	call := func(method string, params map[string]any) error {
		raw, _ := json.Marshal(params)
		_, err := a.CallExt(ctx, method, raw)
		return err
	}

	// review: a permission the manifest never asked for, an unknown version, no version
	wantCode(t, call("plugins.approve", map[string]any{"version_id": v.ID, "permissions": []string{"host_api.notify.send"}}), 400, "bad_permission")
	wantCode(t, call("plugins.approve", map[string]any{"version_id": "plv_nope", "permissions": []string{}}), 404, "version_not_found")
	wantCode(t, call("plugins.approve", map[string]any{}), 400, "bad_request")
	if err := call("plugins.approve", map[string]any{"version_id": v.ID, "permissions": v.Requested}); err != nil {
		t.Fatal(err)
	}

	for _, m := range []string{"plugins.get", "plugins.config_get", "plugins.config_set", "plugins.enable", "plugins.uninstall", "plugins.permission", "plugins.set_secret"} {
		wantCode(t, call(m, map[string]any{}), 400, "bad_request")
		wantCode(t, call(m, map[string]any{"id": "nope-plugin", "permission": "host_api.kv", "name": "token", "value": "x", "values": map[string]any{"region": "eu"}}), 404, "not_found")
	}
	// staged but never approved: nothing to configure yet
	for _, m := range []string{"plugins.config_get", "plugins.config_set", "plugins.permission", "plugins.set_secret"} {
		wantCode(t, call(m, map[string]any{"id": "cfg-pending", "permission": "host_api.kv", "name": "token", "values": map[string]any{}}), 409, "not_installed")
	}

	wantCode(t, call("plugins.permission", map[string]any{"id": "cfg-one", "permission": "host_api.notify.send", "granted": true}), 400, "bad_permission")
	wantCode(t, call("plugins.set_secret", map[string]any{"id": "cfg-one", "name": "other", "value": "x"}), 400, "bad_secret")
	// a refused value keeps the message naming the field
	err = call("plugins.config_set", map[string]any{"id": "cfg-one", "values": map[string]any{"region": "mars"}})
	wantCode(t, err, 400, "bad_config")
	var ce *webui.CapabilityError
	if errors.As(err, &ce) && ce.Message == "" {
		t.Fatal("bad_config lost its message")
	}
	if err := call("plugins.config_set", map[string]any{"id": "cfg-one", "values": map[string]any{"region": "eu"}}); err != nil {
		t.Fatal(err)
	}
	if err := call("plugins.enable", map[string]any{"id": "cfg-one", "enabled": false}); err != nil {
		t.Fatal(err)
	}
	if err := call("plugins.uninstall", map[string]any{"id": "cfg-one"}); err != nil {
		t.Fatal(err)
	}
	// a second uninstall (stale window) is told, not a 500
	wantCode(t, call("plugins.uninstall", map[string]any{"id": "cfg-one"}), 404, "not_found")
	if _, err := a.Plugins.Get(ctx, "cfg-one"); !errors.Is(err, plugin.ErrPluginNotFound) {
		t.Fatalf("uninstall left the plugin: %v", err)
	}
}
