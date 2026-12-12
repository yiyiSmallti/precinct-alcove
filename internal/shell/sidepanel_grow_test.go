package shell

import (
	"sync"
	"testing"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/tasks"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/workspace"
)

// TestSideColumnWidensWindow: folding the column away narrows the window
// by nothing it did not widen, opening it widens the window by its width,
// folding it again gives that back, and going to another task leaves the
// window alone.
func TestSideColumnWidensWindow(t *testing.T) {
	s, tt := newShell(t)
	tt.SetSize(1280, 860) // wide enough for the column beside the page
	var mu sync.Mutex
	var calls []int
	s.mu.Lock()
	s.GrowWindow = func(dx int) int {
		mu.Lock()
		defer mu.Unlock()
		calls = append(calls, dx)
		return dx
	}
	s.workspaces = []workspace.Workspace{{ID: "w0", Name: app.Scratch, Dir: t.TempDir(), Profile: "ws-w0", Owner: "personal"}}
	s.scratchID = "w0"
	v := s.view("w0")
	a := s.addTask(v, tasks.Task{ID: "chat-a", Title: "甲", Runtime: "index"})
	s.addTask(v, tasks.Task{ID: "chat-b", Title: "乙", Runtime: "index"})
	s.openTask(v, "chat-a")
	s.mu.Unlock()
	got := func() []int {
		mu.Lock()
		defer mu.Unlock()
		return append([]int(nil), calls...)
	}
	settle := func() {
		for i := 0; i < 5; i++ {
			tt.Frame()
			s.mu.Lock()
			busy := s.winGrowing
			s.mu.Unlock()
			if !busy {
				tt.Frame()
				return
			}
		}
	}
	settle()
	if c := got(); len(c) != 0 {
		t.Fatalf("the window was resized as the task opened: %v", c)
	}
	s.mu.Lock()
	a.side.hide()
	s.mu.Unlock()
	settle()
	if c := got(); len(c) != 0 {
		t.Fatalf("folding a column the window did not widen for resized it: %v", c)
	}
	// A column with nothing in it stays folded: the tree is what it opens on.
	s.mu.Lock()
	a.side.folded, a.side.treeOn = false, true
	s.mu.Unlock()
	settle()
	want := int(sidePanelW + 5)
	if c := got(); len(c) != 1 || c[0] != want {
		t.Fatalf("opening the column: resizes %v, want [%d]", c, want)
	}
	s.mu.Lock()
	s.openTask(v, "chat-b")
	s.mu.Unlock()
	settle()
	s.mu.Lock()
	s.openTask(v, "chat-a")
	s.mu.Unlock()
	settle()
	s.mu.Lock()
	a.side.hide()
	s.mu.Unlock()
	settle()
	if c := got(); len(c) != 2 || c[1] != -want {
		t.Fatalf("folding the column: resizes %v, want [%d %d]", c, want, -want)
	}
}
