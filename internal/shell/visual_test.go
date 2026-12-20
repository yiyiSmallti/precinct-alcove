package shell

import (
	"strings"
	"testing"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/runtime/events"
)

func TestReplyFigure(t *testing.T) {
	for _, tc := range []struct{ lang, code, kind string }{
		{"chart", `{"type":"bar","labels":["一","二"],"values":[-2,1]}`, "bar"},
		{"chart", `{"type":"line","labels":["一"],"values":[0]}`, "line"},
		{"mermaid", "pie showData title 去向\n\"书籍\": 3\n\"电影\": 2", "pie"},
		{"mermaid", "graph LR; A[开始] --> B{通过}; B -->|是| C; B -->|否| A", "flow"},
		{"mermaid", "flowchart TD\nA --> B --> C\nB --> D", "flow"},
		{"mermaid", "graph LR;A --> B;click B alert", ""},
		{"mermaid", "pie\n\"缺失\": 0", ""},
		{"chart", `{"type":"pie","values":[-1],"labels":["负"]}`, ""},
		{"chart", `{"type":"bar","values":[null],"labels":["缺"]}`, ""},
		{"chart", `{"type":"bar","values":[2],"labels":[]}`, ""},
		{"mermaid", "flowchart TD;" + strings.Repeat("A-->B;", 49), ""},
	} {
		f := parseFigure(tc.lang, tc.code)
		if f == nil && tc.kind != "" || f != nil && f.Type != tc.kind {
			t.Errorf("figure %s: %+v", tc.code, f)
		}
	}
	doc := previewDocument(`"></iframe><script>alert(1)</script>`)
	if strings.Contains(doc, "<script>") || !strings.Contains(doc, `sandbox="allow-scripts"`) || !strings.Contains(doc, "default-src 'none'") {
		t.Error(doc)
	}
}

