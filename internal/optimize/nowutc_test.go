package optimize

import "testing"

// Consecutive timestamps never tie, even where the clock is coarse (Windows): a run
// recorded just before a canary starts must sort before the canary's start.
func TestNowUTCStrictlyIncreasing(t *testing.T) {
	prev := nowUTC()
	for i := 0; i < 20000; i++ {
		cur := nowUTC()
		if len(cur) != len(tsLayout) || cur <= prev {
			t.Fatalf("call %d: %q after %q", i, cur, prev)
		}
		prev = cur
	}
}
