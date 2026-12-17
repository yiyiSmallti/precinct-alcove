package shell

import (
	"testing"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/tablayout"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/tasks"
	"github.com/yiyiSmallti/precinct-alcove/internal/termsess"
)

// A shell open in the right column of one task and as a page in another
// split is drawn once, by its page; the column says where it is.
func TestSideTerminalLeavesSplitScreen(t *testing.T) {
	s, v, tt := testDesk(t)
	s.mu.Lock()
	tk := s.addTask(v, tasks.Task{ID: "term-sh", Title: "命令行测试", Runtime: tasks.RuntimeTerminal, Terminal: &tasks.Terminal{Program: termsess.Shell, Exited: true}})
	tk.term = &termState{}
	s.openTask(v, "chat-a")
	s.deskStart(v, tablayout.Right)
	l := v.desk.layout
	other := l.Focus
	l.Open(l.Group(other), deskTask(tk.meta.ID))
	shown := v.desk.screenVisible(tk)
	for _, n := range []*tablayout.Node{l.Root.First, l.Root.Second} {
		if n.ID != other {
			l.Select(n, deskTask("chat-a").Key())
		}
	}
	v.current = "chat-a"
	s.mu.Unlock()
	tt.Frame() // beside a split the column has no room: it opens over the page
	s.mu.Lock()
	s.sideOpen(v, sideTab{kind: tabTerminal, id: tabIDTerminal(tk.meta.ID), task: tk.meta.ID})
	s.mu.Unlock()
	if !shown {
		t.Fatal("split does not show the shell")
	}
	tt.Frame()
	tt.Frame()
	if !tt.HasText("终端正在页面上显示") || !tt.HasText("前往终端标签") {
		t.Fatal(tt.Texts())
	}
}
