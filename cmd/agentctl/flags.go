package main

import (
	"errors"
	"math"
	"strconv"
	"strings"

	"github.com/Zhengmingming1/tidebot/internal/i18n"
)

// flagSpec lists what one agentctl (sub)command accepts. Before, every
// subcommand except backup create ignored flags it did not know, so a typo
// (--taks, --max_usd) or a guessed flag silently did something else: the
// command ran with the default (all tasks, a $0 budget, ...) and exited 0.
type flagSpec struct {
	values     []string // take a value: --name VALUE or --name=VALUE
	bools      []string // switches, no value
	floats     []string // value flags that must be a number >= 0
	ints       []string // value flags that must be a whole number >= 0
	positional int      // bare words allowed (e.g. "tasks get <id>")
}

// commandFlags is keyed by "cmd" or "cmd sub". A missing key means "not
// checked here" (unknown subcommands keep their own usage error).
var commandFlags = map[string]flagSpec{
	"status":    {},
	"providers": {positional: 1}, // "providers list" (older docs)
	"version":   {},

	"update check": {},
	"update apply": {},

	"tasks ls":   {},
	"tasks list": {},
	"tasks get":  {values: []string{"--id"}, positional: 1},
	"tasks create": {values: []string{"--name", "--prompt", "--cron", "--provider", "--workspace",
		"--effort", "--skill", "--mode", "--skill-version"}},
	"tasks pause":    {values: []string{"--id"}, positional: 1},
	"tasks resume":   {values: []string{"--id"}, positional: 1},
	"tasks run":      {values: []string{"--id"}, positional: 1},
	"tasks versions": {values: []string{"--id"}, positional: 1},
	"tasks rollback": {values: []string{"--id", "--version", "--reason"}},
	"tasks tag":      {values: []string{"--id", "--tag", "--version"}},

	"runs":      {values: []string{"--task"}},
	"runs stop": {values: []string{"--id"}, positional: 1},

	"amend propose": {values: []string{"--task", "--text"}},
	"amend list":    {values: []string{"--task", "--status"}},
	"amend confirm": {values: []string{"--batch", "--only", "--id"}},
	"amend reject":  {values: []string{"--batch", "--only", "--id"}},
	"amend resolve": {values: []string{"--id", "--resolution"}},

	"skills import":   {values: []string{"--name", "--dir"}, bools: []string{"--confirm-risk"}},
	"skills list":     {},
	"skills ls":       {},
	"skills rollback": {values: []string{"--id", "--version"}},
	"skills pin":      {values: []string{"--task", "--skill", "--version"}},

	"spend summary":    {values: []string{"--day"}},
	"spend ls":         {values: []string{"--day"}},
	"spend list":       {values: []string{"--day"}},
	"spend set-budget": {values: []string{"--scope", "--scope-id", "--period", "--bucket"}, floats: []string{"--max-usd"}, ints: []string{"--max-tokens"}},

	"webui":         {},
	"webui on":      {},
	"webui enable":  {},
	"webui off":     {},
	"webui disable": {},
	"webui status":  {},

	"auth set-password": {values: []string{"--password", "--password-env"}},
	"auth totp-setup":   {values: []string{"--secret", "--code"}},
	"auth totp-disable": {},

	"backup ls":     {bools: []string{"--json"}},
	"backup list":   {bools: []string{"--json"}},
	"backup delete": {values: []string{"--id"}, positional: 1},
	"backup rm":     {values: []string{"--id"}, positional: 1},
}

// defaultSub is the subcommand a bare "agentctl <cmd>" (or "agentctl <cmd>
// --flag ...") means. Before, "agentctl spend --day 2026-12-01" and
// "agentctl backup --json" took the flag for a subcommand name and failed.
var defaultSub = map[string]string{"spend": "summary", "backup": "ls", "backups": "ls"}

// commands that take a subcommand word.
var hasSubs = map[string]bool{"update": true, "tasks": true, "amend": true, "skills": true,
	"spend": true, "auth": true, "backup": true, "backups": true}

// splitSub returns (sub, rest) for cmd, filling in defaultSub when the first
// argument is missing or is a flag.
func splitSub(cmd string, args []string) (string, []string) {
	if len(args) == 0 || strings.HasPrefix(args[0], "-") {
		return defaultSub[cmd], args
	}
	return args[0], args[1:]
}

// validateArgs checks flags before agentctl dials agentd, so a typo is
// reported even when the daemon is down and never reaches it.
func validateArgs(cmd string, args []string) error {
	key, rest := cmd, args
	switch {
	case cmd == "runs" && len(args) > 0 && args[0] == "stop":
		key, rest = "runs stop", args[1:]
	case cmd == "webui" && len(args) > 0 && !strings.HasPrefix(args[0], "-"):
		key, rest = "webui "+args[0], args[1:]
	case hasSubs[cmd]:
		var sub string
		sub, rest = splitSub(cmd, args)
		if cmd == "backups" {
			cmd = "backup"
		}
		key = cmd + " " + sub
		if key == "backup create" {
			return checkBackupCreateFlags(rest)
		}
		if key == "backup restore" {
			return restoreOfflineErr(rest)
		}
	}
	spec, ok := commandFlags[key]
	if !ok {
		return nil
	}
	return checkFlags(key, rest, spec)
}

func checkFlags(cmd string, args []string, spec flagSpec) error {
	has := func(list []string, s string) bool {
		for _, x := range list {
			if x == s {
				return true
			}
		}
		return false
	}
	bare := 0
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "" || a[0] != '-' || a == "-" {
			bare++
			if bare > spec.positional {
				return errors.New(i18n.T("cli.extra_arg", a, cmd))
			}
			continue
		}
		name, val, inline := strings.Cut(a, "=")
		switch {
		case has(spec.bools, name):
			if inline {
				return errors.New(i18n.T("cli.unknown_flag", a, cmd))
			}
		case has(spec.values, name), has(spec.floats, name), has(spec.ints, name):
			if !inline {
				if i+1 >= len(args) {
					return errors.New(i18n.T("cli.flag_needs_value", name))
				}
				i++
				val = args[i]
			}
			if has(spec.floats, name) {
				if f, err := strconv.ParseFloat(val, 64); err != nil || f < 0 || math.IsNaN(f) || math.IsInf(f, 0) {
					return errors.New(i18n.T("cli.flag_number", name, val))
				}
			}
			if has(spec.ints, name) {
				if n, err := strconv.ParseInt(val, 10, 64); err != nil || n < 0 {
					return errors.New(i18n.T("cli.flag_int", name, val))
				}
			}
		default:
			return errors.New(i18n.T("cli.unknown_flag", a, cmd))
		}
	}
	return nil
}
