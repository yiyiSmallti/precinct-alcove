package shell

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
)

func TestShortcutBindings(t *testing.T) {
	for _, d := range windowShortcuts {
		k, err := parseChord(d.defaultKey.format(false))
		if err != nil || k != d.defaultKey {
			t.Fatalf("%s %v %v", d.id, k, err)
		}
	}
	for _, bad := range []string{"Q", "Shift+P", "Mod+Mod+U", "Mod+Escape", "Ctrl+NotAKey", "Mod+Left", "Mod+Backspace", "Alt+Up", "Mod+Shift+C", "Alt+F4"} {
		if _, err := parseChord(bad); err == nil {
			t.Errorf("accepted %s", bad)
		}
	}
	s, _ := newShell(t)
	st := &s.keys
	d := windowShortcuts[0]
	if err := st.save(d, []chord{{ui.Cmd, ui.KeyN}}); err == nil || !strings.Contains(err.Error(), "新任务") {
		t.Fatalf("conflict %v", err)
	}
	if err := st.save(d, []chord{{ui.Cmd, ui.KeyP}, {0, ui.KeyF3}}); err != nil {
		t.Fatal(err)
	}
	s.loadShortcuts()
	if len(st.bindings(d)) != 2 || s.shortcutHint("palette") != keyHint("P", false) {
		t.Fatal("reload")
	}
	if err := st.save(d, []chord{}); err != nil {
		t.Fatal(err)
	}
	s.loadShortcuts()
	if s.shortcutTip("搜索", "palette") != "搜索" {
		t.Fatal("disabled still displayed")
	}
	if err := st.save(d, nil); err != nil || s.shortcutHint("palette") != keyHint("K", false) {
		t.Fatalf("reset %v", err)
	}
}

