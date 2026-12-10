package shell

import (
	"image/png"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

// The right column of a task's page: the menu while nothing is open, the
// tabs of the panels that are, and the shortcuts that open and fold it.

// sideNow is the column's state for the page shown.
func sideNow(t *testing.T, s *Shell, v *wsView) sideState {
	t.Helper()
	s.mu.Lock()
	defer s.mu.Unlock()
	st := s.sideOf(v)
	if st == nil {
		t.Fatal("the page has no right column")
	}
	return *st
}

func sideHas(st sideState, p sidePanel) bool { return st.isOpen(p) }

// TestSidePanelMenuAndTabs: the empty column is the menu (no iOS); 浏览器
// opens in it under a tab; 文件 opens beside it and switching works; closing
// them all goes back to the menu.
func TestSidePanelMenuAndTabs(t *testing.T) {
	s, tt := newShell(t)
	tt.SetSize(1280, 860)
	v := demo(t, s)
	s.mu.Lock()
	v.current = "chat-report"
	s.mu.Unlock()
	tt.Frame()

	// The menu: what can be opened, each with its shortcut. No iOS, and no
	// 终端: this task has none.
	for _, want := range []string{"改动", "浏览器", "文件", "后台", "摘要", "⇧⌘D", "⇧⌘B", "⇧⌘F", "⇧⌘K", "⇧⌘I"} {
		if !tt.HasText(want) {
			t.Errorf("the menu has no %q; texts: %v", want, tt.Texts())
		}
	}
	if tt.HasText("iOS") {
		t.Error("the menu lists an iOS simulator")
	}
	if tt.HasText("终端") {
		t.Errorf("a task without a terminal lists 终端; texts: %v", tt.Texts())
	}
	if !tt.HasText("分工") {
		t.Errorf("a task with subagents has no 分工 in the menu; texts: %v", tt.Texts())
	}
	// The title bar's ways into the old panes are gone.
	for _, gone := range []string{"打开浏览器", "收起文件"} {
		if tt.HasText(gone) {
			t.Errorf("the title bar still has %q", gone)
		}
	}

	// 浏览器 opens in the column, under a tab.
	if err := tt.Click("浏览器"); err != nil {
		t.Fatalf("click 浏览器: %v; texts: %v", err, tt.Texts())
	}
	tt.Frame()
	st := sideNow(t, s, v)
	if len(st.open) != 1 || st.open[0] != sideBrowser || st.cur != sideBrowser {
		t.Fatalf("the column did not open 浏览器: %+v", st)
	}
	if !tt.HasText("浏览器") || !tt.HasText("关闭「浏览器」") {
		t.Errorf("the tab bar has no 浏览器 tab; texts: %v", tt.Texts())
	}
	if tt.HasText("改动") && tt.HasText("⇧⌘D") {
		t.Error("the menu still shows under an open panel")
	}

	// 文件 opens beside it: two tabs, and switching works.
	if err := tt.Click("打开面板"); err != nil {
		t.Fatalf("click 打开面板: %v; texts: %v", err, tt.Texts())
	}
	tt.Frame()
	if err := tt.Click("文件"); err != nil {
		t.Fatalf("the 打开面板 menu has no 文件: %v; texts: %v", err, tt.Texts())
	}
	tt.Frame()
	st = sideNow(t, s, v)
	if !sideHas(st, sideBrowser) || !sideHas(st, sideFiles) || st.cur != sideFiles {
		t.Fatalf("the column does not hold both tabs, 文件 in front: %+v", st)
	}
	for _, want := range []string{"浏览器", "文件", "关闭「浏览器」", "关闭「文件」"} {
		if !tt.HasText(want) {
			t.Errorf("the tab bar has no %q; texts: %v", want, tt.Texts())
		}
	}
	if err := tt.Click("浏览器"); err != nil {
		t.Fatalf("click the 浏览器 tab: %v", err)
	}
	tt.Frame()
	if st := sideNow(t, s, v); st.cur != sideBrowser {
		t.Fatalf("the 浏览器 tab did not come to the front: %+v", st)
	}

	// Closing them all goes back to the menu.
	if err := tt.Click("关闭「浏览器」"); err != nil {
		t.Fatalf("close 浏览器: %v", err)
	}
	tt.Frame()
	if st := sideNow(t, s, v); len(st.open) != 1 || st.cur != sideFiles {
		t.Fatalf("closing 浏览器 left %+v", st)
	}
	if err := tt.Click("关闭「文件」"); err != nil {
		t.Fatalf("close 文件: %v", err)
	}
	tt.Frame()
	if st := sideNow(t, s, v); len(st.open) != 0 || st.cur != "" {
		t.Fatalf("closing the last tab left %+v", st)
	}
	for _, want := range []string{"改动", "浏览器", "文件", "⇧⌘F"} {
		if !tt.HasText(want) {
			t.Errorf("the menu did not come back: no %q; texts: %v", want, tt.Texts())
		}
	}
}

// TestSidePanelShortcuts: ⇧⌘F opens the 文件 panel from anywhere on the
// page, and pressed again folds the column away; the 改动 tab shows +a −b; a
// task without subagents has no 分工.
func TestSidePanelShortcuts(t *testing.T) {
	s, tt := newShell(t)
	tt.SetSize(1280, 860)
	v := demo(t, s)
	s.mu.Lock()
	v.current = "chat-report"
	s.mu.Unlock()
	tt.Frame()

	tt.Key(ui.Cmd|ui.Shift, ui.KeyF)
	tt.Frame()
	st := sideNow(t, s, v)
	if st.folded || st.cur != sideFiles || !sideHas(st, sideFiles) {
		t.Fatalf("⇧⌘F did not open the 文件 panel: %+v", st)
	}
	tt.Key(ui.Cmd|ui.Shift, ui.KeyF)
	tt.Frame()
	if st := sideNow(t, s, v); !st.folded {
		t.Fatalf("⇧⌘F again did not fold the column: %+v", st)
	}
	// The changes capsule shows while the column is folded; a click opens
	// the column on 改动.
	if !tt.HasText("改动的文件") {
		t.Fatalf("the folded column has no changes capsule; texts: %v", tt.Texts())
	}
	if err := tt.Click("改动的文件"); err != nil {
		t.Fatalf("click 改动的文件: %v", err)
	}
	tt.Frame()
	st = sideNow(t, s, v)
	if st.folded || st.cur != sideChanges {
		t.Fatalf("the capsule did not open the column on 改动: %+v", st)
	}
	s.mu.Lock()
	ch := changesIn(v.tasks["chat-report"].session.Entries)
	s.mu.Unlock()
	for _, want := range []string{"+" + strconv.Itoa(ch.added), "−" + strconv.Itoa(ch.removed)} {
		if !tt.HasText(want) {
			t.Errorf("the 改动 tab does not show %q; texts: %v", want, tt.Texts())
		}
	}
	// A panel with nothing in it says why, and cannot be opened.
	tt.Key(ui.Cmd|ui.Shift, ui.KeyD)
	tt.Frame()
	if st := sideNow(t, s, v); !st.folded {
		t.Fatalf("⇧⌘D on the 改动 panel did not fold the column: %+v", st)
	}

	// A task that started no subagent has no 分工.
	s.mu.Lock()
	v.current = "chat-today"
	s.mu.Unlock()
	tt.Frame()
	if tt.HasText("分工") {
		t.Errorf("a task without subagents lists 分工; texts: %v", tt.Texts())
	}
	tt.Key(ui.Cmd|ui.Shift, ui.KeyG)
	tt.Frame()
	if st := sideNow(t, s, v); len(st.open) != 0 {
		t.Fatalf("⇧⌘G opened a panel for a task without subagents: %+v", st)
	}
}

// TestSidePanelNarrow: in a window too narrow for both, the column covers
// the conversation and Escape folds it away.
func TestSidePanelNarrow(t *testing.T) {
	s, tt := newShell(t)
	tt.SetSize(900, 860)
	v := demo(t, s)
	s.mu.Lock()
	v.current = "chat-report"
	s.mu.Unlock()
	tt.Frame()

	// A narrow window does not cover the page until the column is asked for.
	if s.sideShown(v) {
		t.Fatal("the column covers the page before it was asked for")
	}
	tt.Key(ui.Cmd|ui.Shift, ui.KeyB)
	tt.Frame()
	if st := sideNow(t, s, v); !s.sideShown(v) || st.cur != sideBrowser {
		t.Fatalf("the narrow window did not cover the page with 浏览器: %+v", st)
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if s.sideShown(v) {
		t.Fatalf("Escape did not take the covering column away: %+v", sideNow(t, s, v))
	}
}

// TestSidePanelScreens draws the column into $ALCOVE_SIDEPANEL_SCREENS (PNG,
// light and dark), for review: the menu, the tabs with 浏览器 and 文件 open,
// and the narrow window with the column over the page.
func TestSidePanelScreens(t *testing.T) {
	dir := os.Getenv("ALCOVE_SIDEPANEL_SCREENS")
	if dir == "" {
		t.Skip("set ALCOVE_SIDEPANEL_SCREENS to a folder")
	}
	os.MkdirAll(dir, 0o755)
	for _, dark := range []bool{false, true} {
		s, tt := newShell(t)
		tt.SetDark(dark)
		tt.SetScale(2)
		tt.SetSize(1280, 800)
		tt.SetTitleBar(ui.TitleBar{Height: 38, Left: 78})
		v := demo(t, s)
		suffix := map[bool]string{false: "light", true: "dark"}[dark]
		shot := func(name string) {
			tt.Frame()
			tt.Advance(time.Second)
			tt.Frame()
			f, err := os.Create(filepath.Join(dir, name+"-"+suffix+".png"))
			if err != nil {
				t.Fatal(err)
			}
			png.Encode(f, tt.Image())
			f.Close()
		}
		s.mu.Lock()
		v.current = "chat-report"
		s.mu.Unlock()
		shot("side-panel-menu")
		s.mu.Lock()
		st := s.sideOf(v)
		st.show(sideBrowser)
		st.show(sideFiles)
		s.mu.Unlock()
		shot("side-panel-tabs")
		tt.SetSize(900, 800)
		s.mu.Lock()
		s.sideOf(v).show(sideSummary)
		s.mu.Unlock()
		shot("side-panel-narrow")
	}
}
