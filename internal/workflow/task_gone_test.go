package workflow

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
)

// A task's workflow run asks TaskGone before each further node: once the task is
// deleted no node starts, the running one's result is kept and the run ends
// canceled with ErrTaskDeleted (not failed). A node that failed because the task
// was deleted under it (skipped at its slot) is canceled too, without a retry.
// A run started by hand (no task) is never asked.
func TestTaskGoneStopsFurtherNodes(t *testing.T) {
	var calls, asked atomic.Int32
	var gone atomic.Bool
	s := service(t, func(ctx context.Context, n Node, _, _ string, _ func(string)) (string, error) {
		calls.Add(1)
		gone.Store(true) // the owner deletes the task while node a runs
		return n.ID, nil
	})
	s.TaskGone = func(_ context.Context, taskID string) bool {
		asked.Add(1)
		if taskID != "task_1" {
			t.Errorf("asked for %q", taskID)
		}
		return gone.Load()
	}
	nodes := []Node{skill("a"), skill("b", Dependency{NodeID: "a"}), skill("c", Dependency{NodeID: "b"})}
	w, err := s.Save(context.Background(), "", 0, Definition{Name: "W", Nodes: nodes})
	if err != nil {
		t.Fatal(err)
	}
	rid, err := s.StartWith(context.Background(), StartOptions{WorkflowID: w.ID, Input: "in", TaskID: "task_1"})
	if err != nil {
		t.Fatal(err)
	}
	r := finished(t, s, rid)
	if r.Status != "canceled" || r.Error != ErrTaskDeleted.Error() {
		t.Fatalf("run: %s %q", r.Status, r.Error)
	}
	if calls.Load() != 1 || r.Nodes[0].Status != "succeeded" {
		t.Fatalf("calls %d, node a %s", calls.Load(), r.Nodes[0].Status)
	}
	for _, n := range r.Nodes[1:] {
		if n.Status != "canceled" || n.Error != "task deleted before this node started" {
			t.Fatalf("node %s: %s %q", n.NodeID, n.Status, n.Error)
		}
	}

	// skipped at its slot because the task went: canceled, no retry, run canceled
	calls.Store(0)
	gone.Store(false)
	s2 := service(t, func(ctx context.Context, n Node, _, _ string, _ func(string)) (string, error) {
		calls.Add(1)
		gone.Store(true)
		return "", errors.New("skipped: task deleted")
	})
	s2.TaskGone = func(context.Context, string) bool { return gone.Load() }
	retrying := skill("a")
	retrying.RetryMax, retrying.RetryBackoffMS = 3, 1
	w2, err := s2.Save(context.Background(), "", 0, Definition{Name: "W2", Nodes: []Node{retrying, skill("b", Dependency{NodeID: "a"})}})
	if err != nil {
		t.Fatal(err)
	}
	rid2, err := s2.StartWith(context.Background(), StartOptions{WorkflowID: w2.ID, TaskID: "task_2"})
	if err != nil {
		t.Fatal(err)
	}
	r2 := finished(t, s2, rid2)
	if r2.Status != "canceled" || r2.Error != ErrTaskDeleted.Error() || calls.Load() != 1 {
		t.Fatalf("run: %s %q after %d calls", r2.Status, r2.Error, calls.Load())
	}
	if r2.Nodes[0].Status != "canceled" || r2.Nodes[0].Error != "skipped: task deleted" || r2.Nodes[1].Status != "canceled" {
		t.Fatalf("nodes: %+v", r2.Nodes)
	}

	// started by hand: never asked
	asked.Store(0)
	gone.Store(true)
	if r := finished(t, s, start(t, s, w)); r.Status != "succeeded" || asked.Load() != 0 {
		t.Fatalf("hand run: %s %q, asked %d", r.Status, r.Error, asked.Load())
	}
}

