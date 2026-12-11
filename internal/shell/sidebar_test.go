package shell

import (
	"testing"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/tasks"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/workspace"
)

// TestSidebarListsTasks: the sidebar lists a workspace's tasks under its
// name (无文件夹 for those outside a project), a click opens one, and a
// click on the name folds them away.
func TestSidebarListsTasks(t *testing.T) {
	s, tt := newShell(t)
	s.mu.Lock()
	s.workspaces = []workspace.Workspace{
		{ID: "w1", Name: "precinct-alcove", Dir: t.TempDir(), Profile: "ws-w1", Owner: "personal"},
		{ID: "w0", Name: app.Scratch, Dir: t.TempDir(), Profile: "ws-w0", Owner: "personal"}}
	s.scratchID = "w0"
	v := s.view(s.scratchID)
	s.addTask(v, tasks.Task{ID: "chat-side", Title: "整理侧边栏", Runtime: "index"})
	s.page = PageTasks
	s.mu.Unlock()
	tt.Frame()
	if !tt.HasText("无文件夹") || !tt.HasText("precinct-alcove") {
		t.Fatalf("no 无文件夹 group; texts: %v", tt.Texts())
	}
	if err := tt.Click("整理侧边栏"); err != nil {
		t.Fatalf("the task is not in the sidebar: %v", err)
	}
	until(t, tt, s, func() bool { return s.page == pageWS+s.scratchID && v.current == "chat-side" })

	count := func() int {
		n := 0
		for _, x := range tt.Texts() {
			if x == "整理侧边栏" {
				n++
			}
		}
		return n
	}
	s.mu.Lock()
	s.page = PageTasks // the 任务 page lists it too, folded or not
	s.mu.Unlock()
	tt.Frame()
	open := count()
	if err := tt.Click("无文件夹"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if n := count(); n >= open {
		t.Fatalf("the folded group still lists its task (%d texts, %d open); texts: %v", n, open, tt.Texts())
	}
}
