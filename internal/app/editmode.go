package app

import (
	"context"
	"strings"

	"github.com/Zhengmingming1/tidebot/internal/runner"
)

// editRunTools are the file-editing tools a 可修改 run may use. Claude Code's
// dontAsk mode refuses Edit unless it is pre-authorized, so without this a
// 可修改 run (and a legacy task without run_mode, which runs as 可修改)
// could read files but never change them. --restricted stays on, which keeps
// these tools inside the working folder (and --add-dir folders).
var editRunTools = []string{"Edit"}

// allowEditTools pre-authorizes Edit for runs that may change files but do not
// run commands. Call after applyExecSandbox, which drops --restricted for
// command runs: Edit outside --restricted is not confined to the working
// folder, and command runs change files through the sandboxed shell instead.
// Read-only runs deny Edit outright; a task with its own allowed-tools list
// keeps exactly that list.
func (a *App) allowEditTools(ctx context.Context, opts *runner.Options) {
	if opts.RunMode == "exec" || opts.RunMode == "read" {
		return
	}
	// "" is 可修改 only for a task saved before the three levels. Elsewhere ""
	// is an ad-hoc prompt run (QuickRun, in tidebot's data folder) or a helper
	// analysis, which stay as they were.
	if opts.RunMode == "" && (opts.TaskID == "" || opts.TriggerKind == "amend_structure") {
		return
	}
	if !hasFlag(opts, "--restricted") || deniesBare(opts, "Edit") {
		return
	}
	if opts.TaskID != "" && a.taskHasAllowedTools(ctx, opts.TaskID) {
		return
	}
	addAllowed(opts, editRunTools)
}

func argLists(opts *runner.Options) []*[]string {
	return []*[]string{&opts.ExtraArgs, &opts.ContextArgs}
}

func hasFlag(opts *runner.Options, flag string) bool {
	for _, list := range argLists(opts) {
		for _, a := range *list {
			if a == flag {
				return true
			}
		}
	}
	return false
}

// deniesBare reports whether a bare tool name (not a Tool(pattern) rule) is in
// any --disallowedTools list.
func deniesBare(opts *runner.Options, tool string) bool {
	for _, list := range argLists(opts) {
		for i := 0; i+1 < len(*list); i++ {
			if (*list)[i] != "--disallowedTools" {
				continue
			}
			for _, t := range strings.Split((*list)[i+1], ",") {
				if strings.TrimSpace(t) == tool {
					return true
				}
			}
		}
	}
	return false
}

func (a *App) taskHasAllowedTools(ctx context.Context, taskID string) bool {
	if a.Policy != nil && strings.TrimSpace(a.Policy.Get(ctx, taskID).AllowedTools) != "" {
		return true
	}
	if a.Tasks != nil {
		if v, err := a.Tasks.Get(ctx, taskID); err == nil && v.Spec != nil && len(v.Spec.AllowedTools) > 0 {
			return true
		}
	}
	return false
}
