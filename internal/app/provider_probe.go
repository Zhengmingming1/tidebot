package app

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/Zhengmingming1/tidebot/internal/provider"
	"github.com/Zhengmingming1/tidebot/internal/textclip"
)

const (
	probeToolName       = "tidebot_capability_probe"
	probeJSONLimit      = 64 << 10
	probeSSELimit       = 256 << 10
	probeCheckMessages  = "messages"
	probeCheckStreaming = "stream"
	probeCheckTools     = "tools"
)

// providerCheck is a protocol-level result, not just an HTTP reachability result.
// A skipped check never counts as supported.
type providerCheck struct {
	ID        string `json:"id"`
	OK        bool   `json:"ok"`
	Status    int    `json:"status,omitempty"`
	LatencyMS int64  `json:"latency_ms"`
	Error     string `json:"error,omitempty"`
	Skipped   bool   `json:"skipped,omitempty"`
}

type probeMessage struct {
	Type       string          `json:"type"`
	Role       string          `json:"role"`
	Model      string          `json:"model"`
	Content    json.RawMessage `json:"content"`
	StopReason string          `json:"stop_reason"`
	Usage      *struct {
		InputTokens  *int `json:"input_tokens"`
		OutputTokens *int `json:"output_tokens"`
	} `json:"usage"`
}

type probeContentBlock struct {
	Type  string          `json:"type"`
	Name  string          `json:"name"`
	Input json.RawMessage `json:"input"`
}

