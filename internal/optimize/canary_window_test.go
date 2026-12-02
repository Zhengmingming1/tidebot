package optimize

import (
	"context"
	"testing"

	"github.com/Zhengmingming1/tidebot/internal/version"
)

// A canary's comparison counts only runs of its own candidate version since
// the canary started. Before, both sides were "runs since the proposal was
// created" with no version filter, so an earlier, withdrawn canary's failures
// were counted against the next one (which was then auto-withdrawn after a
// single successful run), and production runs from before the canary started
// were mixed into the current side.
func TestCanaryCompareCountsOnlyThisCanary(t *testing.T) {
	s, skill := setup(t)
	ctx := context.Background()
	var events []string
	s.OnEvent = func(k, _, _ string) { events = append(events, k) }
	_ = s.SetSettings(ctx, skill, Settings{Mode: "propose", Ratio: 0.5, Runs: 3})
	a, err := s.Propose(ctx, skill, edit("5. Report size.", "5. Report size in MB."), "user", "cleanup", "")
	if err != nil || a.Status != "pending" {
		t.Fatalf("%v %+v", err, a)
	}
	b, err := s.Propose(ctx, skill, edit("3. Verify the archive.", "3. Verify with tar -tf."), "user", "robustness", "")
	if err != nil || b.Status != "pending" {
		t.Fatalf("%v %+v", err, b)
	}
	cur, _ := s.Ver.CurrentVersion(ctx, version.EntitySkill, skill)
	// Production runs while both proposals wait: not part of any canary.
	for _, id := range []string{"c0", "c1"} {
		_ = s.Record(ctx, Outcome{RunID: id, SkillID: skill, VersionID: cur.ID, OK: true, DurationMS: 50})
	}

	// B runs as canary first, fails twice and is auto-withdrawn.
	if err := s.StartCanary(ctx, b.ID); err != nil {
		t.Fatal(err)
	}
	_ = s.Record(ctx, Outcome{RunID: "b1", SkillID: skill, VersionID: b.VersionID, Candidate: true, OK: false, DurationMS: 10})
	_ = s.Record(ctx, Outcome{RunID: "b2", SkillID: skill, VersionID: b.VersionID, Candidate: true, OK: false, DurationMS: 10})
	if c, _ := s.Ver.GetPointer(ctx, version.EntitySkill, skill, version.PointerCanary); c.Valid && c.String != "" {
		t.Fatal("B should have been withdrawn")
	}

	// Then A: nothing has run on A yet.
	if err := s.StartCanary(ctx, a.ID); err != nil {
		t.Fatal(err)
	}
	cmp, err := s.Compare(ctx, skill)
	if err != nil {
		t.Fatal(err)
	}
	if cmp.Candidate.Runs != 0 || cmp.Current.Runs != 0 {
		t.Fatalf("fresh canary must start empty, got candidate=%d current=%d", cmp.Candidate.Runs, cmp.Current.Runs)
	}

	events = nil
	_ = s.Record(ctx, Outcome{RunID: "c2", SkillID: skill, VersionID: cur.ID, OK: true, DurationMS: 100})
	_ = s.Record(ctx, Outcome{RunID: "a1", SkillID: skill, VersionID: a.VersionID, Candidate: true, OK: true, DurationMS: 100})
	if c, _ := s.Ver.GetPointer(ctx, version.EntitySkill, skill, version.PointerCanary); !c.Valid || c.String != a.VersionID {
		t.Fatalf("A must keep running after one successful run (events %v)", events)
	}
	cmp, _ = s.Compare(ctx, skill)
	if cmp.Candidate.Runs != 1 || cmp.Candidate.SuccessRate != 1 || cmp.Current.Runs != 1 || cmp.Current.SuccessRate != 1 {
		t.Fatalf("%+v", cmp)
	}
	for _, e := range events {
		if e == EventCanaryDone || e == EventWithdrawn {
			t.Fatalf("unexpected %s after A's first run", e)
		}
	}
	// "Done" fires when A itself reaches the configured run count.
	_ = s.Record(ctx, Outcome{RunID: "a2", SkillID: skill, VersionID: a.VersionID, Candidate: true, OK: true})
	_ = s.Record(ctx, Outcome{RunID: "a3", SkillID: skill, VersionID: a.VersionID, Candidate: true, OK: true})
	if len(events) == 0 || events[len(events)-1] != EventCanaryDone {
		t.Fatalf("canary done after 3 runs of A, events %v", events)
	}
}

// Calling StartCanary again on a running canary keeps its start time.
func TestStartCanaryAgainKeepsStart(t *testing.T) {
	s, skill := setup(t)
	ctx := context.Background()
	_ = s.SetSettings(ctx, skill, Settings{Mode: "propose", Ratio: 0.5, Runs: 3})
	p, _ := s.Propose(ctx, skill, edit("5. Report size.", "5. Report size in MB."), "user", "cleanup", "")
	if p.CanaryStartedAt != "" {
		t.Fatal("pending proposal has no canary start")
	}
	if err := s.StartCanary(ctx, p.ID); err != nil {
		t.Fatal(err)
	}
	first, _ := s.proposal(ctx, p.ID)
	if first.CanaryStartedAt == "" || first.CanaryStartedAt < first.CreatedAt {
		t.Fatalf("%+v", first)
	}
	_ = s.Record(ctx, Outcome{RunID: "a1", SkillID: skill, VersionID: p.VersionID, Candidate: true, OK: true})
	if err := s.StartCanary(ctx, p.ID); err != nil {
		t.Fatal(err)
	}
	again, _ := s.proposal(ctx, p.ID)
	if again.CanaryStartedAt != first.CanaryStartedAt {
		t.Fatalf("start moved %s → %s", first.CanaryStartedAt, again.CanaryStartedAt)
	}
	if cmp, _ := s.Compare(ctx, skill); cmp == nil || cmp.Candidate.Runs != 1 {
		t.Fatalf("%+v", cmp)
	}
}
