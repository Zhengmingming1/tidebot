package app

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/Zhengmingming1/tidebot/internal/tasksvc"
	"github.com/Zhengmingming1/tidebot/internal/webui"
)

// A task whose bound skill is gone (removed with its extension) or whose pinned version
// does not exist is refused as webui.ErrUnknownSkill when run by hand, which the API
// answers 404 skill_missing (before: "stage skills: skill version not found", a 500
// with English text). Nothing runs and no stage folder is left. A present skill runs.
func TestTaskRunMissingSkill(t *testing.T) {
	t.Setenv("TIDEBOT_MOCK_STEPS", "1")
	t.Setenv("TIDEBOT_MOCK_STEP_SLEEP", "0")
	a := newTestApp(t)
	ctx := context.Background()
	kept, removed := importPinSkill(t, a, "kept"), importPinSkill(t, a, "removed")
	mk := func(name string, b ...tasksvc.SkillBinding) string {
		tv, err := a.Tasks.Create(ctx, tasksvc.CreateInput{Name: name, Prompt: "go", Actor: "user", Spec: &tasksvc.Spec{RunMode: "edit", SkillBindings: b}})
		if err != nil {
			t.Fatal(err)
		}
		return tv.Task.ID
	}
	gone := mk("gone", tasksvc.SkillBinding{SkillID: removed, Mode: "follow"})
	lost := mk("lost", tasksvc.SkillBinding{SkillID: kept, Mode: "pinned", VersionID: "ver_nope"})
	two := mk("two", tasksvc.SkillBinding{SkillID: kept, Mode: "follow"}, tasksvc.SkillBinding{SkillID: removed, Mode: "follow"})
	ok := mk("ok", tasksvc.SkillBinding{SkillID: kept, Mode: "follow"})
	for _, q := range []string{`DELETE FROM pointers WHERE entity_type='skill' AND entity_id=?`, `DELETE FROM skills WHERE id=?`} {
		if _, err := a.DB.Exec(q, removed); err != nil {
			t.Fatal(err)
		}
	}
	runs := func() int {
		var n int
		_ = a.DB.QueryRowContext(ctx, `SELECT COUNT(1) FROM runs`).Scan(&n)
		return n
	}
	for name, id := range map[string]string{"removed": gone, "lost version": lost, "one of two removed": two} {
		if _, err := a.startTaskAsync(id, "production"); !errors.Is(err, webui.ErrUnknownSkill) {
			t.Errorf("%s: %v, want ErrUnknownSkill", name, err)
		}
	}
	if n := runs(); n != 0 {
		t.Fatalf("%d runs started for missing skills", n)
	}
	if ents, _ := os.ReadDir(a.skillStageRoot()); len(ents) != 0 {
		t.Fatalf("stage left after a refused run: %d", len(ents))
	}
	if rid, err := a.startTaskAsync(ok, "production"); err != nil || rid == "" {
		t.Fatalf("present skill: %q %v", rid, err)
	}
	waitFor(t, 15*time.Second, func() bool { n, _ := a.Store.CountActiveRuns(ctx); return n == 0 })
}
