package shell

import (
	"context"
	"image/png"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/board"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/bots"
	"github.com/yiyiSmallti/precinct-alcove/internal/mesh"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/host"
	alrt "github.com/yiyiSmallti/precinct-alcove/internal/runtime"
)

func TestBotDispatchConversation(t *testing.T) {
	s, tt := newShell(t)
	tt.SetSize(1280, 800)
	v := taskPage(t, s, t.TempDir())
	r := &ev{sid: app.TaskSessionID(dailySource, "run")}
	openPage(s, v, r.sid)
	tk := v.tasks[r.sid]
	tk.meta.Source, tk.meta.Runtime, tk.meta.Title = dailySource, "codex", "检查运行记录"
	r.status(s, "running")
	r.user(s, dailyTestPrompt)
	a := &approval{req: alrt.ApprovalRequest{SessionID: r.sid, RequestID: "q", ToolName: "bash", Reason: "读取项目的测试日志并核对失败原因"}, answer: make(chan string, 1)}
	orphan := &approval{req: alrt.ApprovalRequest{SessionID: "unknown", RequestID: "other"}}
	v.approvals = []*approval{orphan, a}
	home := s.App.Identity.ID
	for _, m := range []bots.Message{
		{ID: "original", From: "me", Kind: "message", Text: "检查一下最近这次运行，帮我整理一份报告。", Status: "sent", TS: time.Now().Add(-time.Minute)},
		{ID: "task-started-run", From: "bot", Kind: "message", Text: "已在工作区「项目」开始：检查运行记录。进展在那个工作区的任务里看", TS: time.Now()},
	} {
		if _, err := s.App.Chats.Upsert(home, "code", m); err != nil {
			t.Fatal(err)
		}
	}
	for _, card := range []board.Card{
		{ID: "parent", Title: "排查运行异常", Origin: "index", Home: home, Assignee: "code", State: board.Running},
		{ID: "child", Title: "整理测试报告", Body: "请汇总检查结果并列出需要跟进的事项。", Origin: "bot:code", Home: home, Assignee: "maker", State: board.Proposed, ParentID: "parent", Depth: 2},
		{ID: "done", Title: "核对变更", Origin: "bot:code", Home: home, Assignee: "maker", State: board.Done, Deliverable: &board.Deliverable{Summary: "已核对三处变更"}},
	} {
		if _, err := s.App.Board.Put(card); err != nil {
			t.Fatal(err)
		}
	}
	s.mu.Lock()
	s.loadContacts()
	s.mu.Unlock()
	until(t, tt, s, func() bool { return !s.bots.loading && len(s.bots.board) >= 3 })
	openBotPage(s, "code")
	until(t, tt, s, func() bool { _, ok := s.bots.convs[s.page]; return ok && !s.bots.loading })
	ch := s.botChatState(s.page)
	ch.input = "先保留这段草稿"
	shot := func(name string) {
		t.Helper()
		tt.Frame()
		tt.Advance(time.Second)
		tt.Frame()
		if dir := os.Getenv("ALCOVE_BOT_SCREENS"); dir != "" {
			f, err := os.Create(filepath.Join(dir, name+".png"))
			if err != nil {
				t.Fatal(err)
			}
			defer f.Close()
			if err := png.Encode(f, tt.Image()); err != nil {
				t.Fatal(err)
			}
		}
	}
	click := func(label string) {
		t.Helper()
		if err := tt.Click(label); err != nil {
			t.Fatal(err, tt.Texts())
		}
		tt.Frame()
	}
	shot("conversation")
	ct, _ := s.contact(s.page)
	if len(s.requestsFor(ct)) != 1 || s.dispatchSource(v, tk) != "Mason" {
		t.Fatal(ct, s.requestsFor(ct))
	}
	for _, label := range []string{"打开任务", "查看请求", "Mason → Loom", "上级任务 · 排查运行异常", "等待你确认派发", "已核对三处变更"} {
		if !tt.HasText(label) {
			t.Fatal(label, tt.Texts())
		}
	}
	click("查看请求")
	shot("approval")
	if !tt.HasText("允许") || ch.review != a {
		t.Fatal(tt.Texts())
	}
	click("允许")
	if !a.answered || len(a.answer) != 1 || orphan.answered || ch.review != nil || tt.HasText("查看请求") || ch.input != "先保留这段草稿" {
		t.Fatal("request or draft lost", tt.Texts())
	}
	v.approvals = nil
	click("查看提议")
	shot("proposal")
	if !tt.HasText("请汇总检查结果") || !tt.HasText("确认派发") {
		t.Fatal(tt.Texts())
	}
	if _, err := s.App.CardAction(context.Background(), mesh.CardUpdateRequest{ID: "child", Action: "dispatch", Assignee: "wrong"}); err == nil {
		t.Fatal("stale recipient")
	}
	click("确认派发")
	until(t, tt, s, func() bool {
		for _, it := range s.bots.board {
			if it.ID == "child" && it.State != board.Proposed {
				return true
			}
		}
		return false
	})
	q := &question{req: alrt.QuestionRequest{SessionID: r.sid, RequestID: "ask", Questions: []alrt.Question{{ID: "one", Question: "报告放在哪个目录？"}}}, choice: []int{-1}, multi: [][]bool{nil}, custom: []string{"项目目录"}, answer: make(chan []alrt.Answer, 1)}
	v.questions = []*question{q}
	tt.Frame()
	click("查看请求")
	if !tt.HasText("报告放在哪个目录") {
		t.Fatal(tt.Texts())
	}
	click("提交")
	if !q.answered || len(q.answer) != 1 || ch.review != nil || ch.input != "先保留这段草稿" {
		t.Fatal("lost question or draft")
	}
	v.questions = nil
	click("打开任务")
	if v.current != r.sid || !tt.HasText("Mason 派发") {
		t.Fatal(tt.Texts())
	}
	click("返回 Mason")
	if s.page != botPage(home, "code") || ch.input != "先保留这段草稿" {
		t.Fatal(s.page, ch.input)
	}
	tt.SetSize(700, 620)
	shot("narrow")
	if tt.HasText("手上的任务") || !tt.HasText("打开任务") {
		t.Fatal(tt.Texts())
	}
	click("协作进度")
	if !tt.HasText("手上的任务") {
		t.Fatal(tt.Texts())
	}
	click("返回对话")
	if !tt.HasText("打开任务") || ch.input != "先保留这段草稿" {
		t.Fatal(tt.Texts())
	}
}

