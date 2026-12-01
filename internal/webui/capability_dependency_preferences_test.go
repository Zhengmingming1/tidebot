package webui

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Zhengmingming1/tidebot/internal/capability"
)

type testDependencyPreferenceAPI struct {
	testCapabilityAPI
	method  string
	request CapabilityDependencyPreferenceRequest
}

func (a *testDependencyPreferenceAPI) CapabilityDependencyPreferenceRequest(_ context.Context, method string, request CapabilityDependencyPreferenceRequest) (any, error) {
	a.method = method
	a.request = request
	return map[string]any{"preferences": []CapabilityDependencyPreferenceRequest{request}}, nil
}
func TestCapabilityDependencyPreferenceRoutes(t *testing.T) {
	for _, tc := range []struct {
		method, body string
		status       int
	}{
		{"GET", "", 200}, {"PUT", `{"name":"dws","path":"/opt/bin/dws","prefer_managed":true}`, 200}, {"DELETE", `{"name":"dws"}`, 200}, {"POST", `{}`, 405}, {"PUT", `{"name":"dws","execute":true}`, 400}, {"PUT", `{} {}`, 400},
	} {
		t.Run(tc.method+tc.body, func(t *testing.T) {
			api := &testDependencyPreferenceAPI{}
			s := &Server{deps: Deps{Capabilities: api}}
			w := httptest.NewRecorder()
			s.handleCapabilityDependencyPreferences(w, httptest.NewRequest(tc.method, "/api/capabilities/dependency-preferences", strings.NewReader(tc.body)))
			if w.Code != tc.status {
				t.Fatal(w.Code, w.Body.String())
			}
			if tc.status == 200 && api.method != tc.method {
				t.Fatal(api)
			}
			if tc.status == 200 && w.Header().Get("Cache-Control") != "no-store" {
				t.Fatal("preference path cached")
			}
		})
	}
}

type testBindingErrAPI struct{ err error }

func (a testBindingErrAPI) CapabilityBindingRequest(context.Context, string, capability.Binding) (any, error) {
	return nil, a.err
}
func (a testBindingErrAPI) CapabilityBindingTargets(context.Context) ([]CapabilityTarget, error) {
	return nil, a.err
}

type testPreferenceErrAPI struct {
	testCapabilityAPI
	err error
}

func (a *testPreferenceErrAPI) CapabilityDependencyPreferenceRequest(context.Context, string, CapabilityDependencyPreferenceRequest) (any, error) {
	return nil, a.err
}

// Binding and dependency-preference errors keep their own status and code:
// before, both handlers went through chatErr and every CapabilityError (16
// bindings, relative path, uninstalled extension …) came back as a 500 with
// the raw English message.
func TestCapabilityBindingPreferenceErrorCodes(t *testing.T) {
	for _, tc := range []struct {
		err    error
		status int
		code   string
	}{
		{&CapabilityError{Status: 400, Code: "binding_limit", Message: "at most 16"}, 400, "binding_limit"},
		{&CapabilityError{Status: 400, Code: "invalid_owner", Message: "gone"}, 400, "invalid_owner"},
		{fmt.Errorf("wrapped: %w", &CapabilityError{Status: 409, Code: "not_installed", Message: "gone"}), 409, "not_installed"},
		{&CapabilityError{Status: 400, Code: "invalid_path", Message: "abs"}, 400, "invalid_path"},
		{errors.New("disk"), 500, ""},
	} {
		for _, call := range []struct {
			name string
			do   func(w *httptest.ResponseRecorder)
		}{
			{"bind", func(w *httptest.ResponseRecorder) {
				s := &Server{deps: Deps{CapabilityBindings: testBindingErrAPI{tc.err}}}
				s.handleCapabilityBindings(w, httptest.NewRequest("PUT", "/api/capability-bindings", strings.NewReader(`{"owner_kind":"task","owner_id":"t","capability_id":"c"}`)))
			}},
			{"targets", func(w *httptest.ResponseRecorder) {
				s := &Server{deps: Deps{CapabilityBindings: testBindingErrAPI{tc.err}}}
				s.handleCapabilityBindings(w, httptest.NewRequest("GET", "/api/capability-bindings/targets", nil))
			}},
			{"preference", func(w *httptest.ResponseRecorder) {
				s := &Server{deps: Deps{Capabilities: &testPreferenceErrAPI{err: tc.err}}}
				s.handleCapabilityDependencyPreferences(w, httptest.NewRequest("PUT", "/api/capabilities/dependency-preferences", strings.NewReader(`{"name":"dws","path":"bin/dws"}`)))
			}},
		} {
			w := httptest.NewRecorder()
			call.do(w)
			var body map[string]any
			_ = json.Unmarshal(w.Body.Bytes(), &body)
			if code, _ := body["code"].(string); w.Code != tc.status || code != tc.code {
				t.Fatalf("%s %v: %d %s", call.name, tc.err, w.Code, w.Body.String())
			}
		}
	}
}

