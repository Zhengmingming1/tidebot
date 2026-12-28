package app

import (
	"path/filepath"
	"runtime"
	"strings"

	"github.com/Zhengmingming1/tidebot/internal/runner"
)

// allowExecEditTools lets a 可执行命令 run use the Edit tool inside the folders
// its commands may write (the working folder and --add-dir folders). Claude
// Code's dontAsk mode refuses Edit unless it is pre-authorized, so a command
// run could change files only through the shell. A bare Edit would not be
// confined (command runs drop --restricted), so each folder gets a path rule
// Edit(//<folder>/**), which Claude Code checks against the resolved path:
// outside folders, through a symlink, or via .. stay refused, and the
// agent-config deny rules still win.
//
// A folder whose name holds a glob character (* ? [) or a backslash can't be
// written as a literal pattern (? and * widen the match, [ stops matching), so
// it gets no rule and Edit there stays as it was.
func allowExecEditTools(opts *runner.Options) {
	if deniesBare(opts, "Edit") {
		return
	}
	var rules []string
	for _, d := range runWriteDirs(opts) {
		if rule, ok := editPathRule(d, runtime.GOOS); ok {
			rules = append(rules, rule)
		}
	}
	if len(rules) > 0 {
		addAllowed(opts, rules)
	}
}

// editPathRule is the Edit allow rule for everything inside dir.
func editPathRule(dir, goos string) (string, bool) {
	if strings.TrimSpace(dir) == "" {
		return "", false
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		return "", false
	}
	if real, err := filepath.EvalSymlinks(abs); err == nil {
		abs = real
	}
	p := abs
	if goos == "windows" {
		p = strings.ReplaceAll(p, "\\", "/")
	}
	if strings.ContainsAny(p, "*?["+string(rune(92))+"\n\r,)") {
		return "", false
	}
	if goos == "windows" {
		// Claude Code matches Windows paths in POSIX form: C:/Users -> /c/Users.
		if len(p) >= 2 && p[1] == ':' {
			p = "/" + strings.ToLower(p[:1]) + p[2:]
		} else if strings.HasPrefix(p, "//") {
			return "", false // UNC path: form not verified
		}
	}
	p = strings.TrimRight(p, "/")
	if p == "" {
		return "", false // the filesystem root would allow everything
	}
	return "Edit(/" + p + "/**)", true
}
