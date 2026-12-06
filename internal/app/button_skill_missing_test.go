package app

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/Zhengmingming1/tidebot/internal/version"
	"github.com/Zhengmingming1/tidebot/internal/webui"
)

// A skill button whose skill is gone (removed with its extension) or whose pinned version
// does not exist is refused as webui.ErrUnknownSkill, which the API answers 404
// skill_missing (before: an unmarked error, a 500 with English text). Nothing runs and no
// stage folder is left behind. A present skill still runs.
func TestSkillButtonMissingSkill(t *testing.T) {
	t.Setenv("TIDEBOT_MOCK_STEPS", "1")
	t.Setenv("TIDEBOT_MOCK_STEP_SLEEP", "0")
	a := newTestApp(t)
	ctx := context.Background()
	kept, removed := importPinSkill(t, a, "kept"), importPinSkill(t, a, "removed")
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
	for _, c := range []struct{ name, skill, ver string }{
		{"removed", removed, ""},
		{"unknown", "skl_nope", ""},
		{"lost version", kept, "ver_nope"},
	} {
		if _, err := a.startCapabilityButton("btn", "", "go", "", c.skill, c.ver); !errors.Is(err, webui.ErrUnknownSkill) {
			t.Errorf("capability button, %s: %v, want ErrUnknownSkill", c.name, err)
		}
		if _, err := a.startQuickRunSkill("go", "", c.skill, c.ver); !errors.Is(err, webui.ErrUnknownSkill) {
			t.Errorf("quick run skill, %s: %v, want ErrUnknownSkill", c.name, err)
		}
	}
	if n := runs(); n != 0 {
		t.Fatalf("%d runs started for missing skills", n)
	}
	if ents, _ := os.ReadDir(a.skillStageRoot()); len(ents) != 0 {
		t.Fatalf("stage left after a refused run: %d", len(ents))
	}
	if err := unknownSkill(errors.New("other")); errors.Is(err, webui.ErrUnknownSkill) {
		t.Fatal("unrelated error marked as unknown skill")
	}
	ver, _ := a.Ver.CurrentVersion(ctx, version.EntitySkill, kept)
	for _, v := range []string{"", ver.ID} {
		if rid, err := a.startCapabilityButton("btn", "", "go", "", kept, v); err != nil || rid == "" {
			t.Fatalf("present skill (version %q): %q %v", v, rid, err)
		}
	}
	waitFor(t, 15*time.Second, func() bool { n, _ := a.Store.CountActiveRuns(ctx); return n == 0 })
}
