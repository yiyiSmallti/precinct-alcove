package shell

// 侧栏能收起来：窄窗里把左侧列表折掉，页面多出它的宽度，页面上方那一行的按钮把它
// 放回来。(queue-r5-layout 3)

import (
	"testing"

	"github.com/egoist/mygo/ui"
)

// sidebarDrawn reports whether the sidebar's list is there, by 新任务 at its
// tasks' line.
func sidebarDrawn(tt *ui.Tester) bool {
	_, ok := tt.Find("侧栏新任务")
	return ok
}

// TestSidebarFoldsAwayAndBack: the switch folds the sidebar away and brings it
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
// has the switch, so a sidebar folded by the width can be asked for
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
		t.Fatalf("there is no way back to the sidebar in a narrow window: %v; texts: %v", err, tt.Texts())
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

// TestFoldedSidebarKeepsTheFaces: folded, the sidebar is the bots' pictures
// alone, each still opening its conversation, and it stays folded the next
// time the window opens.
func TestFoldedSidebarKeepsTheFaces(t *testing.T) {
	s, tt := newShell(t)
	offSettings(s)
	tt.SetTitleBar(ui.TitleBar{Height: 52, Left: 74})
	tt.SetSize(1280, 860)
	s.mu.Lock()
	s.loadContacts()
	s.mu.Unlock()
	until(t, tt, s, func() bool { return len(s.bots.contacts) > 1 && !s.bots.loading })
	withAssistant(s)
	tt.Frame()
	place := deskRect(t, tt, "收起侧栏")
	if err := tt.Click("收起侧栏"); err != nil {
		t.Fatal(err)
	}
	// Folding saves the interface setting, whose reload rereads the plugins:
	// wait for it, then put the assistant back for the rail.
	s.saves.pending.Wait()
	withAssistant(s)
	tt.Move(900, 600)
	tt.Frame()
	tt.Frame()
	onRail := func(r ui.Rect) bool { mid := r.X + r.W/2; return mid >= 43 && mid <= 45 }
	for _, name := range []string{s.agentName(), "Loom", "Mason"} {
		r, ok := tt.Find(name)
		if !ok || !onRail(r) {
			t.Errorf("%s's picture is at %v (%v), not on the rail", name, r, ok)
		}
	}
	// The switch stands beside the window's buttons (14 to 74 across, centred
	// at 26) and does not move as the sidebar folds.
	if r := deskRect(t, tt, "展开侧栏"); r != place || r.X < 74 || r.Y+r.H/2 != 26 {
		t.Errorf("the switch went from %v to %v", place, r)
	}
	shot(t, tt, "sidebar-rail")
	if err := tt.Click("Loom"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	s.mu.Lock()
	ct, ok := s.contact(s.page)
	folded := s.settings.Interface.SidebarFolded
	s.sidebarOff, s.sidebarOn = false, false // as the window opens anew
	s.mu.Unlock()
	if !ok || ct.ID != "maker" {
		t.Errorf("Loom's picture opened %q", ct.ID)
	}
	tt.Frame()
	if !folded || sidebarDrawn(tt) {
		t.Errorf("the fold is not remembered (saved %v)", folded)
	}
}

// TestLinesMeet: what stands on the two sides of a line is on one line: the
// sidebar's foot with the status bar, and the split page's tabs, whose first
// line is the title bar's.
func TestLinesMeet(t *testing.T) {
	s, v, tt := testDesk(t)
	tt.SetTitleBar(ui.TitleBar{Height: 52, Left: 74})
	tt.SetSize(1440, 860)
	tt.Frame()
	tt.Frame()
	mid := func(name string) float32 {
		r := deskRect(t, tt, name)
		return r.Y + r.H/2
	}
	if a, b := mid("切换设备"), mid("账号与额度"); a-b > 0.5 || b-a > 0.5 {
		t.Errorf("the sidebar's foot is centred at %v, the status bar at %v", a, b)
	}
	if err := tt.RightClick("显示右栏"); err != nil {
		t.Fatal(err)
	}
	if err := tt.ChooseMenuItem("左右分屏"); err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	s.openTask(v, "chat-b")
	s.mu.Unlock()
	tt.Frame()
	tt.Frame()
	for _, name := range []string{"关闭标签「任务甲」", "关闭标签「任务乙」"} {
		if y := mid(name); y < 25 || y > 27 {
			t.Errorf("%s is centred at %v, not on the window's buttons' line", name, y)
		}
	}
}
