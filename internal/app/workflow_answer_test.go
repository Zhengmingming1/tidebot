package app

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/Zhengmingming1/tidebot/internal/workflow"
)

// A workflow run's answer is what its ends (steps nothing else needs) said, in the
// definition's order; skipped branches, failed steps and conditions don't answer.
func TestWorkflowAnswerEnds(t *testing.T) {
	needs := func(ids ...string) (out []workflow.Dependency) {
		for _, id := range ids {
			out = append(out, workflow.Dependency{NodeID: id})
		}
		return
	}
	run := func(nodes []workflow.Node, states ...workflow.NodeRun) workflow.Run {
		return workflow.Run{Snapshot: workflow.Definition{Nodes: nodes}, Nodes: states}
	}
	ok := func(id, out string) workflow.NodeRun {
		return workflow.NodeRun{NodeID: id, Status: "succeeded", Output: out}
	}
	chain := []workflow.Node{{ID: "a", Kind: "skill"}, {ID: "b", Kind: "skill", Needs: needs("a")}}
	if got, cut := workflow.Answer(run(chain, ok("a", "draft"), ok("b", "final\r\nline\n"))); got != "final\nline" || cut {
		t.Fatalf("chain: %q %v", got, cut)
	}
	// a branch: the condition and the skipped end don't answer
	branch := []workflow.Node{{ID: "c", Kind: "condition"}, {ID: "yes", Kind: "skill", Needs: needs("c")}, {ID: "no", Kind: "skill", Needs: needs("c")}}
	if got, _ := workflow.Answer(run(branch, ok("c", "true"), ok("yes", "picked"), workflow.NodeRun{NodeID: "no", Status: "skipped"})); got != "picked" {
		t.Fatalf("branch: %q", got)
	}
	// two ends: each under its step's name, in the definition's order (not finish order)
	fan := []workflow.Node{{ID: "a", Kind: "skill"}, {ID: "x", Name: "News", Kind: "skill", Needs: needs("a")}, {ID: "y", Kind: "skill", Needs: needs("a")}}
	if got, _ := workflow.Answer(run(fan, ok("y", "two"), ok("a", "in"), ok("x", "one"))); got != "## News\n\none\n\n## y\n\ntwo" {
		t.Fatalf("fan-out: %q", got)
	}
	if got, _ := workflow.Answer(run(chain, ok("a", "draft"), workflow.NodeRun{NodeID: "b", Status: "failed", Output: "x"})); got != "" {
		t.Fatalf("failed end: %q", got)
	}
	big := strings.Repeat("字", 50<<10)
	if got, cut := workflow.Answer(run(chain[:1], ok("a", big))); !cut || len(got) > 128<<10 {
		t.Fatalf("cap: %d %v", len(got), cut)
	}
}

// A workflow task's "only when the answer changed" and "include the answer" settings
// did nothing (its run had no answer): every success notified, none carried the result.
func TestWorkflowTaskAnswerNotice(t *testing.T) {
	t.Setenv("TIDEBOT_MOCK_STEPS", "1")
	t.Setenv("TIDEBOT_MOCK_STEP_SLEEP", "0")
	a := newTestApp(t)
	fakeHome(t)
	ctx := context.Background()
	tv := workflowTask(t, a, "Digest")
	p := a.Policy.Get(ctx, tv.Task.ID)
	p.NotifySuccess, p.NotifyChanged = true, true
	if err := a.Policy.Put(ctx, p); err != nil {
		t.Fatal(err)
	}
	ch := a.Events.Subscribe(64)
	run := func(answer string) (Event, bool) {
		t.Helper()
		t.Setenv("TIDEBOT_MOCK_RESULT_TEXT", answer)
		var rid string
		if err := a.runTaskTriggerOn(ctx, tv.Task, "cron", "", func(id string) { rid = id }); err != nil {
			t.Fatal(err)
		}
		evs := drainRunEvents(ch, 300*time.Millisecond)
		if len(evs) != 1 || evs[0].Kind != EventRunFinished || evs[0].RunID != rid {
			t.Fatalf("events %+v (run %s)", evs, rid)
		}
		_, notified := a.EventToMessage(evs[0])
		return evs[0], notified
	}

	e1, n1 := run("Top stories:\n- a\n- b")
	m, _ := a.EventToMessage(e1)
	if !n1 || e1.Unchanged || !strings.Contains(e1.Answer, "- b") || !strings.Contains(m.Body, "Top stories:") || m.Params["run"] != e1.RunID {
		t.Fatalf("first answer: %+v %q", e1, m.Body)
	}
	e2, n2 := run("Top stories:\r\n- a\n\n- b\n")
	if n2 || !e2.Unchanged || e2.AnswerSameAs != e1.RunID {
		t.Fatalf("same answer notified: %+v", e2)
	}
	e3, n3 := run("Top stories:\n- a\n- c")
	if !n3 || e3.Unchanged || e3.AnswerSameAs != "" {
		t.Fatalf("changed answer: %+v", e3)
	}

	// "include the answer" off: notified, without the answer
	p.NotifyAnswer, p.NotifyChanged = false, false
	_ = a.Policy.Put(ctx, p)
	e4, n4 := run("Top stories:\n- a\n- c")
	m, _ = a.EventToMessage(e4)
	if !n4 || e4.Answer != "" || strings.Contains(m.Body, "Top stories") || e4.AnswerSameAs != e3.RunID {
		t.Fatalf("answer off: %+v %q", e4, m.Body)
	}
}
