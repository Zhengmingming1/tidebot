package app

import (
	"regexp"
	"strings"

	"github.com/Zhengmingming1/tidebot/internal/i18n"
)

var (
	reBudgetWarnMoney   = regexp.MustCompile(`^(?:(.+):\s+)?(global|task|bucket)\s+spend at (\d+(?:\.\d+)?)% of daily ([A-Z]{3}) cap$`)
	reBudgetWarnToken   = regexp.MustCompile(`^(?:(.+):\s+)?(global|task|bucket)\s+token spend at (\d+(?:\.\d+)?)% of daily token cap$`)
	reBudgetScopePrefix = regexp.MustCompile(`^(global|task|bucket)/`)
	reBudgetUSDCap      = regexp.MustCompile(`daily (USD|CNY) cap reached \(([\d.]+)/([\d.]+)\)`)
	reBudgetUSDCapPlain = regexp.MustCompile(`daily (USD|CNY) cap reached$`)
	reBudgetUSDHeld     = regexp.MustCompile(`daily (USD|CNY) cap held by (\d+) running \(([\d.]+)\+([\d.]+)/([\d.]+)\)`)
	reBudgetTokCap      = regexp.MustCompile(`daily token cap reached \((\d+)/(\d+)\)`)
	reBudgetTokCapPlain = regexp.MustCompile(`daily token cap reached$`)
	reBudgetTokHeld     = regexp.MustCompile(`token budget held by running tasks$`)
)

func budgetScopeLabel(scope, taskName string) string {
	if scope == "task" && taskName != "" {
		return taskName
	}
	switch scope {
	case "global", "task", "bucket":
		return i18n.T("budget.scope." + scope)
	default:
		return i18n.T("budget.scope.global")
	}
}

func budgetCurrencySymbol(cur string) string {
	if cur == "CNY" {
		return "¥"
	}
	return "$"
}

// formatBudgetDetail renders canonical English budget warning/breach strings
// into the active i18n language for notification channels and desktop notices.
// Unrecognized strings fall back to the original text (with task/<id> replaced
// by the task name when known).
func formatBudgetDetail(detail, taskID, taskName string) string {
	d := strings.TrimSpace(detail)
	if d == "" {
		return ""
	}
	if m := reBudgetWarnMoney.FindStringSubmatch(d); m != nil {
		label := m[1]
		if label == "" {
			label = budgetScopeLabel(m[2], taskName)
		}
		return i18n.T("budget.warn_money", label, m[3], m[4])
	}
	if m := reBudgetWarnToken.FindStringSubmatch(d); m != nil {
		label := m[1]
		if label == "" {
			label = budgetScopeLabel(m[2], taskName)
		}
		return i18n.T("budget.warn_token", label, m[3])
	}
	scope := ""
	if sm := reBudgetScopePrefix.FindStringSubmatch(d); sm != nil {
		scope = sm[1]
	}
	label := budgetScopeLabel(scope, taskName)
	if m := reBudgetUSDCap.FindStringSubmatch(d); m != nil {
		sym := budgetCurrencySymbol(m[1])
		return i18n.T("budget.usd_cap", label, sym+m[2], sym+m[3])
	}
	if reBudgetUSDCapPlain.MatchString(d) {
		return i18n.T("budget.usd_cap_plain", label)
	}
	if m := reBudgetUSDHeld.FindStringSubmatch(d); m != nil {
		sym := budgetCurrencySymbol(m[1])
		return i18n.T("budget.held", label, m[2], sym+m[3], sym+m[4], sym+m[5])
	}
	if m := reBudgetTokCap.FindStringSubmatch(d); m != nil {
		return i18n.T("budget.token_cap", label, m[1], m[2])
	}
	if reBudgetTokCapPlain.MatchString(d) {
		return i18n.T("budget.token_cap_plain", label)
	}
	if reBudgetTokHeld.MatchString(d) {
		if scope == "" {
			label = budgetScopeLabel("task", taskName)
		}
		return i18n.T("budget.token_held", label)
	}
	if strings.Contains(d, "remaining daily budget is zero") {
		return i18n.T("budget.zero", label)
	}
	if taskID != "" && taskName != "" {
		return strings.ReplaceAll(detail, "task/"+taskID, taskName)
	}
	return detail
}