// A scheduled or externally triggered workflow task paused while its entry node
// waited for a slot ends canceled with ErrTaskPaused (not failed): no node retry,
// sibling entry nodes are canceled immediately, and downstream pending nodes are
// marked "task paused before this node started".
func TestTaskPausedBeforeStartCancelsRun(t *testing.T) {
	var calls atomic.Int32
	s := service(t, func(ctx context.Context, n Node, _, _ string, _ func(string)) (string, error) {
		calls.Add(1)
		return "", ErrTaskPaused
	})
	retrying := skill("a")
	retrying.RetryMax, retrying.RetryBackoffMS = 3, 1
	w, err := s.Save(context.Background(), "", 0, Definition{
		Name:  "PausedEntry",
		Nodes: []Node{retrying, skill("b", Dependency{NodeID: "a"})},
	})
	if err != nil {
		t.Fatal(err)
	}
	rid, err := s.StartWith(context.Background(), StartOptions{
		WorkflowID: w.ID, Input: "in", TaskID: "task_p", Trigger: "webhook",
	})
	if err != nil {
		t.Fatal(err)
	}
	r := finished(t, s, rid)
	if r.Status != "canceled" || r.Error != ErrTaskPaused.Error() || calls.Load() != 1 {
		t.Fatalf("run: %s %q after %d calls", r.Status, r.Error, calls.Load())
	}
	if r.Nodes[0].Status != "canceled" || r.Nodes[0].Error != ErrTaskPaused.Error() {
		t.Fatalf("node a: %+v", r.Nodes[0])
	}
	if r.Nodes[1].Status != "canceled" || r.Nodes[1].Error != "task paused before this node started" {
		t.Fatalf("node b: %+v", r.Nodes[1])
	}

	// Parallel entry nodes: once one is refused with ErrTaskPaused, its sibling's
	// context is canceled right away and the run ends canceled with ErrTaskPaused.
	bStarted := make(chan struct{})
	siblingCanceled := make(chan struct{})
	s2 := service(t, func(ctx context.Context, n Node, _, _ string, _ func(string)) (string, error) {
		if n.ID == "a" {
			<-bStarted
			return "", ErrTaskPaused
		}
		close(bStarted)
		<-ctx.Done()
		close(siblingCanceled)
		return "", ctx.Err()
	})
	w2, err := s2.Save(context.Background(), "", 0, Definition{
		Name:        "PausedParallel",
		MaxParallel: 2,
		Nodes:       []Node{skill("a"), skill("b"), skill("c", Dependency{NodeID: "a"}, Dependency{NodeID: "b"})},
	})
	if err != nil {
		t.Fatal(err)
	}
	rid2, err := s2.StartWith(context.Background(), StartOptions{
		WorkflowID: w2.ID, Input: "in", TaskID: "task_p2", Trigger: "cron",
	})
	if err != nil {
		t.Fatal(err)
	}
	r2 := finished(t, s2, rid2)
	<-siblingCanceled
	if r2.Status != "canceled" || r2.Error != ErrTaskPaused.Error() {
		t.Fatalf("parallel run: %s %q", r2.Status, r2.Error)
	}
	got := map[string]NodeRun{}
	for _, n := range r2.Nodes {
		got[n.NodeID] = n
	}
	if got["c"].Status != "canceled" || got["c"].Error != "task paused before this node started" {
		t.Fatalf("node c: %+v", got["c"])
	}
}

// An entry node held back at its slot to save battery (ErrPowerSaving) is not
// retried, later nodes do not start, and the run ends canceled, not failed.
func TestPowerHeldBeforeStartCancelsRun(t *testing.T) {
	var calls atomic.Int32
	s := service(t, func(ctx context.Context, n Node, _, _ string, _ func(string)) (string, error) {
		calls.Add(1)
		return "", ErrPowerSaving
	})
	retrying := skill("a")
	retrying.RetryMax, retrying.RetryBackoffMS = 3, 1
	w, err := s.Save(context.Background(), "", 0, Definition{
		Name:  "HeldEntry",
		Nodes: []Node{retrying, skill("b", Dependency{NodeID: "a"})},
	})
	if err != nil {
		t.Fatal(err)
	}
	rid, err := s.StartWith(context.Background(), StartOptions{WorkflowID: w.ID, Input: "in", TaskID: "task_h", Trigger: "cron"})
	if err != nil {
		t.Fatal(err)
	}
	r := finished(t, s, rid)
	if r.Status != "canceled" || r.Error != ErrPowerSaving.Error() || calls.Load() != 1 {
		t.Fatalf("run: %s %q after %d calls", r.Status, r.Error, calls.Load())
	}
	if r.Nodes[1].Status != "canceled" || r.Nodes[1].Error != "held back to save battery before this node started" {
		t.Fatalf("node b: %+v", r.Nodes[1])
	}
}

func TestDiskFullCancelsRunWithoutRetry(t *testing.T) {
	var calls atomic.Int32
	s := service(t, func(ctx context.Context, n Node, _, _ string, _ func(string)) (string, error) {
		calls.Add(1)
		return "", ErrDiskFull
	})
	retrying := skill("a")
	retrying.RetryMax, retrying.RetryBackoffMS = 3, 1
	w, err := s.Save(context.Background(), "", 0, Definition{
		Name:  "DiskFullEntry",
		Nodes: []Node{retrying, skill("b", Dependency{NodeID: "a"})},
	})
	if err != nil {
		t.Fatal(err)
	}
	rid, err := s.StartWith(context.Background(), StartOptions{WorkflowID: w.ID, Input: "in", TaskID: "task_d", Trigger: "cron"})
	if err != nil {
		t.Fatal(err)
	}
	r := finished(t, s, rid)
	if r.Status != "canceled" || r.Error != ErrDiskFull.Error() || calls.Load() != 1 {
		t.Fatalf("run: %s %q after %d calls", r.Status, r.Error, calls.Load())
	}
	if r.Nodes[1].Status != "canceled" || r.Nodes[1].Error != "disk full before this node started" {
		t.Fatalf("node b: %+v", r.Nodes[1])
	}
}

