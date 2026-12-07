package policy

import (
	"fmt"
	"testing"

	"github.com/Zhengmingming1/tidebot/internal/id"
)

// Status codes and "EOF" count only as whole tokens: an id, path or amount that
// happens to contain 500 / 401 / 429 / 529 must not change the class.
func TestClassifyStatusCodeTokens(t *testing.T) {
	cases := map[string]string{
		// real provider / transport errors still classify
		`API Error: 500 {"type":"error"}`: "server_error",
		"HTTP 502 Bad Gateway":            "server_error",
		"status 503.":                     "server_error",
		"upstream (500)":                  "server_error",
		`API Error: 529 {"type":"error"}`: "overloaded",
		"429 Too Many Requests":           "rate_limit",
		"got 401 from provider":           "authentication_failed",
		"unexpected EOF":                  "network",
		"read: io.EOF":                    "network",
		"500":                             "server_error",
		// ids, hex, numbers and words that merely contain the digits do not
		"stage skills: skill skill_18f3c500ab or its selected version is unavailable: skill version not found": "skill_missing",
		"task task_19a401ff not found": "unknown",
		"run run_18e429c0d failed":     "unknown",
		"wrote 1500 lines":             "unknown",
		"spent 5290 tokens":            "unknown",
		"price 1.500 per call":         "unknown",
		"version 2.503.1":              "unknown",
		"see thereof":                  "unknown",
		"exit status 1 after 4012 ms":  "process_exit",
	}
	for msg, want := range cases {
		if got, _ := Classify(msg); got != want {
			t.Errorf("Classify(%q) = %q, want %q", msg, got, want)
		}
	}
}

// Before the token match, about 2.4% of missing-skill errors (random hex skill
// ids) were classified as a retryable server_error / rate_limit / overloaded or
// as authentication_failed. Now all are skill_missing (not retried).
func TestClassifyRandomIDsStayUnknown(t *testing.T) {
	for i := 0; i < 20000; i++ {
		msg := fmt.Sprintf("stage skills: skill %s or its selected version is unavailable: skill version not found", id.New("skill"))
		if c, r := Classify(msg); c != "skill_missing" || r {
			t.Fatalf("Classify(%q) = %q retry=%v", msg, c, r)
		}
	}
}

// tidebot's own "skill is gone" sentinels classify as skill_missing (never retried), also
// wrapped as a task run reports them; provider text in the same message still wins.
func TestClassifySkillMissing(t *testing.T) {
	cases := map[string]string{
		"skill not found: stage skills: skill skill_ab or its selected version is unavailable: skill version not found": "skill_missing",
		"skill: skill not found":             "skill_missing",
		"Skill Version Not Found":            "skill_missing",
		"overloaded_error (skill not found)": "overloaded",
		"skills found: 3":                    "unknown",
	}
	for msg, want := range cases {
		if got, r := Classify(msg); got != want || (want == "skill_missing" && r) {
			t.Errorf("Classify(%q) = %q retry=%v, want %q", msg, got, r, want)
		}
	}
}
