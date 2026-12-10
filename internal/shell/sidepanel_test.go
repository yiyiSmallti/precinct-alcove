package shell

import (
	"fmt"
	"image/png"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/workspace"
)

// The right column of a task's page: its fixed tabs (item 10, Eta's
// structure), the 上下文 tab by default, and the shortcuts that bring a tab
// to the front and fold the column away.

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

// sideWide widens the column so every tab of a demo task fits, for tests
// that click tabs.
func sideWide(s *Shell, v *wsView) {
	s.mu.Lock()
	s.sideOf(v).width = 680
	s.mu.Unlock()
}

// TestSidePanelTabs: the column opens on 上下文, not a menu; its tabs bring
// their panels to the front, and no iOS simulator is offered.
func TestSidePanelTabs(t *testing.T) {
	s, tt := newShell(t)
	tt.SetSize(1280, 860)
	v := demo(t, s)
	s.mu.Lock()
	v.current = "chat-report"
	s.mu.Unlock()
	sideWide(s, v)
	tt.Frame()

	// 上下文 by default, and the tabs that have something to show.
	if st := sideNow(t, s, v); st.cur != sideContext || st.folded {
		t.Fatalf("the column does not open on 上下文: %+v", st)
	}
	for _, want := range []string{"上下文", "改动", "文件", "浏览器"} {
		if !tt.HasText(want) {
			t.Errorf("the tabs have no %q; texts: %v", want, tt.Texts())
		}
	}
	if tt.HasText("iOS") {
		t.Error("the column offers an iOS simulator")
	}
	// The title bar's old per-pane switches are gone.
	for _, gone := range []string{"打开浏览器", "收起文件"} {
		if tt.HasText(gone) {
			t.Errorf("the title bar still has %q", gone)
		}
	}
	// The 改动 tab carries +a −b.
	s.mu.Lock()
	ch := changesIn(v.tasks["chat-report"].session.Entries)
	s.mu.Unlock()
	if ch.added > 0 && !tt.HasText(fmt.Sprintf("+%d", ch.added)) {
		t.Errorf("the 改动 tab does not show +%d; texts: %v", ch.added, tt.Texts())
	}

	// 浏览器 brings the browser to the front of the same column.
	if err := tt.Click("浏览器"); err != nil {
		t.Fatalf("click 浏览器: %v; texts: %v", err, tt.Texts())
	}
	tt.Frame()
	if st := sideNow(t, s, v); st.cur != sideBrowser || !s.sideShown(v) {
		t.Fatalf("the 浏览器 tab did not come to the front: %+v", st)
	}
	if !tt.HasText("收起右栏") {
		t.Errorf("the column lost its switch; texts: %v", tt.Texts())
	}

	// 文件 brings its panel to the front, switching works, in one column.
	if err := tt.Click("文件"); err != nil {
		t.Fatalf("click 文件: %v; texts: %v", err, tt.Texts())
	}
	tt.Frame()
	if st := sideNow(t, s, v); st.cur != sideFiles {
		t.Fatalf("the 文件 tab did not come to the front: %+v", st)
	}
	if !tt.HasText("刷新文件") {
		t.Errorf("the 文件 panel is not shown; texts: %v", tt.Texts())
	}
	if err := tt.Click("上下文"); err != nil {
		t.Fatalf("click 上下文: %v", err)
	}
	tt.Frame()
	if st := sideNow(t, s, v); st.cur != sideContext {
		t.Fatalf("the 上下文 tab did not come back: %+v", st)
	}
}

