package shell

// 侧栏能收起来：窄窗里把左侧列表折掉，页面多出它的宽度，轨道上的按钮把它
// 放回来。(queue-r5-layout 3)

import (
	"testing"

	"github.com/egoist/mygo/ui"
)

// sidebarDrawn reports whether the sidebar's list is there, by 新任务 at its
// head: the pages' names are on the rail, which never folds.
func sidebarDrawn(tt *ui.Tester) bool {
	_, ok := tt.Find("侧栏新任务")
	return ok
}

// TestSidebarFoldsAwayAndBack: the rail folds the sidebar away and brings it
// back, the page taking the width it leaves.
func TestSidebarFoldsAwayAndBack(t *testing.T) {
	s, tt := newShell(t)
	tt.SetSize(1280, 860)
	taskPage(t, s, t.TempDir())
	tt.Frame()
	page := func() float32 {
		r, ok := tt.Find("侧栏新任务")
		if !ok {
			t.Fatalf("no 新任务 in the sidebar; texts: %v", tt.Texts())
		}
		return r.X
	}
	before := page()
	if err := tt.Click("收起侧栏"); err != nil {
		t.Fatalf("no way to fold the sidebar: %v; texts: %v", err, tt.Texts())
	}
	tt.Frame()
	if sidebarDrawn(tt) {
		t.Fatalf("the sidebar did not fold away; texts: %v", tt.Texts())
	}
	s.mu.Lock()
	off := s.sidebarOff
	s.mu.Unlock()
	if !off {
		t.Fatalf("the sidebar did not remember that it is folded")
	}
	if err := tt.Click("展开侧栏"); err != nil {
		t.Fatalf("no way back to the sidebar: %v; texts: %v", err, tt.Texts())
	}
	tt.Frame()
	if !sidebarDrawn(tt) {
		t.Fatalf("the sidebar did not come back; texts: %v", tt.Texts())
	}
	if got := page(); got != before {
		t.Fatalf("the sidebar came back at x=%v, not %v", got, before)
	}
}

// TestNarrowWindowKeepsTheConversationWide: a window at or under narrowWin
// gives the page its width and covers it with the column instead.
func TestNarrowWindowKeepsTheConversationWide(t *testing.T) {
	s, tt := newShell(t)
	tt.SetSize(1000, 760)
	s.mu.Lock()
	s.sidebarOff = true
	s.mu.Unlock()
	v := taskPage(t, s, t.TempDir())
	taskWithSubagents(t, s, v, "chat-fold", []struct{ child, task string }{
		{"sub-a", "改 build.sh 的路径解析"},
	}, true)
	tt.Frame()
	s.mu.Lock()
	st := s.sideOf(v)
	narrow := st != nil && st.narrow
	s.mu.Unlock()
	if !narrow {
		t.Fatalf("a 1000-wide window is not narrow; texts: %v", tt.Texts())
	}
	if tt.HasText("写更新说明") {
		t.Fatalf("the column is beside the page in a narrow window; texts: %v", tt.Texts())
	}
}

// TestNarrowWindowKeepsTheWayBack: a window too narrow for the list still
// has the rail's switch, so a sidebar folded by the width can be asked for
// and put back. (queue-r8-layout 3)
func TestNarrowWindowKeepsTheWayBack(t *testing.T) {
	s, tt := newShell(t)
	tt.SetSize(1000, 760)
	taskPage(t, s, t.TempDir())
	tt.Frame()
	if sidebarDrawn(tt) {
		t.Fatalf("a 1000-wide window shows the sidebar; texts: %v", tt.Texts())
	}
	if err := tt.Click("展开侧栏"); err != nil {
		t.Fatalf("the rail has no way back to the sidebar in a narrow window: %v; texts: %v", err, tt.Texts())
	}
	tt.Frame()
	if !sidebarDrawn(tt) {
		t.Fatalf("the sidebar was asked for and did not show; texts: %v", tt.Texts())
	}
	if err := tt.Click("收起侧栏"); err != nil {
		t.Fatalf("the sidebar it asked for has no way to fold again: %v; texts: %v", err, tt.Texts())
	}
	tt.Frame()
	if sidebarDrawn(tt) {
		t.Fatalf("the sidebar did not fold away again; texts: %v", tt.Texts())
	}
}
