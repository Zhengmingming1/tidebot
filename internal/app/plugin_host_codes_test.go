package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Zhengmingming1/tidebot/internal/plugin"
	"github.com/Zhengmingming1/tidebot/internal/webui"
)

// plugins.test / triggers.preview / plugins.trigger_fields / plugins.install_official
// and plugins.ai.* answer a refusal with a status and code the Extensions page can
// explain. Before: every one was an untyped 500 over IPC (a 400 without a code over
// HTTP) carrying the English host text, e.g. "plugin not installed or disabled" for an
// unknown id, a switched-off plugin and an unfinished install review alike.
func TestPluginHostCallCodes(t *testing.T) {
	a := newTestApp(t)
	ctx := context.Background()
	defer a.PluginHost.StopAll()
	call := func(method, params string) (any, error) {
		return a.CallExt(ctx, method, json.RawMessage(params))
	}
	codeOf := func(_ any, err error) error { return err }

	// missing ids never reach the host / store
	for _, m := range []string{"plugins.test", "plugins.install_official", "plugins.ai.iterate", "plugins.ai.messages"} {
		wantCode(t, codeOf(call(m, `{}`)), 400, "bad_request")
	}
	for _, m := range []string{"triggers.preview", "plugins.trigger_fields"} {
		wantCode(t, codeOf(call(m, `{}`)), 400, "bad_request")
	}
	wantCode(t, codeOf(call("plugins.install_official", `{"id":"no-such-official"}`)), 404, "not_official")

	// unknown / staged-only / switched-off plugin
	wantCode(t, codeOf(call("plugins.test", `{"id":"nope-plugin"}`)), 404, "not_found")
	wantCode(t, codeOf(call("triggers.preview", `{"plugin_id":"nope-plugin"}`)), 404, "not_found")
	wantCode(t, codeOf(call("plugins.trigger_fields", `{"plugin_id":"nope-plugin","trigger_id":"x"}`)), 404, "not_found")
	stagePlugin(t, a, "host-pending", "1.0.0", false)
	wantCode(t, codeOf(call("plugins.test", `{"id":"host-pending"}`)), 409, "not_installed")
	wantCode(t, codeOf(call("plugins.trigger_fields", `{"plugin_id":"host-pending","trigger_id":"x"}`)), 409, "not_installed")

	installOfficial(t, a, "rss-feed")
	wantCode(t, codeOf(call("plugins.trigger_fields", `{"plugin_id":"rss-feed","trigger_id":"no-such-trigger"}`)), 404, "trigger_not_found")
	if err := a.Plugins.SetEnabled(ctx, "rss-feed", false); err != nil {
		t.Fatal(err)
	}
	wantCode(t, codeOf(call("triggers.preview", `{"plugin_id":"rss-feed","config":{}}`)), 409, "disabled")
	if err := a.Plugins.SetEnabled(ctx, "rss-feed", true); err != nil {
		t.Fatal(err)
	}
	// an error the plugin answers itself keeps its text, under plugin_error
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { http.Error(w, "gone", http.StatusNotFound) }))
	defer srv.Close()
	_, err := call("triggers.preview", `{"plugin_id":"rss-feed","config":{"url":"`+srv.URL+`"}}`)
	wantCode(t, err, 422, "plugin_error")
	var ce *webui.CapabilityError
	if errors.As(err, &ce) && ce.Message == "" {
		t.Fatal("plugin_error lost the plugin's message")
	}

	// approved, enabled, but nothing to start
	stagePlugin(t, a, "host-noruntime", "1.0.0", true)
	wantCode(t, codeOf(call("plugins.test", `{"id":"host-noruntime"}`)), 409, "no_runtime")

	// the builder: a session lost with a restart, bad input, official plugins
	for _, m := range []string{"plugins.ai.status", "plugins.ai.cancel", "plugins.ai.generate", "plugins.ai.install"} {
		wantCode(t, codeOf(call(m, `{"job_id":"paj_gone"}`)), 404, "job_not_found")
	}
	wantCode(t, codeOf(call("plugins.ai.draft", `{"description":"short"}`)), 400, "bad_description")
	wantCode(t, codeOf(call("plugins.ai.iterate", `{"id":"rss-feed","message":"make it faster"}`)), 409, "official_readonly")
	wantCode(t, codeOf(call("plugins.ai.iterate", `{"id":"nope-plugin","message":"make it faster"}`)), 404, "not_found")
	wantCode(t, codeOf(call("plugins.ai.iterate", `{"id":"host-pending","message":"make it faster"}`)), 409, "not_installed")
	j := a.newAIJob("create", "a plugin that does things")
	wantCode(t, codeOf(call("plugins.ai.generate", `{"job_id":"`+j.ID+`"}`)), 409, "spec_required")
	wantCode(t, codeOf(call("plugins.ai.install", `{"job_id":"`+j.ID+`"}`)), 409, "nothing_to_install")
}

// The host failures that need a crashing or hanging process map one to one.
func TestPluginCallErrMapping(t *testing.T) {
	a := newTestApp(t)
	ctx := context.Background()
	for err, code := range map[error]string{
		plugin.ErrBreakerOpen:                              "breaker_open",
		plugin.ErrNoRuntime:                                "no_runtime",
		plugin.ErrPluginExited:                             "plugin_exited",
		fmt.Errorf("x: %w", plugin.ErrCallTimeout):         "plugin_timeout",
		fmt.Errorf("x: %w", &plugin.CallError{Msg: "bad"}): "plugin_error",
	} {
		got := a.pluginCallErr(ctx, "p", err)
		var ce *webui.CapabilityError
		if !errors.As(got, &ce) || ce.Code != code || ce.Status >= 500 {
			t.Errorf("%v → %v, want %s", err, got, code)
		}
	}
	other := errors.New("disk on fire")
	if got := a.pluginCallErr(ctx, "p", other); got != other {
		t.Fatalf("unknown errors must pass through, got %v", got)
	}
}
