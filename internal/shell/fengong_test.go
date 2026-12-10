package shell

// The task page's 分工 rail: the subagents a task started, one card each,
// under the executor that started them, with the count of how they are doing
// and the task's pull request at their foot.
// Failure modes, written before the code:
//   - a task that started subagents shows no rail, so which one waits and
//     which one runs is only in the conversation, scrolled away;
//   - the rail counts a subagent that finished as still at work, or loses one
//     that was stopped;
//   - a card says nothing about where its subagent runs;
//   - clicking the conversation's subagent line opens nothing on the rail, or
//     opens it without bringing the card into view;
//   - a card's task and answer open nowhere, the rail only saying what it is
//     doing now.

import (
	"encoding/json"
	"fmt"
	"math"
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/credentials"
	alrt "github.com/yiyiSmallti/precinct-alcove/internal/runtime"
)

// taskWithSubagents opens page's task with the given subagent calls: each
// starts, runs a step, and (for ok) answers.
func taskWithSubagents(t *testing.T, s *Shell, v *wsView, sid string, calls []struct{ child, task string }, okLast bool) {
	t.Helper()
	r := &ev{sid: sid}
	r.status(s, "running")
	r.user(s, "把这件事拆开做")
	openPage(s, v, sid)
	for i, c := range calls {
		agent := func(method, extra string) {
			s.OnEvent("rt1", alrt.Event{Method: method, Params: json.RawMessage(
				fmt.Sprintf(`{"parentSessionId":%q,"childSessionId":%q%s}`, sid, c.child, extra))})
		}
		agent("subagent.started", "")
		args, _ := json.Marshal(map[string]string{
			"description": "子代理 " + c.child,
			"prompt":      c.task + "\n这是交给它的完整任务。",
		})
		r.tool(s, fmt.Sprintf("c%d", i+1), "subagent", string(args), "started subagent "+c.child, true)
		(&ev{sid: c.child}).tool(s, "t1", "read", `{"file_path":"data.csv"}`, "ok", true)
		if okLast && i == len(calls)-1 {
			agent("subagent.finished", `,"status":"ok","lastAssistantMessage":[{"type":"text","text":"做好了一份。"}]`)
		}
	}
}

