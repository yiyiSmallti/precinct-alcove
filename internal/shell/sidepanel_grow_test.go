package shell

import (
	"testing"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/tasks"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/workspace"
)

func TestSideColumnSharesWindow(t *testing.T) {
	s, tt := newShell(t)
	tt.SetSize(1280, 860)
	s.mu.Lock()
	s.workspaces = []workspace.Workspace{{ID: "w0", Name: app.Scratch, Dir: t.TempDir(), Profile: "ws-w0", Owner: "personal"}}
	s.scratchID = "w0"
	v := s.view("w0")
	a := s.addTask(v, tasks.Task{ID: "chat-a", Title: "甲", Runtime: "index"})
	s.addTask(v, tasks.Task{ID: "chat-b", Title: "乙", Runtime: "index"})
	s.openTask(v, "chat-a")
	a.side.hide()
	s.mu.Unlock()
	width := func() float32 {
		tt.Frame()
		tt.Frame()
		r, ok := tt.Find("消息")
		if !ok {
			t.Fatal("missing composer")
		}
		return r.W
	}
	full := width()
	s.mu.Lock()
	a.side.folded, a.side.treeOn = false, true
	s.mu.Unlock()
	if got := width(); got >= full {
		t.Fatalf("composer width %v, want less than %v", got, full)
	}
	s.mu.Lock()
	a.side.hide()
	s.mu.Unlock()
	if got := width(); got != full {
		t.Fatalf("restored width %v, want %v", got, full)
	}
}
