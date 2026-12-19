package db

import (
	"context"
	"database/sql"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestOpenMigrateAndCRUD(t *testing.T) {
	path := filepath.Join(t.TempDir(), "t.db")
	sqlDB, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer sqlDB.Close()
	store := NewStore(sqlDB)
	ctx := context.Background()

	now := nowUTC()
	task := Task{
		ID: "task_1", Name: "demo", Status: "active", Prompt: "hello",
		WorkspaceDir: t.TempDir(), CronExpr: "*/5 * * * *", OverlapPolicy: "skip",
		TimeoutMinutes: 10, CreatedAt: now, UpdatedAt: now,
		NextRunAt: sql.NullString{String: time.Now().UTC().Add(-time.Minute).Format(time.RFC3339), Valid: true},
	}
	if err := store.InsertTask(ctx, task); err != nil {
		t.Fatal(err)
	}
	got, err := store.GetTask(ctx, "task_1")
	if err != nil {
		t.Fatal(err)
	}
	if got.Name != "demo" {
		t.Fatalf("name=%s", got.Name)
	}
	due, err := store.ListDueTasks(ctx, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if len(due) != 1 {
		t.Fatalf("due=%d", len(due))
	}
	run := Run{
		ID: "run_1", TaskID: sql.NullString{String: "task_1", Valid: true},
		Status: "queued", TriggerKind: "cron", Prompt: "hello", CreatedAt: now,
	}
	if err := store.InsertRun(ctx, run); err != nil {
		t.Fatal(err)
	}
	active, err := store.HasActiveRun(ctx, "task_1")
	if err != nil || !active {
		t.Fatalf("active=%v err=%v", active, err)
	}
	if err := store.MarkRunRunning(ctx, "run_1", time.Now()); err != nil {
		t.Fatal(err)
	}
	run.Status = "succeeded"
	run.TotalCostUSD = sql.NullFloat64{Float64: 0.01, Valid: true}
	run.FinishedAt = sql.NullString{String: nowUTC(), Valid: true}
	if err := store.UpdateRunFinish(ctx, run); err != nil {
		t.Fatal(err)
	}
	list, err := store.ListRuns(ctx, "task_1", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 || list[0].Status != "succeeded" {
		t.Fatalf("%+v", list)
	}
}

func TestMigrateIdempotent(t *testing.T) {
	path := filepath.Join(t.TempDir(), "t.db")
	db1, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	var count1 int
	if err := db1.QueryRow(`SELECT COUNT(*) FROM schema_migrations`).Scan(&count1); err != nil || count1 == 0 {
		t.Fatalf("migrations count1=%d err=%v", count1, err)
	}
	db1.Close()
	db2, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db2.Close()
	var count2 int
	if err := db2.QueryRow(`SELECT COUNT(*) FROM schema_migrations`).Scan(&count2); err != nil || count2 != count1 {
		t.Fatalf("migrations count2=%d want=%d err=%v", count2, count1, err)
	}
	runCols, err := tableColumns(db2, "runs")
	if err != nil {
		t.Fatal(err)
	}
	for _, col := range []string{"task_version_id", "has_next_run_items", "cost_bucket", "paused_by_budget"} {
		if !runCols[col] {
			t.Fatalf("runs missing column %s", col)
		}
	}
	userCols, err := tableColumns(db2, "users")
	if err != nil {
		t.Fatal(err)
	}
	if !userCols["totp_last_step"] {
		t.Fatalf("users missing column totp_last_step")
	}
}

func TestHasActiveRunWorkflow(t *testing.T) {
	sqlDB, err := Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer sqlDB.Close()
	store := NewStore(sqlDB)
	ctx := context.Background()
	now := time.Now().UTC().Format(time.RFC3339)

	// No runs or workflow_runs yet.
	if active, err := store.HasActiveRun(ctx, "task_wf"); err != nil || active {
		t.Fatalf("empty: active=%v err=%v", active, err)
	}
	if _, err := sqlDB.ExecContext(ctx, `INSERT INTO workflows(id,name,version,created_at,updated_at) VALUES('wf1','w',1,?,?)`, now, now); err != nil {
		t.Fatal(err)
	}
	// Active workflow_run with zero rows in runs (e.g. before first node or between steps).
	if _, err := sqlDB.ExecContext(ctx, `INSERT INTO workflow_runs(id,workflow_id,workflow_version,status,input,snapshot_json,created_at,task_id) VALUES('wfr_1','wf1',1,'queued','','{}',?,'task_wf')`, now); err != nil {
		t.Fatal(err)
	}
	if active, err := store.HasActiveRun(ctx, "task_wf"); err != nil || !active {
		t.Fatalf("queued workflow_run: active=%v err=%v, want true", active, err)
	}
	if _, err := sqlDB.ExecContext(ctx, `UPDATE workflow_runs SET status='running' WHERE id='wfr_1'`); err != nil {
		t.Fatal(err)
	}
	if active, err := store.HasActiveRun(ctx, "task_wf"); err != nil || !active {
		t.Fatalf("running workflow_run: active=%v err=%v, want true", active, err)
	}
	// Unrelated task is not affected.
	if active, err := store.HasActiveRun(ctx, "task_other"); err != nil || active {
		t.Fatalf("other task: active=%v err=%v, want false", active, err)
	}
	// Terminal workflow_run clears HasActiveRun.
	if _, err := sqlDB.ExecContext(ctx, `UPDATE workflow_runs SET status='succeeded' WHERE id='wfr_1'`); err != nil {
		t.Fatal(err)
	}
	if active, err := store.HasActiveRun(ctx, "task_wf"); err != nil || active {
		t.Fatalf("succeeded workflow_run: active=%v err=%v, want false", active, err)
	}
	// Query plan should use idx_workflow_runs_task (partial index WHERE task_id <> '').
	rows, err := sqlDB.QueryContext(ctx, `EXPLAIN QUERY PLAN SELECT EXISTS(SELECT 1 FROM runs WHERE task_id = ? AND status IN ('queued','running')) OR EXISTS(SELECT 1 FROM workflow_runs WHERE task_id = ? AND task_id <> '' AND status IN ('queued','running'))`, "task_wf", "task_wf")
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var plan strings.Builder
	for rows.Next() {
		var id, parent, notused int
		var detail string
		if err := rows.Scan(&id, &parent, &notused, &detail); err != nil {
			t.Fatal(err)
		}
		plan.WriteString(detail)
		plan.WriteByte('\n')
	}
	if !strings.Contains(plan.String(), "idx_workflow_runs_task") {
		t.Errorf("expected query plan to use idx_workflow_runs_task, got:\n%s", plan.String())
	}
}
