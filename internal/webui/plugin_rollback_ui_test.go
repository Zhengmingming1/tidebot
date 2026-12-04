package webui

import (
	"strings"
	"testing"
)

// The extension's version list offers no rollback onto a version whose permissions were
// never approved (it would always be refused) and says why; a refused rollback is told in
// the reader's language, and an uninstalled extension closes the drawer.
func TestPluginRollbackUI(t *testing.T) {
	src := strings.ReplaceAll(appJSSource(t), "\r\n", "\n")
	for _, want := range []string{
		`v.approved_permissions == null ? '<button type="button" class="btn sm" disabled data-tip="' + esc(T("ai.rollback_unapproved"))`,
		`state.dict["ai.rb_" + code] != null`,
		`err.data.code === "not_found") { closeDrawer(); plRedraw(); } else fill();`,
	} {
		if !strings.Contains(src, want) {
			t.Errorf("app.js lost %q", want)
		}
	}
}
