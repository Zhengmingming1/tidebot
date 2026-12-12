package workflow

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
)

// A node retry asks which provider answered: DashScope's TPM throttle reads "You
// exceeded your current quota, please check your plan and billing details." Before,
// a node with retries on the Qwen preset failed at once as billing_error; now it is
// retried there, and still not where the sentence means an empty account.
func TestNodeRetryUsesProviderBaseURL(t *testing.T) {
	for _, tc := range []struct {
		base  string
		calls int32
	}{
		{"https://dashscope.aliyuncs.com/apps/anthropic", 3},
		{"https://api.anthropic.com", 1},
		{"", 1},
	} {
		var calls atomic.Int32
		s := service(t, func(context.Context, Node, string, string, func(string)) (string, error) {
			calls.Add(1)
			return "", errors.New(`API Error: 429 {"error":{"code":"insufficient_quota","message":"You exceeded your current quota, please check your plan and billing details."}}: exit status 1`)
		})
		var mu sync.Mutex
		var asked []string
		s.ProviderBaseURL = func(name string) string {
			mu.Lock()
			defer mu.Unlock()
			asked = append(asked, name)
			return tc.base
		}
		n := skill("a")
		n.RetryMax = 2
		n.RetryBackoffMS = 1
		r := finished(t, s, start(t, s, save(t, s, n)))
		if r.Status != "failed" || calls.Load() != tc.calls {
			t.Errorf("base %q: status %s calls %d, want failed after %d", tc.base, r.Status, calls.Load(), tc.calls)
		}
		mu.Lock()
		got := append([]string(nil), asked...)
		mu.Unlock()
		if len(got) == 0 || got[0] != "mock" {
			t.Errorf("base %q: provider asked = %v, want the run's provider", tc.base, got)
		}
	}
}