// probeProvider checks the capabilities Claude Code actually relies on. Requests are
// deliberately small and sequential; the tool is a declaration only and is never executed.
func probeProvider(ctx context.Context, p provider.Profile, key, model string) (map[string]any, error) {
	base := strings.TrimRight(p.BaseURL, "/")
	if base == "" {
		base = "https://api.anthropic.com"
	}
	url := base + "/v1/messages"
	started := time.Now()
	out := map[string]any{
		"ok": false, "model": model, "tested_at": time.Now().UTC().Format(time.RFC3339),
		"capabilities": map[string]bool{probeCheckMessages: false, probeCheckStreaming: false, probeCheckTools: false},
	}
	checks := make([]providerCheck, 0, 3)
	upstreamModel := ""
	do := func(id string, payload map[string]any, validate func([]byte) error) providerCheck {
		c := providerCheck{ID: id}
		body, _ := json.Marshal(payload)
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
		if err != nil {
			c.Error = "bad base URL"
			return c
		}
		req.Header.Set("content-type", "application/json")
		req.Header.Set("accept", "application/json")
		if id == probeCheckStreaming {
			req.Header.Set("accept", "text/event-stream")
		}
		req.Header.Set("anthropic-version", "2023-06-01")
		if p.AuthEnv == "ANTHROPIC_API_KEY" {
			req.Header.Set("x-api-key", key)
		} else {
			req.Header.Set("authorization", "Bearer "+key)
		}
		begin := time.Now()
		resp, err := providerTestClient.Do(req)
		c.LatencyMS = time.Since(begin).Milliseconds()
		if err != nil {
			c.Error = probeSafeError(err.Error(), key)
			return c
		}
		defer resp.Body.Close()
		c.Status = resp.StatusCode
		if id == probeCheckStreaming {
			if resp.StatusCode == http.StatusOK {
				if err := readProbeStream(resp.Body, &upstreamModel); err != nil {
					c.Error = probeSafeError(err.Error(), key)
					return c
				}
			}
		} else if resp.StatusCode == http.StatusOK {
			rb, err := readProbeJSON(resp.Body)
			if err != nil {
				c.Error = probeSafeError(err.Error(), key)
				return c
			}
			if err := validate(rb); err != nil {
				c.Error = probeSafeError(err.Error(), key)
				return c
			}
		}
		if resp.StatusCode != http.StatusOK {
			rb, _ := readProbeJSON(resp.Body)
			msg := upstreamMessage(rb)
			if msg == "" {
				msg = resp.Status
			}
			c.Error = probeSafeError(msg, key)
			return c
		}
		c.OK = true
		return c
	}
	messageBody := func(stream bool) map[string]any {
		return map[string]any{
			"model": model, "max_tokens": 8, "stream": stream,
			"messages": []map[string]string{{"role": "user", "content": "Reply with exactly OK."}},
		}
	}
	messages := do(probeCheckMessages, messageBody(false), func(rb []byte) error {
		m, err := parseProbeMessage(rb)
		if err == nil {
			upstreamModel = m.Model
		}
		return err
	})
	checks = append(checks, messages)
	out["upstream_model"] = textclip.Head(provider.MaskSecret(upstreamModel, key), 128)
	out["status"] = messages.Status
	out["error"] = messages.Error
	if !messages.OK {
		for _, id := range []string{probeCheckStreaming, probeCheckTools} {
			checks = append(checks, providerCheck{ID: id, Skipped: true, Error: "basic Messages check failed"})
		}
		out["checks"] = checks
		out["latency_ms"] = time.Since(started).Milliseconds()
		return out, nil
	}

	streaming := do(probeCheckStreaming, messageBody(true), nil)
	checks = append(checks, streaming)
	tools := do(probeCheckTools, map[string]any{
		"model": model, "max_tokens": 128,
		"messages": []map[string]string{{"role": "user", "content": "Call tidebot_capability_probe once with status ok. Do not answer in plain text."}},
		"tools": []map[string]any{{
			"name":        probeToolName,
			"description": "Tidebot compatibility check only. This tool has no side effects; call it once with status ok.",
			"input_schema": map[string]any{
				"type":       "object",
				"properties": map[string]any{"status": map[string]any{"type": "string", "enum": []string{"ok"}}},
				"required":   []string{"status"}, "additionalProperties": false,
			},
		}},
		"tool_choice": map[string]any{"type": "tool", "name": probeToolName, "disable_parallel_tool_use": true},
	}, func(rb []byte) error {
		if _, err := parseProbeMessage(rb); err != nil {
			return err
		}
		var m struct {
			Content []probeContentBlock `json:"content"`
		}
		if err := json.Unmarshal(rb, &m); err != nil {
			return errors.New("invalid tool-use response")
		}
		for _, block := range m.Content {
			if block.Type != "tool_use" {
				continue
			}
			if block.Name != probeToolName {
				return fmt.Errorf("unexpected tool name %q", block.Name)
			}
			var input map[string]any
			if len(block.Input) == 0 || json.Unmarshal(block.Input, &input) != nil || input == nil {
				return errors.New("tool input is not a JSON object")
			}
			return nil
		}
		return errors.New("response contains no tool_use block")
	})
	checks = append(checks, tools)
	out["upstream_model"] = textclip.Head(provider.MaskSecret(upstreamModel, key), 128)
	capabilities := out["capabilities"].(map[string]bool)
	for _, c := range checks {
		capabilities[c.ID] = c.OK
		if c.OK {
			continue
		}
		if out["error"] == "" || out["error"] == nil {
			out["error"] = c.Error
		}
		if status, _ := out["status"].(int); status == 0 || status == http.StatusOK {
			out["status"] = c.Status
		}
	}
	out["ok"] = messages.OK && streaming.OK && tools.OK
	out["checks"] = checks
	out["latency_ms"] = time.Since(started).Milliseconds()
	if out["error"] == "" {
		delete(out, "error")
	}
	return out, nil
}

func parseProbeMessage(rb []byte) (probeMessage, error) {
	var m probeMessage
	if err := json.Unmarshal(rb, &m); err != nil {
		return m, errors.New("response is not valid Anthropic Messages JSON")
	}
	switch {
	case m.Type != "message":
		return m, errors.New("response type is not message")
	case m.Role != "assistant":
		return m, errors.New("response role is not assistant")
	case len(m.Content) == 0 || string(m.Content) == "null":
		return m, errors.New("response content is missing")
	case m.StopReason == "":
		return m, errors.New("response stop_reason is missing")
	case m.Usage == nil || m.Usage.InputTokens == nil || m.Usage.OutputTokens == nil:
		return m, errors.New("response usage is missing input_tokens or output_tokens")
	}
	var content []probeContentBlock
	if err := json.Unmarshal(m.Content, &content); err != nil || len(content) == 0 {
		return m, errors.New("response content is not a non-empty block array")
	}
	return m, nil
}

