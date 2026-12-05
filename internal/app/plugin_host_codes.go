package app

import (
	"context"
	"errors"
	"strings"

	"github.com/Zhengmingming1/tidebot/internal/plugin"
	"github.com/Zhengmingming1/tidebot/internal/plugin/official"
)

// errAIJobNotFound: the builder session is kept in memory only; after agentd
// restarted (or the job was dropped) a poll of it is told so, not a 500.
var errAIJobNotFound = errors.New("builder session not found (it may have expired)")

// pluginCallErr maps a Host.Call failure of plugins.test / triggers.preview
// (before: an untyped 500, or a 400 without a code over HTTP, with the English
// host text): unknown plugin 404 not_found, install review unfinished 409
// not_installed, switched off 409 disabled, crashed too often 409 breaker_open,
// no runtime / builtin runtime missing 409 no_runtime / builtin_unavailable, the
// process died or did not answer 409 plugin_exited / plugin_timeout, and an
// error the plugin answered itself (e.g. the remote service refused the token)
// 422 plugin_error with the plugin's (redacted) text. Anything else stays as is.
func (a *App) pluginCallErr(ctx context.Context, id string, err error) error {
	var pe *plugin.CallError
	switch {
	case err == nil:
		return nil
	case errors.Is(err, plugin.ErrHostUnavailable):
		in, gerr := a.Plugins.Get(ctx, id)
		switch {
		case errors.Is(gerr, plugin.ErrPluginNotFound):
			return capError(404, "not_found", "plugin not found")
		case gerr != nil:
			return gerr
		case in.Current == nil:
			return pluginErr(plugin.ErrNotInstalled)
		}
		return capError(409, "disabled", "the plugin is switched off; enable it first")
	case errors.Is(err, plugin.ErrBreakerOpen):
		return capError(409, "breaker_open", "the plugin crashed repeatedly and was stopped; restart it from Extensions")
	case errors.Is(err, plugin.ErrNoRuntime):
		return capError(409, "no_runtime", "the plugin has no runtime to start")
	case errors.Is(err, plugin.ErrBuiltinUnavailable):
		return capError(409, "builtin_unavailable", "the built-in runtime of this plugin is unavailable")
	case errors.Is(err, plugin.ErrPluginExited):
		return capError(409, "plugin_exited", "the plugin exited before it answered")
	case errors.Is(err, plugin.ErrCallTimeout):
		return capError(409, "plugin_timeout", "the plugin did not answer in time")
	case errors.As(err, &pe):
		return capError(422, "plugin_error", pe.Msg)
	}
	return err
}

// needField refuses a call without a required id-like field before it reaches the store.
func needField(name, v string) error {
	if strings.TrimSpace(v) == "" {
		return capError(400, "bad_request", name+" required")
	}
	return nil
}

// officialErr maps plugins.install_official errors: an id that is not in the
// built-in catalog 404 not_official; store errors as pluginErr.
func officialErr(err error) error {
	if errors.Is(err, official.ErrNotOfficial) {
		return capError(404, "not_official", "not an official plugin")
	}
	return pluginErr(err)
}
