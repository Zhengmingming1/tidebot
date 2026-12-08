package policy

import "testing"

// A conversation larger than the model context ("Prompt is too long", after Claude
// Code's own compaction failed) used to read as process_exit and was retried twice;
// a fresh run from the same prompt fills the context again.
func TestClassifyPromptTooLong(t *testing.T) {
	for _, msg := range []string{
		"Prompt is too long: exit status 1",
		"Prompt is too long · automatic compaction failed: exit status 1",
		`API Error: 400 {"type":"error","error":{"type":"invalid_request_error","message":"prompt is too long: 210000 tokens > 200000 maximum"}}: exit status 1`,
		"API Error: 400 Input is too long for requested model.: exit status 1",
		"API Error: 400 context_length_exceeded: exit status 1",
		"Invalid request: Your request exceeded model token limit: 262144: exit status 1",
	} {
		if c, r := Classify(msg); c != "prompt_too_long" || r {
			t.Errorf("Classify(%q) = %q retry=%v, want prompt_too_long, no retry", msg, c, r)
		}
	}
	// tidebot's own skill-instructions check and unrelated limits keep their classes.
	for msg, want := range map[string]string{
		"skill instructions exceed the 256 KiB context budget": "context_too_large",
		"max_tokens: 64000 > 32000: exit status 1":             "process_exit",
		"output too long: exit status 1":                       "process_exit",
	} {
		if c, _ := Classify(msg); c != want {
			t.Errorf("Classify(%q) = %q, want %q", msg, c, want)
		}
	}
}
