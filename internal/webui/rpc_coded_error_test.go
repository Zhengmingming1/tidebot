package webui

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"
)

// A coded client error from an RPC keeps its status and code (the page tells
// "already deleted" from "file in use"); 401 and 5xx codes, and plain errors,
// stay the generic 400 so they never read as sign-in or server faults.
func TestRPCCodedErrorKeepsStatus(t *testing.T) {
	c := login(t)
	cases := []struct {
		err      error
		code     int
		wantCode string
	}{
		{&CapabilityError{Status: 404, Code: "not_found", Message: "backup not found"}, 404, "not_found"},
		{fmt.Errorf("wrapped: %w", &CapabilityError{Status: 409, Code: "remove_failed", Message: "x"}), 409, "remove_failed"},
		{&CapabilityError{Status: 502, Code: "upstream", Message: "x"}, 400, ""},
		{&CapabilityError{Status: 401, Code: "nope", Message: "x"}, 400, ""},
		{errors.New("plain"), 400, ""},
	}
	for _, tc := range cases {
		c.s.deps.Ext = func(context.Context, string, json.RawMessage) (any, error) { return nil, tc.err }
		code, out := c.json(http.MethodPost, "/api/rpc/backups.delete", map[string]any{"id": "bak_1"})
		got, _ := out["code"].(string)
		if code != tc.code || got != tc.wantCode || out["error"] == nil {
			t.Errorf("%v: got %d %v", tc.err, code, out)
		}
	}
}

// Settings › Data: every backup row has a delete button that opens the in-app
// confirm (never window.confirm), names what happens to the file, and handles
// "already gone" / "file in use" in both languages.
func TestBackupDeleteUI(t *testing.T) {
	src := strings.ReplaceAll(appJSSource(t), "\r\n", "\n")
	for _, want := range []string{
		`data-bk-del="' + i + '"`,
		`rpc("backups.delete", { id: x.id })`,
		`confirmDialog({ title: T(file ? "set.bk_del_title" : "set.bk_forget_title")`,
		`code === "not_found"`,
		`code === "remove_failed"`,
		`var file = x.in_folder && !x.missing`,
		`rpc("storage.get", {}).then(storagePaint)`,
	} {
		if !strings.Contains(src, want) {
			t.Errorf("backup delete UI missing %s", want)
		}
	}
	i := strings.Index(src, `data-bk-del="' + i + '"`)
	j := strings.Index(src[i:], `rpc("backups.delete"`)
	if j < 0 || strings.Contains(src[i:i+j], "window.confirm") || strings.Contains(src[i:i+j], " confirm(") {
		t.Error("backup delete must use the in-app confirm dialog")
	}
	for _, lang := range []string{"zh-CN", "en"} {
		raw, _ := Static.ReadFile("static/i18n/" + lang + ".json")
		var m map[string]string
		if err := json.Unmarshal(raw, &m); err != nil {
			t.Fatal(err)
		}
		for _, k := range []string{"set.bk_del", "set.bk_del_title", "set.bk_del_body", "set.bk_del_last", "set.bk_forget", "set.bk_forget_title", "set.bk_forget_body_away", "set.bk_forget_body_missing", "set.bk_deleted", "set.bk_forgotten", "set.bk_gone", "set.bk_del_failed"} {
			if strings.TrimSpace(m[k]) == "" {
				t.Errorf("%s: %s empty", lang, k)
			}
		}
		if !strings.Contains(m["set.bk_del_body"], "{w}") || !strings.Contains(m["set.bk_del_body"], "{s}") {
			t.Errorf("%s: set.bk_del_body should name the time and size", lang)
		}
	}
}
