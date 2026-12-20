package runner

import (
	"context"
	"errors"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// A run that waited for a slot is checked again by BeforeStart when it gets one:
// a "no" ends it as skipped (never started, slot passed on), a "yes" may tighten
// its options. A run that got a slot at once is not checked twice.
func TestBeforeStartRecheckOnSlot(t *testing.T) {
	skipOnWindows(t)
	r, sqlDB, dir := drainRunner(t, 1)
	r.LogDir = t.TempDir()
	slow := slowClaude(t, dir, "0.8")

	var firstCalls atomic.Int32
	o1 := drainOpts(slow, dir)
	o1.BeforeStart = func(context.Context, *Options) error { firstCalls.Add(1); return nil }
	first := make(chan Result, 1)
	go func() { res, _ := r.RunOnce(context.Background(), o1); first <- res }()
	waitActive(t, r, 1)

	type out struct {
		res Result
		err error
	}
	// Queued, turned away at its slot.
	o2 := drainOpts(slow, dir)
	ids := make(chan string, 1)
	o2.OnStart = func(id string) { ids <- id }
	o2.BeforeStart = func(context.Context, *Options) error { return errors.New("budget blocked: global/ daily cap reached") }
	skipped := make(chan out, 1)
	go func() { res, err := r.RunOnce(context.Background(), o2); skipped <- out{res, err} }()
	sid := recvID(t, ids)
	waitPos(t, &r.slots, sid, 1)

	// Queued behind it, allowed but with a tighter timeout than its run needs.
	o3 := drainOpts(slow, dir)
	ids3 := make(chan string, 1)
	o3.OnStart = func(id string) { ids3 <- id }
	var sawTask atomic.Bool
	o3.TaskID = ""
	o3.BeforeStart = func(_ context.Context, o *Options) error {
		sawTask.Store(o.Profile.Name == "zhipu")
		o.Timeout = 150 * time.Millisecond
		return nil
	}
	tightened := make(chan out, 1)
	go func() { res, err := r.RunOnce(context.Background(), o3); tightened <- out{res, err} }()
	tid := recvID(t, ids3)
	waitPos(t, &r.slots, tid, 2)

	if res := <-first; res.Status != "succeeded" || firstCalls.Load() != 0 {
		t.Fatalf("first: %s, BeforeStart calls=%d", res.Status, firstCalls.Load())
	}
	s := <-skipped
	if !errors.Is(s.err, ErrSkipped) || s.res.Status != "skipped" || !strings.Contains(s.err.Error(), "budget blocked") {
		t.Fatalf("skipped: %+v %v", s.res, s.err)
	}
	var st, msg string
	var startedNull, finishedNull bool
	_ = sqlDB.QueryRow(`SELECT status, error_message, started_at IS NULL, finished_at IS NULL FROM runs WHERE id=?`, sid).Scan(&st, &msg, &startedNull, &finishedNull)
	if st != "skipped" || msg != "skipped: budget blocked: global/ daily cap reached" || !startedNull || finishedNull {
		t.Fatalf("row %s %q startedNull=%v finishedNull=%v", st, msg, startedNull, finishedNull)
	}
	b, _ := os.ReadFile(r.LogPath(sid))
	if !strings.Contains(string(b), "skipped before it started") || !strings.HasSuffix(string(b), "[[end]]\n") {
		t.Fatalf("log: %q", b)
	}

	l := <-tightened // got the slot the skipped run passed on; the new timeout applied
	if l.res.Status != "timeout" || !sawTask.Load() {
		t.Fatalf("tightened: %+v %v saw=%v", l.res, l.err, sawTask.Load())
	}
	if r.Active() != 0 {
		t.Fatalf("active=%d", r.Active())
	}
	r.slots.mu.Lock()
	busy := r.slots.busy
	r.slots.mu.Unlock()
	if busy != 0 {
		t.Fatalf("slot leaked: busy=%d", busy)
	}
}

// StartCheck runs for every run, queued or not, before BeforeStart: a "no" (e.g. the
// data disk is almost full) ends the run as skipped and frees the slot.
func TestStartCheckSkipsUnqueuedRun(t *testing.T) {
	skipOnWindows(t)
	r, sqlDB, dir := drainRunner(t, 1)
	r.LogDir = t.TempDir()
	o := drainOpts(slowClaude(t, dir, "0"), dir)
	ids := make(chan string, 1)
	o.OnStart = func(id string) { ids <- id }
	var before atomic.Int32
	o.BeforeStart = func(context.Context, *Options) error { before.Add(1); return nil }
	o.StartCheck = func(context.Context) error { return errors.New("disk full: 1/2") }
	res, err := r.RunOnce(context.Background(), o)
	id := recvID(t, ids)
	if !errors.Is(err, ErrSkipped) || res.Status != "skipped" || before.Load() != 0 {
		t.Fatalf("res %+v err %v before=%d", res, err, before.Load())
	}
	var msg string
	var startedNull bool
	_ = sqlDB.QueryRow(`SELECT error_message, started_at IS NULL FROM runs WHERE id=?`, id).Scan(&msg, &startedNull)
	if msg != "skipped: disk full: 1/2" || !startedNull {
		t.Fatalf("row %q startedNull=%v", msg, startedNull)
	}
	// Check passes: the next run starts and succeeds in the freed slot.
	o.StartCheck = func(context.Context) error { return nil }
	o.OnStart = nil
	if res, err := r.RunOnce(context.Background(), o); err != nil || res.Status != "succeeded" {
		t.Fatalf("second: %+v %v", res, err)
	}
}

// AtStart runs for every run, last (after StartCheck and BeforeStart): a "no"
// skips the run, a "yes" may tighten its options; StartCheck's "no" comes first.
func TestAtStartRunsForEveryRun(t *testing.T) {
	skipOnWindows(t)
	r, sqlDB, dir := drainRunner(t, 1)
	r.LogDir = t.TempDir()
	o := drainOpts(slowClaude(t, dir, "0"), dir)
	var order []string
	o.StartCheck = func(context.Context) error { order = append(order, "check"); return nil }
	o.AtStart = func(context.Context, *Options) error {
		order = append(order, "at")
		return errors.New("budget blocked: global/ daily USD cap held by 1 running (0.1000+0.9000/1.0000)")
	}
	ids := make(chan string, 1)
	o.OnStart = func(id string) { ids <- id }
	res, err := r.RunOnce(context.Background(), o)
	id := recvID(t, ids)
	if !errors.Is(err, ErrSkipped) || res.Status != "skipped" || strings.Join(order, ",") != "check,at" {
		t.Fatalf("res %+v err %v order %v", res, err, order)
	}
	var msg string
	_ = sqlDB.QueryRow(`SELECT error_message FROM runs WHERE id=?`, id).Scan(&msg)
	if !strings.HasPrefix(msg, "skipped: budget blocked: ") || !strings.Contains(msg, "held by 1 running") {
		t.Fatalf("row %q", msg)
	}
	// StartCheck says no: AtStart is not asked.
	order = nil
	o.OnStart = nil
	o.StartCheck = func(context.Context) error { order = append(order, "check"); return errors.New("disk full: 1/2") }
	if _, err := r.RunOnce(context.Background(), o); !errors.Is(err, ErrSkipped) || strings.Join(order, ",") != "check" {
		t.Fatalf("err %v order %v", err, order)
	}
	// AtStart tightens the options of a run that never queued.
	o = drainOpts(slowClaude(t, dir, "0.8"), dir)
	o.AtStart = func(_ context.Context, op *Options) error { op.Timeout = 150 * time.Millisecond; return nil }
	if res, _ := r.RunOnce(context.Background(), o); res.Status != "timeout" {
		t.Fatalf("tightened: %+v", res)
	}
}

// AtStart returning YieldSlot releases the concurrency slot while waiting so
// other runs can proceed, then re-acquires a slot and re-runs StartCheck,
// BeforeStart (since time passed while waiting), and AtStart.
func TestAtStartYieldSlotReleasesAndReacquires(t *testing.T) {
	skipOnWindows(t)
	r, _, dir := drainRunner(t, 1)
	r.LogDir = t.TempDir()
	bin := slowClaude(t, dir, "0")

	yielding := make(chan struct{})
	resume := make(chan struct{})
	var mu sync.Mutex
	var order []string
	record := func(s string) {
		mu.Lock()
		order = append(order, s)
		mu.Unlock()
	}
	attempts := 0

	o1 := drainOpts(bin, dir)
	o1.StartCheck = func(context.Context) error { record("check"); return nil }
	o1.BeforeStart = func(context.Context, *Options) error { record("before"); return nil }
	o1.AtStart = func(context.Context, *Options) error {
		attempts++
		if attempts == 1 {
			record("at-yield")
			return YieldSlot(func(ctx context.Context) error {
				close(yielding)
				select {
				case <-resume:
					return nil
				case <-ctx.Done():
					return context.Cause(ctx)
				}
			})
		}
		record("at-ok")
		return nil
	}

	done1 := make(chan Result, 1)
	err1 := make(chan error, 1)
	go func() {
		res, err := r.RunOnce(context.Background(), o1)
		done1 <- res
		err1 <- err
	}()

	select {
	case <-yielding:
	case <-time.After(5 * time.Second):
		t.Fatal("run 1 did not yield its slot")
	}

	// With only 1 slot in the runner, run 2 can only finish if run 1 released it.
	res2, err2 := r.RunOnce(context.Background(), drainOpts(bin, dir))
	if err2 != nil || res2.Status != "succeeded" {
		t.Fatalf("run 2 while run 1 yielded: res=%+v err=%v", res2, err2)
	}

	close(resume)
	select {
	case res := <-done1:
		err := <-err1
		if err != nil || res.Status != "succeeded" {
			t.Fatalf("run 1 after resume: res=%+v err=%v", res, err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("run 1 did not finish after resume")
	}

	mu.Lock()
	got := strings.Join(order, ",")
	mu.Unlock()
	if got != "check,at-yield,check,before,at-ok" {
		t.Fatalf("hook order = %q, want %q", got, "check,at-yield,check,before,at-ok")
	}
}

// Stopping a run or shutting down the runner while it is waiting in YieldSlot
// ends the wait immediately as canceled with no leaked slot.
func TestAtStartYieldSlotCancelAndQuit(t *testing.T) {
	skipOnWindows(t)
	t.Run("cancel", func(t *testing.T) {
		r, _, dir := drainRunner(t, 1)
		r.LogDir = t.TempDir()
		bin := slowClaude(t, dir, "0")
		yielding := make(chan struct{})
		ids := make(chan string, 1)
		o := drainOpts(bin, dir)
		o.OnStart = func(id string) { ids <- id }
		o.AtStart = func(context.Context, *Options) error {
			return YieldSlot(func(ctx context.Context) error {
				close(yielding)
				<-ctx.Done()
				return context.Cause(ctx)
			})
		}
		done := make(chan error, 1)
		go func() {
			_, err := r.RunOnce(context.Background(), o)
			done <- err
		}()
		id := recvID(t, ids)
		<-yielding
		if !r.Cancel(id) {
			t.Fatal("Cancel returned false for yielding run")
		}
		select {
		case err := <-done:
			if !errors.Is(err, ErrStoppedByUser) {
				t.Fatalf("err = %v, want ErrStoppedByUser", err)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("yielding run did not stop on Cancel")
		}
		// Slot must still be usable.
		if res, err := r.RunOnce(context.Background(), drainOpts(bin, dir)); err != nil || res.Status != "succeeded" {
			t.Fatalf("follow-up run: res=%+v err=%v", res, err)
		}
	})

	t.Run("quit", func(t *testing.T) {
		r, _, dir := drainRunner(t, 1)
		r.LogDir = t.TempDir()
		bin := slowClaude(t, dir, "0")
		yielding := make(chan struct{})
		o := drainOpts(bin, dir)
		o.AtStart = func(context.Context, *Options) error {
			return YieldSlot(func(ctx context.Context) error {
				close(yielding)
				<-ctx.Done()
				return context.Cause(ctx)
			})
		}
		done := make(chan error, 1)
		go func() {
			_, err := r.RunOnce(context.Background(), o)
			done <- err
		}()
		<-yielding
		close(r.quit)
		select {
		case err := <-done:
			if !errors.Is(err, ErrShuttingDown) {
				t.Fatalf("err = %v, want ErrShuttingDown", err)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("yielding run did not stop on quit")
		}
	})
}
