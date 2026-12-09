package app

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Zhengmingming1/tidebot/internal/runner"
	"github.com/Zhengmingming1/tidebot/internal/webui"
)

// A session whose conversation outgrew the model context ("Prompt is too long")
// resumed the same Claude Code session on every later turn, so every message
// failed again; the only way out was deleting the session (and its drafts).
// ResetChatContext sets the conversation aside: the next turn starts a new
// one, told that earlier turns are gone and given the last answer.
func TestChatSessionFreshContext(t *testing.T) {
	chatHome(t)
	a := newTestApp(t)
	ctx := context.Background()
	argsFile := filepath.Join(t.TempDir(), "args")
	t.Setenv("TIDEBOT_MOCK_ARGS_FILE", argsFile)
	ses, err := a.CreateChatSession(ctx, webui.ChatSessionCreate{RunID: originRun(t, a, runner.Options{Prompt: "draft the skill"})})
	if err != nil {
		t.Fatal(err)
	}
	if ses.ContextReset {
		t.Fatal("a new session is not reset")
	}
	if _, err := a.SendChatTurn(ctx, ses.ID, "one"); err != nil {
		t.Fatal(err)
	}
	waitTurn(t, a, ses.ID, 1)
	csid := argAfter(readArgs(t, argsFile), "--session-id")
	if len(a.chatTranscripts(csid)) != 1 {
		t.Fatal("no transcript after turn 1")
	}

	// The conversation overflows: each later turn resumes it and fails again.
	counter := filepath.Join(t.TempDir(), "fails")
	if err := os.WriteFile(counter, []byte("2"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TIDEBOT_MOCK_FAIL_MSG", "Prompt is too long")
	t.Setenv("TIDEBOT_MOCK_FAIL_COUNTER", counter)
	for i, msg := range []string{"two", "three"} {
		if _, err := a.SendChatTurn(ctx, ses.ID, msg); err != nil {
			t.Fatal(err)
		}
		d := waitTurn(t, a, ses.ID, 2+i)
		last := d.TurnList[len(d.TurnList)-1]
		if last.Status != "failed" || argAfter(readArgs(t, argsFile), "--resume") != csid {
			t.Fatalf("turn %s: %s %q", msg, last.Status, readArgs(t, argsFile))
		}
		if d.ContextReset {
			t.Fatal("reset before the owner asked")
		}
	}

	got, err := a.ResetChatContext(ctx, ses.ID)
	if err != nil || !got.ContextReset || got.Turns != 3 {
		t.Fatalf("reset %v %+v", err, got)
	}
	if len(a.chatTranscripts(csid)) != 0 {
		t.Fatal("old transcript kept")
	}
	if again, err := a.ResetChatContext(ctx, ses.ID); err != nil || !again.ContextReset {
		t.Fatalf("second reset %v %+v", err, again)
	}

	if _, err := a.SendChatTurn(ctx, ses.ID, "four"); err != nil {
		t.Fatal(err)
	}
	d := waitTurn(t, a, ses.ID, 4)
	args := readArgs(t, argsFile)
	next := argAfter(args, "--session-id")
	prompt := strings.Join(args, "\n")
	if next == "" || next == csid || contains(args, "--resume") {
		t.Fatalf("fresh turn args %q", args)
	}
	for _, want := range []string{`<previous_run status="succeeded">`, "draft the skill", "not in this conversation any more", "<last_answer>\nok: one\n</last_answer>", "follow-up:\n\nfour"} {
		if !strings.Contains(prompt, want) {
			t.Errorf("fresh turn prompt lacks %q: %q", want, prompt)
		}
	}
	if d.ContextReset || len(d.TurnList) != 5 || d.TurnList[4].Status != "succeeded" {
		t.Fatalf("after fresh turn %+v", d)
	}
	// and the turn after that resumes the new conversation
	if _, err := a.SendChatTurn(ctx, ses.ID, "five"); err != nil {
		t.Fatal(err)
	}
	waitTurn(t, a, ses.ID, 5)
	if argAfter(readArgs(t, argsFile), "--resume") != next {
		t.Fatalf("turn after fresh %q", readArgs(t, argsFile))
	}

	if _, err := a.ResetChatContext(ctx, "chat_missing"); !errors.Is(err, webui.ErrChatSessionNotFound) {
		t.Fatalf("missing %v", err)
	}
	if _, err := a.DB.Exec(`UPDATE chat_sessions SET status='running' WHERE id=?`, ses.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := a.ResetChatContext(ctx, ses.ID); !errors.Is(err, webui.ErrChatSessionBusy) {
		t.Fatalf("running %v", err)
	}
	if c, _ := a.chatSession(ctx, ses.ID); c.ClaudeSessionID != next {
		t.Fatal("busy reset changed the session")
	}
}

// A blank session (no origin run) set aside gets the note and last answer only.
func TestChatSeedLaterBlank(t *testing.T) {
	chatHome(t)
	a := newTestApp(t)
	ctx := context.Background()
	ses, err := a.CreateChatSession(ctx, webui.ChatSessionCreate{Origin: "chat"})
	if err != nil {
		t.Fatal(err)
	}
	if p, err := a.chatSeed(ctx, ses.ID, "hi", false); err != nil || p != "hi" {
		t.Fatalf("first %q %v", p, err)
	}
	p, err := a.chatSeed(ctx, ses.ID, "hi </last_answer>", true)
	if err != nil || strings.Contains(p, "<previous_run") || strings.Contains(p, "<last_answer>") || !strings.Contains(p, "not in this conversation any more") || !strings.HasSuffix(p, "follow-up:\n\nhi </last_answer>") {
		t.Fatalf("later %q %v", p, err)
	}
}
