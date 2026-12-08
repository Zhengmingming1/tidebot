package app

import (
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/Zhengmingming1/tidebot/internal/i18n"
	"github.com/Zhengmingming1/tidebot/internal/policy"
)

// A breaker pause notice used to carry the bare failure class as its body: chat
// channels, email and the tray read "rate_limit" or "unknown". The body now names the
// class in the configured language and says how to resume; the WebUI keeps the class in
// params and words it itself.
func TestBreakerNoticeNamesClass(t *testing.T) {
	a := &App{}
	defer i18n.SetLang("en")
	cases := map[string]map[string]string{
		"en":    {"rate_limit": "rate limited", "unknown": "other error", "authentication_failed": "authentication failed", "made_up": "other error"},
		"zh-CN": {"rate_limit": "请求过于频繁", "unknown": "其他错误", "network": "网络或超时", "made_up": "其他错误"},
	}
	for lang, want := range cases {
		i18n.SetLang(lang)
		for class, words := range want {
			m, ok := a.EventToMessage(Event{Kind: EventBreakerTripped, TaskID: "task_1", TaskName: "Nightly", Detail: class})
			if !ok || m.Key != "breaker_tripped" || m.Params["detail"] != class {
				t.Fatalf("%s %s: %+v", lang, class, m)
			}
			if !strings.Contains(m.Body, words) || strings.Contains(m.Body, class) || strings.Contains(m.Body, "%!") {
				t.Errorf("%s %s: body %q", lang, class, m.Body)
			}
		}
	}
}

// Every class policy.Classify can return has words here, matching the WebUI's pz.cls.* set.
func TestBreakerClassWordsCoverClassify(t *testing.T) {
	defer i18n.SetLang("en")
	samples := []string{"budget", "authentication", "billing", "invalid_request", "blocked by guard", "acceptance",
		"rate_limit", "overloaded", "server_error", "connection", "exit status 1", "skill not found", "context budget", "workflow timeout", "usage limit reached", "Prompt is too long", "???"}
	for _, lang := range i18n.Supported {
		d, err := i18n.Load(lang)
		if err != nil {
			t.Fatal(err)
		}
		for _, s := range samples {
			c, _ := policy.Classify(s)
			if d["notify.cls."+c] == "" {
				t.Errorf("%s: no words for class %q", lang, c)
			}
		}
		raw, err := os.ReadFile("../webui/static/i18n/" + lang + ".json")
		if err != nil {
			t.Fatal(err)
		}
		var web map[string]string
		if err := json.Unmarshal(raw, &web); err != nil {
			t.Fatal(err)
		}
		for k := range web {
			if c, ok := strings.CutPrefix(k, "pz.cls."); ok && d["notify.cls."+c] == "" {
				t.Errorf("%s: WebUI words class %q, notices don't", lang, c)
			}
		}
		if b := web["ntf.breaker_tripped.b"]; !strings.Contains(b, "{c}") || strings.Contains(b, "{detail}") {
			t.Errorf("%s: WebUI breaker body %q", lang, b)
		}
	}
}
