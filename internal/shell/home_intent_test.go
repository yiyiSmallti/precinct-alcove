package shell

import (
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/tasks"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/workspace"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/sidecar"
	"github.com/yiyiSmallti/precinct-alcove/internal/runtime/events"
)

func TestHomeIntent(t *testing.T) {
	for _, tt := range []struct {
		text, want string
	}{
		{"模拟器已通过。真机推送尚未验证。", "验证真机推送"},
		{"文档已经更新，**下一步**：补充离线使用示例。", "补充离线使用示例"},
		{"还没在手机上检查窄屏布局。", "在手机上检查窄屏布局"},
		{"周报已经写完。\n- [ ] 核对华东区销售数据", "核对华东区销售数据"},
		{"构建成功。集成测试仍然失败。", "排查集成测试失败的原因"},
		{"修复已完成，所有自动化测试均已通过。", ""},
		{"下一步：验证真机推送。真机推送已通过。", ""},
		{"不要再验证真机推送。", ""},
		{"下一步：检查 API_KEY 和密码。", ""},
		{"\x60\x60\x60\n下一步：检查某个样例\n\x60\x60\x60", ""},
		{"收到。", ""},
		{"计划模式已经开启。还需要更多信息。", ""},
		{"我每周三下午不开会。", ""},
	} {
		got := inferStarts(time.Now(), []homeClue{{result: tt.text, source: "记忆", ws: "a"}})
		if tt.want == "" && len(got) != 0 || tt.want != "" && (len(got) != 1 || got[0].label != tt.want || !strings.Contains(got[0].prompt, tt.want)) {
			t.Errorf("%s: got %+v, want %q", tt.text, got, tt.want)
		}
	}
}

func TestHomeIntentAcrossConversations(t *testing.T) {
	now := time.Now()
	clues := []homeClue{
		{ws: "a", at: now, request: "调整侧栏分组", result: "已完成分组。"},
		{ws: "a", at: now.Add(-time.Hour), request: "修复侧栏折叠", result: "已修复折叠。"},
		{ws: "a", at: now.Add(-time.Hour), request: "检查移动端", result: "真机推送尚未验证。"},
		{ws: "a", at: now.Add(-time.Hour * 2), result: "真机推送尚未验证。"},
		{ws: "b", at: now, request: "验证真机推送", result: "真机推送已通过。"},
	}
	starts := inferStarts(time.Now(), clues)
	if len(starts) != 2 || starts[0].label != "验证真机推送" || starts[1].label != "一起验收侧栏的改动" || !strings.Contains(starts[1].prompt, "侧栏分组") || !strings.Contains(starts[1].prompt, "侧栏折叠") {
		t.Fatalf("expected one gap and one joint check, got %+v", starts)
	}
	starts = inferStarts(time.Now(), append(clues, homeClue{ws: "a", at: now, request: "验证真机推送", result: "真机推送已通过。"}))
	if len(starts) != 1 || starts[0].label != "一起验收侧栏的改动" {
		t.Fatalf("suggested finished work: %+v", starts)
	}
}

func TestHomeIntentLearnsNextStep(t *testing.T) {
	now := time.Now()
	history := &taskView{meta: tasks.Task{UpdatedAt: now.Add(-time.Hour)}, session: events.NewSession("old")}
	history.session.Entries = []*events.Entry{
		{Kind: events.User, Text: "整理华东区销售数据"},
		{Kind: events.Assistant, Text: "华东区数据已整理。"},
		{Kind: events.User, Text: "生成华东区对比图"},
		{Kind: events.Assistant, Text: "已生成图表。"},
	}
	example := conversationClue(history)
	current := homeClue{at: now, request: "整理西南区销售数据", result: "已整理好数据。"}
	got := inferStarts(time.Now(), []homeClue{example, current})
	if len(got) != 1 || got[0].label != "生成西南区对比图" || strings.Contains(got[0].prompt, "华东区") {
		t.Fatal(got)
	}
	example.ws = "another"
	if got := inferStarts(time.Now(), []homeClue{current, example}); len(got) != 0 {
		t.Fatal(got)
	}
}

