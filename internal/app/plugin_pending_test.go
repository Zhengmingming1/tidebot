package app

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/Zhengmingming1/tidebot/internal/plugin"
)

// A version staged and then left (install review closed without approving) stays in
// plugins.list with no current version and its staged versions newest last, so the
// Extensions page can show it as 待审阅 and reopen the review of the newest one;
// approving that makes it current, and uninstalling a pending one removes it.
func TestPluginPendingReviewResume(t *testing.T) {
	a := newTestApp(t)
	ctx := context.Background()
	stagePlugin(t, a, "pend-one", "1.0.0", false)
	newest := stagePlugin(t, a, "pend-one", "1.1.0", false) // same second as the first
	stagePlugin(t, a, "pend-two", "1.0.0", false)
	call := func(method string, params map[string]any) (any, error) {
		raw, _ := json.Marshal(params)
		return a.CallExt(ctx, method, raw)
	}
	byID := func() map[string]plugin.Info {
		out, err := call("plugins.list", nil)
		if err != nil {
			t.Fatal(err)
		}
		m := map[string]plugin.Info{}
		for _, p := range out.([]plugin.Info) {
			m[p.ID] = p
		}
		return m
	}
	p := byID()["pend-one"]
	if p.Current != nil || len(p.Versions) != 2 || p.Versions[1].ID != newest || p.Versions[1].Version != "1.1.0" {
		t.Fatalf("pending plugin: current %v, versions %+v", p.Current, p.Versions)
	}
	if a.PluginHost.Running("pend-one") {
		t.Fatal("a never-approved extension must not run")
	}
	// 继续审阅 → 批准并安装 on the newest staged version
	if _, err := call("plugins.approve", map[string]any{"version_id": newest, "permissions": p.Versions[1].Requested}); err != nil {
		t.Fatal(err)
	}
	if p = byID()["pend-one"]; p.Current == nil || p.Current.ID != newest {
		t.Fatalf("approve didn't make the newest staged version current: %+v", p.Current)
	}
	// 卸载 on a pending card
	if _, err := call("plugins.uninstall", map[string]any{"id": "pend-two"}); err != nil {
		t.Fatalf("uninstall pending: %v", err)
	}
	if _, ok := byID()["pend-two"]; ok {
		t.Fatal("uninstalled pending extension still listed")
	}
}
