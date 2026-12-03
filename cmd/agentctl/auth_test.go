package main

import (
	"bytes"
	"errors"
	"strings"
	"testing"

	"github.com/Zhengmingming1/tidebot/internal/i18n"
)

func fakePw(stdin string, term bool, typed ...string) (pwInput, *bytes.Buffer, *int) {
	var w bytes.Buffer
	n := 0
	return pwInput{
		stdin:      strings.NewReader(stdin),
		isTerminal: term,
		readSecret: func() (string, error) {
			if n >= len(typed) {
				return "", errors.New("no more input")
			}
			n++
			return typed[n-1], nil
		},
		getenv: func(k string) string { return map[string]string{"PW": "from-env-123"}[k] },
		prompt: &w,
	}, &w, &n
}

func TestNewPasswordSources(t *testing.T) {
	i18n.SetLang("en")
	t.Cleanup(func() { i18n.SetLang("") })

	in, w, _ := fakePw("", false)
	if pw, err := newPassword([]string{"--password-env", "PW"}, in); err != nil || pw != "from-env-123" {
		t.Fatalf("env: %q %v", pw, err)
	}
	if w.Len() != 0 {
		t.Fatalf("env source should not warn: %q", w)
	}
	if _, err := newPassword([]string{"--password-env=NOPE"}, in); err == nil || !strings.Contains(err.Error(), "NOPE") {
		t.Fatalf("empty env: %v", err)
	}

	in, w, _ = fakePw("", false)
	if pw, err := newPassword([]string{"--password", "old-script-pw"}, in); err != nil || pw != "old-script-pw" {
		t.Fatalf("argv: %q %v", pw, err)
	}
	if !strings.Contains(w.String(), "shell history") {
		t.Fatalf("argv should warn, got %q", w)
	}

	in, _, _ = fakePw("piped-pass-1\r\nignored\n", false)
	if pw, err := newPassword(nil, in); err != nil || pw != "piped-pass-1" {
		t.Fatalf("stdin: %q %v", pw, err)
	}
	in, _, _ = fakePw("no-newline-pw", false)
	if pw, err := newPassword(nil, in); err != nil || pw != "no-newline-pw" {
		t.Fatalf("stdin eof: %q %v", pw, err)
	}
	in, _, _ = fakePw("", false)
	if _, err := newPassword(nil, in); err == nil || !strings.Contains(err.Error(), "no password read") {
		t.Fatalf("empty stdin: %v", err)
	}
	in, _, _ = fakePw("short\n", false)
	if _, err := newPassword(nil, in); err == nil || !strings.Contains(err.Error(), "at least 8") {
		t.Fatalf("short: %v", err)
	}
}

func TestNewPasswordPrompt(t *testing.T) {
	i18n.SetLang("en")
	t.Cleanup(func() { i18n.SetLang("") })

	in, w, n := fakePw("", true, "typed-pass-1", "typed-pass-1")
	if pw, err := newPassword(nil, in); err != nil || pw != "typed-pass-1" || *n != 2 {
		t.Fatalf("prompt: %q %v reads=%d", pw, err, *n)
	}
	if !strings.Contains(w.String(), "New password") || !strings.Contains(w.String(), "Again") {
		t.Fatalf("prompts: %q", w)
	}
	if strings.Contains(w.String(), "typed-pass-1") {
		t.Fatal("password echoed")
	}

	in, _, _ = fakePw("", true, "typed-pass-1", "typed-pass-2")
	if _, err := newPassword(nil, in); err == nil || !strings.Contains(err.Error(), "differ") {
		t.Fatalf("mismatch: %v", err)
	}
	// too short: say so at once, don't ask twice
	in, _, n = fakePw("", true, "short")
	if _, err := newPassword(nil, in); err == nil || !strings.Contains(err.Error(), "at least 8") || *n != 1 {
		t.Fatalf("short prompt: %v reads=%d", err, *n)
	}
}
