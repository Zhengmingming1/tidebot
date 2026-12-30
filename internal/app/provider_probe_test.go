package app

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Zhengmingming1/tidebot/internal/provider"
)

type providerProbeRequest struct {
	Model  string            `json:"model"`
	Stream bool              `json:"stream"`
	Tools  []json.RawMessage `json:"tools"`
}

func providerProbeMessage(model string, content any, stopReason string) map[string]any {
	return map[string]any{
		"type": "message", "role": "assistant", "model": model,
		"content": content, "stop_reason": stopReason,
		"usage": map[string]int{"input_tokens": 3, "output_tokens": 2},
	}
}

func writeProviderProbeResponse(t *testing.T, w http.ResponseWriter, req providerProbeRequest) {
	t.Helper()
	if req.Stream {
		w.Header().Set("content-type", "text/event-stream")
		start, _ := json.Marshal(map[string]any{
			"type": "message_start",
			"message": map[string]any{
				"type": "message", "role": "assistant", "model": req.Model + "-stream",
				"content": []any{}, "usage": map[string]int{"input_tokens": 3, "output_tokens": 0},
			},
		})
		_, _ = fmt.Fprintf(w, "event: message_start\ndata: %s\n\n", start)
		_, _ = fmt.Fprint(w, "event: content_block_start\ndata: {\"type\":\"content_block_start\",\"index\":0,\"content_block\":{\"type\":\"text\",\"text\":\"\"}}\n\n")
		_, _ = fmt.Fprint(w, "event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":\"OK\"}}\n\n")
		_, _ = fmt.Fprint(w, "event: content_block_stop\ndata: {\"type\":\"content_block_stop\",\"index\":0}\n\n")
		_, _ = fmt.Fprint(w, "event: message_delta\ndata: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"end_turn\"},\"usage\":{\"output_tokens\":2}}\n\n")
		_, _ = fmt.Fprint(w, "event: message_stop\ndata: {\"type\":\"message_stop\"}\n\n")
		return
	}
	w.Header().Set("content-type", "application/json")
	if len(req.Tools) > 0 {
		_ = json.NewEncoder(w).Encode(providerProbeMessage(req.Model+"-routed", []map[string]any{{
			"type": "tool_use", "id": "toolu_probe", "name": probeToolName,
			"input": map[string]any{"status": "ok"},
		}}, "tool_use"))
		return
	}
	_ = json.NewEncoder(w).Encode(providerProbeMessage(req.Model+"-routed", []map[string]any{{
		"type": "text", "text": "OK",
	}}, "end_turn"))
}

// writeProviderProbeReply is shared by the provider CRUD/model tests and the
// protocol tests. A successful endpoint must speak the protocol, not merely return 200.
func writeProviderProbeReply(t *testing.T, w http.ResponseWriter, r *http.Request) {
	t.Helper()
	if r.URL.Path != "/v1/messages" {
		http.Error(w, "wrong path", http.StatusNotFound)
		return
	}
	var req providerProbeRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "invalid request", http.StatusBadRequest)
		return
	}
	writeProviderProbeResponse(t, w, req)
}