func TestShortcutRecorder(t *testing.T) {
	s, tt := newShell(t)
	tt.Frame()
	click := func(label string) {
		t.Helper()
		if err := tt.Click(label); err != nil {
			t.Fatalf("%s: %v %v", label, err, tt.Texts())
		}
		tt.Frame()
	}
	click("快捷键")
	click("录制命令面板")
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if s.keys.recorder != nil || s.shortcutHint("palette") != keyHint("K", false) {
		t.Fatal("cancel changed the binding")
	}
	click("录制命令面板")
	tt.Key(ui.Cmd, ui.KeyN)
	tt.Frame()
	if !tt.HasText("冲突") || s.page != PageSettings {
		t.Fatalf("conflict: %v", tt.Texts())
	}
	tt.Key(ui.Cmd, ui.KeyP)
	tt.Frame()
	if s.keys.recorder != nil || s.shortcutHint("palette") != keyHint("P", false) {
		t.Fatalf("record: %v", tt.Texts())
	}
	tt.Frame()
	tt.Key(ui.Cmd, ui.KeyK)
	tt.Frame()
	if s.palette.open {
		t.Fatal("old binding still active")
	}
	tt.Key(ui.Cmd, ui.KeyP)
	tt.Frame()
	if !s.palette.open {
		t.Fatal("new binding missed")
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	click("禁用命令面板")
	tt.Frame()
	tt.Key(ui.Cmd, ui.KeyP)
	tt.Frame()
	if s.palette.open {
		t.Fatal("disabled still active")
	}
	click("重置命令面板")
	tt.Frame()
	tt.Key(ui.Cmd, ui.KeyK)
	tt.Frame()
	if !s.palette.open {
		t.Fatal("reset missed")
	}
}

func TestSettingJumpSearch(t *testing.T) {
	s, tt := newShell(t)
	tt.Frame()
	if err := tt.Click("搜索设置"); err != nil {
		t.Fatal(err)
	}
	tt.Type("压缩时机")
	tt.Frame()
	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	if s.prefs.tab != tabModel || !s.isSectionOpen("model:advanced", false) || s.finder.target != "压缩时机" {
		t.Fatalf("failed jump %v %v", s.finder, tt.Texts())
	}
	if r, ok := tt.Find("压缩时机"); !ok || r.Y < 0 || r.Y+r.H > 760 {
		t.Fatalf("target outside viewport %v", r)
	}
}

// A row far down the page is brought clear of its foot, where fadingPage
// hides a card it cuts, and the page can still be scrolled afterwards.
func TestSettingJumpClearsPageFoot(t *testing.T) {
	s, tt := newShell(t)
	tt.Frame()
	if err := tt.Click("搜索设置"); err != nil {
		t.Fatal(err)
	}
	tt.Type("代理")
	tt.Frame()
	tt.Key(0, ui.KeyEnter)
	for range 4 {
		tt.Frame()
	}
	r, ok := tt.Find("网络代理模式 手动")
	if s.prefs.tab != tabOther || !ok || r.Y < 60 || r.Y+r.H > 760-maxCover {
		t.Fatalf("target at %v %v", r, ok)
	}
	s.mu.Lock()
	s.finder.scroll.Y = 0
	s.mu.Unlock()
	tt.Frame()
	tt.Frame()
	if y := s.finder.scroll.Y; y != 0 {
		t.Fatalf("the jump holds the page at %v", y)
	}
}

func TestShortcutFile(t *testing.T) {
	s, tt := newShell(t)
	opened := make(chan string, 1)
	s.OpenPath = func(path string) error { opened <- path; return nil }
	tt.Frame()
	click := func(label string) {
		t.Helper()
		if err := tt.Click(label); err != nil {
			t.Fatalf("%s: %v %v", label, err, tt.Texts())
		}
		tt.Frame()
	}
	click("快捷键")
	click("用默认程序打开快捷键文件")
	path := filepath.Join(s.App.Layout.Root, "keybindings.json")
	if got := <-opened; got != path {
		t.Fatalf("opened %q", got)
	}
	if b, err := os.ReadFile(path); err != nil || string(b) != "{}\n" {
		t.Fatalf("%q %v", b, err)
	}
	click("禁用命令面板")
	if s.keys.problem != "" || s.shortcutHint("palette") != "" {
		t.Fatalf("edit after creating the file: %q", s.keys.problem)
	}

	// One bad entry keeps its default, is named, and spoils nothing else.
	if err := os.WriteFile(path, []byte(`{"palette":["Mod+P","Nope"],"tasks":["Mod+N"],"new":"x"}`), 0600); err != nil {
		t.Fatal(err)
	}
	click("重新读取快捷键文件")
	if s.shortcutHint("palette") != keyHint("K", false) || s.shortcutHint("tasks") != keyHint("N", false) {
		t.Fatal("fallback")
	}
	if !strings.Contains(s.keys.problem, "命令面板") || !strings.Contains(s.keys.problem, "新任务") {
		t.Fatalf("problems %q", s.keys.problem)
	}
	tt.Frame()
	click("只看有冲突")
	tt.Frame()
	for label, want := range map[string]bool{"录制新任务": true, "录制看板 · 任务": true, "录制命令面板": false} {
		if _, ok := tt.Find(label); ok != want {
			t.Errorf("conflicts filter: %s shown %v", label, ok)
		}
	}
	click("只看已修改")
	tt.Frame()
	if _, ok := tt.Find("录制新任务"); ok {
		t.Error("an unchanged command counts as changed")
	}
}

// The board's find shortcut only claims its key on the board; in the file
// editor ⌘F / Ctrl+F still opens the editor's own find bar.
func TestEditorFindReceivesShortcut(t *testing.T) {
	s, tt := newShell(t)
	defer s.ClosePreviewServer()
	tt.SetSize(1280, 860)
	v, dir := editWS(t, s, tt, map[string]string{"main.go": "package main\n"})
	file := filepath.Join(dir, "main.go")
	openTreeFile(t, tt, "main.go")
	until(t, tt, s, func() bool { return s.previewOf(v) != nil && s.previewOf(v).path == file })
	tt.Frame()
	if err := tt.Click("编辑"); err != nil {
		t.Fatalf("no 编辑 on a text file: %v; texts: %v", err, tt.Texts())
	}
	tt.Frame()
	if s.previewOf(v).edit == nil {
		t.Fatalf("the file is not being edited; texts: %v", tt.Texts())
	}
	tt.Key(ui.Cmd, ui.KeyF)
	tt.Frame()
	if !tt.Focused("Find") && !tt.Focused("查找") {
		t.Fatalf("editor find bar did not take the key; texts: %v", tt.Texts())
	}
	tt.Type("main")
	tt.Frame()
	if s.previewOf(v).edit.buf.Modified() {
		t.Fatal("typing in the find bar changed the buffer")
	}
}
