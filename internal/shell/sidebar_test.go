package shell

import (
	"testing"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/tasks"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/workspace"
)

// TestSidebarListsTasks: the sidebar lists a workspace's tasks under its
// name (默认文件夹 for those outside a project), a click opens one, and a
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
	// The contacts load in the background after the window opens; wait for
	// its layout to settle before taking the sidebar's row positions.
	until(t, tt, s, func() bool { return !s.bots.loading })
	tt.Frame()
	if !tt.HasText("默认文件夹") || !tt.HasText("precinct-alcove") {
		t.Fatalf("no 默认文件夹 group; texts: %v", tt.Texts())
	}
	revealSide := func(name string) {
		t.Helper()
		for range 30 {
			if r, ok := tt.Find(name); ok && r.H > 0 && r.Y >= 0 && r.Y+r.H <= 620 {
				return
			}
			tt.Scroll(180, 400, 0, 80)
			tt.Frame()
		}
		t.Fatalf("sidebar %q does not come into view", name)
	}
	revealSide("整理侧边栏")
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
	revealSide("默认文件夹")
	if err := tt.Click("默认文件夹"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if n := count(); n >= open {
		t.Fatalf("the folded group still lists its task (%d texts, %d open); texts: %v", n, open, tt.Texts())
	}
}

// TestRailMorePagesHavePage: every entry in morePages (技能, MCP, and plugin
// pages) carries its target page so the rail button highlights when active.
func TestRailMorePagesHavePage(t *testing.T) {
	s, tt := newShell(t)
	s.mu.Lock()
	pages := s.morePages()
	s.mu.Unlock()

	want := map[string]string{
		pageSkills: "技能",
		pageMCP:    "MCP",
	}
	for _, m := range pages {
		if m.page == "" && m.here == nil {
			t.Errorf("morePage %q (%s) has neither page nor here set; rail button will never show selected state", m.key, m.title)
		}
		if title, ok := want[m.key]; ok {
			if m.page != m.key {
				t.Errorf("morePage %q (%s): page = %q, want %q", m.key, title, m.page, m.key)
			}
			delete(want, m.key)
		}
	}
	if len(want) > 0 {
		t.Fatalf("missing expected morePages entries: %v", want)
	}

	tt.Frame()
	if err := tt.Click("技能"); err != nil {
		t.Fatalf("click 技能: %v", err)
	}
	until(t, tt, s, func() bool { return s.page == pageSkills })
	if err := tt.Click("MCP"); err != nil {
		t.Fatalf("click MCP: %v", err)
	}
	until(t, tt, s, func() bool { return s.page == pageMCP })
}