func TestHomeIntentTiming(t *testing.T) {
	friday := time.Date(2026, 12, 11, 9, 0, 0, 0, time.Local)
	note := homeClue{source: "记忆", result: "用户每周五下午要整理销售周报。", at: friday.AddDate(0, 0, -2)}
	plan := homeClue{source: "对话", request: "先列会议议程，下次再准备产品演示。", result: "议程已整理。", at: friday.AddDate(0, 0, -1)}
	if got := inferStarts(friday, []homeClue{note, plan}); len(got) != 2 || got[0].label != "整理销售周报" || got[1].label != "准备产品演示" {
		t.Fatal(got)
	}
	plan.result = "已完成产品演示。"
	if got := inferStarts(friday.AddDate(0, 0, 1), []homeClue{note, plan}); len(got) != 0 {
		t.Fatal(got)
	}
}

func TestDefaultFolderProjectStarts(t *testing.T) {
	s, tt := newShell(t)
	tt.SetSize(1280, 900)
	s.mu.Lock()
	s.workspaces = []workspace.Workspace{{ID: "scratch", Name: "最近会话", Dir: t.TempDir()}, {ID: "p", Name: "项目", Dir: t.TempDir()}, {ID: "org", Name: "团队", Owner: "cloister", Dir: t.TempDir()}}
	s.scratchID = "scratch"
	s.focus("scratch")
	v := s.view("scratch")
	v.draft = "保留草稿"
	s.addTask(v, tasks.Task{ID: "hello", Title: "只有标题不应生成建议"})
	project := s.view("p")
	project.draft = "原项目草稿"
	add := func(view *wsView, meta tasks.Task, reply string) *taskView {
		tk := s.addTask(view, meta)
		tk.session.Entries = []*events.Entry{
			{Kind: events.User, Text: "更新构建流程"},
			{Kind: events.Assistant, Text: "下一步：过期的建议"},
			{Kind: events.Tool, Result: "下一步：工具调用内容"},
			{Kind: events.Assistant, Text: reply},
		}
		return tk
	}
	add(s.view("org"), tasks.Task{ID: "team"}, "下一步：检查内部部署")
	add(project, tasks.Task{ID: "plugin", Source: "plugin"}, "下一步：自动任务")
	add(project, tasks.Task{ID: "done", GTD: tasks.GTDDone}, "下一步：已关闭的任务")
	add(project, tasks.Task{ID: "old", UpdatedAt: time.Now().AddDate(0, 0, -31)}, "下一步：很久以前的事")
	add(project, tasks.Task{ID: "running"}, "下一步：正在执行的事").session.Status = "running"
	s.mu.Unlock()
	tt.Frame()
	if tt.HasText("你可能想做") {
		t.Fatal(tt.Texts())
	}
	s.mu.Lock()
	build := add(project, tasks.Task{ID: "build", Title: "第 8 轮 C：名字和 bot"}, "构建已通过。下一步：核对安装包签名。")
	s.mu.Unlock()
	tt.Frame()
	if !tt.HasText("你可能想做") || tt.HasText("项目 · 第 8 轮") || tt.HasText("项目 · 过期的建议") {
		t.Fatal(tt.Texts())
	}
	boardClick(t, tt, "项目 · 核对安装包签名")
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.curWS != "p" || v.draft != "保留草稿" || !strings.HasPrefix(project.draft, "原项目草稿\n\n") || !strings.Contains(project.draft, "核对安装包签名") || project.current != "" {
		t.Fatal(s.curWS, v.draft, project.draft)
	}
	build.session.Entries = append(build.session.Entries, &events.Entry{Kind: events.User, Text: "已确认"})
	if got := s.suggestStarts(v.ws, time.Now()); len(got) != 0 {
		t.Fatalf("stale result: %+v", got)
	}
}

