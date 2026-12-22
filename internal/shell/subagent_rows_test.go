package shell

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/tasks"
	alrt "github.com/yiyiSmallti/precinct-alcove/internal/runtime"
	"github.com/yiyiSmallti/precinct-alcove/internal/runtime/events"
	"github.com/yiyiSmallti/precinct-alcove/internal/termsess"
)

func agentEntry(id, status string) *events.Entry {
	return &events.Entry{Kind: events.Tool, Key: "k-" + id, Agent: id, AgentStatus: status, Args: `{"description":"查 ` + id + `"}`}
}

func plainState(e *events.Entry) (mark, string) {
	return (&wsView{}).subagentState(e)
}

// TestSideAgentRowsFollowTheEvents: each subagent entry is a row with its
// state, and how long it ran as the window saw it.
func TestSideAgentRowsFollowTheEvents(t *testing.T) {
	t0 := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	a, b, c := agentEntry("a", "running"), agentEntry("b", "running"), agentEntry("c", "running")
	list := []*events.Entry{a, b, c}
	var sa sideAgents
	sa.observe(list, t0)
	rows, next := sa.rows(list, plainState, true, t0.Add(5*time.Second))
	if len(rows) != 3 || !next.IsZero() {
		t.Fatalf("three running subagents: %+v next %v", rows, next)
	}
	for _, r := range rows {
		if r.st.mark != markRun || r.ran != 5*time.Second {
			t.Fatalf("a running row: %+v", r)
		}
	}
	a.AgentStatus, b.AgentStatus, c.AgentStatus = "ok", "error", "stopped"
	t1 := t0.Add(10 * time.Second)
	sa.observe(list, t1)
	rows, next = sa.rows(list, plainState, true, t1)
	want := []mark{markDone, markFail, markStop}
	if len(rows) != 3 || !next.Equal(t1.Add(agentLinger)) {
		t.Fatalf("finished rows linger while the task works: %+v next %v", rows, next)
	}
	for i, r := range rows {
		if r.st.mark != want[i] || r.ran != 10*time.Second {
			t.Fatalf("row %d: %+v", i, r)
		}
	}
	// The time they ran stays as it was.
	if rows, _ = sa.rows(list, plainState, true, t1.Add(20*time.Second)); len(rows) != 3 || rows[0].ran != 10*time.Second {
		t.Fatalf("a finished row's time moved on: %+v", rows)
	}
}

// TestSideAgentRowsFromClaudeCode: a Claude Code transcript's Task and
// Agent calls are rows too, named by their description; a terminal task
// offers no stop for one of them.
func TestSideAgentRowsFromClaudeCode(t *testing.T) {
	c := termsess.NewConversation(termsess.Claude)
	c.Feed([]byte(`{"type":"user","message":{"content":"查一下"}}`))
	c.Feed([]byte(`{"type":"assistant","message":{"content":[{"type":"tool_use","id":"a","name":"Task","input":{"description":"查日志","prompt":"看看日志"}},{"type":"tool_use","id":"b","name":"Agent","input":{"description":"查配置","prompt":"看看配置"}}]}}`))
	tk := &taskView{meta: tasks.Task{ID: "term", Runtime: tasks.RuntimeTerminal, Terminal: &tasks.Terminal{Program: termsess.Claude}}}
	tk.session = events.NewSession("term")
	tk.session.Entries = c.Entries
	t0 := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	agents := subagents(tk)
	tk.sideAgents.observe(agents, t0)
	rows, _ := tk.sideAgents.rows(agents, plainState, true, t0.Add(time.Minute))
	if len(rows) != 2 || agentTitle(*rows[0].e) != "查日志" || agentTitle(*rows[1].e) != "查配置" || rows[0].st.mark != markRun {
		t.Fatalf("Claude Code subagents: %+v", rows)
	}
	c.Feed([]byte(`{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"a","content":"没问题"},{"type":"tool_result","tool_use_id":"b","content":"坏了","is_error":true}]}}`))
	tk.sideAgents.observe(agents, t0.Add(2*time.Minute))
	rows, _ = tk.sideAgents.rows(agents, plainState, true, t0.Add(2*time.Minute))
	if len(rows) != 2 || rows[0].st.mark != markDone || rows[1].st.mark != markFail || rows[0].ran != 2*time.Minute {
		t.Fatalf("finished Claude Code subagents: %+v", rows)
	}
	if (&Shell{}).canStopSubagent(tk, agentEntry("x", "running")) {
		t.Fatal("a terminal task offers to stop one subagent")
	}
}

