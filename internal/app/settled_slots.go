package app

import (
	"context"
	"time"

	"github.com/Zhengmingming1/tidebot/internal/db"
)

// Quiet hours and a schedule pause hold a due slot until they end; the owner may
// press "Run now" meanwhile (manual runs are never held). Before, the held slot
// still ran when quiet hours or the pause ended: a 23:00 daily task run by hand at
// 23:30 ran again at 08:00, the same result paid for twice. Now a slot is settled
// by a run of the task itself (see notRescueKinds: not a dry run, optimizer
// variant, node run, helper run or session) that started after the slot's fire
// time and succeeded, and only the slots after the latest such run are owed. A run
// that started before the slot (one that was still going when a "queue" task came
// due) does not settle it, nor does a failed one. Same rule as a pending retry or a
// battery-held run (taskRecovered), applied where the scheduler weighs missed slots.
func (a *App) settledSlots(ctx context.Context, task db.Task, missed []time.Time) []time.Time {
	if len(missed) == 0 {
		return missed
	}
	last, ok := a.lastOwnSuccessStart(ctx, task.ID, missed[0])
	if !ok {
		return missed
	}
	out := missed[:0:0]
	for _, t := range missed {
		if !t.Before(last) {
			out = append(out, t)
		}
	}
	return out
}

// lastOwnSuccessStart is when the latest succeeded run of the task itself (or, for a
// workflow task, its workflow run) that started after since started.
func (a *App) lastOwnSuccessStart(ctx context.Context, taskID string, since time.Time) (time.Time, bool) {
	if a.DB == nil || taskID == "" {
		return time.Time{}, false
	}
	at := since.UTC().Format(time.RFC3339Nano)
	var best time.Time
	for _, q := range []string{
		`SELECT started_at FROM runs WHERE task_id=? AND status='succeeded'
AND trigger_kind NOT IN (` + notRescueSQL + `) AND started_at IS NOT NULL AND started_at<>'' AND julianday(started_at) > julianday(?)
ORDER BY julianday(started_at) DESC LIMIT 1`,
		`SELECT started_at FROM workflow_runs WHERE task_id=? AND status='succeeded'
AND started_at<>'' AND julianday(started_at) > julianday(?)
ORDER BY julianday(started_at) DESC LIMIT 1`,
	} {
		var s string
		if err := a.DB.QueryRowContext(ctx, q, taskID, at).Scan(&s); err != nil {
			continue
		}
		if t, err := time.Parse(time.RFC3339Nano, s); err == nil && t.After(best) {
			best = t
		}
	}
	return best, !best.IsZero()
}