func TestProbeProviderAllCapabilities(t *testing.T) {
	const secret = "sk-probe-success-secret"
	requests := 0
	var streams []bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		var req providerProbeRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Errorf("decode request: %v", err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if req.Model != "test-model" {
			t.Errorf("model = %q", req.Model)
		}
		if got := r.Header.Get("x-api-key"); got != secret {
			t.Errorf("x-api-key was not used: %q", got)
		}
		streams = append(streams, req.Stream)
		writeProviderProbeResponse(t, w, req)
	}))
	defer srv.Close()

	out, err := probeProvider(context.Background(), provider.Profile{
		BaseURL: srv.URL + "/", AuthEnv: "ANTHROPIC_API_KEY",
	}, secret, "test-model")
	if err != nil {
		t.Fatal(err)
	}
	if out["ok"] != true || out["model"] != "test-model" || out["upstream_model"] != "test-model-stream" {
		t.Fatalf("unexpected result: %#v", out)
	}
	if requests != 3 || len(streams) != 3 || streams[0] || !streams[1] || streams[2] {
		t.Fatalf("requests = %d, streams = %v", requests, streams)
	}
	caps, ok := out["capabilities"].(map[string]bool)
	if !ok || !caps[probeCheckMessages] || !caps[probeCheckStreaming] || !caps[probeCheckTools] {
		t.Fatalf("capabilities = %#v", out["capabilities"])
	}
	checks, ok := out["checks"].([]providerCheck)
	if !ok || len(checks) != 3 {
		t.Fatalf("checks = %#v", out["checks"])
	}
	for i, id := range []string{probeCheckMessages, probeCheckStreaming, probeCheckTools} {
		if checks[i].ID != id || !checks[i].OK || checks[i].Skipped || checks[i].Status != http.StatusOK {
			t.Errorf("check %d = %+v", i, checks[i])
		}
	}
	if at, _ := out["tested_at"].(string); at == "" {
		t.Fatal("tested_at is missing")
	} else if _, err := time.Parse(time.RFC3339, at); err != nil {
		t.Fatalf("tested_at = %q: %v", at, err)
	}
	encoded, _ := json.Marshal(out)
	if strings.Contains(string(encoded), secret) {
		t.Fatal("result contains the key")
	}
}

func TestProbeProviderRejectsEmptySuccessJSON(t *testing.T) {
	requests := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		_, _ = w.Write([]byte(`{}`))
	}))
	defer srv.Close()

	out, err := probeProvider(context.Background(), provider.Profile{BaseURL: srv.URL}, "key", "model")
	if err != nil {
		t.Fatal(err)
	}
	if out["ok"] != false || requests != 1 || out["status"] != http.StatusOK {
		t.Fatalf("result = %#v, requests = %d", out, requests)
	}
	checks := out["checks"].([]providerCheck)
	if len(checks) != 3 || checks[0].OK || !checks[1].Skipped || !checks[2].Skipped {
		t.Fatalf("checks = %+v", checks)
	}
	if checks[0].Error == "" {
		t.Fatal("protocol validation error is missing")
	}
}

const validProbeStream = "event: message_start\n" +
	"data: {\"type\":\"message_start\",\"message\":{\"type\":\"message\",\"role\":\"assistant\",\"model\":\"routed-model\",\"content\":[]}}\n\n" +
	"event: content_block_start\n" +
	"data: {\"type\":\"content_block_start\",\"index\":0,\"content_block\":{\"type\":\"text\",\"text\":\"\"}}\n\n" +
	"event: content_block_delta\n" +
	"data: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":\"OK\"}}\n\n" +
	"event: content_block_stop\n" +
	"data: {\"type\":\"content_block_stop\",\"index\":0}\n\n" +
	"event: message_delta\n" +
	"data: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"end_turn\"}}\n\n" +
	"event: message_stop\n" +
	"data: {\"type\":\"message_stop\"}\n\n"

