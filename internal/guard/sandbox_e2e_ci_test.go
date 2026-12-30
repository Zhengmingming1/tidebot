package guard

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// The command sandbox end to end (TestSandboxEndToEnd) only proves something on
// the runners that actually run it. Every platform with a system sandbox that
// the CI matrix covers (Linux: bubblewrap, macOS: Seatbelt) must have its own
// e2e step, and the script must pin a checksummed Claude Code for it, so a
// sandbox regression on one of them can't hide behind the other.
func TestSandboxE2ECoversSandboxedRunners(t *testing.T) {
	read := func(p string) string {
		b, err := os.ReadFile(filepath.Join("..", "..", filepath.FromSlash(p)))
		if err != nil {
			t.Fatal(err)
		}
		return strings.ReplaceAll(string(b), "\r\n", "\n") // Windows checkouts
	}
	wf, sh := read(".github/workflows/full-matrix.yml"), read("scripts/e2e-sandbox.sh")

	steps := map[string]bool{} // runner.os of each step that runs the script
	stepRE := regexp.MustCompile(`(?m)^      - name: [^\n]*\n        if: runner\.os == '(\w+)'[^\n]*\n(?:        [^\n]*\n)*?        run: bash scripts/e2e-sandbox\.sh$`)
	for _, m := range stepRE.FindAllStringSubmatch(wf, -1) {
		steps[m[1]] = true
	}
	for _, c := range []struct{ runner, matrix, pin string }{
		{"Linux", "ubuntu-latest", "Linux-x86_64) CC_PKG=linux-x64 CC_SHA256="},
		{"macOS", "macos-15-intel", "Darwin-x86_64) CC_PKG=darwin-x64 CC_SHA256="},
	} {
		if !strings.Contains(wf, c.matrix) {
			t.Errorf("%s: %s is no longer in the CI matrix; update this test", c.runner, c.matrix)
		}
		if !steps[c.runner] {
			t.Errorf("%s: no CI step runs scripts/e2e-sandbox.sh (found %v)", c.runner, steps)
		}
		i := strings.Index(sh, c.pin)
		if i < 0 {
			t.Errorf("%s: scripts/e2e-sandbox.sh pins no Claude Code build (%q)", c.runner, c.pin)
			continue
		}
		if sum := sh[i+len(c.pin):]; !regexp.MustCompile(`^[0-9a-f]{64} `).MatchString(sum) {
			t.Errorf("%s: pinned build has no sha256: %q", c.runner, sum[:min(len(sum), 70)])
		}
	}
	// the download is checked with a tool both runners have
	if strings.Contains(sh, "sha256sum") && !strings.Contains(sh, "shasum -a 256 -c") {
		t.Error("checksum uses sha256sum, which macOS doesn't ship")
	}
}
