package webui

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
)

// A queued run skipped at its slot is explained in the viewer's language; the
// patterns match what the runner stores ("skipped: <why>").
func TestSkippedRunUI(t *testing.T) {
	b := []byte(appJSSource(t))
	src := strings.ReplaceAll(string(b), "\r\n", "\n")
	for _, want := range []string{
		`if (/^skipped: task paused/.test(msg)) return T("rd.err_skip_paused");`,
		`if (/^skipped: task deleted/.test(msg)) return T("rd.err_skip_deleted");`,
		`var b = /^skipped: budget blocked: (.*)$/.exec(msg);`,
		`if (b) return T(/ cap held by \d+ running /.test(b[1]) ? "rd.err_skip_held" : "rd.err_skip_budget", { why: budgetWhy(b[1]) });`,
		`esc(runErrText(r.error_info, r.error))`,
		`function budgetWhy(d) {`,
		`statusPill(r.status, r.queue_pos, r.error, r.queue_wait)`,
		`(st === "skipped" || st === "canceled") && err ? ' data-tip="' + esc(runErr(err))`,
		`T("be.token_cap", { name: name, used: m[1], cap: m[2] })`,
	} {
		if !strings.Contains(src, want) {
			t.Errorf("app.js lacks %q", want)
		}
	}
	for _, f := range []string{"static/i18n/zh-CN.json", "static/i18n/en.json"} {
		raw, _ := os.ReadFile(f)
		var m map[string]string
		if err := json.Unmarshal(raw, &m); err != nil {
			t.Fatalf("%s: %v", f, err)
		}
		for _, k := range []string{"rd.err_skip_budget", "rd.err_skip_paused", "rd.err_skip_deleted", "wfe.run_skip_deleted", "st.skipped"} {
			if m[k] == "" {
				t.Errorf("%s lacks %s", f, k)
			}
		}
		if !strings.Contains(m["rd.err_skip_budget"], "{why}") {
			t.Errorf("%s: rd.err_skip_budget lost {why}", f)
		}
	}
}
