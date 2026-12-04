package webui

import (
	"strings"
	"testing"
)

// TestRunDetailActions: a finished run can be rerun from its page (then the new run opens),
// and a quick run can be saved as a task with its prompt and provider prefilled.
func TestRunDetailActions(t *testing.T) {
	b := []byte(appJSSource(t))
	src := strings.ReplaceAll(string(b), "\r\n", "\n") // Windows checkouts may use CRLF
	for _, want := range []string{
		`id="rd-rerun"' + (live || r.task_deleted ? " disabled" : "")`,
		`api("/api/runs/" + enc(id) + "/rerun", { method: "POST", body: {} })`,
		// a session turn can be saved too (P3); its session's preset pins adopted versions
		`(r.task_id ? "" : '<button type="button" class="btn sm" id="rd-save-task"`,
		`own = { prompt: r.prompt, provider: r.provider, skill_id: r.skill_id, skill_bindings: r.skill_bindings, skill_set_source: cleanSetSource(r.skill_set_source), workspace: r.workspace, run_mode: r.run_mode || "" }`,
		`"/task-preset?from=run"`,
		`run_mode: pre.run_mode || "exec", effort: pre.effort || ""`,
		`prompt: pre.prompt || ""`,
		`runModeTag(r.run_mode) + effortTag(r.effort)`,
		`function effortTag(e)`,
		`workspace: r.workspace, mode: r.run_mode, effort: r.effort`,
	} {
		if !strings.Contains(src, want) {
			t.Errorf("app.js lost %q", want)
		}
	}
}
