package runner

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"testing"

	"github.com/Zhengmingming1/tidebot/internal/db"
	"github.com/Zhengmingming1/tidebot/internal/workflow"
)

func TestWorkflowCausesEndUnstartedAndRunningRuns(t *testing.T) {
	r, sqlDB, _ := drainRunner(t, 1)
	cases := []struct {
		name      string
		cause     error
		status    string
		msg       string
		unstarted error
		running   error
		log       string
	}{
		{"workflow stop", workflow.ErrCanceled, "canceled", db.RunStoppedByUserMsg, ErrStoppedByUser, ErrStoppedByUser, "stopped by user"},
		{"wrapped workflow stop", fmt.Errorf("node: %w", workflow.ErrCanceled), "canceled", db.RunStoppedByUserMsg, ErrStoppedByUser, ErrStoppedByUser, "stopped by user"},
		{"workflow quit", workflow.ErrInterrupted, "canceled", db.RunStoppedOnQuitMsg, ErrShuttingDown, ErrShuttingDown, "tidebot is quitting"},
		{"wrapped workflow quit", fmt.Errorf("node: %w", workflow.ErrInterrupted), "canceled", db.RunStoppedOnQuitMsg, ErrShuttingDown, ErrShuttingDown, "tidebot is quitting"},
		{"direct stop", ErrStoppedByUser, "canceled", db.RunStoppedByUserMsg, ErrStoppedByUser, ErrStoppedByUser, "stopped by user"},
		{"direct quit", ErrShuttingDown, "canceled", db.RunStoppedOnQuitMsg, ErrShuttingDown, ErrShuttingDown, "tidebot is quitting"},
		{"queue quit", errQuit, "canceled", db.RunStoppedOnQuitMsg, ErrShuttingDown, context.Canceled, ""},
		{"plain cancel", context.Canceled, "canceled", "run canceled", context.Canceled, context.Canceled, ""},
		{"sibling failed", workflow.ErrTaskPaused, "canceled", "run canceled", workflow.ErrTaskPaused, context.Canceled, ""},
	}
	for i, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			id := fmt.Sprintf("run_cancel_%d", i)
			if err := r.store.InsertRun(context.Background(), db.Run{ID: id, Status: "queued", TriggerKind: "workflow", Prompt: "x", CreatedAt: "2027-01-01T00:00:00Z"}); err != nil {
				t.Fatal(err)
			}
			res, err := r.finishUnstarted(id, Options{}, io.Discard, c.cause)
			if res.Status != "canceled" || res.ErrorMessage != c.msg || !errors.Is(err, c.unstarted) {
				t.Errorf("finishUnstarted: status=%s msg=%q err=%v; want canceled %q %v", res.Status, res.ErrorMessage, err, c.msg, c.unstarted)
			}
			var st, msg string
			if err := sqlDB.QueryRow("SELECT status, COALESCE(error_message,'') FROM runs WHERE id=?", id).Scan(&st, &msg); err != nil {
				t.Fatal(err)
			}
			if st != "canceled" || msg != c.msg {
				t.Errorf("stored %s %q, want canceled %q", st, msg, c.msg)
			}

			parent, cancel := context.WithCancelCause(context.Background())
			child, childCancel := context.WithCancel(parent)
			defer childCancel()
			cancel(c.cause)
			var log bytes.Buffer
			got, gotErr := endedByContext(child, Result{RunID: id}, &log)
			wantStatus, wantMsg, wantErr := c.status, c.msg, c.running
			if c.name == "queue quit" {
				wantMsg = "run canceled"
			}
			if got.Status != wantStatus || got.ErrorMessage != wantMsg || !errors.Is(gotErr, wantErr) {
				t.Errorf("endedByContext: status=%s msg=%q err=%v; want %s %q %v", got.Status, got.ErrorMessage, gotErr, wantStatus, wantMsg, wantErr)
			}
			if c.log != "" && !strings.Contains(log.String(), c.log) {
				t.Errorf("log %q lacks %q", log.String(), c.log)
			}
		})
	}

	ctx, cancel := context.WithTimeout(context.Background(), 0)
	defer cancel()
	<-ctx.Done()
	got, err := endedByContext(ctx, Result{}, io.Discard)
	if got.Status != "timeout" || got.ErrorMessage != "run timed out" || !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("deadline: %+v %v", got, err)
	}
}
