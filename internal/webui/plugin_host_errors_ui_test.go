package webui

import (
	"strings"
	"testing"
)

// A connector test, trigger preview, official install or AI builder call that is
// refused says why in the reader's language (before: the English host text, e.g.
// "plugin not installed or disabled", or "builder session not found" after a restart);
// the extension's own answer keeps its text after a localized lead, escaped.
func TestPluginHostErrorsUI(t *testing.T) {
	js := appJS(t)
	for _, want := range []string{
		`esc(plErrText(e) || e.message)`,
		`err.textContent = plErrText(e) || e.message;`,
		`wirePluginAutofill($("#tr-pf", root), x.plugin, pfields); }).catch(plFail);`,
		`.catch(function (e) { if (!dead) { stop(); aiFail(e); } });`,
		`.catch(function (err) { b.disabled = false; aiFail(err); }); });`,
	} {
		if !strings.Contains(js, want) {
			t.Errorf("app.js lost %q", want)
		}
	}
	keys := []string{"pl.err_disabled", "pl.err_breaker_open", "pl.err_no_runtime", "pl.err_builtin_unavailable", "pl.err_plugin_exited",
		"pl.err_plugin_timeout", "pl.err_plugin_error", "pl.err_not_official", "pl.err_trigger_not_found",
		"ai.err_job_not_found", "ai.err_bad_description", "ai.err_bad_spec", "ai.err_spec_required", "ai.err_nothing_to_install",
		"ai.err_check_failed", "ai.err_official_readonly", "ai.err_bad_message"}
	for _, lang := range []string{"en", "zh-CN"} {
		d := loadDict(t, lang)
		for _, k := range keys {
			if d[k] == "" {
				t.Errorf("%s missing %s", lang, k)
			}
		}
		if !strings.Contains(d["pl.err_plugin_error"], "{m}") || !strings.Contains(d["ai.err_bad_spec"], "{m}") {
			t.Errorf("%s: plugin_error / bad_spec drop the message", lang)
		}
	}
	src := fnSrc(t, js, "plErrText") + fnSrc(t, js, "plFail") + fnSrc(t, js, "aiFail") + fnSrc(t, js, "plGone")
	runNode(t, `
var state = { dict: { "pl.err_disabled": 1, "pl.err_plugin_error": 1, "pl.err_not_found": 1, "ai.err_job_not_found": 1, "ai.err_bad_spec": 1 } };
function T(k, v) { return k + (v ? "|" + v.m : ""); }
var toasts = [], failed = [], redraws = 0;
function toast(m, bad) { toasts.push(m); } function fail(e) { failed.push(e.message); } function swrClear() {} function refresh() { redraws++; }
eval(SRC);
var bad = [];
function ok(c, m) { if (!c) bad.push(m); }
function E(status, code, msg) { return { status: status, message: msg, data: { code: code } }; }
ok(plErrText(E(409, "disabled", "plugin is off")) === "pl.err_disabled", "disabled");
ok(plErrText(E(422, "plugin_error", "401 bad token")) === "pl.err_plugin_error|401 bad token", "plugin_error keeps its text");
ok(plErrText(E(409, "unknown_code", "x")) === "" && plErrText(null) === "" && plErrText({ message: "x" }) === "", "uncoded");
aiFail(E(404, "job_not_found", "builder session not found"));
aiFail(E(400, "bad_spec", "type must be trigger"));
aiFail(E(404, "not_found", "plugin not found"));
aiFail(E(500, "", "disk on fire"));
ok(toasts[0] === "ai.err_job_not_found" && toasts[1] === "ai.err_bad_spec|type must be trigger" && toasts[2] === "pl.err_not_found", "ai toasts " + JSON.stringify(toasts));
ok(redraws === 1, "gone extension not redrawn");
ok(failed.length === 1 && failed[0] === "disk on fire", "uncoded not passed to fail " + JSON.stringify(failed));
if (bad.length) { console.error(bad.join("\n")); process.exitCode = 1; }
`, map[string]string{"SRC": src})
}
