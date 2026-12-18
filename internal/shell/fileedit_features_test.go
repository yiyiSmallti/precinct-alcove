package shell

import (
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/editorx"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/worktree"
	"github.com/yiyiSmallti/precinct-alcove/internal/filepreview"
)

// TestEditorSettingsPersistAndApply: toggling editor preferences in 设置 > 通用 > 编辑器
// saves to settings.json and updates open editors immediately.
func TestEditorSettingsPersistAndApply(t *testing.T) {
	s, tt := newShell(t)
	defer s.ClosePreviewServer()
	tt.SetSize(1280, 1600)

	s.mu.Lock()
	s.page = PageSettings
	s.prefs.tab = tabOther
	s.setSectionOpen("other:editor", true)
	s.mu.Unlock()
	tt.Frame()

	for _, want := range []string{"编辑器", "自动保存", "保存时格式化", "缩进方式", "自动换行", "行尾符"} {
		if !tt.HasText(want) {
			t.Fatalf("editor settings missing %q; texts: %v", want, tt.Texts())
		}
	}

	// The switch stands right of its label.
	flip := func(label string, on func() bool) {
		t.Helper()
		tt.Advance(time.Second) // the section has opened
		r, ok := tt.Find(label)
		if !ok {
			t.Fatalf("no row %q", label)
		}
		for x := r.X + r.W; x < r.X+r.W+80 && !on(); x += 12 {
			tt.ClickAt(x, r.Y+r.H/2)
			tt.Frame()
		}
		if !on() {
			t.Fatalf("no switch answers on the row %q", label)
		}
	}
	flip("自动保存", func() bool { return s.settings.Editor.AutoSave })
	flip("保存时格式化", func() bool { return s.settings.Editor.FormatOnSave })
	until(t, tt, s, func() bool {
		st, err := s.App.Settings()
		return err == nil && st.Editor.AutoSave && st.Editor.FormatOnSave
	})
}

// editFile opens name from the tree and 编辑s it.
func editFile(t *testing.T, s *Shell, tt *ui.Tester, v *wsView, dir, name string) *filePreviewState {
	t.Helper()
	openTreeFile(t, tt, name)
	file := filepath.Join(dir, name)
	until(t, tt, s, func() bool { return s.previewOf(v) != nil && s.previewOf(v).path == file })
	tt.Frame()
	click(t, tt, "编辑")
	s.mu.Lock()
	defer s.mu.Unlock()
	fp := s.previewOf(v)
	if fp == nil || fp.edit == nil {
		t.Fatalf("%s is not being edited; texts: %v", name, tt.Texts())
	}
	return fp
}

// put makes the edit's text text, as typing would.
func put(s *Shell, fp *filePreviewState, text string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	fp.edit.buf.Edit(editor.Edit{Start: 0, End: fp.edit.buf.Len(), Text: text})
}