func TestBudgetBlockedCancelsRunWithoutRetry(t *testing.T) {
	var calls atomic.Int32
	s := service(t, func(ctx context.Context, n Node, _, _ string, _ func(string)) (string, error) {
		calls.Add(1)
		return "", ErrBudgetBlocked
	})
	retrying := skill("a")
	retrying.RetryMax, retrying.RetryBackoffMS = 3, 1
	w, err := s.Save(context.Background(), "", 0, Definition{
		Name:  "BudgetBlockedEntry",
		Nodes: []Node{retrying, skill("b", Dependency{NodeID: "a"})},
	})
	if err != nil {
		t.Fatal(err)
	}
	rid, err := s.StartWith(context.Background(), StartOptions{WorkflowID: w.ID, Input: "in", TaskID: "task_b", Trigger: "cron"})
	if err != nil {
		t.Fatal(err)
	}
	r := finished(t, s, rid)
	if r.Status != "canceled" || r.Error != ErrBudgetBlocked.Error() || calls.Load() != 1 {
		t.Fatalf("run: %s %q after %d calls", r.Status, r.Error, calls.Load())
	}
	if r.Nodes[0].Status != "canceled" || r.Nodes[1].Status != "canceled" || r.Nodes[1].Error != "budget reached before this node started" {
		t.Fatalf("nodes: %+v", r.Nodes)
	}
}

func TestBudgetHeldCancelsRunWithoutRetry(t *testing.T) {
	var calls atomic.Int32
	s := service(t, func(ctx context.Context, n Node, _, _ string, _ func(string)) (string, error) {
		calls.Add(1)
		return "", ErrBudgetHeld
	})
	retrying := skill("a")
	retrying.RetryMax, retrying.RetryBackoffMS = 3, 1
	w, err := s.Save(context.Background(), "", 0, Definition{
		Name:  "BudgetHeldEntry",
		Nodes: []Node{retrying, skill("b", Dependency{NodeID: "a"})},
	})
	if err != nil {
		t.Fatal(err)
	}
	rid, err := s.StartWith(context.Background(), StartOptions{WorkflowID: w.ID, Input: "in", TaskID: "task_b", Trigger: "cron"})
	if err != nil {
		t.Fatal(err)
	}
	r := finished(t, s, rid)
	if r.Status != "canceled" || r.Error != ErrBudgetHeld.Error() || calls.Load() != 1 {
		t.Fatalf("run: %s %q after %d calls", r.Status, r.Error, calls.Load())
	}
	if r.Nodes[0].Status != "canceled" || r.Nodes[1].Status != "canceled" || r.Nodes[1].Error != "budget held before this node started" {
		t.Fatalf("nodes: %+v", r.Nodes)
	}
}

func TestAccountingPendingCancelsRunWithoutRetry(t *testing.T) {
	var calls atomic.Int32
	s := service(t, func(ctx context.Context, n Node, _, _ string, _ func(string)) (string, error) {
		calls.Add(1)
		return "", ErrAccountingPending
	})
	retrying := skill("a")
	retrying.RetryMax, retrying.RetryBackoffMS = 3, 1
	w, err := s.Save(context.Background(), "", 0, Definition{
		Name:  "AccountingPendingEntry",
		Nodes: []Node{retrying, skill("b", Dependency{NodeID: "a"})},
	})
	if err != nil {
		t.Fatal(err)
	}
	rid, err := s.StartWith(context.Background(), StartOptions{WorkflowID: w.ID, Input: "in", TaskID: "task_c", Trigger: "cron"})
	if err != nil {
		t.Fatal(err)
	}
	r := finished(t, s, rid)
	if r.Status != "canceled" || r.Error != ErrAccountingPending.Error() || calls.Load() != 1 {
		t.Fatalf("run: %s %q after %d calls", r.Status, r.Error, calls.Load())
	}
	if r.Nodes[0].Status != "canceled" || r.Nodes[1].Status != "canceled" || r.Nodes[1].Error != "accounting pending before this node started" {
		t.Fatalf("nodes: %+v", r.Nodes)
	}
}