// TestSideAgentRowsFoldAway: a finished row goes after agentLinger, or as
// soon as the task's turn is over; one first seen already finished (a saved
// conversation) never shows; a running one stays whatever the task does.
func TestSideAgentRowsFoldAway(t *testing.T) {
	t0 := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	done, run := agentEntry("done", "running"), agentEntry("run", "running")
	old := agentEntry("old", "ok")
	list := []*events.Entry{old, done, run}
	var sa sideAgents
	sa.observe(list, t0)
	done.AgentStatus = "ok"
	sa.observe(list, t0.Add(time.Second))
	names := func(rows []sideAgent) (out []string) {
		for _, r := range rows {
			out = append(out, r.e.Agent)
		}
		return out
	}
	if rows, _ := sa.rows(list, plainState, true, t0.Add(2*time.Second)); len(rows) != 2 || rows[0].e != done || rows[1].e != run {
		t.Fatalf("want done and run: %v", names(rows))
	}
	if rows, _ := sa.rows(list, plainState, true, t0.Add(time.Second+agentLinger)); len(rows) != 1 || rows[0].e != run {
		t.Fatalf("the finished row did not fold away after a while: %v", names(rows))
	}
	if rows, _ := sa.rows(list, plainState, false, t0.Add(2*time.Second)); len(rows) != 1 || rows[0].e != run {
		t.Fatalf("the finished row did not fold away with the turn: %v", names(rows))
	}
}

