package webui

import (
	"encoding/json"
	"os/exec"
	"strings"
	"testing"
)

func TestBudgetNotifAndParseUI(t *testing.T) {
	// 1. parseBudgetDetail covers legacy plain caps and token held in addition to numbered caps.
	for _, tc := range []struct {
		detail, code string
	}{
		{"global/ daily USD cap reached", "usd_cap_plain"},
		{"task/t1 daily CNY cap reached", "usd_cap_plain"},
		{"task/t1 daily token cap reached", "token_cap_plain"},
		{"task/t1 token budget held by running tasks", "token_held"},
	} {
		if c, _, _ := parseBudgetDetail(tc.detail); c != tc.code {
			t.Errorf("parseBudgetDetail(%q) = %q, want %q", tc.detail, c, tc.code)
		}
	}

	// 2. budgetWhy + notifText localize structured and legacy budget_warning / budget_breached notices.
	src := appJSSource(t)
	bwA, bwB := strings.Index(src, "  function budgetWhy("), strings.Index(src, "  // Why a paused task is paused:")
	ntA, ntB := strings.Index(src, "  function notifText("), strings.Index(src, "  // Where a bell row leads")
	if bwA < 0 || bwB < bwA || ntA < 0 || ntB < ntA {
		t.Fatal("budgetWhy or notifText not found in app.js")
	}
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not installed")
	}

	for _, lang := range []string{"zh-CN", "en"} {
		d := readDict(t, lang)
		dict, _ := json.Marshal(d)
		script := `var D = ` + string(dict) + `;
function T(k, v) { var s = D[k] === undefined ? k : D[k]; Object.keys(v || {}).forEach(function (n) { s = s.split("{" + n + "}").join(v[n]); }); return s; }
function notifTitle() { return ""; } function pauseClass(s) { return s; }
` + src[bwA:bwB] + "\n" + src[ntA:ntB] + `
var out = [
  notifText({ key: "budget_warning", params: { name: "", detail: "global spend at 85% of daily USD cap" } }).b,
  notifText({ key: "budget_warning", params: { name: "日报: 汇总", detail: "日报: 汇总: task spend at 90% of daily CNY cap" } }).b,
  notifText({ key: "budget_warning", params: { name: "日报", detail: "日报: task token spend at 85% of daily token cap" } }).b,
  notifText({ key: "budget_warning", params: { name: "日报", detail: "task spend at 80% of daily USD cap" } }).b,
  notifText({ key: "budget_breached", params: { name: "日报", detail: "global/ daily USD cap reached (5.1000/5.0000)" } }).b,
  notifText({ key: "budget_breached", params: { name: "日报", detail: "global/ daily USD cap reached" } }).b,
  notifText({ key: "budget_breached", params: { name: "日报", detail: "task/t1 daily token cap reached (12000/10000)" } }).b,
  notifText({ key: "budget_breached", params: { name: "日报", detail: "task/t1 token budget held by running tasks" } }).b,
  notifText({ event: "budget_warning", body: "global spend at 85% of daily USD cap" }).b
];
console.log(JSON.stringify(out));`
		cmd := exec.Command(node)
		cmd.Stdin = strings.NewReader(script)
		raw, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("%s: %v\n%s", lang, err, raw)
		}
		var got []string
		if err := json.Unmarshal(raw, &got); err != nil {
			t.Fatalf("%s: %s", lang, raw)
		}
		want := map[string][]string{
			"zh-CN": {
				"全局：已达每日上限的 85%（USD）",
				"日报: 汇总：已达每日上限的 90%（CNY）",
				"日报：已达每日 token 上限的 85%",
				"日报：已达每日上限的 80%（USD）",
				"全局：已达每日花费上限（$5.1000 / $5.0000）",
				"全局：已达每日花费上限",
				"任务：已达每日 token 上限（12000 / 10000）",
				"任务：剩余 token 预算已被进行中的运行预留",
				"全局：已达每日上限的 85%（USD）",
			},
			"en": {
				"global: at 85% of daily USD spend cap",
				"日报: 汇总: at 90% of daily CNY spend cap",
				"日报: at 85% of daily token cap",
				"日报: at 80% of daily USD spend cap",
				"global: daily spend cap reached ($5.1000 of $5.0000)",
				"global: daily spend cap reached",
				"task: daily token cap reached (12000 of 10000)",
				"task: remaining token budget is held by running tasks",
				"global: at 85% of daily USD spend cap",
			},
		}[lang]
		for i, w := range want {
			if got[i] != w {
				t.Errorf("%s[%d] = %q, want %q", lang, i, got[i], w)
			}
		}
	}
}
