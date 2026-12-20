package shell

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/tasks"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/workspace"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/worktree"
	"github.com/yiyiSmallti/precinct-alcove/internal/mesh"
)

// showViewer puts 查看改动 of dir's added file name on screen.
func showViewer(t *testing.T, s *Shell, tt *ui.Tester, v *wsView, dir, name string) {
	t.Helper()
	index, err := worktree.LayerViewer(t.TempDir(), dir, []string{name})
	if err != nil {
		t.Fatal(err)
	}
	d := &diffState{title: "测试", ws: v.ws.ID, browser: s.newDiffBrowser(index, ""), res: &index.Diff}
	s.mu.Lock()
	s.diff = d
	s.OpenPath = func(string) error { return nil }
	s.mu.Unlock()
	tt.Frame()
	tt.Frame()
}

func hideViewer(s *Shell, tt *ui.Tester) {
	s.mu.Lock()
	s.diff = nil
	s.mu.Unlock()
	tt.Frame()
}

// viewerEdit opens name from 查看改动 and types into it.
func viewerEdit(t *testing.T, s *Shell, tt *ui.Tester, v *wsView, dir, name string) *fileEdit {
	t.Helper()
	showViewer(t, s, tt, v, dir, name)
	diffClick(t, tt, "打开")
	until(t, tt, s, func() bool { return s.previewOf(v) != nil })
	hideViewer(s, tt)
	diffClick(t, tt, "编辑")
	s.mu.Lock()
	e := s.previewOf(v).edit
	s.mu.Unlock()
	if e == nil {
		t.Fatalf("not editing; notice %q; texts %v", s.notice, tt.Texts())
	}
	tt.Type("MINE")
	tt.Frame()
	if !e.buf.Modified() {
		t.Fatal("nothing typed")
	}
	return e
}

// TestViewerReopenKeepsEdit: 打开 in 查看改动 on a file with unsaved edits
// goes back to them, whichever preview the file would open in.
func TestViewerReopenKeepsEdit(t *testing.T) {
	for _, plugin := range []bool{false, true} {
		s, tt := newShell(t)
		defer s.ClosePreviewServer()
		tt.SetSize(1280, 860)
		v, dir := editWS(t, s, tt, map[string]string{"big.txt": strings.Repeat("line\n", 6000), "other.txt": "x"})
		e := viewerEdit(t, s, tt, v, dir, "big.txt")

		asked := make(chan struct{}, 1)
		s.mu.Lock()
		s.Previews = func(string, string) bool { asked <- struct{}{}; return plugin }
		s.OpenPreview = func(context.Context, string, string) (string, error) {
			t.Error("the plugin took the edited file")
			return "https://plugin.test/x", nil
		}
		// Another tab is in front when the viewer asks again.
		s.sideOf(v).tab(sideTab{kind: tabFile, id: fileTabID(filepath.Join(dir, "other.txt")), path: filepath.Join(dir, "other.txt")})
		s.mu.Unlock()
		showViewer(t, s, tt, v, dir, "big.txt")
		diffClick(t, tt, "打开")
		select {
		case <-asked:
		case <-time.After(10 * time.Second):
			t.Fatal("no open request")
		}
		until(t, tt, s, func() bool { return s.previewOf(v) != nil })
		s.mu.Lock()
		got := s.previewOf(v).edit
		s.mu.Unlock()
		if got != e || !e.buf.Modified() || !strings.Contains(e.buf.String(), "MINE") {
			t.Fatalf("plugin %v: the unsaved edit was replaced", plugin)
		}
	}
}

func symlink(t *testing.T, target, link string) {
	t.Helper()
	if err := os.Symlink(target, link); err != nil {
		t.Skip(err)
	}
}

