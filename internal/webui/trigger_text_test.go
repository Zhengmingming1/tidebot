package webui

import (
	"encoding/json"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"testing"
)

var triggerKinds = []string{"cron", "manual", "quick", "button", "session", "retry", "webhook", "file_change", "plugin",
	"email", "im", "rss", "web_monitor", "poll", "dry_run", "optimization", "workflow",
	"dependency_check", "plugin_ai", "skill_set_eval", "amend_structure"}

// TestTriggerTextNamesEveryTrigger: triggerText only knew cron, manual, quick,
// button and session, so a retry, webhook, file change or plugin run showed the
// raw kind ("触发方式：retry", "Trigger: webhook") on the run page, the runs list
// and the workflow run lists. Every kind tidebot records now has zh-CN and en
// wording; unknown kinds keep the old fallback, and prototype names such as
// "constructor" are not mistaken for known kinds.
func TestTriggerTextNamesEveryTrigger(t *testing.T) {
	src := liveSrc(t)
	block := regexp.MustCompile(`(?s)  var TRIGGER_KEYS = \{\n.*?\n  \}\n`).FindString(src)
	if block == "" {
		t.Fatal("triggerText not found")
	}
	dicts := map[string]map[string]string{}
	rawKind := regexp.MustCompile(`^[a-z_]+$`)
	for _, lang := range []string{"zh-CN", "en"} {
		raw, err := os.ReadFile("static/i18n/" + lang + ".json")
		if err != nil {
			t.Fatal(err)
		}
		var d map[string]string
		if err := json.Unmarshal(raw, &d); err != nil {
			t.Fatal(err)
		}
		trig := map[string]string{}
		for k, v := range d {
			if strings.HasPrefix(k, "trig.") {
				trig[k] = v
			}
		}
		dicts[lang] = trig
		for _, k := range triggerKinds {
			v := d["trig."+k]
			if v == "" || strings.Contains(v, "{t}") {
				t.Errorf("%s: trig.%s missing or a fallback: %q", lang, k, v)
			}
			if lang == "zh-CN" && rawKind.MatchString(v) {
				t.Errorf("zh-CN trig.%s is a raw kind: %q", k, v)
			}
		}
	}
	// The CSV / JSONL export names the same kinds instead of writing the raw kind.
	for _, lang := range []string{"zh", "en"} {
		for _, k := range triggerKinds {
			if runsExportTrigger[lang][k] == "" {
				t.Errorf("export %s: trigger %s has no label", lang, k)
			}
		}
	}

	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not installed")
	}
	kindsJSON, _ := json.Marshal(triggerKinds)
	dictsJSON, _ := json.Marshal(dicts)
	script := `
var dict = {};
function T(k, v) { var s = dict[k] !== undefined ? dict[k] : "<" + k + ">"; if (v) for (var p in v) s = s.split("{" + p + "}").join(v[p]); return s; }
` + block + `
var bad = [];
var kinds = ` + string(kindsJSON) + `;
var dicts = ` + string(dictsJSON) + `;
["zh-CN", "en"].forEach(function (lang) {
  dict = dicts[lang];
  kinds.forEach(function (k) {
    var got = triggerText(k);
    if (got !== dict["trig." + k]) bad.push(lang + " " + k + ": " + got);
  });
});
dict = { "trig.other": "Trigger: {t}" };
if (triggerText("future_kind") !== "Trigger: future_kind") bad.push("unknown: " + triggerText("future_kind"));
["constructor", "__proto__", "toString", "hasOwnProperty"].forEach(function (k) {
  if (triggerText(k) !== "Trigger: " + k) bad.push("prototype " + k + ": " + triggerText(k));
});
if (bad.length) { console.log(bad.join("\n")); process.exit(1); }
`
	cmd := exec.Command(node, "-e", script)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("node: %v\n%s", err, out)
	}
}
