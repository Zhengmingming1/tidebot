package webui

import (
	"os/exec"
	"regexp"
	"strings"
	"testing"
)

// TestTaskDeleteDialogMentionsRunningRun: deleting a task leaves a run already
// going to finish, but the delete dialog only said the task "stops running".
// The task page and the task list's batch delete now ask confirmTaskDelete,
// which adds that the running run will finish (and can be stopped on the run
// page) only when one of those tasks has a run with status running; queued runs
// are withdrawn on delete and don't count, nor do other tasks' running runs.
func TestTaskDeleteDialogMentionsRunningRun(t *testing.T) {
	src := liveSrc(t)
	for _, want := range []string{
		"confirmTaskDelete([id], { title: T(\"td.del_title\")",
		"confirmTaskDelete(ids, { title: T(\"tl.del_title\", { n: ids.length })",
	} {
		if !strings.Contains(src, want) {
			t.Errorf("delete dialog not wired through confirmTaskDelete: %s", want)
		}
	}
	fn := regexp.MustCompile(`(?s)  var delAskBusy = false;\n.*?\n  }\n`).FindString(src)
	if fn == "" {
		t.Fatal("confirmTaskDelete not found")
	}
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not installed")
	}
	script := `
var asked = [], calls = [];
var runs = [];
var failNext = false;
function api(path) { calls.push(path); if (failNext) return Promise.reject(new Error("down")); return Promise.resolve(runs); }
function T(k) { return "<" + k + ">"; }
function confirmDialog(o) { asked.push(o); return Promise.resolve(true); }
` + fn + `
var bad = [];
(async function () {
  runs = [{ status: "running", task_id: "other" }, { status: "queued", task_id: "a" }];
  await confirmTaskDelete(["a"], { title: "T1", body: "B1", typeName: "A" });
  if (asked[0].body !== "B1" || asked[0].typeName !== "A" || !asked[0].danger) bad.push("idle: " + JSON.stringify(asked[0]));
  runs = [{ status: "running", task_id: "a" }];
  await confirmTaskDelete(["a"], { title: "T1", body: "B1" });
  if (asked[1].body !== "B1 <td.del_running>") bad.push("running: " + asked[1].body);
  await confirmTaskDelete(["x", "a"], { title: "T2", body: "B2" });
  if (asked[2].body !== "B2 <tl.del_running>") bad.push("batch running: " + asked[2].body);
  runs = [{ status: "running", task_id: "zz" }];
  await confirmTaskDelete(["x", "a"], { title: "T2", body: "B2" });
  if (asked[3].body !== "B2") bad.push("batch other: " + asked[3].body);
  failNext = true;
  var ok = await confirmTaskDelete(["a"], { title: "T1", body: "B1" });
  if (asked[4].body !== "B1" || ok !== true) bad.push("check failed: " + JSON.stringify(asked[4]));
  failNext = false;
  if (calls[0] !== "/api/runs?status=running&limit=1000") bad.push("path " + calls[0]);
  var n = asked.length;
  var p1 = confirmTaskDelete(["a"], { title: "T1", body: "B1" });
  var r2 = await confirmTaskDelete(["a"], { title: "T1", body: "B1" });
  await p1;
  if (r2 !== false || asked.length !== n + 1) bad.push("double click opened " + (asked.length - n));
  if (bad.length) { console.log(bad.join("\n")); process.exit(1); }
})();
`
	cmd := exec.Command(node, "-e", script)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("node: %v\n%s", err, out)
	}
}
