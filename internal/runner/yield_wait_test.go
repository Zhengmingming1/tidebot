package runner

import (
	"context"
	"sync/atomic"
	"testing"
	"time"
)

// A run that yields its slot with a reason reports that reason through
// QueueWait while it waits without a slot, and nothing once it waits again or ends.
func TestQueueWaitReportsYieldReason(t *testing.T) {
	skipOnWindows(t)
	for _, stop := range []bool{false, true} {
		r, _, dir := drainRunner(t, 1)
		r.LogDir = t.TempDir()
		bin := slowClaude(t, dir, "0")
		yielding := make(chan struct{})
		resume := make(chan struct{})
		ids := make(chan string, 1)
		var attempts atomic.Int32
		o := drainOpts(bin, dir)
		o.OnStart = func(id string) { ids <- id }
		o.AtStart = func(context.Context, *Options) error {
			if attempts.Add(1) > 1 {
				return nil
			}
			return YieldSlotFor("budget", func(ctx context.Context) error {
				close(yielding)
				select {
				case <-resume:
					return nil
				case <-ctx.Done():
					return context.Cause(ctx)
				}
			})
		}
		done := make(chan Result, 1)
		go func() {
			res, _ := r.RunOnce(context.Background(), o)
			done <- res
		}()
		id := recvID(t, ids)
		select {
		case <-yielding:
		case <-time.After(5 * time.Second):
			t.Fatal("run did not yield")
		}
		if got := r.QueueWait(id); got != "budget" {
			t.Fatalf("stop=%v: QueueWait while yielded = %q, want budget", stop, got)
		}
		if r.QueuePos(id) != 0 {
			t.Fatalf("yielded run has a place in line: %d", r.QueuePos(id))
		}
		if stop {
			if !r.Cancel(id) {
				t.Fatal("Cancel returned false")
			}
		} else {
			close(resume)
		}
		select {
		case res := <-done:
			if !stop && res.Status != "succeeded" {
				t.Fatalf("res = %+v", res)
			}
		case <-time.After(10 * time.Second):
			t.Fatal("run did not end")
		}
		if got := r.QueueWait(id); got != "" {
			t.Fatalf("stop=%v: QueueWait after end = %q, want empty", stop, got)
		}
	}
}