func TestHomeMemoryPage(t *testing.T) {
	s, _ := newShell(t)
	s.mu.Lock()
	defer s.mu.Unlock()
	s.scratchID = "scratch"
	w := workspace.Workspace{ID: "scratch"}
	p := workspace.Workspace{ID: "p", Name: "项目"}
	org := workspace.Workspace{ID: "org", Name: "团队", Owner: "cloister"}
	s.workspaces = []workspace.Workspace{w, p, org}
	now := time.Now()
	at := now.Format("2006-01-02 15:04")
	raw := json.RawMessage(fmt.Sprintf(`{"sections":[
		{"description":"记于 %s · 在 Alcove 对话里说的","fields":[{"type":"textarea","id":"text:a","value":"我打算整理下周汇报材料。"}]},
		{"description":"记于 %s · 只用于工作区 p","fields":[{"type":"textarea","id":"text:b","value":"下一步：补齐交接清单。"}]},
		{"description":"记于 %s · 只用于工作区 org","fields":[{"type":"textarea","id":"text:c","value":"下一步：私有工作区资料。"}]},
		{"description":"记于 2020-01-01 12:05","fields":[{"type":"textarea","id":"text:d","value":"下一步：陈旧的建议。"}]},
		{"description":"记于 %s","fields":[{"type":"textarea","id":"new-text","value":"下一步：未保存的记忆。"}]},
		{"description":"测试报告尚未验收。","fields":[{"type":"button","id":"forget-day:%s"}]}
	]}`, at, at, at, at, now.Format(time.DateOnly)))
	s.registerLocked("@precinct/daily", sidecar.Contribution{Type: "settings_page", ID: "memory", Raw: raw})
	check := func(page workspace.Workspace, want ...string) {
		t.Helper()
		var labels []string
		for _, item := range s.suggestStarts(page, now) {
			labels = append(labels, item.label)
		}
		slices.Sort(labels)
		slices.Sort(want)
		if !slices.Equal(labels, want) {
			t.Fatalf("%s: got %v, want %v", page.ID, labels, want)
		}
	}
	check(w, "整理下周汇报材料", "项目 · 补齐交接清单", "验收测试报告")
	check(p, "补齐交接清单")
	check(org)
	s.scope = scopeOrg
	check(w)
	s.scope = scopeAll
	s.remote.activeID = "elsewhere"
	check(w)
	s.remote.activeID = ""
	check(w, "整理下周汇报材料", "项目 · 补齐交接清单", "验收测试报告")
	s.updateLocked("@precinct/daily", "memory", json.RawMessage(`{"sections":[]}`))
	check(w)
}

func TestHomeMemoryDropsLateResults(t *testing.T) {
	posted := make(chan func(), 1)
	now := time.Now()
	w := workspace.Workspace{ID: "scratch"}
	s := Shell{scratchID: w.ID, contribState: contribState{contribs: map[string]sidecar.Contribution{}}}
	s.Post = func(fn func()) { posted <- fn }
	raw := fmt.Sprintf(`{"sections":[{"description":"记于 %s","fields":[{"type":"textarea","id":"text:a","value":"%s。下一步：整理会议记录。"}]}]}`, now.Format("2006-01-02 15:04"), strings.Repeat("已阅读资料。", 360))
	s.registerLocked("@precinct/daily", sidecar.Contribution{ID: "memory", Raw: json.RawMessage(raw)})
	s.suggestStarts(w, now)
	select {
	case apply := <-posted:
		s.unregisterLocked("@precinct/daily", "memory")
		s.suggestStarts(w, now)
		apply()
		if got := s.suggestStarts(w, now); len(got) > 0 {
			t.Fatal("forgotten memory resurfaced", got)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no analysis result")
	}
}

// The question, the box, what waits and the recent tasks read down one left
// edge, from the top of the page, and the row of what waits opens its task
// wherever it is pressed.
func TestHomeReadsDownOneEdge(t *testing.T) {
	s, tt := newShell(t)
	tt.SetSize(1280, 860)
	v := demo(t, s)
	s.mu.Lock()
	v.current = ""
	s.focus(v.ws.ID)
	s.mu.Unlock()
	tt.Frame()
	tt.Frame()
	waits := "「把 data/ 下的报表汇总成季度报告」等你确认"
	title, _ := tt.Find("要做什么？")
	last := title
	for _, label := range []string{waits, "最近的任务", "打开「总结 README」"} {
		r, ok := tt.Find(label)
		if !ok || math.Abs(float64(r.X-title.X)) > 1 || r.Y <= last.Y {
			t.Fatalf("%s at %v (found %t), the title at %v, the one before at %v", label, r, ok, title, last)
		}
		last = r
	}
	if title.Y > 120 {
		t.Fatalf("the title starts at %v: a blank page over it", title.Y)
	}
	r, _ := tt.Find(waits)
	tt.ClickAt(r.X+r.W-4, r.Y+r.H/2)
	tt.Frame()
	s.mu.Lock()
	defer s.mu.Unlock()
	if v.current != "chat-report" {
		t.Fatalf("the waiting row opened %q", v.current)
	}
}
