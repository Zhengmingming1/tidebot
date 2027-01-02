package webui

import (
	"encoding/json"
	"os"
	"os/exec"
	"strings"
	"testing"

	"github.com/Zhengmingming1/tidebot/internal/workflow"
)

func TestWorkflowCallerCancelTranslated(t *testing.T) {
	msg := "workflow canceled by caller"
	view := workflowRunView(workflow.Run{Status: "canceled", Error: msg, Nodes: []workflow.NodeRun{
		{NodeID: "a", Status: "canceled", Error: msg},
	}}, nil)
	for _, info := range []*errInfo{view.ErrorInfo, view.Nodes[0].ErrorInfo} {
		if info == nil || info.Code != "wf_caller_canceled" {
			b, _ := json.Marshal(info)
			t.Fatalf("caller cancel info %s", b)
		}
	}
	for text, want := range map[string]string{
		"workflow stopped by user":                  "wf_stopped",
		"context canceled":                          "wf_canceled",
		"workflow interrupted by shutdown":          "wf_interrupted",
		"run canceled: workflow canceled by caller": "run_canceled",
		"run canceled: workflow stopped by user":    "run_canceled",
	} {
		if info := explainError(text); info == nil || info.Code != want {
			t.Errorf("%q -> %+v, want %s", text, info, want)
		}
	}
	if info := explainError("node a: " + msg); info == nil {
		t.Error("wrapped caller cancel has no explanation")
	} else if info.Cause == nil || info.Cause.Code != "wf_caller_canceled" {
		b, _ := json.Marshal(info)
		t.Errorf("wrapped caller cancel %s", b)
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
	for lang, want := range map[string]string{
		"zh-CN": "发起这次运行的调用已取消，工作流已停止。",
		"en":    "The call that started this run was canceled, so the workflow stopped.",
	} {
		b, err := os.ReadFile("static/i18n/" + lang + ".json")
		if err != nil {
			t.Fatal(err)
		}
		var d map[string]string
		if err := json.Unmarshal(b, &d); err != nil {
			t.Fatal(err)
		}
		dict, _ := json.Marshal(map[string]string{"wfe.wf_caller_canceled": d["wfe.wf_caller_canceled"]})
		for name, src := range map[string]string{"source": liveSrc(t), "bundle": string(bundle)} {
			src = strings.ReplaceAll(src, "\r\n", "\n")
			a := strings.Index(src, "function T(")
			z := strings.Index(src, "function depText(")
			if a < 0 || z <= a {
				t.Fatalf("%s: translation functions not found", name)
			}
			newline := string([]byte{10})
			script := "var state = {dict: " + string(dict) + "};" + newline + src[a:z] + newline +
				"process.stdout.write(errInfoText(" + string(info) + ", '" + msg + "'));"
			cmd := exec.Command(node, "-")
			cmd.Stdin = strings.NewReader(script)
			out, err := cmd.CombinedOutput()
			if err != nil {
				t.Fatalf("%s %s: %v\n%s", lang, name, err, out)
			}
			if string(out) != want {
				t.Errorf("%s %s: got %q, want %q", lang, name, out, want)
			}
		}
	}
}
