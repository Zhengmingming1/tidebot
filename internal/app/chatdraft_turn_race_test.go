package app

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/Zhengmingming1/tidebot/internal/webui"
)

// A message sent while a draft is being discarded (the session was idle when
// the discard checked it) waits for the discard: the turn neither loads nor
// gets --add-dir for the folder being removed, and nothing recreates it.
func TestChatTurnWaitsForDraftChange(t *testing.T) {
	chatHome(t)
	a := newTestApp(t)
	sandboxDeps(t, true)
	ctx := context.Background()
	argsFile := filepath.Join(t.TempDir(), "args")
	t.Setenv("TIDEBOT_MOCK_ARGS_FILE", argsFile)
	sk := importSkill(t, a, "weekly-notes", "Summarize the week, version one.")
	ses, err := a.CreateChatSession(ctx, webui.ChatSessionCreate{Origin: "chat", PermissionMode: "edit"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.SetChatBindings(ctx, ses.ID, webui.ChatBindingsInput{Skills: []string{sk}}); err != nil {
		t.Fatal(err)
	}
	if _, err := a.StartChatDraft(ctx, ses.ID, sk); err != nil {
		t.Fatal(err)
	}
	dir := a.chatDraftDir(ses.ID, sk)

	sent := make(chan error, 1)
	chatDraftIdleHook = func() {
		chatDraftIdleHook = nil
		go func() {
			_, err := a.SendChatTurn(ctx, ses.ID, "go on")
			sent <- err
		}()
		// Without the lock the turn starts here and launches with the draft.
		deadline := time.Now().Add(time.Second)
		for time.Now().Before(deadline) {
			if _, err := os.Stat(argsFile); err == nil {
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
	t.Cleanup(func() { chatDraftIdleHook = nil })

	d, err := a.DiscardChatDraft(ctx, ses.ID, sk)
	if err != nil || d.Active {
		t.Fatalf("discard %v %+v", err, d)
	}
	if err := <-sent; err != nil {
		t.Fatalf("turn after discard: %v", err)
	}
	waitTurn(t, a, ses.ID, 1)
	if args := readArgs(t, argsFile); contains(args, dir) {
		t.Fatalf("turn got the discarded draft folder: %q", args)
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("discarded draft folder back: %v", err)
	}
}
