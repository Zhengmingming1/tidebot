package webui

import (
	"strings"
	"testing"
)

// A refused extension call (uninstalled in another window, install review unfinished,
// a permission it never asked for) is told in the reader's language; a second
// uninstall counts as done, and the enable switch can't be double-submitted.
func TestPluginCallErrorsUI(t *testing.T) {
	src := strings.ReplaceAll(appJSSource(t), "\r\n", "\n")
	for _, want := range []string{
		`state.dict["pl.err_" + code] != null) { toast(T("pl.err_" + code), true); if (plGone(e)) plRedraw(); return; }`,
		`if (plGone(e)) { toast(T("pl.uninstalled_already")); plRedraw(); } else plFail(e);`,
		`b.disabled = true; rpc("plugins.enable"`,
		`.catch(plFail); };`,
		`if (plGone(e)) { close(); plFail(e); return; }`,
		`if (plGone(err)) close(); else e.target.disabled = false; plFail(err);`,
		`function plRedraw() { swrClear(); refresh(); }`,
	} {
		if !strings.Contains(src, want) {
			t.Errorf("app.js lost %q", want)
		}
	}
	for _, k := range []string{"pl.err_not_found", "pl.err_version_not_found", "pl.err_not_installed", "pl.err_bad_permission", "pl.uninstalled_already"} {
		for _, lang := range []string{"en", "zh-CN"} {
			if d := loadDict(t, lang); d[k] == "" {
				t.Errorf("%s missing %s", lang, k)
			}
		}
	}
}
