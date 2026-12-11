package policy

import "testing"

// dashErr is DashScope's own error body behind Claude Code's "API Error: <status>".
func dashErr(status, code, msg string) string {
	return `API Error: ` + status + ` {"error":{"code":"` + code + `","message":"` + msg + `"}}: exit status 1`
}

// Qwen / DashScope (pay-as-you-go and the two Coding Plan presets): wordings from
// Alibaba Cloud Model Studio's error code reference. Before, the Coding Plan's
// 5-hour / weekly / monthly allowance read as rate_limit (429, retried after 1 and
// 5 minutes) and an account in arrears, the free tier or a budget stop, a model
// the account can't use and the content inspection refusal as process_exit
// (retried twice): one scheduled fire started Claude Code 3 times.
func TestClassifyDashScope(t *testing.T) {
	for msg, want := range map[string]string{
		// Coding Plan allowance windows (and the short-term resource limit, ~1 hour)
		apiErr("429", "rate_limit_error", "hour allocated quota exceeded"):                                      "usage_limit",
		apiErr("429", "rate_limit_error", "week allocated quota exceeded"):                                      "usage_limit",
		apiErr("429", "rate_limit_error", "month allocated quota exceeded"):                                     "usage_limit",
		dashErr("429", "Throttling.AllocationQuota", "usage allocated quota exceeded. please try again later."): "usage_limit",
		// money: arrears, free tier only, budget stop, workspace bills
		dashErr("400", "Arrearage", "Access denied, please make sure your account is in good standing."): "billing_error",
		apiErr("403", "permission_error", "isv.OUT_OF_SERVICE"):                                          "billing_error",
		dashErr("403", "AllocationQuota.FreeTierOnly", `The free tier of the model has been exhausted. If you wish to continue access the model on a paid basis, please disable the use free tier only mode in the management console.`): "billing_error",
		dashErr("429", "BudgetLimitExceeded", "The budget configured in Budget Management has been exhausted. You will be unable to make further API calls until the budget limit is increased or reset."):                               "billing_error",
		dashErr("429", "PrepaidBillOverdue", "The prepaid bill is overdue."):        "billing_error",
		dashErr("429", "PostpaidBillOverdue", "The postpaid bill is overdue."):      "billing_error",
		dashErr("429", "CommodityNotPurchased", "Commodity has not purchased yet."): "billing_error",
		// the account can't use this model, or the name is wrong
		dashErr("403", "Model.AccessDenied", "Model access denied."):                                             "model_unavailable",
		dashErr("400", "InvalidParameter", "Model not exist."):                                                   "model_unavailable",
		dashErr("404", "ModelNotFound", "Model can not be found."):                                               "model_unavailable",
		dashErr("404", "model_not_found", "The model qwen9-max does not exist or you do not have access to it."): "model_unavailable",
		dashErr("429", "Throttling.AllocationQuota", "Free allocated quota exceeded."):                           "model_unavailable",
		// content inspection (green net) refused input or output
		dashErr("400", "DataInspectionFailed", "Input data may contain inappropriate content."):             "content_filter",
		apiErr("400", "invalid_request_error", "Output data may contain inappropriate content."):            "content_filter",
		dashErr("400", "data_inspection_failed", "Input or output data may contain inappropriate content."): "content_filter",
	} {
		if c, r := Classify(msg); c != want || r {
			t.Errorf("Classify(%.90q) = %q retry=%v, want %q, no retry", msg, c, r, want)
		}
	}
}

// DashScope's per-second / per-minute throttling and concurrency limits clear in
// seconds to minutes: still retried.
func TestClassifyDashScopeTransientStays(t *testing.T) {
	for msg, want := range map[string]string{
		apiErr("429", "rate_limit_error", "concurrency allocated quota exceeded"):                                   "rate_limit",
		dashErr("429", "Throttling.AllocationQuota", "Allocated quota exceeded, please increase your quota limit."): "rate_limit",
		dashErr("429", "Throttling.RateQuota", "Requests rate limit exceeded, please try again later."):             "rate_limit",
		dashErr("429", "Throttling.Concurrency", "Too many concurrent requests."):                                   "rate_limit",
		dashErr("429", "throttling.data_inspection", "Output inspection rate limit exceeded."):                      "rate_limit",
		"All models are temporarily rate-limited. Please try again in a few minutes.: exit status 1":                "rate_limit",
		dashErr("500", "internal_error.data_inspection", "Internal error during data inspection."):                  "server_error",
	} {
		if c, r := Classify(msg); c != want || !r {
			t.Errorf("Classify(%.90q) = %q retry=%v, want %q, retry", msg, c, r, want)
		}
	}
}