func TestVisualConversation(t *testing.T) {
	s, tt := newShell(t)
	tt.SetSize(1520, 1140)
	v := taskPage(t, s, t.TempDir())
	r := &ev{sid: "chat-figure"}
	r.status(s, "running")
	r.user(s, "按周对比访问量，画出发布流程。")
	openPage(s, v, r.sid)
	r.tool(s, "read", "read", `{"file_path":"统计.csv"}`, "ok", true)
	r.say(s, 1, 1, "最近四周的访问量稳步增长。\n\n```chart\n{\"type\":\"bar\",\"title\":\"每周访问量\",\"labels\":[\"第一周\",\"第二周\",\"第三周\",\"第四周\"],\"values\":[120,145,160,215]}\n```\n\n```mermaid\nflowchart TD\nA[提交] --> B{测试}\nB -->|通过| C[发布]\nB -->|失败| D[修复]\n```\n\n```html\n<button>示例</button>\n```")
	r.status(s, "idle")
	tt.Frame()
	timelineShot(t, tt, "figures")
	for _, label := range []string{"每周访问量", "第一周", "流程图", "通过", "发布", "预览 HTML", "完成 1/1 步"} {
		if !tt.HasText(label) {
			t.Errorf("missing %q: %v", label, tt.Texts())
		}
	}
	if err := tt.Click("查看源码"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("查看图形") {
		t.Fatal(tt.Texts())
	}
	if err := tt.Click("查看图形"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if tt.HasText("查看图形") {
		t.Fatal("figure stayed in source mode")
	}
	for _, label := range []string{"第二周 · 145", "切换为折线图", "节点 测试", "筛选已完成"} {
		boardClick(t, tt, label)
		tt.Frame()
	}
	for _, label := range []string{"+25", "测试 → 通过 → 发布", "收起步骤"} {
		if !tt.HasText(label) {
			t.Fatalf("missing %q: %v", label, tt.Texts())
		}
	}
	timelineShot(t, tt, "selected")
	tk := v.tasks[r.sid]
	setDraft(&tk.input, "继续分析")
	tt.Frame()
	if err := tt.Click("追问"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !strings.HasPrefix(tk.input, "继续分析\n\n") || !strings.Contains(tk.input, "「第二周」（145）") {
		t.Fatalf("unexpected draft %q", tk.input)
	}
	setDraft(&tk.input, "")
	tt.Frame()
	boardClick(t, tt, "切换为占比图")
	tt.Frame()
	boardClick(t, tt, "选择占比 第一周")
	tt.Frame()
	if !tt.HasText("120") {
		t.Fatal(tt.Texts())
	}
	timelineShot(t, tt, "donut")
	boardClick(t, tt, "切换为柱状图")
	v.current = ""
	tt.Frame()
	if err := tt.Click("显示概览"); err != nil {
		t.Fatal(err, tt.Texts())
	}
	tt.Frame()
	if !tt.HasText("近 7 天") {
		t.Fatal(tt.Texts())
	}
	boardClick(t, tt, "筛选今天")
	tt.Frame()
	if !tt.HasText("清除筛选") {
		t.Fatal(tt.Texts())
	}
	timelineShot(t, tt, "project-activity")
	boardClick(t, tt, "清除筛选")
	boardClick(t, tt, "筛选"+taskGroups[groupOf(s.sessionMark(v, v.tasks[r.sid], false))].title)
	tt.Frame()
	boardClick(t, tt, "打开任务 "+taskTitle(v.tasks[r.sid]))
	if v.current != r.sid {
		t.Fatal("filtered task not opened")
	}
}

func TestLatestActivity(t *testing.T) {
	a := (&taskView{}).latestActivity([]*events.Entry{
		{Kind: events.Tool, Done: true}, {Kind: events.User}, {Kind: events.Tool, Done: true},
		{Kind: events.Tool, Done: true, Agent: "a", AgentSteps: 3, AgentStatus: "running"},
		{Kind: events.Tool, Done: true, IsError: true}, {Kind: events.Tool, Done: true, Agent: "b", AgentStatus: "stopped"},
	})
	if a != (turnActivity{done: 1, running: 1, failed: 1, stopped: 1, agents: 2, childSteps: 3}) {
		t.Fatal(a)
	}
	s, _ := newShell(t)
	v := taskPage(t, s, t.TempDir())
	openPage(s, v, "a", "b", "c")
	now := time.Date(2026, 12, 3, 10, 20, 0, 0, time.FixedZone("local", -8*3600))
	v.tasks["a"].meta.UpdatedAt = now.AddDate(0, 0, -6)
	v.tasks["b"].meta.UpdatedAt = now.AddDate(0, 0, -7)
	v.tasks["c"].meta.UpdatedAt = now.Add(13 * time.Hour).UTC()
	// The overview counts the board's rows: the tasks the index lists.
	for i, meta := range s.index[v.ws.ID] {
		if tk := v.tasks[meta.ID]; tk != nil {
			s.index[v.ws.ID][i].UpdatedAt = tk.meta.UpdatedAt
		}
	}
	if a := s.projectActivity(v, now); a.days != [7]int{1, 0, 0, 0, 0, 0, 1} || a.states[groupNew] != 3 {
		t.Fatal(a)
	}
}

func TestVisualMenuDraft(t *testing.T) {
	s, tt := newShell(t)
	v := taskPage(t, s, t.TempDir())
	v.draft = "分析上周访问量"
	tt.Frame()
	boardClick(t, tt, "加到这条消息")
	r, ok := tt.Find("可视化回复")
	if !ok {
		t.Fatal(tt.Texts())
	}
	tt.Move(r.X+10, r.Y+6)
	tt.Frame()
	tt.Frame()
	if !tt.HasText("折线图") {
		boardClick(t, tt, "可视化回复")
	}
	boardClick(t, tt, "折线图")
	if !strings.HasPrefix(v.draft, "分析上周访问量\n\n") || !strings.Contains(v.draft, `"type":"line"`) || len(v.tasks) != 0 {
		t.Fatal(v.draft)
	}
}

func TestVisualFallbackAndSeries(t *testing.T) {
	s, tt := newShell(t)
	tt.SetSize(974, 940)
	v := taskPage(t, s, t.TempDir())
	r := &ev{sid: "series"}
	r.status(s, "running")
	r.user(s, "对比各月的变化和分类占比")
	openPage(s, v, r.sid)
	r.say(s, 1, 1, "```chart\n{\"type\":\"line\",\"labels\":[\"1月\",\"2月\",\"3月\",\"4月\"],\"values\":[4,-3,2,6]}\n```\n\n```mermaid\npie title 分类占比\n\"书籍\": 3\n\"电影\": 2\n```\n\n```html\n<div>还没写完")
	tt.Frame()
	tt.Frame()
	if !tt.HasText("分类占比") || !tt.HasText("折线图") || tt.HasText("预览 HTML") {
		t.Fatal(tt.Texts())
	}
	timelineShot(t, tt, "series")
}
