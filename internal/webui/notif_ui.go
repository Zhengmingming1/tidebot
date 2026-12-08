package webui

import (
	"context"
	"encoding/json"
	"net/http"
	"regexp"
	"time"

	"github.com/Zhengmingming1/tidebot/internal/id"
)

// handleNotifCenter groups recent notifications (failed / needs me / other)
// and lists tasks with pending requirement amendments so the bell can link to them.
func (s *Server) handleNotifCenter(w http.ResponseWriter, r *http.Request) {
	type item struct {
		ID        string            `json:"id"`
		Event     string            `json:"event"`
		Body      string            `json:"body"` // server-rendered fallback (legacy rows)
		Key       string            `json:"key,omitempty"`
		Params    map[string]string `json:"params,omitempty"`
		CreatedAt string            `json:"created_at"`
		Group     string            `json:"group"`
		// TaskID: the task a task notice is about (a structured notice's ref), so the bell
		// can open the task page; omitted when the task is deleted or the row has none.
		TaskID string `json:"task_id,omitempty"`
	}
	type pend struct {
		TaskID   string `json:"task_id"`
		TaskName string `json:"task_name"`
		Count    int    `json:"count"`
	}
	ctx := r.Context()
	items := []item{}
	rows, err := s.deps.DB.QueryContext(ctx, `SELECT id, event, body, created_at, msg_key, msg_params, COALESCE(ref,'') FROM notifications WHERE cleared_at='' ORDER BY created_at DESC LIMIT 50`)
	if err != nil {
		writeErr(w, 500, "query failed")
		return
	}
	for rows.Next() {
		var x item
		var params, ref string
		if rows.Scan(&x.ID, &x.Event, &x.Body, &x.CreatedAt, &x.Key, &params, &ref) == nil {
			if x.Key != "" && json.Unmarshal([]byte(params), &x.Params) != nil {
				x.Key = "" // unreadable params: show the stored text instead
			}
			if x.Key != "" && taskNoticeKeys[x.Key] {
				// structured notices store the task id as ref (notify.Service.log); the
				// budget log's own rows use "scope:id" and have no key
				x.TaskID = ref
			}
			switch x.Event {
			case "run_failed", "budget_breached", "channel_down", "breaker_tripped":
				// a paused task (breaker / skill missing) no longer runs: as urgent as a failure
				x.Group = "failed"
			case "approval_needed":
				x.Group = "confirm"
			default:
				x.Group = "other"
			}
			items = append(items, x)
		}
	}
	rows.Close()
	gone := map[string]bool{} // each task looked up once
	for i := range items {
		tid := items[i].TaskID
		if tid == "" {
			continue
		}
		g, ok := gone[tid]
		if !ok {
			g = !notifIDRe.MatchString(tid) || s.taskGone(ctx, tid)
			gone[tid] = g
		}
		if g {
			items[i].TaskID = ""
		}
	}
	pending := []pend{}
	prow, err := s.deps.DB.QueryContext(ctx, `
SELECT r.task_id, COALESCE(t.name,''), COUNT(1) FROM requirement_items r LEFT JOIN tasks t ON t.id=r.task_id
WHERE r.status='pending' GROUP BY r.task_id ORDER BY MAX(r.created_at) DESC LIMIT 20`)
	if err == nil {
		for prow.Next() {
			var p pend
			if prow.Scan(&p.TaskID, &p.TaskName, &p.Count) == nil {
				pending = append(pending, p)
			}
		}
		prow.Close()
	}
	// enabled notification channels whose last send failed: a dot on Settings › Notifications
	failing := 0
	_ = s.deps.DB.QueryRowContext(ctx, `SELECT COUNT(1) FROM notify_channels WHERE enabled=1 AND last_at IS NOT NULL AND last_ok=0`).Scan(&failing)
	writeJSON(w, 200, map[string]any{"items": items, "pending": pending, "channels_failing": failing, "seen_at": s.notifSeenAt(ctx)})
}

// taskNoticeKeys: notice keys about one task whose page is the place to act (resume a
// paused task, look at its budget, confirm its amendments).
var taskNoticeKeys = map[string]bool{"breaker_tripped": true, "skill_paused": true, "budget_breached": true,
	"approval_needed": true, "run_failed": true, "run_interrupted": true, "run_finished": true}

// taskGone: the task is deleted (archived or its row gone), or the lookup failed. The
// bell then doesn't link to a page that can't resume or edit anything.
func (s *Server) taskGone(ctx context.Context, id string) bool {
	var st string
	err := s.deps.DB.QueryRowContext(ctx, `SELECT status FROM tasks WHERE id=?`, id).Scan(&st)
	return err != nil || st == "archived"
}

// notifSeenKey holds the "read up to" mark of the bell: one per tidebot, not per browser,
// so marking read in the desktop window clears the dot in every browser too.
const notifSeenKey = "notif.seen_at"

