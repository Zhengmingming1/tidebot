package cost

import (
	"context"
	"database/sql"
	"strings"
	"testing"

	"github.com/Zhengmingming1/tidebot/internal/pricing"
)

func TestCheckPolicyBreachReasonIncludesNumbers(t *testing.T) {
	t.Run("money cap", func(t *testing.T) {
		s := holdService(t)
		ctx := context.Background()
		if err := s.UpsertBudget(ctx, Budget{
			Scope: "global", Period: "day",
			MaxUSD: sql.NullFloat64{Float64: 5, Valid: true}, Currency: pricing.USD,
			Action: "pause_notify", WarnAtPct: 80,
		}); err != nil {
			t.Fatal(err)
		}
		if err := s.RecordEntry(ctx, Entry{
			RunID: "r1", TaskID: "t1", Amount: 5.5, Currency: pricing.USD, Source: pricing.SourceClaude,
		}); err != nil {
			t.Fatal(err)
		}
		chk, err := s.CheckBeforeRunPolicy(ctx, "t1", BucketProduction, 0, ModeTask)
		if err != nil {
			t.Fatal(err)
		}
		if chk.OK || !strings.Contains(chk.Reason, "daily USD cap reached (5.5000/5.0000)") {
			t.Fatalf("money breach reason = %q, want numbers included", chk.Reason)
		}
	})

	t.Run("token cap", func(t *testing.T) {
		s := holdService(t)
		ctx := context.Background()
		if err := s.UpsertBudget(ctx, Budget{
			Scope: "task", ScopeID: "t2", Period: "day",
			MaxTokens: sql.NullInt64{Int64: 1000, Valid: true}, Currency: pricing.USD,
			Action: "pause_notify", WarnAtPct: 80,
		}); err != nil {
			t.Fatal(err)
		}
		if err := s.RecordEntry(ctx, Entry{
			RunID: "r2", TaskID: "t2", Input: 600, Output: 500, Currency: pricing.USD, Source: pricing.SourceClaude,
		}); err != nil {
			t.Fatal(err)
		}
		chk, err := s.CheckBeforeRunPolicy(ctx, "t2", BucketProduction, 0, ModeTask)
		if err != nil {
			t.Fatal(err)
		}
		if chk.OK || !strings.Contains(chk.Reason, "daily token cap reached (1100/1000)") {
			t.Fatalf("token breach reason = %q, want numbers included", chk.Reason)
		}
	})
}