// TestSidebarListsSubagentsUnderTheTask: an Index task's subagents are rows
// under its own in the sidebar, each with a way to stop it alone; a click
// opens the task at the subagent's group; the task's row folds them.
func TestSidebarListsSubagentsUnderTheTask(t *testing.T) {
	s, tt := newShell(t)
	tt.SetSize(1280, 900)
	v := taskPage(t, s, t.TempDir())
	s.mu.Lock()
	s.addTask(v, tasks.Task{ID: "chat-other", Title: "另一件事", Runtime: alrt.KindIndex})
	s.mu.Unlock()
	taskWithSubagents(t, s, v, "chat-side", []struct{ child, task string }{
		{"sub-a", "改 build.sh 的路径解析"},
		{"sub-b", "写更新说明"},
	}, false)
	var stopped []string
	old := cancelSubagent
	cancelSubagent = func(_ *Shell, _ context.Context, rt, sid string) error {
		stopped = append(stopped, rt+"/"+sid)
		return nil
	}
	t.Cleanup(func() { cancelSubagent = old })
	s.mu.Lock()
	v.tasks["chat-side"].meta.Runtime = alrt.KindIndex
	v.current = "chat-other"
	s.mu.Unlock()
	until(t, tt, s, func() bool { return len(subagents(v.tasks["chat-side"])) == 2 })
	tt.Frame()
	for _, label := range []string{"子代理 · 子代理 sub-a", "子代理 · 子代理 sub-b", "收起子代理"} {
		if _, ok := tt.Find(label); !ok {
			t.Fatalf("no %q in the sidebar; texts: %v", label, tt.Texts())
		}
	}
	if n := countLabel(tt, "停止这个子代理"); n != 2 {
		t.Fatalf("want a stop button per running subagent, got %d; texts: %v", n, tt.Texts())
	}

	// Stop one: its own session, not the task's.
	if err := tt.Click("停止这个子代理"); err != nil {
		t.Fatal(err)
	}
	until(t, tt, s, func() bool { return len(stopped) == 1 })
	if stopped[0] != "rt1/sub-a" {
		t.Fatalf("stopped %v, want sub-a's session", stopped)
	}

	// A click opens the task at that subagent's card.
	if err := tt.Click("子代理 · 子代理 sub-b"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	tt.Frame()
	tk := v.tasks["chat-side"]
	s.mu.Lock()
	opened := v.current == "chat-side" && tk.open["step:"+subagents(tk)[1].Key]
	s.mu.Unlock()
	if !opened || !tt.HasText("这是交给它的完整任务。") {
		t.Fatalf("the row did not open its subagent; current %q; texts: %v", v.current, tt.Texts())
	}

	// The task's row folds its rows, and says how many it folds.
	if err := tt.Click("收起子代理"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if _, ok := tt.Find("子代理 · 子代理 sub-a"); ok {
		t.Fatalf("the rows did not fold; texts: %v", tt.Texts())
	}
	if err := tt.Click("展开 2 个子代理"); err != nil {
		t.Fatalf("no way to unfold them: %v", err)
	}
	tt.Frame()
	if _, ok := tt.Find("子代理 · 子代理 sub-a"); !ok {
		t.Fatalf("the rows did not come back; texts: %v", tt.Texts())
	}

	// Once they finish and the turn ends, the rows fold away.
	finishChild(s, "chat-side", "sub-a", "ok", "好了")
	finishChild(s, "chat-side", "sub-b", "error", "出错了")
	s.OnEvent("rt1", alrt.Event{Method: "session.status", Params: json.RawMessage(`{"sessionId":"chat-side","status":"idle"}`)})
	until(t, tt, s, func() bool { return tk.session.AgentsRunning() == 0 && !tk.session.Running() })
	tt.Frame()
	if _, ok := tt.Find("子代理 · 子代理 sub-a"); ok {
		t.Fatalf("finished rows stayed after the turn; texts: %v", tt.Texts())
	}
}

// TestSubagentStopOnlyWhereItWorks: a runtime that stops only the whole
// task offers no stop for one subagent.
func TestSubagentStopOnlyWhereItWorks(t *testing.T) {
	s, tt := newShell(t)
	tt.SetSize(1280, 900)
	v := taskPage(t, s, t.TempDir())
	taskWithSubagents(t, s, v, "chat-dsh", []struct{ child, task string }{
		{"sub-a", "改 build.sh 的路径解析"},
	}, false)
	until(t, tt, s, func() bool { return len(subagents(v.tasks["chat-dsh"])) == 1 })
	s.mu.Lock()
	v.tasks["chat-dsh"].meta.Runtime = "dsh"
	s.mu.Unlock()
	tt.Frame()
	if _, ok := tt.Find("子代理 · 子代理 sub-a"); !ok {
		t.Fatalf("no row for the subagent; texts: %v", tt.Texts())
	}
	if _, ok := tt.Find("停止这个子代理"); ok {
		t.Fatalf("a dsh task offers to stop one subagent")
	}
	s.mu.Lock()
	tk := v.tasks["chat-dsh"]
	e := subagents(tk)[0]
	tk.meta.Runtime = alrt.KindIndex
	can := s.canStopSubagent(tk, e)
	e.AgentStatus = "ok"
	after := s.canStopSubagent(tk, e)
	s.mu.Unlock()
	if !can {
		t.Fatal("an Index task cannot stop its running subagent")
	}
	if after {
		t.Fatal("a finished subagent offers a stop")
	}
}

func countLabel(tt interface{ Texts() []string }, label string) int {
	n := 0
	for _, x := range tt.Texts() {
		if x == label {
			n++
		}
	}
	return n
}