// Every code these dialogs can get has words in both languages, and both
// dialogs use them.
func TestCapabilityBindingPreferenceErrorTexts(t *testing.T) {
	b, err := os.ReadFile(filepath.Join("src", "capabilities.js"))
	if err != nil {
		t.Fatal(err)
	}
	src := string(b)
	if strings.Count(src, `textContent = capErrText(err)`) != 2 || strings.Count(src, `err.textContent=capErrText(e)`) != 2 {
		t.Fatal("binding / preference dialogs do not use capErrText")
	}
	for _, lang := range []string{"zh-CN", "en"} {
		raw, err := os.ReadFile(filepath.Join("static", "i18n", lang+".json"))
		if err != nil {
			t.Fatal(err)
		}
		var d map[string]string
		if err = json.Unmarshal(raw, &d); err != nil {
			t.Fatal(err)
		}
		for _, code := range []string{"invalid_owner", "binding_limit", "not_installed", "invalid_tool", "invalid_path", "preference_limit"} {
			if strings.TrimSpace(d["cap.err_"+code]) == "" {
				t.Fatalf("%s: cap.err_%s missing", lang, code)
			}
		}
	}
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not installed")
	}
	if out, err := exec.Command(node, "testdata/capability-errors.cjs").CombinedOutput(); err != nil {
		t.Fatalf("capability errors: %v\n%s", err, out)
	}
}

// Saving or resetting a preference redraws the list in place from the answer
// (before: the dialog closed, reopened and fetched the list again, so it flashed).
func TestCapabilityPreferencesRedrawInPlace(t *testing.T) {
	b, err := os.ReadFile(filepath.Join("src", "capabilities.js"))
	if err != nil {
		t.Fatal(err)
	}
	src := string(b)
	if strings.Contains(src, "close();return capDependencyPreferences();") {
		t.Fatal("preference dialog still closes and reopens after a change")
	}
	for _, lang := range []string{"zh-CN", "en"} {
		raw, err := os.ReadFile(filepath.Join("static", "i18n", lang+".json"))
		if err != nil {
			t.Fatal(err)
		}
		var d map[string]string
		if err = json.Unmarshal(raw, &d); err != nil {
			t.Fatal(err)
		}
		if strings.TrimSpace(d["cap.preferences_empty"]) == "" {
			t.Fatalf("%s: cap.preferences_empty missing", lang)
		}
	}
	css, err := os.ReadFile(filepath.Join("src", "styles.css"))
	if err != nil {
		t.Fatal(err)
	}
	for _, sel := range []string{".cap-pref-row {", ".cap-pref-meta {"} {
		if !strings.Contains(string(css), sel) {
			t.Fatalf("styles: %s missing", sel)
		}
	}
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not installed")
	}
	if out, err := exec.Command(node, "testdata/capability-preferences.cjs").CombinedOutput(); err != nil {
		t.Fatalf("capability preferences: %v\n%s", err, out)
	}
}
