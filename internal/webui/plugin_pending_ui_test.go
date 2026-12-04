package webui

import (
	"strings"
	"testing"
)

// An extension whose install review was closed without approving has no current
// version: its card says 待审阅 (tooltip says why), offers 继续审阅 (the newest staged
// version) and 卸载, and no enable switch, permission toggles or settings that would
// only be refused. Installed cards are unchanged.
func TestPluginPendingCardUI(t *testing.T) {
	js := appJS(t)
	for _, want := range []string{
		`plugins.map(function (p) { return plCardHtml(p, cat); })`,
		`$$("[data-pl-review]").forEach(function (b) { b.addEventListener("click", function () { plResumeReview(byId[b.getAttribute("data-pl-review")]); }); });`,
		`rpc("plugins.approve", { version_id: ver.id, permissions: granted })`,
		`if (plGone(err)) close(); else b.disabled = false; plFail(err);`,
	} {
		if !strings.Contains(js, want) {
			t.Fatalf("app.js lost %q", want)
		}
	}
	for _, lang := range []string{"en", "zh-CN"} {
		d := loadDict(t, lang)
		for _, k := range []string{"pl.pending", "pl.pending_tip", "pl.pending_note", "pl.review", "pl.review_title"} {
			if d[k] == "" {
				t.Errorf("%s missing %s", lang, k)
			}
		}
	}
	css, err := Static.ReadFile("static/styles.css")
	if err != nil || !strings.Contains(string(css), ".plug.pending{") {
		t.Fatalf("no .plug.pending style %v", err)
	}
	src := fnSrc(t, js, "plCardHtml") + fnSrc(t, js, "plPendingVer")
	runNode(t, `
function T(k) { return k; } function ic() { return ""; } function permCard() { return "<perm>"; }
function esc(s) { return String(s).replace(/&/g, "&amp;").replace(/</g, "&lt;").replace(/"/g, "&quot;"); }
var state = { dict: {} }, OF_BRAND = {};
function plName(p) { return p.name || p.id; }
eval(SRC);
var bad = [];
function ok(c, m) { if (!c) bad.push(m); }
var pend = { id: "p<1", name: "<b>N</b>", enabled: true, source: "local", versions: [{ id: "v1", version: "1.0.0" }, { id: "v2", version: "1.1.0" }] };
var h = plCardHtml(pend, []);
ok(h.indexOf("plug pending") > 0, "no pending class " + h);
ok(h.indexOf('data-pl-review="p&lt;1"') > 0, "no 继续审阅 " + h);
ok(h.indexOf('data-pl-uninstall="p&lt;1"') > 0, "no 卸载 " + h);
ok(h.indexOf("data-pl-en") < 0 && h.indexOf("<perm>") < 0 && h.indexOf("data-pl-cfg") < 0, "pending card offers refused controls " + h);
ok(h.indexOf('data-tip="pl.pending_tip"') > 0 && h.indexOf("pl.pending_note") > 0, "pending says nothing " + h);
ok(h.indexOf(">1.1.0<") > 0 && h.indexOf("&lt;b>N&lt;/b>") > 0 && h.indexOf("<b>N") < 0, "newest version / escaped name " + h);
ok(plPendingVer(pend).id === "v2" && plPendingVer({}) === null && plPendingVer(null) === null, "plPendingVer");
ok(plCardHtml({ id: "x", versions: [] }, []).indexOf("data-pl-review") < 0, "review offered with nothing staged");
var inst = { id: "y", enabled: true, source: "local", current: { id: "v1", version: "2.0.0", manifest: {} }, versions: [{ id: "v1" }, { id: "v2" }] };
h = plCardHtml(inst, []);
ok(h.indexOf("data-pl-en") > 0 && h.indexOf("<perm>") > 0 && h.indexOf("data-pl-review") < 0 && h.indexOf("pending") < 0, "installed card changed " + h);
if (bad.length) { console.error(bad.join("\n")); process.exitCode = 1; }
`, map[string]string{"SRC": src})
}