func TestReadProbeStreamLifecycle(t *testing.T) {
	tests := []struct {
		name, stream, wantError string
	}{
		{name: "valid without done sentinel", stream: validProbeStream},
		{name: "missing stop", stream: strings.TrimSuffix(validProbeStream, "event: message_stop\ndata: {\"type\":\"message_stop\"}\n\n"), wantError: "without message_stop"},
		{name: "event payload mismatch", stream: strings.Replace(validProbeStream, "event: message_stop\ndata: {\"type\":\"message_stop\"}", "event: message_delta\ndata: {\"type\":\"message_stop\"}", 1), wantError: "payload type"},
		{name: "empty text", stream: strings.Replace(validProbeStream, `"text":"OK"`, `"text":""`, 1), wantError: "without text"},
		{name: "upstream error", stream: "event: error\ndata: {\"type\":\"error\",\"error\":{\"message\":\"upstream rejected\"}}\n\n", wantError: "upstream rejected"},
		{name: "invalid JSON", stream: "data: not-json\n\n", wantError: "invalid JSON"},
		{name: "incomplete final event", stream: "event: message_stop\ndata: {\"type\":", wantError: "invalid JSON"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			model := ""
			err := readProbeStream(strings.NewReader(tt.stream), &model)
			if tt.wantError == "" {
				if err != nil || model != "routed-model" {
					t.Fatalf("model = %q, err = %v", model, err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tt.wantError) {
				t.Fatalf("err = %v, want substring %q", err, tt.wantError)
			}
		})
	}
}

func TestProbeResponseLimits(t *testing.T) {
	if _, err := readProbeJSON(strings.NewReader(strings.Repeat(" ", probeJSONLimit+1))); err == nil || !strings.Contains(err.Error(), "64 KiB") {
		t.Fatalf("JSON limit err = %v", err)
	}
	model := ""
	if err := readProbeStream(strings.NewReader(strings.Repeat("x", probeSSELimit+1)), &model); err == nil || !strings.Contains(err.Error(), "256 KiB") {
		t.Fatalf("stream limit err = %v", err)
	}
}

func TestProbeProviderRejectsInvalidToolUse(t *testing.T) {
	tests := []struct {
		name    string
		content any
		want    string
	}{
		{name: "wrong name", content: []map[string]any{{"type": "tool_use", "name": "other_tool", "input": map[string]any{}}}, want: "unexpected tool name"},
		{name: "no tool block", content: []map[string]any{{"type": "text", "text": "OK"}}, want: "no tool_use"},
		{name: "array input", content: []map[string]any{{"type": "tool_use", "name": probeToolName, "input": []string{"bad"}}}, want: "not a JSON object"},
		{name: "null input", content: []map[string]any{{"type": "tool_use", "name": probeToolName, "input": nil}}, want: "not a JSON object"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			requests := 0
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				requests++
				var req providerProbeRequest
				_ = json.NewDecoder(r.Body).Decode(&req)
				if len(req.Tools) > 0 {
					_ = json.NewEncoder(w).Encode(providerProbeMessage("model", tt.content, "tool_use"))
					return
				}
				writeProviderProbeResponse(t, w, req)
			}))
			defer srv.Close()
			out, err := probeProvider(context.Background(), provider.Profile{BaseURL: srv.URL}, "key", "model")
			if err != nil {
				t.Fatal(err)
			}
			checks := out["checks"].([]providerCheck)
			if out["ok"] != false || requests != 3 || len(checks) != 3 || !checks[1].OK || checks[2].OK {
				t.Fatalf("result = %#v, requests = %d", out, requests)
			}
			if !strings.Contains(checks[2].Error, tt.want) {
				t.Fatalf("tool error = %q, want %q", checks[2].Error, tt.want)
			}
		})
	}
}

func TestProbeProviderMasksHTTPAndStreamErrors(t *testing.T) {
	const secret = "sk-probe-DO-NOT-LEAK"
	t.Run("HTTP error", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusUnauthorized)
			_ = json.NewEncoder(w).Encode(map[string]any{"error": map[string]string{"message": "bad key " + secret}})
		}))
		defer srv.Close()
		out, err := probeProvider(context.Background(), provider.Profile{BaseURL: srv.URL}, secret, "model")
		if err != nil {
			t.Fatal(err)
		}
		encoded, _ := json.Marshal(out)
		if out["ok"] != false || strings.Contains(string(encoded), secret) || !strings.Contains(string(encoded), "***") {
			t.Fatalf("unsafe result: %s", encoded)
		}
	})

	t.Run("SSE error", func(t *testing.T) {
		requests := 0
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			requests++
			var req providerProbeRequest
			_ = json.NewDecoder(r.Body).Decode(&req)
			if req.Stream {
				_, _ = fmt.Fprint(w, "event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"type\":\"message\",\"role\":\"assistant\",\"model\":\"model\"}}\n\n")
				_, _ = fmt.Fprintf(w, "event: error\ndata: {\"type\":\"error\",\"error\":{\"message\":%q}}\n\n", "bad key "+secret)
				return
			}
			writeProviderProbeResponse(t, w, req)
		}))
		defer srv.Close()
		out, err := probeProvider(context.Background(), provider.Profile{BaseURL: srv.URL}, secret, "model")
		if err != nil {
			t.Fatal(err)
		}
		encoded, _ := json.Marshal(out)
		if out["ok"] != false || requests != 3 || strings.Contains(string(encoded), secret) || !strings.Contains(string(encoded), "***") {
			t.Fatalf("unsafe result: %s, requests = %d", encoded, requests)
		}
	})
}