func onDisk(t *testing.T, fp *filePreviewState) string {
	t.Helper()
	b, err := os.ReadFile(fp.path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func editorShell(t *testing.T, prefs app.EditorSettings) (*Shell, *ui.Tester) {
	t.Helper()
	s, tt := newShell(t)
	t.Cleanup(s.ClosePreviewServer)
	t.Cleanup(s.CloseEdits)
	tt.SetSize(1800, 860)
	s.mu.Lock()
	s.settings.Editor = prefs
	s.mu.Unlock()
	return s, tt
}

// TestEditorAutoSave: the pause after the last change saves, also when
// another tab came to the front, and never over what someone else wrote.
func TestEditorAutoSave(t *testing.T) {
	s, tt := editorShell(t, app.EditorSettings{AutoSave: true, AutoSaveDelayMs: 250})
	v, dir := editWS(t, s, tt, map[string]string{"a.txt": "a\n", "b.txt": "b\n"})
	a := editFile(t, s, tt, v, dir, "a.txt")
	put(s, a, "a1\n")
	tt.Frame()
	click(t, tt, "b.txt") // no question: it is saved on its own
	until(t, tt, s, func() bool { return s.previewOf(v) != a })
	until(t, tt, s, func() bool { return !a.edit.dirty() })
	if got := onDisk(t, a); got != "a1\n" {
		t.Fatalf("a tab behind another was not saved: %q", got)
	}

	s.mu.Lock()
	s.switchToFile(v, a.path)
	s.mu.Unlock()
	tt.Frame()
	if err := os.WriteFile(a.path, []byte("theirs\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	put(s, a, "mine\n")
	until(t, tt, s, func() bool { return a.edit.conflict })
	tt.Frame()
	if got := onDisk(t, a); got != "theirs\n" {
		t.Fatalf("自动保存 wrote over the other change: %q", got)
	}
	if !tt.HasText("文件已被修改") || !tt.HasText("自动保存已暂停") {
		t.Fatalf("the conflict does not show; texts: %v", tt.Texts())
	}
	// More typing does not save either, until the user chooses.
	put(s, a, "mine 2\n")
	for until := time.Now().Add(600 * time.Millisecond); time.Now().Before(until); time.Sleep(20 * time.Millisecond) {
		tt.Frame()
	}
	if got := onDisk(t, a); got != "theirs\n" {
		t.Fatalf("自动保存 went on over a conflict: %q", got)
	}
	click(t, tt, "覆盖")
	if got := onDisk(t, a); got != "mine 2\n" {
		t.Fatalf("覆盖 wrote %q", got)
	}
}

// TestEditorSaveWhileTyping: what is typed while a save is on its way is not
// taken for saved, and is saved after.
func TestEditorSaveWhileTyping(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the formatter is a shell script")
	}
	s, tt := editorShell(t, app.EditorSettings{FormatOnSave: true, FormatCommand: "sh -c 'sleep 0.4; tr a-z A-Z'"})
	v, dir := editWS(t, s, tt, map[string]string{"a.txt": "one\n"})
	fp := editFile(t, s, tt, v, dir, "a.txt")
	put(s, fp, "two\n")
	tt.Frame()
	click(t, tt, "保存")
	put(s, fp, "two three\n")
	until(t, tt, s, func() bool { return !fp.edit.saving })
	s.mu.Lock()
	dirty, text := fp.edit.dirty(), fp.edit.buf.String()
	s.mu.Unlock()
	if got := onDisk(t, fp); got != "TWO\n" || text != "two three\n" || !dirty {
		t.Fatalf("disk %q, editor %q, unsaved %v", got, text, dirty)
	}
	// Going back to the text as it was opened is still a change of the file.
	put(s, fp, "one\n")
	s.mu.Lock()
	dirty = fp.edit.dirty()
	s.mu.Unlock()
	if !dirty {
		t.Fatal("the editor and the file differ, and it does not say so")
	}
	click(t, tt, "保存")
	until(t, tt, s, func() bool { return !fp.edit.saving && !fp.edit.dirty() })
	if got := onDisk(t, fp); got != "ONE\n" || fp.edit.buf.String() != got {
		t.Fatalf("disk %q, editor %q", got, fp.edit.buf.String())
	}
}

// TestEditorFormatFailureSaves: a formatter that fails keeps and saves the
// text as it was typed.
func TestEditorFormatFailureSaves(t *testing.T) {
	s, tt := editorShell(t, app.EditorSettings{FormatOnSave: true, InsertFinalNewline: true, FormatCommand: "alcove-no-such-tool"})
	v, dir := editWS(t, s, tt, map[string]string{"a.txt": "one\n"})
	fp := editFile(t, s, tt, v, dir, "a.txt")
	put(s, fp, "two")
	tt.Frame()
	click(t, tt, "保存")
	until(t, tt, s, func() bool { return !fp.edit.saving && !fp.edit.dirty() })
	if got := onDisk(t, fp); got != "two\n" || !strings.Contains(fp.edit.statusNote, "没有格式化") {
		t.Fatalf("disk %q, note %q", got, fp.edit.statusNote)
	}
}

// TestEditorFormatOnSaveGo: the local gofmt runs on what is saved.
func TestEditorFormatOnSaveGo(t *testing.T) {
	if _, err := exec.LookPath("gofmt"); err != nil {
		t.Skip("no gofmt")
	}
	s, tt := editorShell(t, app.EditorSettings{AutoSave: true, AutoSaveDelayMs: 250, FormatOnSave: true})
	v, dir := editWS(t, s, tt, map[string]string{"a.go": "package a\n"})
	fp := editFile(t, s, tt, v, dir, "a.go")
	put(s, fp, "package a\nfunc   f(a int,b int)int{return a+b}\n")
	tt.Frame()
	until(t, tt, s, func() bool { return !fp.edit.dirty() })
	if got := onDisk(t, fp); !strings.Contains(got, "func f(a int, b int) int") || got != fp.edit.buf.String() {
		t.Fatalf("not formatted: %q", got)
	}
}

// TestEditorCloseAsks: closing a tab with unsaved changes asks, whichever
// way it is closed, and opening the file again keeps the edit.
func TestEditorCloseAsks(t *testing.T) {
	s, tt := editorShell(t, app.EditorSettings{})
	v, dir := editWS(t, s, tt, map[string]string{"a.txt": "a\n", "b.txt": "b\n"})
	fp := editFile(t, s, tt, v, dir, "a.txt")
	put(s, fp, "a1\n")
	tt.Frame()
	s.openFilePreview(v.ws.ID, fp.path, nil, 0)
	s.mu.Lock()
	same := s.previewOf(v) == fp
	s.mu.Unlock()
	if !same {
		t.Fatal("opening the file again replaced its edit")
	}
	click(t, tt, "关闭「a.txt」")
	if !tt.HasText("有未保存的修改") {
		t.Fatalf("the tab did not ask; texts: %v", tt.Texts())
	}
	click(t, tt, "取消")
	click(t, tt, "b.txt")
	if !tt.HasText("有未保存的修改") {
		t.Fatalf("another file did not ask; texts: %v", tt.Texts())
	}
	click(t, tt, "取消")
	if n := s.SaveEdits(); n != 1 || !s.EditsUnsaved() {
		t.Fatalf("quitting would lose the file: %d unsaved", n)
	}
	// A workspace with unsaved files does not go.
	s.mu.Lock()
	s.removeWorkspaceUndoable(v)
	hidden := s.hiddenWS[v.ws.ID]
	s.notice = ""
	s.mu.Unlock()
	if hidden {
		t.Fatal("the workspace went with an unsaved file")
	}
	click(t, tt, "关闭「a.txt」")
	click(t, tt, "保存并继续")
	s.mu.Lock()
	open := s.hasFileTab(v, fp.path)
	s.mu.Unlock()
	if got := onDisk(t, fp); got != "a1\n" || open {
		t.Fatalf("保存并继续: disk %q, tab open %v", got, open)
	}
	// 放弃修改 closes it as the file is.
	fp = editFile(t, s, tt, v, dir, "a.txt")
	put(s, fp, "a2\n")
	tt.Frame()
	click(t, tt, "关闭「a.txt」")
	click(t, tt, "放弃修改")
	s.mu.Lock()
	open = s.hasFileTab(v, fp.path)
	s.mu.Unlock()
	if got := onDisk(t, fp); got != "a1\n" || open {
		t.Fatalf("放弃修改: disk %q, tab open %v", got, open)
	}
}

// TestEditorKeepsEditsOfRemovedTask: a task that goes leaves its unsaved
// files in the workspace's own column.
func TestEditorKeepsEditsOfRemovedTask(t *testing.T) {
	s, tt := editorShell(t, app.EditorSettings{})
	v, dir := editWS(t, s, tt, map[string]string{"a.txt": "a\n"})
	fp := editFile(t, s, tt, v, dir, "a.txt")
	put(s, fp, "a1\n")
	s.mu.Lock()
	defer s.mu.Unlock()
	id := fileTabID(fp.path)
	tk := &taskView{}
	tk.side.previews = map[string]*filePreviewState{id: fp}
	v.homeSide = sideState{}
	s.keepTaskEdits(v, tk)
	if v.homeSide.preview(id) != fp || v.homeSide.find(id) == nil || fp.edit.closed {
		t.Fatal("the edit went with the task")
	}

	// An edit in the task's worktree has nowhere to go: the task stays.
	wt := &taskView{}
	wt.meta.Worktree = &worktree.Info{}
	wt.side.previews = map[string]*filePreviewState{id: fp}
	s.removeTask(v, wt)
	if fp.edit.closed || wt.side.previews[id] != fp || !strings.Contains(s.notice, "还没保存") {
		t.Fatalf("a task with unsaved changes in its worktree went; notice %q", s.notice)
	}
}

// TestEditorRefusesWhatItWouldGarble: text of another encoding does not open
// for editing.
func TestEditorRefusesWhatItWouldGarble(t *testing.T) {
	s, tt := editorShell(t, app.EditorSettings{})
	v, dir := editWS(t, s, tt, map[string]string{"a.txt": "\xc4\xe3\xba\xc3 abc\n"})
	openTreeFile(t, tt, "a.txt")
	until(t, tt, s, func() bool { return s.previewOf(v) != nil })
	s.mu.Lock()
	defer s.mu.Unlock()
	fp := &filePreviewState{path: filepath.Join(dir, "a.txt"), meta: filepreview.FileMeta{Kind: filepreview.KindCode}}
	s.beginEditAt(v, nil, fp, nil)
	if fp.edit != nil || !strings.Contains(s.notice, "UTF-8") {
		t.Fatalf("a GBK file opened for editing; notice %q", s.notice)
	}
}

// TestEditorLongLine: a line of megabytes opens without wrap and colours,
// and typing in it stays quick.
func TestEditorLongLine(t *testing.T) {
	s, tt := editorShell(t, app.EditorSettings{})
	v, dir := editWS(t, s, tt, map[string]string{"a.json": `{"a":"` + strings.Repeat("x ", 900_000) + `"}`})
	fp := editFile(t, s, tt, v, dir, "a.json")
	if fp.edit.st.SoftWrap || fp.edit.buf.Language() != nil && fp.edit.buf.Language().Name == "JSON" {
		t.Fatal("a line of 1.8 MB wraps and is coloured")
	}
	from := time.Now()
	for range 5 {
		tt.Type("y")
		tt.Frame()
	}
	if d := time.Since(from); d > 5*time.Second {
		t.Fatalf("five keys took %v", d)
	}
}

// TestEditorOutlineDefRefsAndStatusBar: tests Outline panel jump, cross-file
// Go to Definition, Find References, and status bar controls.
func TestEditorOutlineDefRefsAndStatusBar(t *testing.T) {
	s, tt := newShell(t)
	defer s.ClosePreviewServer()
	tt.SetSize(1800, 860)

	srcA := "package main\n\nfunc main() {\n\tTargetFunc()\n}\n"
	srcB := "package main\n\nfunc TargetFunc() {}\n"
	v, dir := editWS(t, s, tt, map[string]string{
		"main.go":   srcA,
		"helper.go": srcB,
	})
	fileA := filepath.Join(dir, "main.go")
	fileB := filepath.Join(dir, "helper.go")

	openTreeFile(t, tt, "main.go")
	until(t, tt, s, func() bool { return s.previewOf(v) != nil && s.previewOf(v).path == fileA })
	tt.Frame()
	if err := tt.Click("编辑"); err != nil {
		t.Fatalf("click 编辑: %v", err)
	}
	tt.Frame()

	// Open Outline and verify main symbol appears.
	if err := tt.Click("大纲"); err != nil {
		t.Fatalf("click 大纲: %v", err)
	}
	tt.Frame()
	if !tt.HasText("大纲（1）") || !tt.HasText("main") {
		t.Fatalf("outline did not show main symbol; texts: %v", tt.Texts())
	}

	// Place caret on TargetFunc and find references.
	s.mu.Lock()
	fp := s.previewOf(v)
	fp.edit.st.GoTo(editor.Pos{Line: 3, Col: 3})
	s.mu.Unlock()
	tt.Frame()
	if err := tt.Click("引用"); err != nil {
		t.Fatalf("click 引用: %v", err)
	}
	tt.Frame()
	if !tt.HasText("引用：TargetFunc（2）") {
		t.Fatalf("references panel missing TargetFunc matches; texts: %v", tt.Texts())
	}

	// Click 定义 -> jumps directly to helper.go:3.
	if err := tt.Click("定义"); err != nil {
		t.Fatalf("click 定义: %v", err)
	}
	tt.Frame()
	tt.Frame()
	s.mu.Lock()
	curPath := ""
	curLine := -1
	if cur := s.previewOf(v); cur != nil && cur.edit != nil {
		curPath = cur.path
		curLine = cur.edit.st.CursorPos().Line
	}
	s.mu.Unlock()
	if filepath.Clean(curPath) != filepath.Clean(fileB) || curLine != 2 {
		t.Fatalf("goto definition landed on %s line %d, want %s line 2", curPath, curLine, fileB)
	}
}

// TestEditorMarkdownSplitAndToolbar: Markdown formatting toolbar modifies text
// and side-by-side preview stays open across ⌘S saves.
func TestEditorMarkdownSplitAndToolbar(t *testing.T) {
	s, tt := newShell(t)
	defer s.ClosePreviewServer()
	tt.SetSize(1800, 860)

	v, dir := editWS(t, s, tt, map[string]string{"doc.md": "hello\n"})
	file := filepath.Join(dir, "doc.md")
	openTreeFile(t, tt, "doc.md")
	until(t, tt, s, func() bool { return s.previewOf(v) != nil && s.previewOf(v).path == file })
	tt.Frame()
	if err := tt.Click("编辑"); err != nil {
		t.Fatalf("click 编辑: %v", err)
	}
	tt.Frame()

	// Select "hello" and click 粗体.
	s.mu.Lock()
	s.previewOf(v).edit.st.Select(0, 5)
	s.mu.Unlock()
	tt.Frame()
	if err := tt.Click("粗体"); err != nil {
		t.Fatalf("click 粗体: %v; texts: %v", err, tt.Texts())
	}
	tt.Frame()

	// Enable side-by-side preview.
	if err := tt.Click("并排预览"); err != nil {
		t.Fatalf("click 并排预览: %v", err)
	}
	tt.Frame()
	if !tt.HasText("实时预览") {
		t.Fatalf("side-by-side preview did not open; texts: %v", tt.Texts())
	}

	// ⌘S saves to disk and stays in split editor.
	tt.Key(ui.Cmd, ui.KeyS)
	tt.Frame()
	got, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(got), "**hello**") {
		t.Fatalf("saved markdown missing bold text: %q", string(got))
	}
	if s.previewOf(v).edit == nil {
		t.Fatal("split preview should keep editor open on save")
	}
}

// TestMarkdownPictures: the preview shows the workspace's pictures alone.
func TestMarkdownPictures(t *testing.T) {
	root, outside := t.TempDir(), t.TempDir()
	const svg = `<svg xmlns="http://www.w3.org/2000/svg" width="4" height="4"><path d="M0 0h4v4z"/></svg>`
	for _, p := range []string{filepath.Join(root, "a b.svg"), filepath.Join(outside, "x.svg")} {
		if err := os.WriteFile(p, []byte(svg), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	load := imagesWithin(root, filepath.Join(root, "docs"))
	if err := os.Mkdir(filepath.Join(root, "docs"), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := load("../a%20b.svg"); err != nil {
		t.Errorf("a picture of the workspace: %v", err)
	}
	bad := []string{filepath.Join(outside, "x.svg"), "../../" + filepath.Base(outside) + "/x.svg", "https://example.com/x.png"}
	if os.Symlink(outside, filepath.Join(root, "docs", "link")) == nil {
		bad = append(bad, "link/x.svg")
	}
	for _, u := range bad {
		if _, err := load(u); err == nil {
			t.Errorf("%s loaded", u)
		}
	}
}

// TestEditorCSVTable: a cell is chosen and edited, rows and columns come and
// go, and the file keeps how the rest was written.
func TestEditorCSVTable(t *testing.T) {
	s, tt := editorShell(t, app.EditorSettings{})
	v, dir := editWS(t, s, tt, map[string]string{"a.csv": "name,\"note\"\n\"zoe\",10\namy,9\n"})
	fp := editFile(t, s, tt, v, dir, "a.csv")
	cs := fp.edit.csvEdit
	click(t, tt, "amy")
	if !tt.HasText("第 2 行 · name") {
		t.Fatalf("the cell is not chosen; texts: %v", tt.Texts())
	}
	tt.Key(0, ui.KeyEnter) // to the bar
	tt.Frame()
	tt.Frame()
	tt.Key(ui.Cmd, ui.KeyA)
	tt.Type("ann, b")
	tt.Frame()
	if !fp.edit.dirty() {
		t.Fatal("a cell being typed in does not count as unsaved")
	}
	tt.Key(ui.Cmd, ui.KeyS) // saves what the bar has, without Enter
	tt.Frame()
	if got := onDisk(t, fp); got != "name,\"note\"\n\"zoe\",10\n\"ann, b\",9\n" {
		t.Fatalf("saved %q", got)
	}
	click(t, tt, "note") // sorts
	s.mu.Lock()
	first := cs.view[0]
	s.mu.Unlock()
	if first != 2 || !tt.HasText("筛选和排序只影响显示，文件里的行序不变") || fp.edit.dirty() {
		t.Fatalf("sorted: first row %d, texts %v", first, tt.Texts())
	}
	click(t, tt, "清除排序")

	s.mu.Lock()
	cs.choose(fp.edit.buf, 1, 0)
	s.mu.Unlock()
	tt.Frame()
	click(t, tt, "+ 行")
	if got := fp.edit.buf.String(); got != "name,\"note\"\n\"zoe\",10\n,\n\"ann, b\",9\n" {
		t.Fatalf("+ 行: %q", got)
	}
	s.mu.Lock()
	lost := cs.paste(fp.edit.buf, "p\tq\tr\ns\tt")
	s.mu.Unlock()
	if got := fp.edit.buf.String(); got != "name,\"note\"\n\"zoe\",10\np,q\n\"s\",t\n" || lost != 1 {
		t.Fatalf("paste: %q, %d lost", got, lost)
	}
	tt.Frame()
	click(t, tt, "撤销")
	click(t, tt, "删行")
	click(t, tt, "+ 列")
	if got := fp.edit.buf.String(); !strings.HasPrefix(got, "name,列 2,\"note\"\n") || strings.Count(got, "\n") != 3 {
		t.Fatalf("删行 and + 列: %q", got)
	}
	click(t, tt, "删列")
	if got := fp.edit.buf.String(); got != "name,\"note\"\n\"zoe\",10\n\"ann, b\",9\n" {
		t.Fatalf("back to where it was: %q", got)
	}
	// A renamed column is the header's cell.
	if err := tt.RightClick("note"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.ChooseMenuItem("修改列名"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	tt.Frame()
	tt.Key(ui.Cmd, ui.KeyA)
	tt.Type("n")
	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	if got := fp.edit.buf.String(); !strings.HasPrefix(got, "name,\"n\"\n") {
		t.Fatalf("修改列名: %q", got)
	}
	click(t, tt, "源码")
	if tt.HasText("+ 行") || !tt.HasText("转到行") {
		t.Fatalf("the source does not show; texts: %v", tt.Texts())
	}
}

const runNotebook = `{"cells": [
 {"cell_type": "code", "execution_count": null, "metadata": {}, "outputs": [], "source": ["x = 6\n", "print('NB', x * 7)"]},
 {"cell_type": "code", "execution_count": null, "metadata": {}, "outputs": [], "source": ["import time\n", "print('on', x, flush=True)\n", "while True: time.sleep(0.05)"]}
], "metadata": {"keep": 1}, "nbformat": 4, "nbformat_minor": 4}`

// TestEditorNotebook: the code runs only once the user trusts it, its output
// saves with the file, and a cell that does not end can be stopped.
func TestEditorNotebook(t *testing.T) {
	if _, ok := editorx.FindPython(t.TempDir(), t.TempDir()); !ok {
		t.Skip("no Python on this computer")
	}
	s, tt := editorShell(t, app.EditorSettings{})
	v, dir := editWS(t, s, tt, map[string]string{"a.ipynb": runNotebook})
	fp := editFile(t, s, tt, v, dir, "a.ipynb")
	ns := fp.edit.nbEdit
	click(t, tt, "全部运行")
	if !tt.HasText("运行这个笔记本里的代码？") || ns.kernel != nil {
		t.Fatalf("it ran without asking; texts: %v", tt.Texts())
	}
	click(t, tt, "取消")
	click(t, tt, "全部运行")
	click(t, tt, "信任并运行")
	until(t, tt, s, func() bool { return tt.HasText("NB 42") && tt.HasText("on 6") })
	click(t, tt, "停止")
	until(t, tt, s, func() bool { return ns.running == 0 })
	tt.Frame()
	if !tt.HasText("全部运行") || ns.kernel == nil {
		t.Fatalf("stopping a cell ended more than it; texts: %v", tt.Texts())
	}
	click(t, tt, "保存")
	if got := onDisk(t, fp); !strings.Contains(got, "NB 42") || !strings.Contains(got, `"keep": 1`) || strings.Contains(got, `"id"`) || fp.edit.dirty() {
		t.Fatalf("saved %s", got)
	}

	// Cells: typing counts as a change, 删除 can be undone.
	s.mu.Lock()
	cell := ns.nb.Cells[0]
	ns.cells[cell.Key].buf.Edit(editor.Edit{Text: "# new\n"})
	s.mu.Unlock()
	tt.Frame()
	if !tt.HasText("未保存") {
		t.Fatal("typing in a cell does not count as unsaved")
	}
	s.mu.Lock()
	ns.deleted = append(ns.deleted, nbDeleted{0, ns.nb.Delete(0)})
	ns.rev++
	s.mu.Unlock()
	tt.Frame()
	click(t, tt, "撤销删除")
	if len(ns.nb.Cells) != 2 || ns.nb.Cells[0] != cell || !strings.HasPrefix(cell.Source, "# new\n") {
		t.Fatalf("撤销删除: %+v", ns.nb.Cells)
	}
	click(t, tt, "源码")
	if got := fp.edit.buf.String(); !strings.Contains(got, "# new") {
		t.Fatalf("the source lacks the edit: %s", got)
	}
	click(t, tt, "笔记本")
	if ns.nb.Cells[0] != cell {
		t.Fatal("looking at the source lost the cells")
	}

	// 重启 Python asks while there are variables to lose.
	k := ns.kernel
	click(t, tt, "重启 Python")
	if !tt.HasText("所有变量会清空") || ns.kernel != k {
		t.Fatalf("it restarted without asking; texts: %v", tt.Texts())
	}
	click(t, tt, "取消")

	// Closing the tab ends the Python.
	click(t, tt, "关闭「a.ipynb」")
	click(t, tt, "放弃修改")
	for until := time.Now().Add(20 * time.Second); k.Run(1, "1") == nil; time.Sleep(20 * time.Millisecond) {
		if time.Now().After(until) {
			t.Fatal("the Python outlived its tab")
		}
	}
}

// TestPDFFind: 查找 over a PDF lists where the words are and sends the viewer
// to the page.
func TestPDFFind(t *testing.T) {
	s, tt := editorShell(t, app.EditorSettings{})
	pdf := "%PDF-1.4\n"
	for i, text := range []string{"First page", "Alcove target here", "target again"} {
		pdf += fmt.Sprintf("%d 0 obj\n<< /Type /Page /Contents %d 0 R >>\nendobj\n%d 0 obj\n<< >>\nstream\nBT /F1 12 Tf (%s) Tj ET\nendstream\nendobj\n", i+1, i+10, i+10, text)
	}
	v, _ := editWS(t, s, tt, map[string]string{"a.pdf": pdf + "%%EOF\n"})
	openTreeFile(t, tt, "a.pdf")
	until(t, tt, s, func() bool { return s.previewOf(v) != nil })
	tt.Frame()
	tt.Key(ui.Cmd, ui.KeyF)
	tt.Frame()
	tt.Frame()
	tt.Type("TARGET")
	tt.Frame()
	tt.Frame()
	if !tt.HasText("1/2") || !tt.HasText("第 2 页") || !tt.HasText("第 3 页") {
		t.Fatalf("no matches; texts: %v", tt.Texts())
	}
	url := func() string { s.mu.Lock(); defer s.mu.Unlock(); return s.previewOf(v).url }
	first := url()
	if !strings.HasSuffix(first, "#page=2") {
		t.Fatalf("the viewer is at %s", first)
	}
	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	if u := url(); !tt.HasText("2/2") || !strings.HasSuffix(u, "#page=3") || strings.TrimSuffix(u, "#page=3") == strings.TrimSuffix(first, "#page=2") {
		t.Fatalf("Enter: %s; texts: %v", u, tt.Texts())
	}
	if resp, err := http.Get(url()); err != nil || resp.StatusCode != 200 || resp.Header.Get("Content-Type") != "application/pdf" {
		t.Fatalf("the address does not give the file: %v %v", resp, err)
	}
	tt.Type("zzz")
	tt.Frame()
	tt.Frame()
	if !tt.HasText("没有找到") {
		t.Fatalf("texts: %v", tt.Texts())
	}
	click(t, tt, "关闭查找")
	if tt.HasText("没有找到") {
		t.Fatal("the search did not close")
	}
}

// TestEditorNarrow: beside the file tree of a small window the edit still has
// a text to type in, and every tool within reach.
func TestEditorNarrow(t *testing.T) {
	s, tt := editorShell(t, app.EditorSettings{})
	tt.SetSize(1280, 760)
	v, dir := editWS(t, s, tt, map[string]string{"a.md": "# one\n\ntext\n", "b.csv": "x,y\n1,2\n"})
	fp := editFile(t, s, tt, v, dir, "a.md")
	tt.Frame()
	if !fp.edit.tight {
		t.Fatal("the panel has room here: the test wants a smaller window")
	}
	click(t, tt, "大纲")
	click(t, tt, "工具")
	click(t, tt, "实时预览")
	tt.Type("typed ")
	tt.Frame()
	if got := fp.edit.buf.String(); !strings.HasPrefix(got, "typed ") {
		t.Fatalf("typing does not reach the text: %q", got)
	}
	click(t, tt, "格式")
	click(t, tt, "一级标题")
	for _, label := range []string{"保存", "完成", "关闭大纲", "查找", "格式", "工具"} {
		r, ok := tt.Find(label)
		if !ok || r.X < 0 || r.X+r.W > 1280 || r.Y+r.H > 760 {
			t.Fatalf("%s is out of the window: %v %v", label, ok, r)
		}
	}
	fp.edit.st.Run(editor.FindReplace)
	tt.Frame()
	for _, label := range []string{"关闭查找", "正则", "全部替换"} {
		if r, ok := tt.Find(label); !ok || r.X < 0 || r.X+r.W > 1280 {
			t.Fatalf("%s is out of the window: %v %v", label, ok, r)
		}
	}
	tt.Key(ui.Cmd, ui.KeyS)
	tt.Frame()

	click(t, tt, "文件") // openTreeFile shows the tree again
	fp = editFile(t, s, tt, v, dir, "b.csv")
	tt.Frame()
	click(t, tt, "工具")
	click(t, tt, "在下方插入行")
	if got := fp.edit.buf.String(); got != "x,y\n1,2\n,\n" {
		t.Fatalf("the menu added %q", got)
	}
}