func readProbeJSON(r io.Reader) ([]byte, error) {
	rb, err := io.ReadAll(io.LimitReader(r, probeJSONLimit+1))
	if err != nil {
		return nil, err
	}
	if len(rb) > probeJSONLimit {
		return nil, errors.New("response exceeds the 64 KiB safety limit")
	}
	return rb, nil
}

func probeSafeError(msg, key string) string {
	msg = strings.TrimSpace(msg)
	if msg == "" {
		msg = "provider compatibility check failed"
	}
	// Mask before clipping: otherwise a key split by the clip boundary can leak in part.
	return textclip.Head(provider.MaskSecret(msg, key), 300)
}

// readProbeStream accepts ordinary SSE event/data framing and validates the full
// Anthropic event lifecycle. [DONE] is neither required nor treated as message_stop.
func readProbeStream(r io.Reader, upstreamModel *string) error {
	reader := bufio.NewReader(io.LimitReader(r, probeSSELimit+1))
	seen := map[string]bool{}
	eventName := ""
	var data []string
	total := 0
	dispatch := func() error {
		if eventName == "" && len(data) == 0 {
			return nil
		}
		raw := []byte(strings.Join(data, "\n"))
		name := eventName
		eventName, data = "", nil
		if len(raw) == 0 {
			return nil
		}
		var event struct {
			Type    string `json:"type"`
			Message struct {
				Type  string `json:"type"`
				Role  string `json:"role"`
				Model string `json:"model"`
			} `json:"message"`
			ContentBlock struct {
				Type string `json:"type"`
			} `json:"content_block"`
			Delta struct {
				Type       string `json:"type"`
				Text       string `json:"text"`
				StopReason string `json:"stop_reason"`
			} `json:"delta"`
			Error json.RawMessage `json:"error"`
		}
		if err := json.Unmarshal(raw, &event); err != nil {
			return errors.New("stream contains invalid JSON")
		}
		if name != "" && event.Type != name {
			return fmt.Errorf("stream event %q has payload type %q", name, event.Type)
		}
		switch event.Type {
		case "message_start":
			if event.Message.Type != "message" || event.Message.Role != "assistant" {
				return errors.New("message_start is missing its assistant message")
			}
			seen[event.Type] = true
			if event.Message.Model != "" {
				*upstreamModel = event.Message.Model
			}
		case "content_block_delta":
			if event.Delta.Type == "text_delta" && event.Delta.Text != "" {
				seen["text"] = true
			}
		case "content_block_stop", "message_delta":
			if event.Type == "message_delta" && event.Delta.StopReason == "" {
				return errors.New("message_delta is missing stop_reason")
			}
			seen[event.Type] = true
		case "message_stop":
			seen[event.Type] = true
		case "error":
			return errors.New(upstreamMessage(raw))
		case "ping", "content_block_start":
			// Valid protocol events, but not sufficient to prove a working stream.
		}
		return nil
	}
	for {
		line, err := reader.ReadString('\n')
		total += len(line)
		if total > probeSSELimit {
			return errors.New("stream exceeds the 256 KiB safety limit")
		}
		line = strings.TrimRight(line, "\r\n")
		if line == "" {
			if e := dispatch(); e != nil {
				return e
			}
		} else if !strings.HasPrefix(line, ":") {
			field, value, _ := strings.Cut(line, ":")
			value = strings.TrimPrefix(value, " ")
			switch field {
			case "event":
				eventName = value
			case "data":
				data = append(data, value)
			}
		}
		if seen["message_stop"] {
			for _, required := range []string{"message_start", "text", "content_block_stop", "message_delta"} {
				if !seen[required] {
					return fmt.Errorf("stream ended without %s", required)
				}
			}
			return nil
		}
		if err != nil {
			if errors.Is(err, io.EOF) {
				if e := dispatch(); e != nil {
					return e
				}
				return errors.New("stream ended without message_stop")
			}
			return err
		}
	}
}
