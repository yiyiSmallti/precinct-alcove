package shell

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/workspace"
	alrt "github.com/yiyiSmallti/precinct-alcove/internal/runtime"
)

// The 文件 panel's editing (item 7) and the Office file through a plugin's
// editor (item 8).

// editWS lays a workspace on dir with the given files, on its home page.
func editWS(t *testing.T, s *Shell, tt *ui.Tester, files map[string]string) (*wsView, string) {
	t.Helper()
	v := openWorkspace(s, "rt-edit")
	dir := t.TempDir()
	for name, body := range files {
		p := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	s.mu.Lock()
	v.ws.Dir = dir
	s.panels.dirs = nil
	s.mu.Unlock()
	return v, dir
}

// openTreeFile opens the 文件 tab and clicks path's name in the tree.
func openTreeFile(t *testing.T, tt *ui.Tester, name string) {
	t.Helper()
	tt.Frame()
	if err := tt.Click("文件"); err != nil {
		t.Fatalf("no 文件 tab: %v; texts: %v", err, tt.Texts())
	}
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

// TestSidePanelEditSave: a text file edits in the preview, and ⌘S writes the
// buffer to disk.
func TestSidePanelEditSave(t *testing.T) {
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
	tt.Type("// edited\n")
	tt.Frame()
	// ⌘S writes it.
	tt.Key(ui.Cmd, ui.KeyS)
	tt.Frame()
	got, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	if !contains(string(got), "// edited") {
		t.Fatalf("⌘S did not write the buffer to disk: %q", string(got))
	}
}

// TestSidePanelEditExternalChange: a file changed on disk during the edit is
// not overwritten silently: the save asks.
func TestSidePanelEditExternalChange(t *testing.T) {
	s, tt := newShell(t)
	defer s.ClosePreviewServer()
	tt.SetSize(1280, 860)
	v, dir := editWS(t, s, tt, map[string]string{"notes.txt": "one\n"})
	file := filepath.Join(dir, "notes.txt")
	openTreeFile(t, tt, "notes.txt")
	until(t, tt, s, func() bool { return s.previewOf(v) != nil && s.previewOf(v).path == file })
	tt.Frame()
	if err := tt.Click("编辑"); err != nil {
		t.Fatalf("no 编辑: %v; texts: %v", err, tt.Texts())
	}
	tt.Frame()
	tt.Type("mine\n")

	// The Agent changed the file while it was being edited.
	time.Sleep(10 * time.Millisecond)
	if err := os.WriteFile(file, []byte("theirs\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	tt.Key(ui.Cmd, ui.KeyS)
	tt.Frame()
	if !tt.HasText("文件已被修改") {
		t.Fatalf("the save did not ask; texts: %v", tt.Texts())
	}
	got, _ := os.ReadFile(file)
	if contains(string(got), "mine") {
		t.Fatalf("the save overwrote the file: %q", string(got))
	}
	if string(got) != "theirs\n" {
		t.Fatalf("the file on disk is %q, want the external change", string(got))
	}
}

// TestSidePanelReadOnlyNoEdit: an org-managed workspace cannot edit files.
func TestSidePanelReadOnlyNoEdit(t *testing.T) {
	s, tt := newShell(t)
	defer s.ClosePreviewServer()
	tt.SetSize(1280, 860)
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "main.go"), []byte("package main\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	s.workspaces = append(s.workspaces, workspace.Workspace{ID: "w9", Name: "组织项目", Dir: dir, Profile: "ws-w9", Owner: "@acme/org"})
	s.focus("w9")
	s.panels.dirs = nil
	s.mu.Unlock()
	openTreeFile(t, tt, "main.go")
	v := s.view("w9")
	until(t, tt, s, func() bool { return s.previewOf(v) != nil })
	tt.Frame()
	if tt.HasText("编辑") {
		t.Fatalf("a read-only workspace offers 编辑; texts: %v", tt.Texts())
	}
}

// TestSidePanelOfficeInFiles: a .docx that a plugin previews opens through the
// plugin in the 文件 panel, not in a browser tab.
func TestSidePanelOfficeInFiles(t *testing.T) {
	s, tt := newShell(t)
	defer s.ClosePreviewServer()
	tt.SetSize(1280, 860)
	s.Previews = func(ws, path string) bool { return filepath.Ext(path) == ".docx" }
	s.OpenPreview = func(_ context.Context, ws, path string) (string, error) { return "https://plugin.test/doc", nil }
	v, _ := editWS(t, s, tt, map[string]string{"报告.docx": "PK"})
	openTreeFile(t, tt, "报告.docx")
	until(t, tt, s, func() bool { return s.previewOf(v) != nil && s.previewOf(v).plugin })
	tt.Frame()
	if st := s.sideOf(v); st.cur != sideFiles {
		t.Fatalf("the plugin editor is not in the 文件 panel: %+v", *st)
	}
	if s.browsing(v) {
		t.Fatal("the plugin editor opened in the browser tab")
	}
}

// TestSidePanelOfficeNoPlugin: without the plugin, the built-in read-only
// preview shows the way to the plugin.
func TestSidePanelOfficeNoPlugin(t *testing.T) {
	s, tt := newShell(t)
	defer s.ClosePreviewServer()
	tt.SetSize(1280, 860)
	s.Previews = func(ws, path string) bool { return false }
	v, _ := editWS(t, s, tt, map[string]string{"报告.docx": "PK"})
	openTreeFile(t, tt, "报告.docx")
	until(t, tt, s, func() bool { return s.previewOf(v) != nil })
	tt.Frame()
	if !tt.HasText("用 Quire 插件编辑") {
		t.Fatalf("no way to the plugin for an Office file; texts: %v", tt.Texts())
	}
}

func contains(hay, needle string) bool {
	for i := 0; i+len(needle) <= len(hay); i++ {
		if hay[i:i+len(needle)] == needle {
			return true
		}
	}
	return false
}

// TestSidePanelEditDoneAndMarkdown: 完成 leaves the editor for the rendered
// preview, and a Markdown save (⌘S) writes the file and goes back to it.
func TestSidePanelEditDoneAndMarkdown(t *testing.T) {
	s, tt := newShell(t)
	defer s.ClosePreviewServer()
	tt.SetSize(1280, 860)
	v, dir := editWS(t, s, tt, map[string]string{"a.md": "# hello\n"})
	file := filepath.Join(dir, "a.md")
	openTreeFile(t, tt, "a.md")
	until(t, tt, s, func() bool { return s.previewOf(v) != nil && s.previewOf(v).path == file })
	tt.Frame()
	if err := tt.Click("编辑"); err != nil {
		t.Fatalf("no 编辑 on a Markdown file: %v; texts: %v", err, tt.Texts())
	}
	tt.Frame()
	if err := tt.Click("完成"); err != nil {
		t.Fatalf("no 完成 in the editor: %v; texts: %v", err, tt.Texts())
	}
	tt.Frame()
	if tt.HasText("保存") || !tt.HasText("关闭预览") {
		t.Fatalf("完成 did not return to the rendered preview; texts: %v", tt.Texts())
	}

	// Again, and save a Markdown edit with ⌘S: it writes and renders again.
	if err := tt.Click("编辑"); err != nil {
		t.Fatalf("no 编辑 the second time: %v", err)
	}
	tt.Frame()
	tt.Type("x")
	tt.Frame()
	tt.Key(ui.Cmd, ui.KeyS)
	tt.Frame()
	got, _ := os.ReadFile(file)
	if !contains(string(got), "x") {
		t.Fatalf("⌘S did not write the Markdown edit: %q", string(got))
	}
	if !tt.HasText("关闭预览") || tt.HasText("保存") {
		t.Fatalf("a Markdown save did not return to the rendered view; texts: %v", tt.Texts())
	}
}

// TestSidePanelEditCRLF: saving a CRLF file keeps its line endings.
func TestSidePanelEditCRLF(t *testing.T) {
	s, tt := newShell(t)
	defer s.ClosePreviewServer()
	tt.SetSize(1280, 860)
	v, dir := editWS(t, s, tt, map[string]string{"crlf.txt": "a\r\nb\r\n"})
	file := filepath.Join(dir, "crlf.txt")
	openTreeFile(t, tt, "crlf.txt")
	until(t, tt, s, func() bool { return s.previewOf(v) != nil && s.previewOf(v).path == file })
	tt.Frame()
	if err := tt.Click("编辑"); err != nil {
		t.Fatalf("no 编辑 on a text file; texts: %v", tt.Texts())
	}
	tt.Frame()
	tt.Type("Z")
	tt.Frame()
	tt.Key(ui.Cmd, ui.KeyS)
	tt.Frame()
	got, _ := os.ReadFile(file)
	if !strings.HasPrefix(string(got), "Z") {
		t.Fatalf("the edit was not saved: %q", string(got))
	}
	if !strings.Contains(string(got), "\r\n") || strings.Count(string(got), "\n") != strings.Count(string(got), "\r\n") {
		t.Fatalf("a CRLF file was saved with mixed line endings: %q", string(got))
	}
}

// TestSidePanelPendingAtDefaultWidth: 待处理 is reachable at the default
// column width, and shows the task's waiting approvals.
func TestSidePanelPendingAtDefaultWidth(t *testing.T) {
	s, tt := newShell(t)
	tt.SetSize(1280, 860)
	v := taskPage(t, s, t.TempDir())
	r := &ev{sid: "chat-pend"}
	r.status(s, "running")
	r.user(s, "跑一下")
	openPage(s, v, "chat-pend")
	go s.Approve(context.Background(), "rt1", alrt.ApprovalRequest{RequestID: "r1", SessionID: "chat-pend", ToolName: "bash",
		CallID: "c1", Reason: "write outside", DisplayReason: alrt.LocalText{"zh": "命令要写工作区外"}})
	until(t, tt, s, func() bool { return len(v.approvals) == 1 })
	tt.Frame()
	// The default width is not widened here.
	if s.sideOf(v).width != 0 {
		t.Fatalf("the width was widened: %v", s.sideOf(v).width)
	}
	if err := tt.Click("待处理"); err != nil {
		t.Fatalf("no 待处理 tab at the default width: %v; texts: %v", err, tt.Texts())
	}
	tt.Frame()
	if !tt.HasText("命令要写工作区外") {
		t.Fatalf("the 待处理 panel does not show the approval; texts: %v", tt.Texts())
	}
}
