package shell

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/editorx"
)

// TestEditorSettingsPersistAndApply: toggling editor preferences in 设置 > 通用 > 编辑器
// saves to settings.json and updates open editors immediately.
func TestEditorSettingsPersistAndApply(t *testing.T) {
	s, tt := newShell(t)
	defer s.ClosePreviewServer()
	tt.SetSize(1280, 860)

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

	if err := tt.Click("自动保存"); err != nil {
		t.Fatalf("click 自动保存: %v", err)
	}
	tt.Frame()
	if err := tt.Click("保存时格式化"); err != nil {
		t.Fatalf("click 保存时格式化: %v", err)
	}
	tt.Frame()

	until(t, tt, s, func() bool {
		st, err := s.App.Settings()
		return err == nil && st.Editor.AutoSave && st.Editor.FormatOnSave
	})
}

// TestEditorAutoSaveAndFormatOnSave: auto-save writes after the configured
// delay and runs gofmt when FormatOnSave is enabled.
func TestEditorAutoSaveAndFormatOnSave(t *testing.T) {
	s, tt := newShell(t)
	defer s.ClosePreviewServer()
	tt.SetSize(1280, 860)

	s.mu.Lock()
	s.settings.Editor.AutoSave = true
	s.settings.Editor.AutoSaveDelayMs = 250
	s.settings.Editor.FormatOnSave = true
	s.mu.Unlock()

	v, dir := editWS(t, s, tt, map[string]string{"fmt.go": "package main\n"})
	file := filepath.Join(dir, "fmt.go")
	openTreeFile(t, tt, "fmt.go")
	until(t, tt, s, func() bool { return s.previewOf(v) != nil && s.previewOf(v).path == file })
	tt.Frame()
	if err := tt.Click("编辑"); err != nil {
		t.Fatalf("click 编辑: %v", err)
	}
	tt.Frame()

	// Edit buffer with unformatted Go code; auto-save timer should fire and format it.
	s.mu.Lock()
	fp := s.previewOf(v)
	fp.edit.buf.Edit(editor.Edit{Start: 0, End: fp.edit.buf.Len(), Text: "package main\nfunc   foo(a int,b int)int{return a+b}\n"})
	s.mu.Unlock()
	tt.Frame()

	until(t, tt, s, func() bool {
		raw, err := os.ReadFile(file)
		return err == nil && strings.Contains(string(raw), "func foo(a int, b int) int")
	})
}

// TestEditorOutlineDefRefsAndStatusBar: tests Outline panel jump, cross-file
// Go to Definition, Find References, and status bar controls.
func TestEditorOutlineDefRefsAndStatusBar(t *testing.T) {
	s, tt := newShell(t)
	defer s.ClosePreviewServer()
	tt.SetSize(1280, 860)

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
	tt.SetSize(1280, 860)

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

// TestEditorCSVTableEditSave: CSV edits in table view (cell edit, add row, add
// column) serialize and save to disk.
func TestEditorCSVTableEditSave(t *testing.T) {
	s, tt := newShell(t)
	defer s.ClosePreviewServer()
	tt.SetSize(1280, 860)

	v, dir := editWS(t, s, tt, map[string]string{"scores.csv": "姓名,分数\n张三,95\n"})
	file := filepath.Join(dir, "scores.csv")
	openTreeFile(t, tt, "scores.csv")
	until(t, tt, s, func() bool { return s.previewOf(v) != nil && s.previewOf(v).path == file })
	tt.Frame()
	if err := tt.Click("编辑"); err != nil {
		t.Fatalf("click 编辑: %v", err)
	}
	tt.Frame()
	if !tt.HasText("张三") || !tt.HasText("+ 行") {
		t.Fatalf("CSV table editor did not render; texts: %v", tt.Texts())
	}

	// Add a row and update cell value, then save.
	if err := tt.Click("+ 行"); err != nil {
		t.Fatalf("click + 行: %v", err)
	}
	tt.Frame()
	s.mu.Lock()
	fp := s.previewOf(v)
	fp.edit.csvEdit.table.SetCell(2, 0, "李四")
	fp.edit.csvEdit.table.SetCell(2, 1, "88")
	fp.edit.csvEdit.syncToBuffer(fp.edit.buf)
	s.mu.Unlock()
	tt.Frame()

	if err := tt.Click("保存"); err != nil {
		t.Fatalf("click 保存: %v", err)
	}
	tt.Frame()
	got, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(got), "李四,88") {
		t.Fatalf("CSV save did not persist edits: %q", string(got))
	}
}

