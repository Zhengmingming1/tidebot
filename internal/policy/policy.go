// Package policy holds per-task failure, retry, catch-up and priority policies (final-plan §12).
package policy

import (
	"context"
	"database/sql"
	"math/rand"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// Policy is the per-task configuration stored in task_policies.
type Policy struct {
	TaskID              string `json:"task_id"`
	Catchup             string `json:"catchup"` // skip | run_once | run_all
	CatchupGraceMinutes int    `json:"catchup_grace_minutes"`
	RetryMax            int    `json:"retry_max"`
	Priority            string `json:"priority"` // urgent | normal | background
	AllowedTools        string `json:"allowed_tools"`
	SideEffects         bool   `json:"side_effects"`
	NotifySuccess       bool   `json:"notify_success"`
	// NotifyAnswer: the success notice carries the first lines of the final answer.
	NotifyAnswer bool `json:"notify_answer"`
	// NotifyChanged: no success notice when the final answer is the same as the previous
	// succeeded run's (whitespace ignored), for digest and watch tasks.
	NotifyChanged       bool `json:"notify_changed"`
	ConsecutiveFailures int  `json:"consecutive_failures"`
}

// Defaults (suggested values from the plan).
const (
	BreakerThreshold = 3
	MaxCatchupRuns   = 5
)

// Default returns the default policy for a task.
func Default(taskID string) Policy {
	return Policy{TaskID: taskID, Catchup: "run_once", CatchupGraceMinutes: 360, RetryMax: 2, Priority: "normal", NotifyAnswer: true}
}

// Store persists policies.
type Store struct{ DB *sql.DB }

// Get returns the stored policy or the default.
func (s *Store) Get(ctx context.Context, taskID string) Policy {
	p := Default(taskID)
	var se, ns, na, nc int
	err := s.DB.QueryRowContext(ctx, `SELECT catchup, catchup_grace_minutes, retry_max, priority, allowed_tools, side_effects, notify_success, notify_answer, notify_changed, consecutive_failures
FROM task_policies WHERE task_id=?`, taskID).Scan(&p.Catchup, &p.CatchupGraceMinutes, &p.RetryMax, &p.Priority, &p.AllowedTools, &se, &ns, &na, &nc, &p.ConsecutiveFailures)
	if err != nil {
		return Default(taskID)
	}
	p.SideEffects, p.NotifySuccess, p.NotifyAnswer, p.NotifyChanged = se == 1, ns == 1, na == 1, nc == 1
	return p
}

// Validate normalizes and checks a policy.
func Validate(p *Policy) error {
	switch p.Catchup {
	case "skip", "run_once", "run_all":
	case "":
		p.Catchup = "run_once"
	default:
		return errInvalid("catchup")
	}
	switch p.Priority {
	case "urgent", "normal", "background":
	case "":
		p.Priority = "normal"
	default:
		return errInvalid("priority")
	}
	if p.RetryMax < 0 || p.RetryMax > 5 {
		return errInvalid("retry_max (0..5)")
	}
	if p.CatchupGraceMinutes <= 0 {
		p.CatchupGraceMinutes = 360
	}
	return nil
}

type errInvalid string

func (e errInvalid) Error() string { return "invalid policy field: " + string(e) }

// Put upserts a policy (consecutive_failures is preserved).
func (s *Store) Put(ctx context.Context, p Policy) error {
	if err := Validate(&p); err != nil {
		return err
	}
	_, err := s.DB.ExecContext(ctx, `INSERT INTO task_policies(task_id, catchup, catchup_grace_minutes, retry_max, priority, allowed_tools, side_effects, notify_success, notify_answer, notify_changed, updated_at)
VALUES(?,?,?,?,?,?,?,?,?,?,?)
ON CONFLICT(task_id) DO UPDATE SET catchup=excluded.catchup, catchup_grace_minutes=excluded.catchup_grace_minutes,
 retry_max=excluded.retry_max, priority=excluded.priority, allowed_tools=excluded.allowed_tools,
 side_effects=excluded.side_effects, notify_success=excluded.notify_success, notify_answer=excluded.notify_answer, notify_changed=excluded.notify_changed, updated_at=excluded.updated_at`,
		p.TaskID, p.Catchup, p.CatchupGraceMinutes, p.RetryMax, p.Priority, p.AllowedTools, b2i(p.SideEffects), b2i(p.NotifySuccess), b2i(p.NotifyAnswer), b2i(p.NotifyChanged), now())
	return err
}

// RecordOutcome updates the consecutive-failure counter and reports whether the breaker tripped.
func (s *Store) RecordOutcome(ctx context.Context, taskID string, ok bool) (failures int, tripped bool, err error) {
	// Update the counter in one SQLite statement: parallel completions cannot
	// lose increments or overwrite an owner's concurrent policy edit.
	initial := 0
	if !ok {
		initial = 1
	}
	err = s.DB.QueryRowContext(ctx, `INSERT INTO task_policies(task_id,consecutive_failures,updated_at) VALUES(?,?,?)
ON CONFLICT(task_id) DO UPDATE SET consecutive_failures=CASE WHEN ? THEN 0 ELSE task_policies.consecutive_failures+1 END,updated_at=excluded.updated_at
RETURNING consecutive_failures`, taskID, initial, now(), ok).Scan(&failures)
	return failures, !ok && failures >= BreakerThreshold, err
}

// Classify maps a run error to a class and whether a run-level retry makes sense.
// It does not know which provider answered; ClassifyAt does.
func Classify(msg string) (class string, retryable bool) {
	return ClassifyAt(msg, "")
}

// ClassifyAt is Classify for a run whose provider's base URL is known ("" = unknown
// or Anthropic's own API). A few provider wordings mean different things at
// different providers: DashScope (Qwen / Model Studio) answers its tokens-per-minute
// throttle (Throttling.AllocationQuota / insufficient_quota, 429) with OpenAI's
// "You exceeded your current quota, please check your plan and billing details."
// — at OpenAI an empty account, at DashScope a limit that clears within a minute.
// Before, the "billing" in it made every provider's copy a billing_error: a
// scheduled Qwen run hit by the TPM throttle was not retried, counted toward the
// breaker and told the owner to top up an account that had money.
func ClassifyAt(msg, baseURL string) (class string, retryable bool) {
	m := strings.ToLower(msg)
	if m != "" && IsDashScope(baseURL) && strings.Contains(m, "exceeded your current quota") &&
		!providerBilling(m) && !usageLimit(m) {
		return "rate_limit", true
	}
	switch {
	case m == "":
		return "ok", false
	case strings.Contains(m, "context budget") || strings.Contains(m, "instructions exceed"):
		// skill / plugin instructions too large for the model context (skillstage,
		// skillpkg, contextplan): not money, and the same next time. Before this
		// class they read as "budget" ("预算不足"), sending the owner to spending.
		return "context_too_large", false
	case promptTooLong(m):
		// the conversation outgrew the model context ("Prompt is too long", after Claude
		// Code's own compaction failed): a fresh run from the same prompt fills it again.
		// Before this class the "…: exit status 1" read as process_exit and was retried
		// twice, each attempt near a full context of input tokens.
		return "prompt_too_long", false
	case ownTimeLimit(m):
		// the owner's opt-in max duration (task / workflow timeout) was reached: the
		// limit doing its job, not a flaky network. Before this class "task timeout" and
		// "workflow timeout" read as "network" and a scheduled workflow task was run again
		// (RetryMax, 2 by default): three times the time and money the owner capped.
		return "time_limit", false
	case providerBilling(m):
		// the provider account is out of money (Claude Code: "Credit balance is too
		// low", "monthly spend limit", "team's shared budget"): not tidebot's own
		// budget, and before this case the fast "…: exit status 1" was retried as a crash.
		return "billing_error", false
	case moneyBudget(m):
		return "budget", false
	case strings.Contains(m, "authentication") || hasToken(m, "401") || strings.Contains(m, "api key"):
		return "authentication_failed", false
	case usageLimit(m):
		// the subscription / plan usage window is used up ("You've hit your limit ·
		// resets 5pm", Kimi Code's "You've reached your 5-hour usage limit"); it resets
		// in hours, so a retry 1 or 5 minutes later only fails again. Before this class
		// the "…: exit status 1" read as process_exit, and a third-party "API Error: 429"
		// as rate_limit (both retried). Checked before "billing": Kimi's monthly window
		// says "…usage limit for this billing cycle".
		return "usage_limit", false
	case strings.Contains(m, "billing"):
		return "billing_error", false
	case modelUnavailable(m):
		// the plan or account cannot use this model (or this context size), or the
		// model name is wrong: the same on every attempt until the owner changes the
		// model or the plan. Before this class a "API Error: 403/404" read as
		// process_exit and was retried twice.
		return "model_unavailable", false
	case contentFilter(m):
		// the provider's safety review refused the request (Claude Code's Usage Policy /
		// cyber safeguard refusal, Kimi's content_filter, DeepSeek's "Content Exists
		// Risk", Zhipu GLM 1301): the same prompt and skill trip it again, and Claude
		// Code checks the whole conversation. Before this class a "…: exit status 1"
		// read as process_exit and was run twice more; DeepSeek's read as invalid_request.
		return "content_filter", false
	case strings.Contains(m, "invalid_request") || strings.Contains(m, "invalid request"):
		return "invalid_request", false
	case strings.Contains(m, "blocked by guard") || hasToken(m, "dangerous"):
		return "danger_blocked", false
	case strings.Contains(m, "acceptance"):
		return "acceptance_failed", false
	case strings.Contains(m, "rate_limit") || strings.Contains(m, "rate limit") || strings.Contains(m, "rate-limited") || hasToken(m, "429"):
		return "rate_limit", true
	case strings.Contains(m, "overloaded") || hasToken(m, "529"):
		return "overloaded", true
	case strings.Contains(m, "server_error") || hasToken(m, "500") || hasToken(m, "502") || hasToken(m, "503"):
		return "server_error", true
	case strings.Contains(m, "connection") || strings.Contains(m, "network") || hasToken(m, "eof") || strings.Contains(m, "timeout") ||
		strings.Contains(m, "request timed out"): // Claude Code's "API Error: Request timed out."
		return "network", true
	case strings.Contains(m, "exit status") || strings.Contains(m, "signal"):
		return "process_exit", true
	case strings.Contains(m, "skill version not found") || strings.Contains(m, "skill not found"):
		// tidebot's own sentinels (skillstore / webui): the bound skill is gone and
		// retrying can't help. Checked last so provider text in the message wins.
		return "skill_missing", false
	}
	return "unknown", false
}

// IsDashScope reports whether baseURL is an Alibaba Cloud Model Studio (DashScope)
// endpoint: the Qwen presets (Beijing pay-as-you-go, both Coding Plans) and the other
// regions' hosts (dashscope-intl, dashscope-us, …) a custom provider may point at.
func IsDashScope(baseURL string) bool {
	u, err := url.Parse(strings.TrimSpace(baseURL))
	if err != nil {
		return false
	}
	h := strings.ToLower(u.Hostname())
	if !strings.HasSuffix(h, ".aliyuncs.com") {
		return false
	}
	for _, label := range strings.Split(strings.TrimSuffix(h, ".aliyuncs.com"), ".") {
		if label == "dashscope" || strings.HasPrefix(label, "dashscope-") {
			return true
		}
	}
	return false
}

// TaskTimeoutMsg and WorkflowTimeoutMsg are tidebot's own words for a run stopped at
// the max duration its owner set (app runTaskWorkflow, workflow engine).
const (
	TaskTimeoutMsg     = "task timeout"
	WorkflowTimeoutMsg = "workflow timeout"
)

// ownTimeLimit: the message is tidebot stopping a run at the owner's max duration.
// Only tidebot's own wording counts; a provider's "Request timed out" or an HTTP
// client's "Client.Timeout exceeded" stays "network". A bare "context deadline
// exceeded" is what a skill run's own timeout returns; with more text around it
// (an HTTP call's deadline) it is left to the other cases.
func ownTimeLimit(m string) bool {
	if m == "context deadline exceeded" || m == "run timed out" || m == WorkflowTimeoutMsg ||
		strings.HasSuffix(m, ": "+WorkflowTimeoutMsg) {
		return true
	}
	if strings.HasPrefix(m, TaskTimeoutMsg+" (") && strings.HasSuffix(m, " min)") {
		// the workflow run itself stores the task's limit
		n := strings.TrimSuffix(strings.TrimPrefix(m, TaskTimeoutMsg+" ("), " min)")
		if v, err := strconv.Atoi(n); err == nil && v > 0 && strconv.Itoa(v) == n {
			return true
		}
	}
	return strings.Contains(m, ": "+TaskTimeoutMsg+" (")
}

// promptTooLong: provider words for a conversation larger than the model context
// (Claude Code / Anthropic, Bedrock, OpenAI-compatible, Moonshot). Not tidebot's own
// "context budget" (skill instructions), which is context_too_large.
func promptTooLong(m string) bool {
	for _, k := range []string{"prompt is too long", "input is too long for requested model",
		"context_length_exceeded", "exceeded model token limit"} {
		if strings.Contains(m, k) {
			return true
		}
	}
	return false
}

// moneyBudget: "budget" in a message means spending (daily / task / workflow budget,
// cost caps) unless it is one of tidebot's internal work budgets, which say nothing
// about money.
func moneyBudget(m string) bool {
	for _, internal := range []string{"search budget", "metadata budget"} {
		m = strings.ReplaceAll(m, internal, "")
	}
	return strings.Contains(m, "budget")
}

// providerBilling: a provider account without money left. Claude Code's own words,
// and those of the Anthropic-compatible presets: Kimi Code ("Your credit balance is
// insufficient", organization Extra Usage), DeepSeek ("402 Insufficient Balance"),
// Zhipu GLM / Z.ai (1113 "Insufficient balance or no resource package", BigModel's
// Chinese "余额不足" / "欠费", 1309 expired Coding Plan package), Qwen / DashScope.
func providerBilling(m string) bool {
	for _, k := range []string{"credit balance is too low", "credit balance too low", "monthly spend limit",
		"shared budget", "out of extra usage", "requires usage credits",
		"credit balance is insufficient", "insufficient balance", "extra usage balance has run out",
		"extra usage limit set for your account", "coding plan package has expired", "余额不足", "欠费",
		// Qwen / DashScope (Model Studio error codes): Arrearage, isv.OUT_OF_SERVICE,
		// AllocationQuota.FreeTierOnly, BudgetLimitExceeded (the owner's budget at
		// Alibaba Cloud, not tidebot's), workspace bills, CommodityNotPurchased
		"make sure your account is in good standing", "isv.out_of_service", "free tier of the model has been exhausted",
		"budget configured in budget management has been exhausted", "prepaid bill is overdue", "postpaid bill is overdue",
		"commodity has not purchased yet"} {
		if strings.Contains(m, k) {
			return true
		}
	}
	return false
}

// usageLimit: Claude Code's words for a used-up subscription usage window (5-hour,
// weekly, per-model). Only these phrases count; a bare "limit" (context, output,
// tidebot's own caps) is left to the other cases.
func usageLimit(m string) bool {
	m = strings.ReplaceAll(m, "\u2019", "'")
	if strings.Contains(m, "usage limit reached") || strings.Contains(m, "weekly limit reached") ||
		strings.Contains(m, "session limit reached") {
		return true
	}
	for _, k := range []string{"you've hit your limit", "you've hit your session limit", "you've hit your weekly limit",
		"you've hit your fast limit", "you've hit your opus limit", "you've hit your sonnet limit",
		"weekly/monthly limit exhausted", // Zhipu GLM / Z.ai Coding Plan 1310
		// Qwen / DashScope Coding Plan: 5-hour, weekly, monthly allowance, and the
		// short-term resource limit ("usually back after an hour"). Not "concurrency
		// allocated quota exceeded" nor the bare TPM "Allocated quota exceeded".
		"hour allocated quota exceeded", "week allocated quota exceeded", "month allocated quota exceeded",
		"usage allocated quota exceeded"} {
		if strings.Contains(m, k) {
			return true
		}
	}
	// Kimi Code: "You've reached your 5-hour usage limit", "…your weekly (7-day) usage
	// limit", "…your monthly usage limit for this billing cycle". Not "You've reached
	// the Extra Usage limit set … by your organization" (money: providerBilling) nor
	// "your concurrent request limit" (requests in flight: a later retry can pass).
	if i := strings.Index(m, "you've reached your "); i >= 0 {
		rest := m[i:]
		if end := strings.IndexAny(rest, ".\""); end >= 0 {
			rest = rest[:end]
		}
		return strings.Contains(rest, "usage limit")
	}
	return false
}

// modelUnavailable: the provider will not serve this model to this account. Claude
// Code's own "There's an issue with the selected model (…)" and Kimi Code's plan
// errors ("Your current subscription does not have access to k3", "Your current plan
// supports only k3 up to 256K context", "Not found the model … or Permission denied").
func modelUnavailable(m string) bool {
	for _, k := range []string{"issue with the selected model", "subscription does not have access to",
		"your current plan supports only", "not found the model",
		// Qwen / DashScope: Model.AccessDenied, InvalidParameter "Model not exist.",
		// ModelNotFound, AccessDenied.Unpurchased, and "Free allocated quota exceeded"
		// (free quota gone on a model without pay-as-you-go: pick another model)
		"model access denied", "model not exist", "model can not be found",
		"does not exist or you do not have access to it", "access to model denied", "free allocated quota exceeded"} {
		if strings.Contains(m, k) {
			return true
		}
	}
	return false
}

// contentFilter: a provider's content safety review refused the input or the output.
// Claude Code ("…appears to violate our Usage Policy", "…has safety measures that
// flagged this message for a cybersecurity topic", older "…safeguards flagged this
// message…"), Kimi ("The request was rejected because it was considered high risk",
// type content_filter), DeepSeek ("Content Exists Risk"), Zhipu GLM / Z.ai (1301 and
// its Chinese text, or a stream ending with finish_reason "sensitive"), Qwen /
// DashScope (DataInspectionFailed).
func contentFilter(m string) bool {
	for _, k := range []string{"appears to violate our usage policy", "flagged this message for a cybersecurity topic",
		"safeguards flagged this message", "rejected because it was considered high risk",
		`"content_filter"`, "content exists risk", "可能包含不安全或敏感内容", `"finish_reason":"sensitive"`,
		// Qwen / DashScope DataInspectionFailed ("Input / Output data may contain
		// inappropriate content"); not throttling.data_inspection (a rate limit)
		"data_inspection_failed", "datainspectionfailed", "data may contain inappropriate content"} {
		if strings.Contains(m, k) {
			return true
		}
	}
	return false
}

// hasToken reports whether tok occurs in m as a whole token: not inside a
// longer word, hex id or number. Status codes and "EOF" are short enough to
// show up by chance in ids (skill_18f3c500…), paths and amounts (1.500), which
// used to turn e.g. a missing-skill error into a retried "server_error".
func hasToken(m, tok string) bool {
	for i := 0; ; {
		j := strings.Index(m[i:], tok)
		if j < 0 {
			return false
		}
		start, end := i+j, i+j+len(tok)
		if (start == 0 || !tokenByte(m[start-1]) && !(m[start-1] == '.' && start >= 2 && isDigit(m[start-2]))) &&
			(end == len(m) || !tokenByte(m[end]) && !(m[end] == '.' && end+1 < len(m) && isDigit(m[end+1]))) {
			return true
		}
		i = start + 1
	}
}

func tokenByte(c byte) bool {
	return isDigit(c) || c >= 'a' && c <= 'z' || c == '_'
}

func isDigit(c byte) bool { return c >= '0' && c <= '9' }

// Backoff returns the wait before retry attempt n (1-based): 1m, 5m, then 5m, ±20% jitter.
func Backoff(n int, r *rand.Rand) time.Duration {
	base := time.Minute
	if n >= 2 {
		base = 5 * time.Minute
	}
	j := 0.8 + 0.4*r.Float64()
	return time.Duration(float64(base) * j)
}

// CatchupRuns decides how many missed fire times to run now.
// missed are the fire times strictly before now that were not run, oldest first.
func CatchupRuns(policy string, missed []time.Time, now time.Time, grace time.Duration) int {
	var inGrace int
	for _, t := range missed {
		if now.Sub(t) <= grace {
			inGrace++
		}
	}
	if inGrace == 0 {
		return 0
	}
	switch policy {
	case "skip":
		// The most recent slot counts as "on time" if it is within one minute.
		if now.Sub(missed[len(missed)-1]) <= time.Minute {
			return 1
		}
		return 0
	case "run_all":
		if inGrace > MaxCatchupRuns {
			return MaxCatchupRuns
		}
		return inGrace
	default:
		return 1
	}
}

// AllowedOnBattery reports whether a task of this priority may start on battery / low power.
func AllowedOnBattery(priority string) bool { return priority == "urgent" }

func b2i(b bool) int {
	if b {
		return 1
	}
	return 0
}

func now() string { return time.Now().UTC().Format(time.RFC3339) }