// TestSidePanelShortcuts: ⇧⌘F brings the 文件 tab up and folds the column
// on a second press; the changes capsule opens it on 改动; a task without
// subagents has no 分工 tab.
func TestSidePanelShortcuts(t *testing.T) {
	s, tt := newShell(t)
	tt.SetSize(1280, 860)
	v := demo(t, s)
	s.mu.Lock()
	v.current = "chat-report"
	s.mu.Unlock()
	sideWide(s, v)
	tt.Frame()

	tt.Key(ui.Cmd|ui.Shift, ui.KeyF)
	tt.Frame()
	if st := sideNow(t, s, v); st.folded || st.cur != sideFiles {
		t.Fatalf("⇧⌘F did not bring 文件 to the front: %+v", st)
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
	if st := sideNow(t, s, v); st.folded || st.cur != sideChanges {
		t.Fatalf("the capsule did not open 改动: %+v", st)
	}

	// A task that started no subagent has no 分工 tab.
	s.mu.Lock()
	v.current = "chat-today"
	s.mu.Unlock()
	sideWide(s, v)
	tt.Frame()
	if tt.HasText("分工") {
		t.Errorf("a task without subagents shows a 分工 tab; texts: %v", tt.Texts())
	}
	tt.Key(ui.Cmd|ui.Shift, ui.KeyG)
	tt.Frame()
	if st := sideNow(t, s, v); st.cur == sideFengong {
		t.Fatalf("⇧⌘G opened 分工 for a task without subagents: %+v", st)
	}
}

// TestSidePanelNarrow: in a window too narrow for both, the column covers
// the conversation from the title bar's switch, and Escape folds it away.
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
	if err := tt.Click("显示右栏"); err != nil {
		t.Fatalf("no way to show the column: %v; texts: %v", err, tt.Texts())
	}
	tt.Frame()
	if !s.sideShown(v) {
		t.Fatalf("the switch did not cover the page with the column: %+v", sideNow(t, s, v))
	}
	if !tt.HasText("上下文") {
		t.Errorf("the covering column shows no tabs; texts: %v", tt.Texts())
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if s.sideShown(v) {
		t.Fatalf("Escape did not fold the covering column away: %+v", sideNow(t, s, v))
	}
}

// TestSidePanelFiles: the 文件 tab shows the tree and the preview at once;
// another file in the tree swaps the preview and the tree's selection
// follows; the folders the tree opened stay open; the tree folds to a strip.
func TestSidePanelFiles(t *testing.T) {
	s, tt := newShell(t)
	defer s.ClosePreviewServer()
	tt.SetSize(1280, 860)
	v := demo(t, s)
	s.mu.Lock()
	v.current = "chat-report"
	s.mu.Unlock()
	sideWide(s, v)
	tt.Frame()
	dir := v.ws.Dir
	clickTree := func(name string) {
		t.Helper()
		for deadline := time.Now().Add(3 * time.Second); ; {
			tt.Frame()
			if err := tt.Click(name); err == nil {
				return
			}
			if time.Now().After(deadline) {
				t.Fatalf("%s did not show in the tree; texts: %v", name, tt.Texts())
			}
			time.Sleep(15 * time.Millisecond)
		}
	}
	preview := func(name string) {
		t.Helper()
		path := filepath.Join(dir, name)
		until(t, tt, s, func() bool { return s.previewOf(v) != nil && s.previewOf(v).path == path })
		tt.Frame()
	}
	if err := tt.Click("文件"); err != nil {
		t.Fatalf("the column has no 文件 tab: %v; texts: %v", err, tt.Texts())
	}
	clickTree("data")
	clickTree("README.md")
	preview("README.md")

	// The tree is still there, left of the preview, with its folder open.
	for _, want := range []string{"刷新文件", "折叠文件树", "关闭预览", "summarize.py", "2026-07.csv"} {
		if !tt.HasText(want) {
			t.Errorf("the tree and the preview are not both shown: no %q; texts: %v", want, tt.Texts())
		}
	}
	tree, okTree := tt.Find("summarize.py")
	head, okHead := tt.Find("关闭预览")
	if !okTree || !okHead || tree.X+tree.W > head.X {
		t.Fatalf("the tree is not left of the preview: %v %v", tree, head)
	}

	// Another file in the tree: the preview swaps, the selection follows,
	// and the folder stays open.
	clickTree("summarize.py")
	preview("summarize.py")
	if s.selectedFile(v.ws.ID) != filepath.Join(dir, "summarize.py") {
		t.Errorf("the tree's selection is %q", s.selectedFile(v.ws.ID))
	}
	if !s.panels.open[filepath.Join(dir, "data")] {
		t.Error("the tree lost its opened folder")
	}

	// The tree folds to a strip, and comes back.
	if err := tt.Click("折叠文件树"); err != nil {
		t.Fatalf("click 折叠文件树: %v", err)
	}
	tt.Frame()
	if tt.HasText("刷新文件") || !tt.HasText("展开文件树") {
		t.Errorf("the tree did not fold to a strip; texts: %v", tt.Texts())
	}
	if err := tt.Click("展开文件树"); err != nil {
		t.Fatalf("click 展开文件树: %v", err)
	}
	tt.Frame()
	if !tt.HasText("刷新文件") || !tt.HasText("2026-07.csv") {
		t.Errorf("the tree did not come back; texts: %v", tt.Texts())
	}
}

// TestSidePanelScreens draws the column into $ALCOVE_SIDEPANEL_SCREENS (PNG,
// light and dark), for review: the tabs over 上下文, and the narrow window
// with the column over the page.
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
		tt.SetSize(1500, 820)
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
		s.sideOf(v).width = 700
		s.mu.Unlock()
		shot("side-panel-tabs")

		// 文件: the tree beside a code file.
		openTreeFile(t, tt, "summarize.py")
		until(t, tt, s, func() bool { return s.previewOf(v) != nil && filepath.Base(s.previewOf(v).path) == "summarize.py" })
		shot("side-panel-files")

		// Office: a .docx with no plugin installed.
		if err := os.WriteFile(filepath.Join(v.ws.Dir, "报告.docx"), []byte("PK"), 0o644); err == nil {
			s.mu.Lock()
			s.panels.dirs = nil
			s.mu.Unlock()
			openTreeFile(t, tt, "报告.docx")
			until(t, tt, s, func() bool { return s.previewOf(v) != nil && filepath.Base(s.previewOf(v).path) == "报告.docx" })
			shot("side-panel-office")
		}

		// Edit: on a personal workspace (an org's files are read-only), the
		// code file in the editor, with an unsaved change.
		dir2 := t.TempDir()
		code := "package main\n\nfunc main() {\n\tprintln(\"hi\")\n}\n"
		if err := os.WriteFile(filepath.Join(dir2, "main.go"), []byte(code), 0o644); err != nil {
			t.Fatal(err)
		}
		s.mu.Lock()
		s.workspaces = append(s.workspaces, workspace.Workspace{ID: "w-edit", Name: "代码练习", Dir: dir2, Profile: "ws-edit", Owner: "personal"})
		ve := s.view("w-edit")
		ve.current = ""
		s.focus("w-edit")
		s.panels.dirs = nil
		s.sideOf(ve).width = 700
		s.mu.Unlock()
		tt.Frame()
		openTreeFile(t, tt, "main.go")
		until(t, tt, s, func() bool { return s.previewOf(ve) != nil && filepath.Base(s.previewOf(ve).path) == "main.go" })
		tt.Frame()
		// Enter the editor directly: the click path is the tested one.
		s.mu.Lock()
		s.beginEdit(ve, ve.tasks[ve.current])
		s.mu.Unlock()
		tt.Frame()
		tt.Type("\n// edited\n")
		shot("side-panel-edit")

		tt.SetSize(900, 820)
		s.mu.Lock()
		s.sideOf(ve).show(sideContext)
		s.sideOf(ve).float = true
		s.mu.Unlock()
		shot("side-panel-narrow")
	}
}
