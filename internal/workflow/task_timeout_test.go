package workflow

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"
)

// A task timeout ends the workflow as failed, cancels running and unstarted nodes
// with no further attempts, and the first stop reason wins.
func TestStopWithTimeout(t *testing.T) {
	for _, c := range []struct {
		name, status, reason string
		minutes              int
		before               string
	}{
		{"task", "failed", "task timeout (10 min)", 10, ""},
		{"caller deadline", "failed", "workflow timeout", 0, ""},
		{"owner first", "canceled", ErrCanceled.Error(), 10, "owner"},
		{"shutdown first", "interrupted", ErrInterrupted.Error(), 10, "shutdown"},
	} {
		t.Run(c.name, func(t *testing.T) {
			started := make(chan struct{}, 4)
			var calls atomic.Int32
			s := service(t, func(ctx context.Context, n Node, prompt, provider string, child func(string)) (string, error) {
				calls.Add(1)
				started <- struct{}{}
				<-ctx.Done()
				return "", ctx.Err()
			})
			first := skill("a")
			first.RetryMax = 2
			first.RetryBackoffMS = 1
			w := save(t, s, first, skill("b", Dependency{NodeID: "a"}))
			rid := start(t, s, w)
			select {
			case <-started:
			case <-time.After(5 * time.Second):
				t.Fatal("node did not start")
			}
			switch c.before {
			case "owner":
				if err := s.Stop(rid); err != nil {
					t.Fatal(err)
				}
			case "shutdown":
				s.BeginShutdown()
			}
			if err := s.StopWithTimeout(rid, c.minutes); err != nil && !errors.Is(err, ErrNotActive) {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			if err := s.WaitRun(ctx, rid); err != nil {
				t.Fatal(err)
			}
			r, err := s.GetRun(ctx, rid)
			if err != nil {
				t.Fatal(err)
			}
			if r.Status != c.status || r.Error != c.reason {
				t.Errorf("run %s %q, want %s %q", r.Status, r.Error, c.status, c.reason)
			}
			for _, n := range r.Nodes {
				if n.Status != "canceled" {
					t.Errorf("node %+v, want canceled", n)
				}
			}
			if n := calls.Load(); n != 1 {
				t.Errorf("%d node attempts, want 1", n)
			}
			if err := s.StopWithTimeout(rid, 10); !errors.Is(err, ErrNotActive) {
				t.Errorf("second stop: %v, want ErrNotActive", err)
			}
		})
	}
}