// TestViewerEditSwappedForLink: once the file, or a folder above it, becomes
// a link out of the workspace, neither saving nor overwriting follows it.
func TestViewerEditSwappedForLink(t *testing.T) {
	for _, parent := range []bool{false, true} {
		s, tt := newShell(t)
		defer s.ClosePreviewServer()
		tt.SetSize(1280, 860)
		v, dir := editWS(t, s, tt, map[string]string{"sub/a.txt": "one\n"})
		e := viewerEdit(t, s, tt, v, dir, "sub/a.txt")

		outside := t.TempDir()
		secret := filepath.Join(outside, "a.txt")
		if err := os.WriteFile(secret, []byte("outside\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		old := time.Now().Add(-time.Hour)
		if err := os.Chtimes(secret, old, old); err != nil {
			t.Fatal(err)
		}
		swap, target := filepath.Join(dir, "sub", "a.txt"), secret
		if parent {
			swap, target = filepath.Join(dir, "sub"), outside
		}
		if err := os.Rename(swap, swap+".bak"); err != nil {
			t.Fatal(err)
		}
		symlink(t, target, swap)

		tt.Key(ui.Cmd, ui.KeyS)
		tt.Frame()
		s.mu.Lock()
		notice := s.notice
		fp := s.previewOf(v)
		s.saveFile(v, fp, saveAsk{overwrite: true})
		s.reloadEdit(v, nil, fp)
		e.next = func() { t.Error("a save that failed went on") }
		s.mu.Unlock()
		if !strings.Contains(notice, "保存失败") {
			t.Errorf("parent %v: the save did not say it failed: %q", parent, notice)
		}
		// A save that fails must not go on to close the tab.
		tt.Frame()
		diffClick(t, tt, "保存并继续")
		if fp := s.previewOf(v); fp == nil || fp.edit != e || !strings.Contains(e.buf.String(), "MINE") || !e.buf.Modified() {
			t.Errorf("parent %v: the unsaved text is gone", parent)
		}
		if got, _ := os.ReadFile(secret); string(got) != "outside\n" {
			t.Fatalf("parent %v: the file outside was overwritten: %q", parent, got)
		}
		if names, _ := os.ReadDir(outside); len(names) != 1 {
			t.Errorf("parent %v: files left outside: %v", parent, names)
		}
	}
}

// TestViewerSwappedBeforeEdit: the check made when the file was opened still
// holds when 编辑 is clicked later.
func TestViewerSwappedBeforeEdit(t *testing.T) {
	s, tt := newShell(t)
	defer s.ClosePreviewServer()
	tt.SetSize(1280, 860)
	v, dir := editWS(t, s, tt, map[string]string{"a.txt": "one\n"})
	showViewer(t, s, tt, v, dir, "a.txt")
	diffClick(t, tt, "打开")
	until(t, tt, s, func() bool { return s.previewOf(v) != nil })
	hideViewer(s, tt)
	secret, file := filepath.Join(t.TempDir(), "a.txt"), filepath.Join(dir, "a.txt")
	if err := os.WriteFile(secret, []byte("outside\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	symlink(t, secret, file)
	diffClick(t, tt, "编辑")
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.previewOf(v).edit != nil || !strings.Contains(s.notice, "读不了这个文件") {
		t.Fatalf("the link was opened for editing; notice %q", s.notice)
	}
}

// TestEditOlderReplacementAsks: a regular file moved over the edited one
// asks, even when it is the older of the two, and 覆盖 then writes.
func TestEditOlderReplacementAsks(t *testing.T) {
	s, tt := newShell(t)
	defer s.ClosePreviewServer()
	tt.SetSize(1280, 860)
	v, dir := editWS(t, s, tt, map[string]string{"a.txt": "one\n", "b.txt": "theirs\n"})
	e := viewerEdit(t, s, tt, v, dir, "a.txt")
	a, b := filepath.Join(dir, "a.txt"), filepath.Join(dir, "b.txt")
	old := time.Now().Add(-time.Hour)
	if err := os.Chtimes(b, old, old); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(b, a); err != nil {
		t.Fatal(err)
	}
	tt.Key(ui.Cmd, ui.KeyS)
	tt.Frame()
	if got, _ := os.ReadFile(a); string(got) != "theirs\n" || !e.conflict {
		t.Fatalf("the save did not ask: %q", got)
	}
	diffClick(t, tt, "覆盖")
	if got, _ := os.ReadFile(a); !strings.Contains(string(got), "MINE") {
		t.Fatalf("覆盖 did not write: %q", got)
	}
}

// TestFilePin: a link opened as such is edited through to its target, and
// the link, its mode and no temporary file remain.
func TestFilePin(t *testing.T) {
	s, tt := newShell(t)
	defer s.ClosePreviewServer()
	tt.SetSize(1280, 860)
	v, dir := editWS(t, s, tt, map[string]string{"gone.txt": "x"})
	e := viewerEdit(t, s, tt, v, dir, "gone.txt")

	folder := t.TempDir()
	target, link := filepath.Join(folder, "target"), filepath.Join(t.TempDir(), "link")
	if err := os.WriteFile(target, []byte("old"), 0o640); err != nil {
		t.Fatal(err)
	}
	before, err := os.Stat(target)
	if err != nil {
		t.Fatal(err)
	}
	symlink(t, target, link)
	pin, err := pinFile(link)
	if err != nil {
		t.Fatal(err)
	}
	if err := pin.write([]byte(e.buf.String()), func() error { return nil }); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(target); string(got) != e.buf.String() {
		t.Errorf("target holds %q", got)
	}
	if st, _ := os.Lstat(link); st.Mode()&os.ModeSymlink == 0 {
		t.Error("the link was replaced")
	}
	if st, _ := os.Stat(target); st.Mode() != before.Mode() {
		t.Errorf("mode %v, was %v", st.Mode(), before.Mode())
	}
	if names, _ := os.ReadDir(folder); len(names) != 1 {
		t.Errorf("left over: %v", names)
	}

	// A file deleted during the edit is written again in its folder once the
	// user says so.
	gone := filepath.Join(dir, "gone.txt")
	if err := os.Remove(gone); err != nil {
		t.Fatal(err)
	}
	tt.Key(ui.Cmd, ui.KeyS)
	tt.Frame()
	if !e.gone {
		t.Error("saving a deleted file did not ask")
	}
	diffClick(t, tt, "覆盖")
	if got, _ := os.ReadFile(gone); !strings.Contains(string(got), "MINE") {
		t.Errorf("the deleted file was not written again: %q", got)
	}

	if _, err := pinFileIn(filepath.Dir(link), link); err == nil {
		t.Error("a link was accepted as a file of the root")
	}
	if _, err := pinFileIn(filepath.Dir(link), target); err == nil {
		t.Error("a file outside the root was accepted")
	}
}

// TestUnsavedHoldsCleanupAndPrune: 空间清理 skips a task with an unsaved file
// in its worktree, and a task the host dropped leaves its files behind.
func TestUnsavedHoldsCleanupAndPrune(t *testing.T) {
	s, tt := editorShell(t, app.EditorSettings{})
	v, dir := editWS(t, s, tt, map[string]string{"a.txt": "a\n"})
	fp := editFile(t, s, tt, v, dir, "a.txt")
	put(s, fp, "a1\n")
	s.mu.Lock()
	defer s.mu.Unlock()
	id := fileTabID(fp.path)
	tk := s.addTask(v, tasks.Task{ID: "chat-x", Worktree: &worktree.Info{}})
	tk.side.previews = map[string]*filePreviewState{id: fp}
	v.homeSide = sideState{}
	if why := s.spaceBlock(app.SpaceRow{Ref: spaceRef(v, tk)}); why != "有未保存的文件" {
		t.Fatalf("cleanup goes on: %q", why)
	}
	tk.meta.Worktree = nil
	s.index[v.ws.ID] = []tasks.Task{{ID: "chat-x"}}
	s.pruneDesktop(&mesh.Snapshot{Workspaces: []workspace.Workspace{v.ws}, Tasks: map[string][]tasks.Task{v.ws.ID: nil}, UnreadableTasks: []string{}})
	if v.tasks["chat-x"] != nil || v.homeSide.preview(id) != fp || fp.edit.closed {
		t.Fatal("the unsaved file went with the task")
	}
}
