package shell

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/agents"
	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/tasks"
)

// agentInSidebar registers Antigravity CLI and waits for its row, and for the
// default folder it works in.
func agentInSidebar(t *testing.T) (*Shell, *ui.Tester) {
	t.Helper()
	s, tt := newShell(t)
	offSettings(s)
	tt.SetSize(1280, 900)
	t.Cleanup(func() {
		s.HangUpTerminals()
		s.saves.pending.Wait()
	})
	agy, ok := agents.Get("agy")
	if !ok {
		t.Fatal("missing agy in catalog")
	}
	if _, err := s.App.SyncLocalAgentBots([]agents.Agent{agy}); err != nil {
		t.Fatal(err)
	}
	if err := s.App.SetScratchDir(context.Background(), t.TempDir()); err != nil {
		t.Fatal(err)
	}
	s.reload()
	s.mu.Lock()
	s.loadContacts()
	s.mu.Unlock()
	until(t, tt, s, func() bool {
		return !s.bots.loading && s.scratchID != "" && slices.ContainsFunc(s.bots.contacts, func(ct app.Contact) bool { return ct.ID == "agy" })
	})
	tt.Frame()
	return s, tt
}

// TestLocalAgentOpensAsAChat: a coding CLI is not in the Bot list; its old
// conversation is in the sidebar's tasks and opens, its 新对话 button opens a
// box to write in with no folder to choose, and the first message starts it
// in the default folder.
func TestLocalAgentOpensAsAChat(t *testing.T) {
	s, tt := agentInSidebar(t)
	if tt.HasText("Antigravity CLI") {
		t.Fatalf("local agent is listed in the sidebar; texts: %v", tt.Texts())
	}
	s.mu.Lock()
	scratch := s.scratchID
	s.mu.Unlock()
	now := time.Now().UTC()
	if err := s.App.Tasks.Put(scratch, tasks.Task{
		ID: "chat-old-agy", Title: "之前的 Antigravity 对话", Runtime: tasks.RuntimeTerminal,
		Terminal:  &tasks.Terminal{Program: "agy", Exited: true},
		CreatedAt: now.Add(-time.Hour), UpdatedAt: now.Add(-time.Hour),
	}); err != nil {
		t.Fatal(err)
	}
	s.reload()
	until(t, tt, s, func() bool {
		v := s.views[scratch]
		return s.scratchID == scratch && v != nil && v.tasks["chat-old-agy"] != nil && !s.bots.loading
	})
	s.mu.Lock()
	s.page = PageAutomations
	s.mu.Unlock()
	tt.Frame()
	if err := tt.Click("之前的 Antigravity 对话"); err != nil {
		t.Fatalf("old local agent session is not in the sidebar tasks: %v; texts: %v", err, tt.Texts())
	}
	until(t, tt, s, func() bool {
		v := s.views[scratch]
		return s.page == pageWS+scratch && v != nil && v.current == "chat-old-agy"
	})
	tt.Frame()
	if err := tt.Click("新对话"); err != nil {
		t.Fatalf("no way from the old conversation to a new one: %v; texts: %v", err, tt.Texts())
	}
	tt.Frame()
	if tt.HasText("选择目录启动") || tt.HasText("选择文件夹…") {
		t.Fatalf("the agent asks for a folder first; texts: %v", tt.Texts())
	}
	if _, ok := tt.Find("消息"); !ok || !tt.HasText("本机 CLI") {
		t.Fatalf("新对话 shows no box to write in; texts: %v", tt.Texts())
	}
	shot(t, tt, "local-agent-chat")
	tt.Type("看看这个目录")
	tt.Key(0, ui.KeyEnter)
	tt.Frame()

	s.mu.Lock()
	v := s.views[s.scratchID]
	page, scratch := s.page, s.scratchID
	var tk *taskView
	if v != nil {
		tk = v.tasks[v.current]
	}
	draft := ""
	if v != nil {
		draft = v.draftRuntime
	}
	s.mu.Unlock()
	if page != pageWS+scratch || tk == nil || tk.meta.Terminal == nil || tk.meta.Terminal.Program != "agy" {
		t.Fatalf("the message started no agy session in the default folder: page %q, task %#v", page, tk)
	}
	if tk.meta.ID == "chat-old-agy" {
		t.Fatal("新对话 reused the old terminal session instead of starting a new one")
	}
	if tk.meta.Terminal.View == viewTerminal {
		t.Fatal("the session does not open as a conversation")
	}
	if draft != "" {
		t.Fatalf("新任务 was left on %q", draft)
	}

	s.mu.Lock()
	ct, ok := s.localAgentOf(v, tk)
	inFront := ok && s.localAgentInFront(ct)
	s.page = PageTasks
	s.mu.Unlock()
	if !inFront {
		t.Fatal("the old conversation no longer resolves to its local agent while in front")
	}
	tt.Frame()
	s.mu.Lock()
	s.openBot(ct)
	page, cur := s.page, v.current
	s.mu.Unlock()
	if page != pageWS+scratch || cur != tk.meta.ID {
		t.Fatalf("reopening the agent opened %q, %q, not the conversation under way", page, cur)
	}
	tt.Frame()
	if err := tt.Click("新对话"); err != nil {
		t.Fatalf("no way to a new conversation: %v; texts: %v", err, tt.Texts())
	}
	tt.Frame()
	if _, ok := tt.Find("消息"); !ok {
		t.Fatalf("新对话 shows no empty conversation; texts: %v", tt.Texts())
	}
}

// Simulate a successful CLI lookup arriving after the window closed.
func TestLocalAgentLateLaunchAfterQuit(t *testing.T) {
	s, _ := newShell(t)
	v := taskPage(t, s, t.TempDir())
	ts := &termState{gen: 1, launching: true}
	tk := &taskView{term: ts, meta: tasks.Task{ID: "late", Terminal: &tasks.Terminal{Program: "agy"}}}
	s.HangUpTerminals()
	s.mu.Lock()
	defer s.mu.Unlock()
	s.startProgram(v, tk, ts.gen, false, "")
	if ts.launching || ts.run != 0 || ts.term != nil {
		t.Fatal("started a terminal after shutdown")
	}
}
