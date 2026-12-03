package webui

import (
	"os"
	"regexp"
	"strings"
	"testing"
)

// The designer has one scrolling palette row and a canvas/settings pair above
// 900px; the canvas fills the window height and the settings column can fold
// away. Narrow windows stack the settings instead of squeezing the canvas.
// Browser geometry and keyboard coverage lives in testdata/responsive-workspaces.cjs.
func TestWorkflowWorkspaceLayout(t *testing.T) {
	raw, err := Static.ReadFile("static/styles.css")
	if err != nil {
		t.Fatal(err)
	}
	css := string(raw)
	for _, rule := range []struct {
		selector string
		property string
		value    string
	}{
		{".wf-designer", "grid-template-columns", `minmax\(0,\s*1fr\)\s+280px`},
		{".wf-designer .wf-palette", "grid-column", `1\s*/\s*-1`},
		{".wf-designer .wf-palette", "display", "flex"},
		{".wf-designer .wf-palette", "flex-wrap", "nowrap"},
		{".wf-designer .wf-palette", "overflow-x", "auto"},
		{".wf-designer .wf-palette", "max-height", `[1-9][0-9]*px`},
		{"#wf-palette-skills", "display", "contents"},
		{".wf-canvas-scroll", "overflow", "auto"},
		{".wf-canvas-scroll", "flex", `1\s+1\s+auto`},
		{".wf-inspector", "position", "static"},
		{".wf-inspector", "height", "100%"},
		{".wf-inspector", "overflow", "auto"},
		{".wf-designer.insp-off", "grid-template-columns", `minmax\(0,\s*1fr\)`},
		{".wf-opt-body", "position", "absolute"},
	} {
		requireLayoutDeclaration(t, css, rule.selector, rule.property, rule.value)
	}

	var narrow string
	for _, body := range cssAtRuleBody(css, `@media[^{]*max-width:\s*900px`) {
		if strings.Contains(body, ".wf-designer") {
			narrow = body
		}
	}
	if narrow == "" {
		t.Fatal("workflow editor needs a stacked layout at 900px and below")
	}
	requireLayoutDeclaration(t, narrow, ".wf-designer", "grid-template-columns", `minmax\(0,\s*1fr\)`)
	requireLayoutDeclaration(t, narrow, ".wf-inspector", "position", "static")
	requireLayoutDeclaration(t, narrow, ".wf-inspector", "max-height", "none")
	requireLayoutDeclaration(t, narrow, ".wf-canvas-scroll", "height", `[1-9][0-9]*px`)
	requireLayoutDeclaration(t, narrow, ".wf-opt-body", "position", "static")

	source, err := os.ReadFile("src/compositions-workflows.js")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(source), `<details class="wf-options"><summary>`) {
		t.Error("optional workflow settings should start collapsed in a native details control")
	}
	for _, want := range []string{"tb_wf_inspector", "wfFillHeight", "fitZoom"} {
		if !strings.Contains(string(source), want) {
			t.Errorf("workflow editor lost %s", want)
		}
	}
	for _, field := range []string{"name", "max_parallel", "timeout_minutes", "description"} {
		if !strings.Contains(string(source), `name="`+field+`"`) {
			t.Errorf("workflow settings lost the %s form control", field)
		}
	}
}

func TestChatHistoryOwnsItsScrollArea(t *testing.T) {
	raw, err := Static.ReadFile("static/styles.css")
	if err != nil {
		t.Fatal(err)
	}
	css := string(raw)
	for _, rule := range []struct{ property, value string }{
		{"flex", `1\s+1\s+0`},
		{"min-width", "0"},
		{"min-height", "0"},
		{"overflow-x", "hidden"},
		{"overflow-y", "auto"},
	} {
		requireLayoutDeclaration(t, css, ".cs-list", rule.property, rule.value)
	}
	source, err := os.ReadFile("src/chat-page.js")
	if err != nil {
		t.Fatal(err)
	}
	item := regexpFunc(t, string(source), "  function csItemHtml(s, cur) {")
	if strings.Contains(item, "data-tip=") {
		t.Error("history item tooltips must not add pseudo-element overflow to its scroll container")
	}
	if !strings.Contains(item, `title="`) {
		t.Error("history metadata should remain available through a native title")
	}
}

func TestSelectPopupFitsOptionText(t *testing.T) {
	raw, err := Static.ReadFile("static/styles.css")
	if err != nil {
		t.Fatal(err)
	}
	// Narrow triggers must not force ordinary provider names to wrap. The popup
	// controller still clamps maxWidth to the viewport for unusually long names.
	requireLayoutDeclaration(t, string(raw), ".select-popup", "width", "max-content")
	requireLayoutDeclaration(t, string(raw), ".select-popup-option > span:last-child", "overflow-wrap", "anywhere")
}

// Check declarations independently of whitespace or unrelated declarations. This
// avoids preserving an obsolete exact CSS block merely to satisfy a string test.
func requireLayoutDeclaration(t *testing.T, css, selector, property, valuePattern string) {
	t.Helper()
	sel := regexp.MustCompile(`\s+`).ReplaceAllString(regexp.QuoteMeta(selector), `\s*`)
	pattern := `(?s)(?:^|[}\n{])\s*` + sel + `\s*\{[^}]*?\b` + regexp.QuoteMeta(property) + `\s*:\s*` + valuePattern + `\s*[;}]`
	if !regexp.MustCompile(pattern).MatchString(css) {
		t.Errorf("missing %s declaration %s: %s", selector, property, valuePattern)
	}
}
