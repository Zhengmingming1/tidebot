package workflow

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// A caller that cancels is not the owner stopping the workflow. The first stop
// reason wins, and no later node starts.
func TestStopWithCaller(t *testing.T) {
	for _, ignoreCancel := range []bool{false, true} {
		for _, c := range []struct {
			name, before, after, status, reason string
		}{
			{name: "caller", status: "canceled", reason: "workflow canceled by caller"},
			{name: "caller then owner", after: "owner", status: "canceled", reason: "workflow canceled by caller"},
			{name: "caller then shutdown", after: "shutdown", status: "canceled", reason: "workflow canceled by caller"},
			{name: "owner first", before: "owner", status: "canceled", reason: ErrCanceled.Error()},
			{name: "shutdown first", before: "shutdown", status: "interrupted", reason: ErrInterrupted.Error()},
		} {
			name := c.name
			if ignoreCancel {
				name += " returns success"
			}
			t.Run(name, func(t *testing.T) {
				started := make(chan struct{}, 4)
				release := make(chan struct{})
				var calls atomic.Int32
				causes := make(chan error, 4)
				s := service(t, func(ctx context.Context, n Node, prompt, provider string, child func(string)) (string, error) {
					calls.Add(1)
					started <- struct{}{}
					<-ctx.Done()
					causes <- context.Cause(ctx)
					<-release
					if ignoreCancel {
						return "done", nil
					}
					return "", ctx.Err()
				})
				released := false
				defer func() {
					if !released {
						close(release)
					}
				}()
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
				act := func(action string) {
					switch action {
					case "owner":
						if err := s.Stop(rid); err != nil {
							t.Fatal(err)
						}
					case "shutdown":
						s.BeginShutdown()
					}
				}
				act(c.before)
				if err := s.StopWithCaller(rid); err != nil {
					t.Fatal(err)
				}
				act(c.after)
				close(release)
				released = true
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
					if n.NodeID == "a" && c.before == "" {
						want := "context canceled"
						if ignoreCancel {
							want = "workflow canceled by caller"
						}
						if n.Error != want {
							t.Errorf("node a %q, want %q", n.Error, want)
						}
					}
					if n.NodeID == "b" && !strings.Contains(n.Error, "before this node started") {
						t.Errorf("node b %+v, want not started", n)
					}
				}
				select {
				case cause := <-causes:
					if c.before == "" && (errors.Is(cause, ErrCanceled) || errors.Is(cause, ErrInterrupted)) {
						t.Errorf("node cause %v attributed to owner or shutdown", cause)
					}
				default:
					t.Error("node cause missing")
				}
				if n := calls.Load(); n != 1 {
					t.Errorf("%d node attempts, want 1", n)
				}
				if err := s.StopWithCaller(rid); !errors.Is(err, ErrNotActive) {
					t.Errorf("second stop: %v, want ErrNotActive", err)
				}
			})
		}
	}
}
