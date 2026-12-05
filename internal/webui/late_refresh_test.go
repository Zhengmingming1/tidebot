package webui

import (
	"strings"
	"testing"
)

// An action that refreshed the page when its answer came back (stop a run, enable an
// extension, take a backup, batch-pause tasks, …) called a bare refresh(). After moving on
// meanwhile, that repainted the page you had moved to: stop a run, go to 运行 and type into
// the search box, and the text was wiped and the focus dropped (Playwright at 1024×655,
// stop answer delayed 800 ms: 0/4 kept before, 4/4 after). refreshHere() remembers the
// address the action started on and refreshes only while it is still shown, after the press.
func TestRefreshHereOnlyWhileShown(t *testing.T) {
	js := appJS(t)
	src := cutBlock(t, js, "  function refreshHere() {", "\n  }\n")
	runNode(t, `
var held = false, q = [], refreshed = 0;
var location = { hash: "#/runs/r1" };
function afterPress(fn) { if (held) q.push(fn); else fn(); }
function refresh() { refreshed++; }
eval(SRC);
var bad = [];
var re = refreshHere();
re();
if (refreshed !== 1) bad.push("same page: no refresh");
location.hash = "#/runs"; re();
if (refreshed !== 1) bad.push("refreshed the page moved to");
location.hash = "#/runs/r12"; re();
if (refreshed !== 1) bad.push("refreshed run r12");
location.hash = "#/runs/r1"; held = true; re();
if (refreshed !== 1) bad.push("repainted while the press is held");
held = false; q.splice(0).forEach(function (f) { f(); });
if (refreshed !== 2) bad.push("no repaint after the press");
location.hash = "#/settings"; var re2 = refreshHere(); location.hash = "#/settings/security"; re2();
if (refreshed !== 2) bad.push("address taken late");
if (bad.length) { process.stderr.write(bad.join("\n")); process.exitCode = 1; }
`, map[string]string{"SRC": src})
}

// The actions that wait for an answer use refreshHere, not a bare refresh().
func TestLateActionsUseRefreshHere(t *testing.T) {
	js := appJS(t)
	for _, old := range []string{
		`stopRun(id, r.status).then(function (y) { if (y) refresh();`,
		`toast(T("toast.started", { name: r.started })); refresh();`,
		`toast(T('sm.saved'));refresh();`,
		`toast(T("pl.backup_done", { path: r.path })); refresh();`,
		`toast(T(on ? "pl.enabled_on" : "pl.enabled_off")); refresh();`,
		`toast(T(on ? "perm.revoked" : "perm.granted")); refresh();`,
		`toast(T(on ? "tr.on" : "tr.off")); refresh();`,
		`setTimeout(refresh, 800)`,
		`rpc("plugins.uninstall", { id: pid }).then(refresh)`,
		`rpc("triggers.delete", { id: b.getAttribute("data-trg-del") }).then(refresh)`,
		`toast(T("tr.created")); refresh();`,
		`n: m.name || m.id })); refresh();`,
		`source: p.source }, refresh);`,
		`applyPack(id); } : refresh);`,
		`location.hash = "#/tasks/" + enc(r.task_ids[0]); else refresh();`,
		`done: function () { close(); refresh(); }`,
		`.then(function () { close(); refresh(); });`,
		`.then(function(){close();refresh();});`,
		`then(function (report) { close(); refresh();`,
		`v.sel = {}; refresh();`,
		`{ ids: ids, action: inv } }).then(function () { refresh(); })`,
		`T("pw.done"));
            refresh();`,
		`toast(T("tf.disabled")); refresh();`,
		`toast(T("sr.applied")); refresh();`,
		`toast(T('sr.cache_cleared')); refresh();`,
		`if (taskId) refresh(); else`,
	} {
		if strings.Contains(js, old) {
			t.Errorf("still refreshes whatever page is shown when the answer lands: %s", old)
		}
	}
	if n := strings.Count(js, "refreshHere()"); n < 25 {
		t.Errorf("refreshHere taken %d times, want at least 25", n)
	}
}
