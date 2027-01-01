package webui

import (
	"encoding/json"
	"os"
	"os/exec"
	"strings"
	"testing"

	"github.com/Zhengmingming1/tidebot/internal/db"
)

// Workflow node runs canceled together with their workflow run used to store
// "run canceled" (node errors: "run canceled: <cause>"), which the WebUI showed
// as-is in English. Older records keep that text, so it is translated; node
// errors that now start with the stable stop / quit message and add the cause
// are translated like the bare message.
func TestWorkflowNodeCancelTextTranslated(t *testing.T) {
	for _, c := range []struct{ msg, code string }{
		{"run canceled", "run_canceled"},
		{"run canceled: context canceled", "run_canceled"},
		{"run canceled: workflow stopped by user", "run_canceled"},
		{"stopped: by user", "run_stopped"},
		{"stopped: by user: run stopped by user", "run_stopped"},
		{"stopped: by user: context canceled", "run_stopped"},
		{"interrupted: quit: tidebot was quitting and stopped this run", "run_quit"},
		{"interrupted: quit: tidebot was quitting and stopped this run: tidebot is shutting down", "run_quit"},
	} {
		info := explainError(c.msg)
		if info == nil || info.Code != c.code {
			b, _ := json.Marshal(info)
			t.Errorf("%q -> %s, want %s", c.msg, b, c.code)
		}
	}
	info := explainError("node a: run canceled: context canceled")
	if info == nil || info.Cause == nil || info.Cause.Code != "run_canceled" {
		b, _ := json.Marshal(info)
		t.Errorf("wrapped node error -> %s", b)
	}
	// Unrelated text that merely mentions a cancel stays as it is.
	if info := explainError("run canceled by provider"); info != nil && info.Code == "run_canceled" {
		t.Errorf("unrelated text matched: %+v", info)
	}
	for _, msg := range []string{"stopped: by user elsewhere", "interrupted: quit: tidebot was quitting and stopped this runner", "run canceled:"} {
		if info := explainError(msg); info != nil && (info.Code == "run_stopped" || info.Code == "run_quit" || info.Code == "run_canceled") {
			t.Errorf("unrelated %q matched %s", msg, info.Code)
		}
	}
	src, err := os.ReadFile("src/shell-status.js")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(strings.ReplaceAll(string(src), "\r\n", "\n"), `if (/^run canceled(?::|$)/.test(msg)) return T("rd.err_canceled");`) {
		t.Error("runErr does not translate \"run canceled\" for the status tooltip")
	}
	bundle, _ := os.ReadFile("static/app.js")
	if !strings.Contains(string(bundle), "rd.err_canceled") {
		t.Error("static/app.js lacks the new rule; regenerate it")
	}
	for _, lang := range []string{"zh-CN", "en"} {
		b, err := os.ReadFile("static/i18n/" + lang + ".json")
		if err != nil {
			t.Fatal(err)
		}
		var d map[string]string
		if err := json.Unmarshal(b, &d); err != nil {
			t.Fatal(err)
		}
		for _, k := range []string{"wfe.run_canceled", "rd.err_canceled"} {
			if d[k] == "" {
				t.Errorf("%s lacks %s", lang, k)
			}
		}
	}
}

// Execute both the source and the checked-in bundle: old canceled records and
// current node errors read in the viewer's language.
func TestWorkflowNodeCancelTextInPage(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not installed")
	}
	bundle, err := os.ReadFile("static/app.js")
	if err != nil {
		t.Fatal(err)
	}
	sources := map[string]string{
		"source": strings.ReplaceAll(liveSrc(t), "\r\n", "\n"),
		"bundle": strings.ReplaceAll(string(bundle), "\r\n", "\n"),
	}
	dicts := map[string]map[string]string{}
	for _, lang := range []string{"zh-CN", "en"} {
		b, err := os.ReadFile("static/i18n/" + lang + ".json")
		if err != nil {
			t.Fatal(err)
		}
		var d map[string]string
		if err := json.Unmarshal(b, &d); err != nil {
			t.Fatal(err)
		}
		small := map[string]string{}
		for k, v := range d {
			if strings.HasPrefix(k, "rd.err_") {
				small[k] = v
			}
		}
		dicts[lang] = small
	}
	dictsJSON, _ := json.Marshal(dicts)
	cases := [][2]string{
		{db.RunStoppedByUserMsg, "rd.err_stopped"},
		{db.RunStoppedByUserMsg + ": run stopped by user", "rd.err_stopped"},
		{db.RunStoppedOnQuitMsg, "rd.err_quit"},
		{db.RunStoppedOnQuitMsg + ": tidebot is shutting down", "rd.err_quit"},
		{"run canceled", "rd.err_canceled"},
		{"run canceled: context canceled", "rd.err_canceled"},
		{"run canceled by provider", ""},
		{"another run canceled", ""},
		{"", ""},
	}
	casesJSON, _ := json.Marshal(cases)
	for name, src := range sources {
		t.Run(name, func(t *testing.T) {
			a := strings.Index(src, "function runErr(msg)")
			b := strings.Index(src, "function runErrText(")
			if a < 0 || b <= a {
				t.Fatal("runErr not found")
			}
			script := "var dict = {}; function T(k) { return dict[k] !== undefined ? dict[k] : '<' + k + '>'; }\n" + src[a:b] + "\n" +
				"var dicts = " + string(dictsJSON) + "; var cases = " + string(casesJSON) + ";\n" + `
var bad = [];
["zh-CN", "en"].forEach(function (lang) {
  dict = dicts[lang];
  cases.forEach(function (c) {
    var want = c[1] ? dict[c[1]] : c[0];
    var got = runErr(c[0]);
    if (got !== want || (c[1] && !want)) bad.push(lang + " " + JSON.stringify(c[0]) + ": " + got + " != " + want);
  });
});
if (bad.length) { console.log(bad.join("\n")); process.exit(1); }
`
			cmd := exec.Command(node, "-")
			cmd.Stdin = strings.NewReader(script)
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("node: %v\n%s", err, out)
			}
		})
	}
}
