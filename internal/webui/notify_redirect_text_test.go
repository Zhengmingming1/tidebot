package webui

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"testing"

	"github.com/Zhengmingming1/tidebot/internal/notify"
)

func TestNotifyRedirectErrorsTranslated(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not installed")
	}
	cross := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Location", "https://other.example/final")
		w.WriteHeader(http.StatusTemporaryRedirect)
	}))
	defer cross.Close()
	loop := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Location", "/again")
		w.WriteHeader(http.StatusTemporaryRedirect)
	}))
	defer loop.Close()

	s := &notify.Service{HTTP: &http.Client{}}
	cases := [][2]string{{"request failed", ""}, {"notify: url_bad", "nt.err.url_bad"}}
	for _, tc := range []struct{ url, key string }{
		{cross.URL, "nt.err.redirect_origin"},
		{loop.URL, "nt.err.redirect_limit"},
	} {
		err := s.Send(context.Background(), notify.Channel{Kind: "webhook", Config: map[string]string{"url": tc.url}}, notify.Message{Title: "test"})
		if err == nil {
			t.Fatal("refused redirect returned no error")
		}
		cases = append(cases, [2]string{err.Error(), tc.key})
	}
	invalid := s.Send(context.Background(), notify.Channel{Kind: "webhook", Config: map[string]string{"url": "https://example.com/demo-secret%ZZ"}}, notify.Message{Title: "test"})
	if invalid == nil {
		t.Fatal("invalid notification address returned no error")
	}
	cases = append(cases, [2]string{invalid.Error(), "nt.err.invalid_request"})
	casesJSON, _ := json.Marshal(cases)
	for _, lang := range []string{"zh-CN", "en"} {
		b, err := os.ReadFile("static/i18n/" + lang + ".json")
		if err != nil {
			t.Fatal(err)
		}
		var all map[string]string
		if err := json.Unmarshal(b, &all); err != nil {
			t.Fatal(err)
		}
		dict := map[string]string{}
		for _, c := range cases {
			if c[1] != "" {
				if all[c[1]] == "" {
					t.Fatalf("%s lacks %s", lang, c[1])
				}
				dict[c[1]] = all[c[1]]
			}
		}
		dictJSON, _ := json.Marshal(dict)
		for _, path := range []string{"src/settings-security.js", "static/app.js"} {
			b, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			src := strings.ReplaceAll(string(b), "\r\n", "\n")
			a := strings.Index(src, "function ntErr(e)")
			end := strings.Index(src, "function ntGroupsText(c)")
			if a < 0 || end <= a {
				t.Fatalf("%s: ntErr not found", path)
			}
			script := "var dict=" + string(dictJSON) + ";var cases=" + string(casesJSON) + ";\n" +
				"function T(k){return dict[k]!==undefined?dict[k]:k;}\n" + src[a:end] + "\n" +
				"cases.forEach(function(c){var want=c[1]?dict[c[1]]:c[0];if(ntErr({message:c[0]})!==want){console.error('unexpected translation for '+c[0]);process.exit(1);}});\n" +
				"if(ntErr(null)!=='')process.exit(1);\n"
			cmd := exec.Command(node, "-")
			cmd.Stdin = strings.NewReader(script)
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("%s %s: %v\n%s", lang, path, err, out)
			}
		}
	}
}