// TestTaskShowsItsDivisionOfWork: a task whose subagents run, finish and run
// shows the 分工 rail, its counts and its cards; a click on a card opens the
// task it was given in full.
func TestTaskShowsItsDivisionOfWork(t *testing.T) {
	s, tt := newShell(t)
	tt.SetSize(1280, 900)
	// The window knows a model, as the composer's picker would name it.
	s.creds = []credentials.Credential{{ID: "c1", Label: "DeepSeek", Provider: "deepseek-official", Model: "deepseek-v4-pro"}}
	v := taskPage(t, s, t.TempDir())
	taskWithSubagents(t, s, v, "chat-fg", []struct{ child, task string }{
		{"sub-a", "改 build.sh 的路径解析"},
		{"sub-b", "写更新说明"},
		{"sub-c", "在 Linux 上验证构建"},
	}, true)
	until(t, tt, s, func() bool {
		tk := v.tasks["chat-fg"]
		return tk != nil && len(subagents(tk)) == 3
	})
	tt.Frame()
	// The 分工 panel of the column, from the menu.
	if err := tt.Click("分工"); err != nil {
		t.Fatalf("the column's menu has no 分工: %v; texts: %v", err, tt.Texts())
	}
	tt.Frame()

	// The card names the device the task runs on, from the same place the
	// rail takes it, and the model the window knows.
	for _, want := range []string{"分工", "2 在跑 · 0 等你 · 1 完成",
		"改 build.sh 的路径解析", "写更新说明", "在 Linux 上验证构建",
		s.localDeviceName() + " · deepseek-v4-pro"} {
		if !tt.HasText(want) {
			t.Fatalf("%q is not on the rail; texts: %v", want, tt.Texts())
		}
	}

	// Every card takes the rail's width: one narrower than the others would
	// leave its edge (and the turn into it) off the line.
	titles := []string{"改 build.sh 的路径解析", "写更新说明", "在 Linux 上验证构建"}
	var first ui.Rect
	for i, title := range titles {
		r, ok := tt.Find(title)
		if !ok {
			t.Fatalf("no card shows %q", title)
		}
		if i == 0 {
			first = r
			continue
		}
		if math.Abs(float64(r.W-first.W)) > 0.5 || math.Abs(float64(r.X-first.X)) > 0.5 {
			t.Fatalf("card %q is %.1f wide at %.1f, want %.1f wide at %.1f",
				title, r.W, r.X, first.W, first.X)
		}
	}

	// The card's prompt's second line is the rail's alone: the conversation's
	// line says the description.
	if tt.HasText("这是交给它的完整任务。") {
		t.Fatal("a closed card shows its whole prompt")
	}
	if err := tt.Click("改 build.sh 的路径解析"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("这是交给它的完整任务。") {
		t.Fatalf("the card did not open; texts: %v", tt.Texts())
	}
}

// TestConversationLineOpensItsCard: clicking a subagent's line in the
// conversation opens its card on the rail, and the card comes into view, so
// the full task is readable where the rail is.
func TestConversationLineOpensItsCard(t *testing.T) {
	s, tt := newShell(t)
	tt.SetSize(1280, 900)
	v := taskPage(t, s, t.TempDir())
	taskWithSubagents(t, s, v, "chat-line", []struct{ child, task string }{
		{"sub-a", "改 build.sh 的路径解析"},
		{"sub-b", "写更新说明"},
	}, true)
	until(t, tt, s, func() bool {
		tk := v.tasks["chat-line"]
		return tk != nil && len(subagents(tk)) == 2
	})
	tt.Frame()
	// The turn is over: its calls are one line, which opens into the
	// subagents' own lines; a click on one opens its card in full.
	s.OnEvent("rt1", alrt.Event{Method: "session.status", Params: json.RawMessage(`{"sessionId":"chat-line","status":"idle"}`)})
	tt.Frame()
	clickLine(t, tt, "派了 2 个子代理")
	tt.Frame()

	// The conversation line says the call's description; clicking it opens
	// the card, whose task is the prompt, in full under it.
	if err := tt.Click("子代理 sub-a"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("这是交给它的完整任务。") {
		t.Fatalf("the line did not open its card; texts: %v", tt.Texts())
	}
}

// TestTaskWithoutSubagentsKeepsItsLayout: a task that started no subagent has
// no 分工 rail, and the conversation takes the page.
func TestTaskWithoutSubagentsKeepsItsLayout(t *testing.T) {
	s, tt := newShell(t)
	tt.SetSize(1280, 900)
	v := taskPage(t, s, t.TempDir())
	r := &ev{sid: "chat-plain"}
	r.status(s, "running")
	r.user(s, "改问候")
	openPage(s, v, "chat-plain")
	r.tool(s, "c1", "bash", `{"command":"ls"}`, "README.md", true)
	tt.Frame()
	if tt.HasText("分工") {
		t.Fatalf("a rail for a task that started no subagent; texts: %v", tt.Texts())
	}
}

// TestNarrowWindowCoversThePageWithTheColumn: a window without room for two
// columns has the column cover the page; Escape folds it away.
func TestNarrowWindowCoversThePageWithTheColumn(t *testing.T) {
	s, tt := newShell(t)
	tt.SetSize(1000, 860)
	v := taskPage(t, s, t.TempDir())
	taskWithSubagents(t, s, v, "chat-narrow", []struct{ child, task string }{
		{"sub-a", "改 build.sh 的路径解析"},
		{"sub-b", "写更新说明"},
	}, true)
	until(t, tt, s, func() bool {
		tk := v.tasks["chat-narrow"]
		return tk != nil && len(subagents(tk)) == 2
	})
	tt.Frame()
	if tt.HasText("写更新说明") {
		t.Fatalf("the panel shows beside a narrow conversation; texts: %v", tt.Texts())
	}
	// The column is asked for: it covers the page with its menu.
	if err := tt.Click("显示右栏"); err != nil {
		t.Fatalf("no way to show the column: %v; texts: %v", err, tt.Texts())
	}
	tt.Frame()
	if err := tt.Click("分工"); err != nil {
		t.Fatalf("the column's menu has no 分工: %v; texts: %v", err, tt.Texts())
	}
	tt.Frame()
	if !tt.HasText("写更新说明") {
		t.Fatalf("the column did not open over the page; texts: %v", tt.Texts())
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if tt.HasText("写更新说明") {
		t.Fatalf("Escape did not fold the column away; texts: %v", tt.Texts())
	}
}
