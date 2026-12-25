package cost

import (
	"context"
	"database/sql"
	"strings"
	"testing"

	"github.com/Zhengmingming1/tidebot/internal/pricing"
)

func TestCheckPreservesGlobalAndTaskWarnings(t *testing.T) {
	s := holdService(t)
	ctx := context.Background()
	if err := s.UpsertBudget(ctx, Budget{
		Scope: "global", Period: "day",
		MaxUSD: sql.NullFloat64{Float64: 10, Valid: true}, Currency: pricing.USD,
		Action: "block_notify", WarnAtPct: 80,
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.UpsertBudget(ctx, Budget{
		Scope: "task", ScopeID: "t1", Period: "day",
		MaxUSD: sql.NullFloat64{Float64: 10, Valid: true}, Currency: pricing.USD,
		Action: "block_notify", WarnAtPct: 80,
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.RecordEntry(ctx, Entry{RunID: "r1", TaskID: "t1", Amount: 8.5, Currency: pricing.USD, Source: pricing.SourceClaude}); err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		name string
		fn   func() (CheckResult, error)
	}{
		{"CheckBeforeRun", func() (CheckResult, error) { return s.CheckBeforeRun(ctx, "t1", BucketProduction, 0) }},
		{"CheckBeforeRunPolicy", func() (CheckResult, error) { return s.CheckBeforeRunPolicy(ctx, "t1", BucketProduction, 0, ModeTask) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			chk, err := tc.fn()
			if err != nil {
				t.Fatal(err)
			}
			if !chk.OK || !chk.Warn {
				t.Fatalf("want OK+Warn, got %+v", chk)
			}
			if len(chk.Warnings) != 2 {
				t.Fatalf("want 2 warnings (global + task), got %+v", chk.Warnings)
			}
			if chk.Warnings[0].Scope != "global" || chk.Warnings[0].ScopeID != "" || chk.Warnings[0].Metric != "money" {
				t.Fatalf("unexpected global warning: %+v", chk.Warnings[0])
			}
			if !strings.Contains(chk.Warnings[0].Detail, "85%") || !strings.Contains(chk.Warnings[0].Detail, "USD") {
				t.Fatalf("global detail missing pct/currency: %q", chk.Warnings[0].Detail)
			}
			if chk.Warnings[1].Scope != "task" || chk.Warnings[1].ScopeID != "t1" || chk.Warnings[1].Metric != "money" {
				t.Fatalf("unexpected task warning: %+v", chk.Warnings[1])
			}
			if !strings.Contains(chk.Warnings[1].Detail, "85%") || !strings.Contains(chk.Warnings[1].Detail, "USD") {
				t.Fatalf("task detail missing pct/currency: %q", chk.Warnings[1].Detail)
			}
		})
	}
}

func TestCheckTaskTokenWarning(t *testing.T) {
	s := holdService(t)
	ctx := context.Background()
	if err := s.UpsertBudget(ctx, Budget{
		Scope: "task", ScopeID: "t1", Period: "day",
		MaxTokens: sql.NullInt64{Int64: 1000, Valid: true}, Currency: pricing.USD,
		Action: "block_notify", WarnAtPct: 80,
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.RecordEntry(ctx, Entry{RunID: "r1", TaskID: "t1", Input: 500, Output: 350, Currency: pricing.USD, Source: pricing.SourceClaude}); err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		name string
		fn   func() (CheckResult, error)
	}{
		{"CheckBeforeRun", func() (CheckResult, error) { return s.CheckBeforeRun(ctx, "t1", BucketProduction, 0) }},
		{"CheckBeforeRunPolicy", func() (CheckResult, error) { return s.CheckBeforeRunPolicy(ctx, "t1", BucketProduction, 0, ModeTask) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			chk, err := tc.fn()
			if err != nil {
				t.Fatal(err)
			}
			if !chk.OK || !chk.Warn {
				t.Fatalf("want OK+Warn, got %+v", chk)
			}
			if len(chk.Warnings) != 1 || chk.Warnings[0].Scope != "task" || chk.Warnings[0].ScopeID != "t1" || chk.Warnings[0].Metric != "tokens" {
				t.Fatalf("unexpected token warnings: %+v", chk.Warnings)
			}
			if !strings.Contains(chk.Warnings[0].Detail, "85%") {
				t.Fatalf("token detail missing pct: %q", chk.Warnings[0].Detail)
			}
		})
	}
}
