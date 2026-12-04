package app

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/Zhengmingming1/tidebot/internal/tasksvc"
	"github.com/Zhengmingming1/tidebot/internal/version"
)

func importPinSkill(t *testing.T, a *App, name string) string {
	t.Helper()
	d := t.TempDir()
	md := "---\nname: " + name + "\ndescription: d\n---\n\nstep\n"
	if err := os.WriteFile(filepath.Join(d, "SKILL.md"), []byte(md), 0o644); err != nil {
		t.Fatal(err)
	}
	sk, err := a.Skills.ImportDir(context.Background(), name, d, "user")
	if err != nil {
		t.Fatal(err)
	}
	return sk.ID
}

// agentctl skills pin on an unknown or deleted task: 404 not_found, and a deleted task
// gets no new version (before: the deleted task's spec and prompt row were rewritten);
// an unknown or another skill's version is 404 version_not_found instead of a 500.
func TestSkillsPinChecks(t *testing.T) {
	a := newTestApp(t)
	ctx := context.Background()
	s1, s2 := importPinSkill(t, a, "one"), importPinSkill(t, a, "two")
	v2, err := a.Ver.CurrentVersion(ctx, version.EntitySkill, s2)
	if err != nil {
		t.Fatal(err)
	}
	v1, _ := a.Ver.CurrentVersion(ctx, version.EntitySkill, s1)
	tv, err := a.Tasks.Create(ctx, tasksvc.CreateInput{Name: "t", Prompt: "say hi", Actor: "user"})
	if err != nil {
		t.Fatal(err)
	}
	pin := func(task, skill, ver string) error {
		raw, _ := json.Marshal(map[string]string{"task_id": task, "skill_id": skill, "skill_version_id": ver})
		_, err := a.rpcSkillsPin(ctx, raw)
		return err
	}
	wantCode(t, pin(tv.Task.ID, s1, v2.ID), 404, "version_not_found")
	wantCode(t, pin(tv.Task.ID, s1, "ver_nope"), 404, "version_not_found")
	wantCode(t, pin(tv.Task.ID, "skill_nope", v1.ID), 404, "version_not_found")
	wantCode(t, pin("task_nope", s1, v1.ID), 404, "not_found")
	if err := pin(tv.Task.ID, s1, v1.ID); err != nil {
		t.Fatal(err)
	}
	if err := a.Tasks.SetStatus(ctx, tv.Task.ID, "archived", "deleted"); err != nil {
		t.Fatal(err)
	}
	before, _ := a.Ver.CurrentVersion(ctx, version.EntityTask, tv.Task.ID)
	wantCode(t, pin(tv.Task.ID, s2, v2.ID), 404, "not_found")
	after, _ := a.Ver.CurrentVersion(ctx, version.EntityTask, tv.Task.ID)
	if after.ID != before.ID {
		t.Fatal("deleted task got a new version")
	}
	if tk, _ := a.Store.GetTask(ctx, tv.Task.ID); tk.Status != "archived" {
		t.Fatalf("status %q", tk.Status)
	}
}

// agentctl skills rollback: an unknown version 404 version_not_found, another skill's
// version 400 version_mismatch (before: both 500), current pointer unchanged.
func TestSkillsRollbackChecks(t *testing.T) {
	a := newTestApp(t)
	ctx := context.Background()
	s1, s2 := importPinSkill(t, a, "one"), importPinSkill(t, a, "two")
	v1, _ := a.Ver.CurrentVersion(ctx, version.EntitySkill, s1)
	v2, _ := a.Ver.CurrentVersion(ctx, version.EntitySkill, s2)
	rb := func(skill, ver string) error {
		raw, _ := json.Marshal(map[string]string{"id": skill, "version_id": ver})
		_, err := a.rpcSkillsRollback(ctx, raw)
		return err
	}
	wantCode(t, rb(s1, "ver_nope"), 404, "version_not_found")
	wantCode(t, rb(s1, v2.ID), 400, "version_mismatch")
	tv, _ := a.Tasks.Create(ctx, tasksvc.CreateInput{Name: "t", Prompt: "p", Actor: "user"})
	wantCode(t, rb(s1, tv.CurrentVersion.ID), 400, "version_mismatch")
	if cur, _ := a.Ver.CurrentVersion(ctx, version.EntitySkill, s1); cur.ID != v1.ID {
		t.Fatal("pointer moved")
	}
	if err := rb(s1, v1.ID); err != nil {
		t.Fatal(err)
	}
}