func TestBotDispatchIdentity(t *testing.T) {
	s, _ := newShell(t)
	// Load reads contacts in the background; let it finish before installing
	// the synthetic dispatcher list, or the read replaces it.
	for {
		s.mu.Lock()
		done := !s.bots.loading && !s.bots.again
		s.mu.Unlock()
		if done {
			break
		}
		time.Sleep(time.Millisecond)
	}
	v := taskPage(t, s, t.TempDir())
	sid := app.TaskSessionID(dailySource, "run")
	openPage(s, v, sid)
	tk := v.tasks[sid]
	tk.meta.Source = dailySource
	local := app.Contact{Home: s.App.Identity.ID, ID: "code", DispatchRuns: []string{"run"}}
	other := local
	other.ID = "maker"
	msg := bots.Message{From: "bot", ID: "task-started-run"}
	s.bots.dispatchers = dispatchers([]app.Contact{local, other})
	if s.localReceipt(local, msg) || s.localReceipt(other, msg) {
		t.Fatal("ambiguous owner")
	}
	s.bots.dispatchers = dispatchers([]app.Contact{local})
	if !s.localReceipt(local, msg) || s.localReceipt(other, msg) {
		t.Fatal("wrong contact")
	}
	other = local
	other.Home = "other"
	if s.localReceipt(other, msg) {
		t.Fatal("remote receipt")
	}
	tk.meta.Source = "another-plugin"
	if _, match := s.dispatchSession(dailySource, sid); match != nil {
		t.Fatal("different plugin")
	}
	tk.meta.Source = dailySource
	s.views["other"] = &wsView{tasks: map[string]*taskView{sid: tk}}
	if _, match := s.dispatchSession(dailySource, sid); match != nil {
		t.Fatal("ambiguous workspace")
	}
}

func TestIndexDispatchProgress(t *testing.T) {
	s, tt := newShell(t)
	tt.SetSize(1280, 800)
	v := taskPage(t, s, t.TempDir())
	sid := app.TaskSessionID(dailySource, "index-run")
	openPage(s, v, sid)
	tk := v.tasks[sid]
	tk.meta.Source, tk.meta.Runtime, tk.meta.Title = dailySource, "codex", "核对发布清单"
	v.approvals = []*approval{{req: alrt.ApprovalRequest{SessionID: sid, RequestID: "pending", ToolName: "bash"}}}
	s.mu.Lock()
	s.plugins = []host.Installed{{Name: dailySource, Title: "日常助手", Assistant: true, Sidecar: "bin/daily", Capabilities: []string{"inbox", "background"}}}
	ch := s.chat(dailySource)
	e := &chatEntry{item: &inboxItem{ID: "task-started-index-run", Kind: "message", Text: "开始检查"}}
	ch.entries = append(ch.entries, e)
	ch.byID[e.item.ID] = e
	s.openIndex()
	s.mu.Unlock()
	tt.Frame()
	tt.Frame()
	if !tt.HasText("协作进度") || !tt.HasText("核对发布清单") || !tt.HasText("查看请求") || !tt.HasText("插件设置") {
		t.Fatal(tt.Texts())
	}
	if err := tt.Click("查看请求"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("拒绝") {
		t.Fatal(tt.Texts())
	}
	v.approvals = []*approval{{req: alrt.ApprovalRequest{SessionID: sid, RequestID: "new", ToolName: "bash"}}}
	tt.Frame()
	if tt.HasText("拒绝") || !tt.HasText("查看请求") {
		t.Fatal("stale review leaked to replacement request", tt.Texts())
	}
}

func TestBotHandoffBranches(t *testing.T) {
	index := app.Contact{ID: bots.IndexID, Home: "here"}
	cards := []app.BoardItem{
		{Card: board.Card{ID: "one", Home: "here", ParentID: "root", Origin: "bot:code", Assignee: "maker", Depth: 2}},
		{Card: board.Card{ID: "unrelated", Home: "here", ParentID: "root", Origin: "bot:someone", Assignee: "maker", Depth: 2}},
		{Card: board.Card{ID: "root", Home: "here", Origin: "index", Assignee: "code", Depth: 1}},
		{Card: board.Card{ID: "other", Home: "away", ParentID: "root", Origin: "bot:code", Assignee: "maker", Depth: 2}},
		{Card: board.Card{ID: "two", Home: "here", ParentID: "root", Origin: "bot:code", Assignee: "other", Depth: 2}},
	}
	got := handoffCards(cards, index, true)
	if len(got) != 3 || got[0].ID != "root" || got[1].ID != "one" || got[2].ID != "two" {
		t.Fatal(got)
	}
	if got := handoffCards(cards, index, false); len(got) != 0 {
		t.Fatal("claimed another device's outgoing work")
	}
}
