package webui

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"
)

type testGrantAPI struct {
	testCapabilityAPI
	method string
	grant  CapabilityGrantRequest
	err    error
}

func (a *testGrantAPI) CapabilityGrantRequest(_ context.Context, method string, req CapabilityGrantRequest) (any, error) {
	a.method = method
	a.grant = req
	if a.err != nil {
		return nil, a.err
	}
	return map[string]bool{"ok": true}, nil
}
func TestCapabilityGrantRoutes(t *testing.T) {
	for _, tc := range []struct {
		method, body string
		status       int
	}{{"GET", "", 200}, {"PUT", `{"session_id":"s","capability_id":"c","version_id":"v","component":"server","discovery_hash":"h","tools":["lookup"]}`, 200}, {"DELETE", `{"session_id":"s","capability_id":"c","version_id":"v","component":"server"}`, 200}, {"POST", `{}`, 405}, {"PUT", `{"trusted":true}`, 400}, {"PUT", `{} {}`, 400}} {
		t.Run(tc.method+tc.body, func(t *testing.T) {
			api := &testGrantAPI{}
			s := &Server{deps: Deps{Capabilities: api}}
			w := httptest.NewRecorder()
			s.handleCapabilityGrants(w, httptest.NewRequest(tc.method, "/api/capability-grants?session_id=s", strings.NewReader(tc.body)))
			if w.Code != tc.status {
				t.Fatal(w.Code, w.Body.String())
			}
			if tc.status == 200 && (api.method != tc.method || api.grant.SessionID != "s") {
				t.Fatal(api)
			}
		})
	}
}

// Grant errors keep their own status and code: before, every one went through
// chatErr and came back as a 500 with the raw English message.
func TestCapabilityGrantErrorCodes(t *testing.T) {
	for _, tc := range []struct {
		err    error
		status int
		code   string
	}{
		{&CapabilityError{Status: 409, Code: "session_busy", Message: "busy"}, 409, "session_busy"},
		{&CapabilityError{Status: 409, Code: "discovery_changed", Message: "stale"}, 409, "discovery_changed"},
		{&CapabilityError{Status: 400, Code: "unknown_tool", Message: "bad"}, 400, "unknown_tool"},
		{fmt.Errorf("wrapped: %w", &CapabilityError{Status: 409, Code: "not_installed", Message: "gone"}), 409, "not_installed"},
		{ErrChatSessionNotFound, 404, "not_found"},
	} {
		s := &Server{deps: Deps{Capabilities: &testGrantAPI{err: tc.err}}}
		w := httptest.NewRecorder()
		s.handleCapabilityGrants(w, httptest.NewRequest("PUT", "/api/capability-grants", strings.NewReader(`{"session_id":"s","capability_id":"c","version_id":"v","component":"server"}`)))
		var body map[string]string
		_ = json.Unmarshal(w.Body.Bytes(), &body)
		if w.Code != tc.status || body["code"] != tc.code {
			t.Fatalf("%v: %d %s", tc.err, w.Code, w.Body.String())
		}
	}
}
