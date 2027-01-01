package db

import (
	"database/sql"
	"encoding/json"
	"path/filepath"
	"testing"
)

func TestNotifyInvalidRequestErrorsMigration(t *testing.T) {
	database, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "old.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	migrateBefore(t, database, "061_")
	const fixed = "invalid notification address or Telegram bot token"
	const old = "parse \"[demo-secret]\": invalid host"
	for id, c := range map[string][2]string{
		"webhook":  {"webhook", old},
		"telegram": {"telegram", old},
		"network":  {"webhook", "request failed"},
		"email":    {"email", old},
		"empty":    {"feishu", ""},
	} {
		if _, err := database.Exec("INSERT INTO notify_channels(id,kind,name,created_at,last_error,fail_streak) VALUES(?,?,?,'t',?,3)", id, c[0], id, c[1]); err != nil {
			t.Fatal(err)
		}
	}
	params, _ := json.Marshal(map[string]string{"name": "demo", "detail": old})
	notices := []struct{ id, event, body, params, wantBody, wantDetail string }{
		{"down", "channel_down", "通知渠道失败\n" + old, string(params), "通知渠道失败\n" + fixed, fixed},
		{"legacy", "channel_down", "Channel failed\n" + old, "invalid json", "Channel failed\n" + fixed, ""},
		{"array", "channel_down", "other", "[]", "other", ""},
		{"network", "channel_down", "Channel failed\nrequest failed", "{\"detail\":\"request failed\"}", "Channel failed\nrequest failed", "request failed"},
		{"other", "run_failed", "Run failed\n" + old, string(params), "Run failed\n" + old, old},
	}
	for _, n := range notices {
		if _, err := database.Exec("INSERT INTO notifications(id,event,body,status,created_at,msg_params) VALUES(?,?,?,'held','t',?)", n.id, n.event, n.body, n.params); err != nil {
			t.Fatal(err)
		}
	}
	if err := Migrate(database); err != nil {
		t.Fatal(err)
	}
	for id, want := range map[string]string{"webhook": fixed, "telegram": fixed, "network": "request failed", "email": old, "empty": ""} {
		var got string
		var streak int
		if err := database.QueryRow("SELECT last_error, fail_streak FROM notify_channels WHERE id=?", id).Scan(&got, &streak); err != nil {
			t.Fatal(err)
		}
		if got != want || streak != 3 {
			t.Errorf("channel %s = %q (streak %d), want %q (streak 3)", id, got, streak, want)
		}
	}
	for _, n := range notices {
		var body, p, status string
		if err := database.QueryRow("SELECT body,msg_params,status FROM notifications WHERE id=?", n.id).Scan(&body, &p, &status); err != nil {
			t.Fatal(err)
		}
		if body != n.wantBody || status != "held" {
			t.Errorf("notification %s = %q (%s), want %q (held)", n.id, body, status, n.wantBody)
		}
		var m map[string]string
		if json.Unmarshal([]byte(p), &m) == nil && m != nil {
			if m["detail"] != n.wantDetail {
				t.Errorf("notification %s detail = %q, want %q", n.id, m["detail"], n.wantDetail)
			}
			if n.id == "down" && m["name"] != "demo" {
				t.Errorf("notification %s lost channel name", n.id)
			}
		} else if p != n.params {
			t.Errorf("notification %s params = %q, want %q", n.id, p, n.params)
		}
	}
}