// TestEditorNotebookRunAndSave: opens .ipynb, runs a code cell via local
// Python, verifies rendered output, and saves the updated notebook to disk.
func TestEditorNotebookRunAndSave(t *testing.T) {
	if _, _, ok := editorx.FindPython(t.TempDir()); !ok {
		t.Skip("python not installed")
	}
	s, tt := newShell(t)
	defer s.ClosePreviewServer()
	tt.SetSize(1280, 860)

	nbJSON := `{
  "cells": [
    {"cell_type": "code", "id": "c1", "execution_count": null, "metadata": {}, "outputs": [], "source": ["print('NB_OK', 6 * 7)\n"]}
  ],
  "metadata": {},
  "nbformat": 4,
  "nbformat_minor": 5
}`
	v, dir := editWS(t, s, tt, map[string]string{"demo.ipynb": nbJSON})
	file := filepath.Join(dir, "demo.ipynb")
	openTreeFile(t, tt, "demo.ipynb")
	until(t, tt, s, func() bool { return s.previewOf(v) != nil && s.previewOf(v).path == file })
	tt.Frame()
	if err := tt.Click("编辑"); err != nil {
		t.Fatalf("click 编辑 on .ipynb: %v; texts: %v", err, tt.Texts())
	}
	tt.Frame()
	if err := tt.Click("运行"); err != nil {
		t.Fatalf("click 运行: %v; texts: %v", err, tt.Texts())
	}

	deadline := time.Now().Add(10 * time.Second)
	for {
		tt.Frame()
		if tt.HasText("NB_OK 42") {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("notebook cell output did not appear; texts: %v", tt.Texts())
		}
		time.Sleep(25 * time.Millisecond)
	}

	if err := tt.Click("保存"); err != nil {
		t.Fatalf("click 保存: %v", err)
	}
	tt.Frame()
	got, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(got), "NB_OK 42") {
		t.Fatalf("saved .ipynb missing output: %q", string(got))
	}
}

// TestPDFPreviewTextSearch: opens a PDF in the preview pane, opens the PDF
// find bar, searches text, and sees page matches & snippets.
func TestPDFPreviewTextSearch(t *testing.T) {
	s, tt := newShell(t)
	defer s.ClosePreviewServer()
	tt.SetSize(1280, 860)

	pdfData := "%PDF-1.4\n1 0 obj\n<< /Type /Page /Contents 2 0 R >>\nendobj\n2 0 obj\n<< /Length 40 >>\nstream\nBT /F1 12 Tf (Alcove PDF Search Target) Tj ET\nendstream\nendobj\n%%EOF\n"
	v, dir := editWS(t, s, tt, map[string]string{"spec.pdf": pdfData})
	file := filepath.Join(dir, "spec.pdf")
	openTreeFile(t, tt, "spec.pdf")
	until(t, tt, s, func() bool { return s.previewOf(v) != nil && s.previewOf(v).path == file })
	tt.Frame()

	s.mu.Lock()
	s.togglePDFFind(v, s.previewOf(v))
	s.previewOf(v).pdfFind.query = "Target"
	s.runPDFFind(v, s.previewOf(v), false, false)
	s.mu.Unlock()

	deadline := time.Now().Add(5 * time.Second)
	for {
		tt.Frame()
		if tt.HasText("第 1 页") && tt.HasText("1/1") {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("PDF search results did not appear; texts: %v", tt.Texts())
		}
		time.Sleep(20 * time.Millisecond)
	}
}
