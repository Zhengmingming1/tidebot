package webui

import (
	"strings"
	"testing"
)

// TestChatGoneDraftRowSaysDeleted: once the session is deleted elsewhere the frozen
// draft rows no longer say "有改动" / "已存为 vN，待采用" — the draft folder went with
// the session. Unsaved rows say their changes were deleted, the others that the draft
// was (nothing unsaved lost); the tooltip says why and that saved versions stay on the
// skill; the row is greyed (dashed, no warn colour), the stale mark and read-only eye
// are dropped, every button stays off. Before: the row still read "有改动" in warn colour.
func TestChatGoneDraftRowSaysDeleted(t *testing.T) {
	js := appJS(t)
	src := fnSrc(t, js, "csDraftRowHtml") + fnSrc(t, js, "draftStale")
	runNode(t, `function T(k, v) { return k + (v ? JSON.stringify(v) : ""); }
function esc(s) { return String(s).replace(/&/g, "&amp;").replace(/</g, "&lt;").replace(/>/g, "&gt;").replace(/"/g, "&quot;"); }
function ic(n) { return '<svg class="i ' + n + '"></svg>'; }
eval(FN);
var bad = [];
function ok(name, c) { if (!c) bad.push(name); }
var dirty = { skill_id: "s1", skill_name: "<one>", base_no: 1, current_no: 3, base_version_id: "v1", current_version_id: "v3", unsaved: true };
var pend = { skill_id: "s2", skill_name: "two", base_no: 3, current_no: 3, saved: { no: 4, status: "pending" } };
// live rows unchanged
var live = csDraftRowHtml(dirty, true, false, "");
ok("live dirty " + live, live.indexOf('cs-draft-st on">sd.st_changed<') > 0 && live.indexOf("cs-draft-stale") > 0 && live.indexOf("cs-draft-ro") > 0 && live.indexOf(" gone") < 0);
// frozen rows
var r1 = csDraftRowHtml(dirty, true, false, " disabled", true), r2 = csDraftRowHtml(pend, false, true, " disabled", true);
ok("row class " + r1, /^<div class="cs-draft has-try gone"/.test(r1) && /^<div class="cs-draft gone"/.test(r2));
ok("unsaved state " + r1, r1.indexOf('cs-draft-st lost">sd.st_gone<') > 0 && r1.indexOf("sd.st_changed") < 0 && r1.indexOf(" on\"") < 0);
ok("kept state " + r2, r2.indexOf('cs-draft-st lost">sd.st_gone_kept<') > 0 && r2.indexOf("sd.st_saved") < 0);
ok("unsaved tip escaped " + r1, r1.indexOf('data-tip="sd.gone_tip{&quot;s&quot;:&quot;&lt;one&gt;&quot;}"') > 0 && r1.indexOf("sd.read_tip") < 0);
ok("kept tip " + r2, r2.indexOf('data-tip="sd.gone_kept_tip{&quot;s&quot;:&quot;two&quot;}"') > 0);
ok("no stale mark / eye " + r1, r1.indexOf("cs-draft-stale") < 0 && r1.indexOf("cs-draft-ro") < 0);
["try", "save", "adopt", "discard"].forEach(function (b) {
  var m = new RegExp('data-dr="' + b + '"[^>]*>').exec(r1);
  ok(b + " off", m && m[0].indexOf("disabled") > 0);
});
if (bad.length) { console.error(bad.join("\n")); process.exitCode = 1; }
`, map[string]string{"FN": src})

	if !strings.Contains(js, "csDraftRowHtml(x, i === 0, ed, off, gone)") && !strings.Contains(js, "csDraftRowHtml(x,i===0,ed,off,gone)") {
		t.Fatal("the draft bar doesn't tell the rows the session is gone")
	}
	for _, lang := range []string{"zh-CN", "en"} {
		b, err := Static.ReadFile("static/i18n/" + lang + ".json")
		if err != nil {
			t.Fatal(err)
		}
		for _, k := range []string{"sd.st_gone", "sd.st_gone_kept", "sd.gone_tip", "sd.gone_kept_tip"} {
			if !strings.Contains(string(b), `"`+k+`"`) {
				t.Fatalf("%s: missing %s", lang, k)
			}
		}
	}
	css, err := Static.ReadFile("static/styles.css")
	if err != nil {
		t.Fatal(err)
	}
	for _, sel := range []string{".cs-draft.gone{", ".cs-draft-st.lost{"} {
		if !strings.Contains(string(css), sel) {
			t.Fatalf("no %s style", sel)
		}
	}
}
