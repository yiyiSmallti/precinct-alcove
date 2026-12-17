package app

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"testing"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/board"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/bots"
	alrt "github.com/yiyiSmallti/precinct-alcove/internal/runtime"
)

// A child of the test binary acts as an offline runtime. Echo the actual
// initialize route as the assistant answer and supply one usage sample.
func TestAutomationChild(t *testing.T) {
	if os.Getenv("ALCOVE_AUTOMATION_CHILD") != "yes" {
		return
	}
	in := bufio.NewScanner(os.Stdin)
	var route string
	for in.Scan() {
		var msg struct {
			ID     json.RawMessage
			Method string
			Params struct{ SessionID, Model string }
		}
		if json.Unmarshal(in.Bytes(), &msg) != nil || len(msg.ID) == 0 {
			continue
		}
		var result any
		switch msg.Method {
		case "initialize":
			route = msg.Params.Model
			result = map[string]any{"serverInfo": map[string]string{"name": "auto", "version": "1"}}
		case "session/prompt":
			result = map[string]any{"messageId": "m1", "running": true}
			fmt.Printf(`{"jsonrpc":"2.0","method":"session.event","params":{"sessionId":%q,"event":{"type":"assistant/message","seq":1,"data":{"turn":1,"step":1,"message":{"content":[{"type":"text","text":%q}]},"usage":{"inputTokens":7,"outputTokens":9}}}}}`+"\n", msg.Params.SessionID, route)
			fmt.Printf(`{"jsonrpc":"2.0","method":"session.event","params":{"sessionId":%q,"event":{"type":"turn/end","seq":2,"data":{"reason":{"kind":"completed"}}}}}`+"\n", msg.Params.SessionID)
		}
		_ = json.NewEncoder(os.Stdout).Encode(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": result})
		if msg.Method == "shutdown" {
			os.Exit(0)
		}
	}
	os.Exit(0)
}

func TestAutomationExecutorModelUsage(t *testing.T) {
	a, _ := autoTestApp(t)
	if err := a.Bridge.Start(t.Context(), "auto-"+a.Identity.ID[:8]); err != nil {
		t.Fatal(err)
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if err = a.Runtimes.RegisterProvider(alrt.ProviderSpec{Kind: "autotest", Title: "测试执行者", Plugin: "@precinct/test", Command: exe, Args: []string{"-test.run=^TestAutomationChild$"}, Env: []string{"ALCOVE_AUTOMATION_CHILD=yes"}}); err != nil {
		t.Fatal(err)
	}
	w, err := a.Workspaces.Create("工作区", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	cr, err := a.Creds.Add("测试服务", "deepseek-official", "http://127.0.0.1:9", "sk-test", "deepseek-v4-flash")
	if err != nil {
		t.Fatal(err)
	}
	const model = "deepseek-v4-pro"
	if err = a.Creds.SetModels(cr.ID, []string{cr.Model, model}); err != nil {
		t.Fatal(err)
	}
	if err = a.Creds.SetEfforts(cr.ID, model, []string{"high"}, false); err != nil {
		t.Fatal(err)
	}
	c, err := a.TryAutomation(context.Background(), AutomationInput{Bot: bots.IndexID, Prompt: "从测试运行时读取模型", Workspace: w.ID, Options: AutomationOptions{Runtime: "autotest", Credential: cr.ID, Model: model, Effort: "high"}})
	if err != nil {
		t.Fatal(err)
	}
	awaitAuto(t, func() bool { out, _ := a.Board.Get(c.ID); return board.Terminal(out.State) })
	out, _ := a.Board.Get(c.ID)
	row := automationRun(out)
	if !row.OK || row.Tokens != 16 || row.Remark != model {
		t.Fatalf("run %+v", row)
	}
	if task, ok := a.Tasks.Get(w.ID, row.Session); !ok || task.Runtime != "autotest" {
		t.Fatal("missing task", task)
	}
	saved, _ := a.Creds.Get(cr.ID)
	if saved.Model != cr.Model {
		t.Fatalf("overwrote default %q", saved.Model)
	}
}
