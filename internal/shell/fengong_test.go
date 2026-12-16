package shell

import (
	"encoding/json"
	"fmt"
	"strings"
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

// A parent can finish its own work while two children still run.
func TestTaskShowsItsDivisionOfWork(t *testing.T) {
	s, tt := newShell(t)
	tt.SetSize(1120, 900)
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
	// Their progress stays visible without opening a completed step fold.
	s.OnEvent("rt1", alrt.Event{Method: "session.status", Params: json.RawMessage(`{"sessionId":"chat-fg","status":"idle"}`)})
	tt.Frame()
	// The turn is not over while its children run: its work stays open.
	for _, want := range []string{"派了 3 个子代理", "进行中 2 · 已完成 1", "1 步 · 读取文件 data.csv", "1 步 · 做好了一份。"} {
		if !tt.HasText(want) {
			t.Fatalf("missing %q after parent stopped: %v", want, tt.Texts())
		}
	}
	// A click on one opens its card, with the task it was given in full.
	if err := tt.Click("子代理 sub-a"); err != nil {
		t.Fatalf("no 子代理 sub-a line: %v; texts: %v", err, tt.Texts())
	}
	tt.Frame()
	if !tt.HasText("这是交给它的完整任务。") {
		t.Fatalf("the card did not open; texts: %v", tt.Texts())
	}
}

func TestConversationLineOpensItsCard(t *testing.T) {
	s, tt := newShell(t)
	tt.SetSize(1120, 900)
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
	finishChild(s, "chat-line", "sub-a", "ok", "构建路径已修复。")
	s.OnEvent("rt1", alrt.Event{Method: "session.status", Params: json.RawMessage(`{"sessionId":"chat-line","status":"idle"}`)})
	tt.Frame()
	// The turn is over: its work folds under one line over its answer.
	clickLine(t, tt, "共 2 步")
	tt.Frame()
	if !tt.HasText("已完成 2") || tt.HasText("子代理 sub-a") {
		t.Fatalf("finished group did not fold: %v", tt.Texts())
	}
	clickLine(t, tt, "派了 2 个子代理")
	tt.Frame()

	// The conversation line says the call's description; clicking it opens
	// the card, whose task is the prompt, in full under it.
	if err := tt.Click("子代理 sub-a"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("这是交给它的完整任务。") || !hasExact(tt, "构建路径已修复。") {
		t.Fatalf("the line did not open its card; texts: %v", tt.Texts())
	}
}

// TestTaskWithoutSubagentsKeepsItsLayout: a task that started no subagent has
// no 分工 rail, and the conversation takes the page.
func TestTaskWithoutSubagentsKeepsItsLayout(t *testing.T) {
	s, tt := newShell(t)
	tt.SetSize(1120, 900)
	v := taskPage(t, s, t.TempDir())
	r := &ev{sid: "chat-plain"}
	r.status(s, "running")
	r.user(s, "改问候")
	openPage(s, v, "chat-plain")
	r.tool(s, "c1", "bash", `{"command":"ls"}`, "README.md", true)
	tt.Frame()
	if tt.HasText("分工") || tt.HasText("子代理") {
		t.Fatalf("a rail for a task that started no subagent; texts: %v", tt.Texts())
	}
}

// TestNarrowWindowCoversThePageWithTheColumn: a window without room for two
// columns has the column cover the page; Escape folds it away.
func TestNarrowWindowCoversThePageWithTheColumn(t *testing.T) {
	s, tt := newShell(t)
	tt.SetSize(760, 860)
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
	// The column is asked for: it covers the page, its strip of tabs over it.
	if err := tt.Click("显示右栏"); err != nil {
		t.Fatalf("no way to show the column: %v; texts: %v", err, tt.Texts())
	}
	until(t, tt, s, func() bool { return tt.HasText("文件夹是空的。") })
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if tt.HasText("文件夹是空的。") {
		t.Fatalf("Escape did not fold the column away; texts: %v", tt.Texts())
	}
	// And the switch brings it back.
	if err := tt.Click("显示右栏"); err != nil {
		t.Fatalf("the column does not come back: %v; texts: %v", err, tt.Texts())
	}
}

func finishChild(s *Shell, sid, child, status, text string) {
	s.OnEvent("rt1", alrt.Event{Method: "subagent.finished", Params: json.RawMessage(
		fmt.Sprintf(`{"parentSessionId":%q,"childSessionId":%q,"status":%q,"lastAssistantMessage":[{"type":"text","text":%q}]}`, sid, child, status, text))})
}

func TestSubagentsAcrossStepGroups(t *testing.T) {
	s, tt := newShell(t)
	tt.SetSize(1120, 810)
	v := taskPage(t, s, t.TempDir())
	r := &ev{sid: "chat-team"}
	r.status(s, "running")
	r.user(s, "帮我核对季度报表，检查一下有没有漏记的退款。")
	openPage(s, v, r.sid)
	r.say(s, 1, 1, "我会分月核对原始流水，同时检查汇总公式。")
	for i, title := range []string{"核对七月退款", "核对八月退款", "核对九月退款", "复查汇总公式"} {
		if i == 2 {
			r.say(s, 1, 2, "七月和八月的流水已经找到，接下来检查九月和汇总表。")
		}
		id := fmt.Sprintf("child-%d", i)
		r.tool(s, id, "subagent", fmt.Sprintf(`{"prompt":%q}`, title+"\n逐笔对照银行流水和订单号，列出差额。"), "started subagent "+id, true)
		(&ev{sid: id}).tool(s, "read", "read", fmt.Sprintf(`{"file_path":"data/%02d.csv"}`, i+7), "ok", true)
	}
	finishChild(s, r.sid, "child-1", "ok", "发现 3 笔退款，合计 4,820 元，均已入账。")
	finishChild(s, r.sid, "child-2", "error", "缺少九月的银行流水。")
	finishChild(s, r.sid, "child-3", "stopped", "")
	for i := 0; i < 5; i++ {
		r.tool(s, fmt.Sprintf("read-%d", i), "read", fmt.Sprintf(`{"path":"report-%d.csv"}`, i), "ok", true)
	}
	tt.Frame()
	for _, want := range []string{"派了 4 个子代理", "出错 1 · 进行中 1 · 已停止 1 · 已完成 1", "核对七月退款", "核对八月退款", "核对九月退款", "复查汇总公式", "report-4.csv"} {
		if !tt.HasText(want) {
			t.Fatalf("missing %q: %v", want, tt.Texts())
		}
	}
	if tt.HasText(`{"prompt"`) || hasExact(tt, "report-0.csv") {
		t.Fatalf("raw prompt or ordinary calls escaped the fold: %v", tt.Texts())
	}
	timelineShot(t, tt, "agents")
	tt.SetSize(760, 860)
	tt.Frame()
	timelineShot(t, tt, "agents-narrow")
	if err := tt.Click("核对七月退款"); err != nil {
		t.Fatal(err)
	}
	answer := strings.Repeat("核对无误。", 350) + "最后一笔已核实。"
	finishChild(s, r.sid, "child-0", "ok", answer)
	r.say(s, 1, 3, "汇总表已更新。")
	r.status(s, "idle")
	tt.Frame()
	if !tt.HasText("共 9 步") || !tt.HasText("交给子代理的任务") || !tt.HasText("展开全文") || tt.HasText("最后一笔已核实。") {
		t.Fatalf("lost open detail, wrong total or unclipped preview: %v", tt.Texts())
	}
	timelineShot(t, tt, "agents-preview")

	if err := tt.Click("展开全文"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("最后一笔已核实。") {
		t.Fatal("cannot read the end of the answer")
	}
	if rect, ok := tt.Find("收起全文"); !ok || rect.H <= 0 {
		t.Fatal("expanding a long answer scrolled its control out of view")
	}
}

func TestSingleSubagentHistory(t *testing.T) {
	s, tt := newShell(t)
	v := taskPage(t, s, t.TempDir())
	r := &ev{sid: "chat-agent-history"}
	r.status(s, "running")
	r.user(s, "检查测试")
	openPage(s, v, r.sid)
	r.tool(s, "a", "Agent", `{"description":"检查测试覆盖率","prompt":"检查遗漏的测试用例。"}`, "started subagent first", true)
	finishChild(s, r.sid, "first", "ok", "没有遗漏。")
	r.say(s, 1, 1, "检查结束。")
	r.status(s, "idle")
	tt.Frame()
	clickLine(t, tt, "共 1 步")
	tt.Frame()
	if !tt.HasText("子代理 · 检查测试覆盖率") || tt.HasText("没有遗漏。") {
		t.Fatalf("folded history lost the assignment or leaked its reply: %v", tt.Texts())
	}
	clickLine(t, tt, "子代理 · 检查测试覆盖率")
	tt.Frame()
	if !hasExact(tt, "检查测试覆盖率") || timelineY(t, tt, "检查测试覆盖率") >= timelineY(t, tt, "检查结束。") {
		t.Fatalf("expand all did not restore the agent above the reply: %v", tt.Texts())
	}
	r.status(s, "running")
	r.user(s, "再跑一次")
	r.tool(s, "b", "subagent", `{"prompt":"重跑测试"}`, "started subagent second", true)
	finishChild(s, r.sid, "second", "error", "构建失败。")
	r.status(s, "idle")
	tt.Frame()
	if !hasExact(tt, "检查测试覆盖率") || !hasExact(tt, "重跑测试") || !tt.HasText("构建失败。") || tt.HasText("派了 2 个子代理") {
		t.Fatalf("turns merged or failure folded: %v", tt.Texts())
	}
}
