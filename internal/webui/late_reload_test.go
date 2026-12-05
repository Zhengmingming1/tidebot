package webui

import (
	"strings"
	"testing"
)

// cutBlock returns the text from the line starting with start up to and including the first
// line after it that equals end.
func cutBlock(t *testing.T, js, start, end string) string {
	t.Helper()
	i := strings.Index(js, start)
	if i < 0 {
		t.Fatalf("no %q", start)
	}
	j := strings.Index(js[i:], end)
	if j < 0 {
		t.Fatalf("no end %q after %q", end, start)
	}
	return js[i : i+j+len(end)]
}

// Task page actions (立即运行, pause / resume, rollback and its undo, amendments) repainted
// with renderTaskDetail(id, tab) when their answer came back. After moving on meanwhile, the
// old tab of the task was painted over the page the address showed (Playwright at 1024×655,
// answer delayed 800 ms: 运行 tab 0/4, 技能 page 0/4, undo on the rollback toast from 运行 list
// 0/4; after the fix 4/4 each). The repaint now waits for the press and soft-refreshes only
// while the task is still shown, on the tab shown now.
func TestTaskReloadOnlyWhileShown(t *testing.T) {
	js := appJS(t)
	if strings.Contains(js, "var reload = function () { renderTaskDetail(id, tab); };") {
		t.Fatal("task page still repaints its old tab directly")
	}
	line := cutBlock(t, js, "      var reload = function () { afterPress(", "}); };\n")
	runNode(t, `
var held = false, q = [], hash = "", refreshed = 0, rendered = 0, id = "t1";
function afterPress(fn) { if (held) q.push(fn); else fn(); }
function taskHashIs(x) { return hash === "#/tasks/" + x || hash.indexOf("#/tasks/" + x + "/") === 0; }
function refresh() { refreshed++; }
function renderTaskDetail() { rendered++; }
eval(SRC);
var bad = [];
hash = "#/tasks/t1/runs"; reload();
if (refreshed !== 1) bad.push("no refresh while on another tab of the task");
hash = "#/skills"; reload();
if (refreshed !== 1) bad.push("refreshed after leaving the task");
hash = "#/tasks/t12"; reload();
if (refreshed !== 1) bad.push("refreshed on task t12");
hash = "#/tasks/t1"; held = true; reload();
if (refreshed !== 1) bad.push("repainted while the press is held");
held = false; q.splice(0).forEach(function (f) { f(); });
if (refreshed !== 2) bad.push("no repaint after the press");
if (rendered) bad.push("renderTaskDetail called directly");
if (bad.length) { process.stderr.write(bad.join("\n")); process.exitCode = 1; }
`, map[string]string{"SRC": line})
}

// Skill page actions (rollback and its undo, optimizer mode, canary, discard, promote)
// reloaded with syncHash() + renderSkillDetail(): after leaving, syncHash() rewrote the
// address back to the skill (or threw on the missing #d-a) and the skill was painted over
// the page you were on. Only the render still on screen syncs the address; a newer render
// of the same skill refreshes; any other page is left alone.
func TestSkillReloadOnlyWhileShown(t *testing.T) {
	js := appJS(t)
	if strings.Contains(js, `var reload = function () { syncHash(); renderSkillDetail(`) {
		t.Fatal("skill page still rewrites the address after leaving")
	}
	block := cutBlock(t, js, "      var reloadRoot = $(\"#d-a\");", "\n      };\n")
	runNode(t, `
var held = false, q = [], synced = 0, rendered = 0, refreshed = 0, id = "s1";
var root = { id: "old" }, onScreen = [root];
var location = { hash: "#/skills/s1?a=v1&b=v2" };
var document = { contains: function (el) { return onScreen.indexOf(el) >= 0; } };
function $(s) { if (s !== "#d-a") throw new Error(s); return root; }
function afterPress(fn) { if (held) q.push(fn); else fn(); }
function enc(s) { return encodeURIComponent(s); }
function syncHash() { synced++; }
function renderSkillDetail() { rendered++; }
function refresh() { refreshed++; }
eval(SKH); eval(SRC);
var bad = [];
reload();
if (synced !== 1 || rendered !== 1) bad.push("this render on screen: not reloaded");
onScreen = [{ id: "new" }]; reload();
if (synced !== 1 || refreshed !== 1) bad.push("newer render of the same skill: synced the old view or did not refresh");
onScreen = []; location.hash = "#/runs"; reload();
if (synced !== 1 || rendered !== 1 || refreshed !== 1) bad.push("touched another page after leaving");
location.hash = "#/skills/s10"; reload();
if (refreshed !== 1) bad.push("refreshed skill s10");
location.hash = "#/skills/s1"; held = true; reload();
if (refreshed !== 1) bad.push("repainted while the press is held");
held = false; q.splice(0).forEach(function (f) { f(); });
if (refreshed !== 2) bad.push("no repaint after the press");
[["#/skills/s1", true], ["#/skills/s1?tab=files", true], ["#/skills/s1/x", true], ["#/skills/s12", false], ["#/skills", false]].forEach(function (c) {
  location.hash = c[0]; if (skillHashIs("s1") !== c[1]) bad.push("skillHashIs " + c[0]);
});
if (bad.length) { process.stderr.write(bad.join("\n")); process.exitCode = 1; }
`, map[string]string{"SRC": block, "SKH": fnSrcLine(t, js, "skillHashIs")})
}

// fnSrcLine cuts a one-line two-space-indented function out of the source.
func fnSrcLine(t *testing.T, js, name string) string {
	t.Helper()
	i := strings.Index(js, "  function "+name+"(")
	if i < 0 {
		t.Fatalf("no %s", name)
	}
	return js[i : i+strings.Index(js[i:], "\n")]
}
