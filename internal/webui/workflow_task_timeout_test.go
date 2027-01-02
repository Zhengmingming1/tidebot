package webui

import (
	"encoding/json"
	"os"
	"os/exec"
	"strings"
	"testing"

	"github.com/Zhengmingming1/tidebot/internal/workflow"
)

func TestWorkflowTaskTimeoutTranslated(t *testing.T) {
	view := workflowRunView(workflow.Run{Status: "failed", Error: "task timeout (30 min)", Nodes: []workflow.NodeRun{
		{NodeID: "a", Status: "canceled", Error: "task timeout (30 min)"},
	}}, nil)
	for _, info := range []*errInfo{view.ErrorInfo, view.Nodes[0].ErrorInfo} {
		if info == nil || info.Code != "wf_task_timeout" || info.Params["minutes"] != "30" {
			b, _ := json.Marshal(info)
			t.Fatalf("timeout info %s", b)
		}
	}
	for msg, want := range map[string]string{
		"workflow timeout":         "wf_deadline",
		"workflow stopped by user": "wf_stopped",
		"context canceled":         "wf_canceled",
	} {
		if info := explainError(msg); info == nil || info.Code != want {
			t.Errorf("%q -> %+v, want %s", msg, info, want)
		}
	}
	for _, msg := range []string{"task timeout (many min)", "provider said task timeout (30 min)"} {
		if info := explainError(msg); info != nil && info.Code == "wf_task_timeout" {
			t.Errorf("unrelated %q matched", msg)
		}
	}

	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not installed")
	}
	bundle, err := os.ReadFile("static/app.js")
	if err != nil {
		t.Fatal(err)
	}
	info, _ := json.Marshal(view.ErrorInfo)
	for _, lang := range []string{"zh-CN", "en"} {
		b, err := os.ReadFile("static/i18n/" + lang + ".json")
		if err != nil {
			t.Fatal(err)
		}
		var d map[string]string
		if err := json.Unmarshal(b, &d); err != nil {
			t.Fatal(err)
		}
		dict, _ := json.Marshal(map[string]string{"wfe.wf_task_timeout": d["wfe.wf_task_timeout"]})
		for name, src := range map[string]string{"source": liveSrc(t), "bundle": string(bundle)} {
			src = strings.ReplaceAll(src, "\r\n", "\n")
			a := strings.Index(src, "function T(")
			z := strings.Index(src, "function depText(")
			if a < 0 || z <= a {
				t.Fatalf("%s: translation functions not found", name)
			}
			newline := string([]byte{10})
			script := "var state = {dict: " + string(dict) + "};" + newline + src[a:z] + newline +
				"process.stdout.write(errInfoText(" + string(info) + ", 'task timeout (30 min)'));"
			cmd := exec.Command(node, "-")
			cmd.Stdin = strings.NewReader(script)
			out, err := cmd.CombinedOutput()
			if err != nil {
				t.Fatalf("%s %s: %v\n%s", lang, name, err, out)
			}
			want := strings.ReplaceAll(d["wfe.wf_task_timeout"], "{minutes}", "30")
			if d["wfe.wf_task_timeout"] == "" || string(out) != want {
				t.Errorf("%s %s: got %q, want %q", lang, name, out, want)
			}
		}
	}
}
