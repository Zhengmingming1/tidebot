package webui

import (
	"strings"
	"testing"
)

// Task tags: typing "op" to filter the in-use tags and then clicking "+ ops" used to add
// the half-typed "op" and never "ops" (the blur on mousedown added it and redrew the
// suggestion list, so the clicked button was gone by mouseup; Playwright 0/4). The ×
// on a chip was lost the same way while text was typed. Pressing either keeps focus in
// the box, a picked suggestion replaces the typed filter, and a chip added on blur is
// drawn after the press so a wrapping chip row doesn't move the next control.
func TestTagInputKeepsSuggestionClicks(t *testing.T) {
	js := appJS(t)
	src := fnSrc(t, js, "tagInput")
	for _, want := range []string{
		`[box, sug].forEach(function (el) { el.addEventListener("mousedown", function (e) { if (e.button === 0 && e.target.closest("[data-rm], [data-add]")) e.preventDefault(); }); });`,
		`if (a && add(a.getAttribute("data-add"))) { inp.value = ""; paint();`,
		`inp.addEventListener("blur", function () { if (inp.value.trim() && add(inp.value)) { inp.value = ""; afterPress(paint); } });`,
	} {
		if !strings.Contains(src, want) {
			t.Errorf("tagInput lost %q", want)
		}
	}
	if strings.Contains(src, `inp.value = ""; paint(); } });`) {
		t.Error("blur still redraws the chips while the press is held")
	}
	// afterPress is shared: defined once, before the task and plugin sources use it.
	if n := strings.Count(js, "function afterPress("); n != 1 {
		t.Fatalf("afterPress defined %d times", n)
	}
	if strings.Index(js, "function afterPress(") > strings.Index(js, "function tagInput(") {
		t.Error("afterPress should live in the shared page plumbing, not a feature file")
	}
}