func (s *Server) notifSeenAt(ctx context.Context) string {
	var v string
	if s.deps.DB.QueryRowContext(ctx, `SELECT value_json FROM settings WHERE user_id='owner' AND key=?`, notifSeenKey).Scan(&v) != nil {
		return ""
	}
	var t string
	if json.Unmarshal([]byte(v), &t) != nil {
		return ""
	}
	return t
}

// handleNotifRead moves the shared read mark forward (never back, so a stale tab or an
// old browser can't bring read notices back as unread): {"seen_at": t}. A time in the
// future is capped at now, so a wrong client clock can't silence notices still to come.
// Returns the mark now in force.
func (s *Server) handleNotifRead(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, 405, "method")
		return
	}
	var body struct {
		SeenAt string `json:"seen_at"`
	}
	r.Body = http.MaxBytesReader(w, r.Body, 1<<10)
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeErr(w, 400, "bad json")
		return
	}
	t, err := time.Parse(time.RFC3339Nano, body.SeenAt)
	if err != nil {
		writeErr(w, 400, "bad time")
		return
	}
	if now := time.Now(); t.After(now) {
		t = now
	}
	// created_at is UTC RFC3339 (seconds); the mark uses the same form so text order is time order.
	v, _ := json.Marshal(t.UTC().Format(time.RFC3339))
	ctx := r.Context()
	_, err = s.deps.DB.ExecContext(ctx, `
INSERT INTO settings(user_id, key, value_json, updated_at) VALUES('owner',?,?,?)
ON CONFLICT(user_id, key) DO UPDATE SET value_json=excluded.value_json, updated_at=excluded.updated_at
WHERE excluded.value_json > settings.value_json`, notifSeenKey, string(v), time.Now().UTC().Format(time.RFC3339))
	if err != nil {
		writeErr(w, 500, "save failed")
		return
	}
	writeJSON(w, 200, map[string]any{"seen_at": s.notifSeenAt(ctx)})
}

var notifIDRe = regexp.MustCompile(`^[\w-]{1,64}$`)

// handleNotifClear hides notifications from the bell (Novu's "archive" / "archive read",
// minus the archive tab): {"ids": [...]} clears those rows, {"read_before": t} clears
// every row created at or before t (the viewer's "seen up to" mark, so whatever this
// browser counts as read), {"undo": batch} brings back the rows of one earlier clear.
// Rows stay in the log; only the center stops listing them.
func (s *Server) handleNotifClear(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, 405, "method")
		return
	}
	var body struct {
		IDs        []string `json:"ids"`
		ReadBefore string   `json:"read_before"`
		Undo       string   `json:"undo"`
	}
	r.Body = http.MaxBytesReader(w, r.Body, 8<<10)
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeErr(w, 400, "bad json")
		return
	}
	ctx := r.Context()
	if body.Undo != "" {
		if !notifIDRe.MatchString(body.Undo) {
			writeErr(w, 400, "bad batch")
			return
		}
		res, err := s.deps.DB.ExecContext(ctx, `UPDATE notifications SET cleared_at='' WHERE cleared_at=?`, body.Undo)
		if err != nil {
			writeErr(w, 500, "restore failed")
			return
		}
		n, _ := res.RowsAffected()
		writeJSON(w, 200, map[string]any{"restored": n})
		return
	}
	batch := id.New("nc")
	var n int64
	switch {
	case len(body.IDs) > 0:
		if len(body.IDs) > 100 {
			writeErr(w, 400, "too many ids")
			return
		}
		for _, x := range body.IDs {
			if !notifIDRe.MatchString(x) {
				writeErr(w, 400, "bad id")
				return
			}
		}
		tx, err := s.deps.DB.BeginTx(ctx, nil)
		if err != nil {
			writeErr(w, 500, "clear failed")
			return
		}
		for _, x := range body.IDs {
			res, err := tx.ExecContext(ctx, `UPDATE notifications SET cleared_at=? WHERE id=? AND cleared_at=''`, batch, x)
			if err != nil {
				_ = tx.Rollback()
				writeErr(w, 500, "clear failed")
				return
			}
			k, _ := res.RowsAffected()
			n += k
		}
		if tx.Commit() != nil {
			writeErr(w, 500, "clear failed")
			return
		}
	case body.ReadBefore != "":
		t, err := time.Parse(time.RFC3339Nano, body.ReadBefore)
		if err != nil {
			writeErr(w, 400, "bad time")
			return
		}
		// created_at is stored as UTC RFC3339 (seconds), so text order is time order.
		res, err := s.deps.DB.ExecContext(ctx, `UPDATE notifications SET cleared_at=? WHERE cleared_at='' AND created_at<=?`, batch, t.UTC().Format(time.RFC3339))
		if err != nil {
			writeErr(w, 500, "clear failed")
			return
		}
		n, _ = res.RowsAffected()
	default:
		writeErr(w, 400, "nothing to clear")
		return
	}
	out := map[string]any{"cleared": n}
	if n > 0 {
		out["batch"] = batch
	}
	writeJSON(w, 200, out)
}
