package shell

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui/editor"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/editorx"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/tasks"
	"github.com/yiyiSmallti/precinct-alcove/internal/mesh"
	alrt "github.com/yiyiSmallti/precinct-alcove/internal/runtime"
)

// showDevice has the window show device id, whose settings are st.
func showDevice(t *testing.T, s *Shell, id string, st app.Settings) {
	t.Helper()
	snap := remoteSnap("ws-" + id)
	var err error
	if snap.Settings, err = json.Marshal(st); err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.applyRemoteSnapshotLocked(&mesh.RemoteClient{DeviceID: id}, snap)
}

// TestEditorUnsavedWhileOnAnotherDevice: quitting while the window shows
// another device still knows of this computer's unsaved files.
func TestEditorUnsavedWhileOnAnotherDevice(t *testing.T) {
	s, tt := editorShell(t, app.EditorSettings{})
	v, dir := editWS(t, s, tt, map[string]string{"a.txt": "a\n"})
	fp := editFile(t, s, tt, v, dir, "a.txt")
	put(s, fp, "a1\n")
	// The other device's 自动保存 and formatter are not for files here.
	showDevice(t, s, "B", app.Settings{Editor: app.EditorSettings{AutoSave: true, FormatOnSave: true, FormatCommand: "false"}})
	if !s.EditsUnsaved() || !s.EditsAside() {
		t.Fatal("quitting would drop the file without a word")
	}
	if n := s.SaveEdits(); n != 1 || onDisk(t, fp) != "a\n" {
		t.Fatalf("%d left; on disk %q", n, onDisk(t, fp))
	}
	s.mu.Lock()
	if ok, why := s.editableFile(s.views["ws-B"], nil, fp.meta); ok || why == "" {
		t.Error("a file of another device opens for editing here")
	}
	// With 自动保存 on here, quitting saves it.
	s.remote.local.settings.Editor.AutoSave = true
	s.mu.Unlock()
	if n := s.SaveEdits(); n != 0 || onDisk(t, fp) != "a1\n" || s.EditsUnsaved() {
		t.Fatalf("%d left; on disk %q", n, onDisk(t, fp))
	}
	s.mu.Lock()
	s.restoreLocalLocked()
	s.mu.Unlock()
	tt.Frame()
	if s.EditsAside() || s.previewOf(v) != fp || fp.edit == nil || fp.edit.closed {
		t.Fatal("the edit did not come back with this computer")
	}
}

// TestEditorAutoSaveWhileOnAnotherDevice: the pause running when the window
// goes to a device with 自动保存 off saves all the same.
func TestEditorAutoSaveWhileOnAnotherDevice(t *testing.T) {
	s, tt := editorShell(t, app.EditorSettings{AutoSave: true, AutoSaveDelayMs: 250})
	v, dir := editWS(t, s, tt, map[string]string{"a.txt": "a\n"})
	fp := editFile(t, s, tt, v, dir, "a.txt")
	put(s, fp, "a1\n")
	tt.Frame()
	showDevice(t, s, "B", app.Settings{})
	until(t, tt, s, func() bool { return !fp.edit.dirty() })
	if got := onDisk(t, fp); got != "a1\n" {
		t.Fatalf("on disk %q", got)
	}
}

// TestEditorHoldsResidentHost: the views of a resident host go when the
// window leaves it, so it stays while a file there is unsaved.
func TestEditorHoldsResidentHost(t *testing.T) {
	s, tt := editorShell(t, app.EditorSettings{})
	v, dir := editWS(t, s, tt, map[string]string{"a.txt": "a\n"})
	fp := editFile(t, s, tt, v, dir, "a.txt")
	s.mu.Lock()
	s.hostID = "H"
	s.mu.Unlock()
	showDevice(t, s, "H", app.Settings{Editor: app.EditorSettings{FormatCommand: "host"}})
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.elsewhere() || s.ownSettings().Editor.FormatCommand != "host" {
		t.Fatal("the resident host does not count as this computer")
	}
	s.views[v.ws.ID] = v // opened there
	fp.edit.buf.Edit(editor.Edit{Text: "x"})
	s.switchToDeviceLocked("B")
	if s.remote.switching || !strings.Contains(s.notice, "还没保存") || s.views[v.ws.ID] != v {
		t.Fatalf("it left the unsaved file behind; notice %q", s.notice)
	}
	fp.edit.buf.Undo()
	if fp.edit.dirty() {
		t.Fatal("still unsaved")
	}
	delete(s.remote.local.views, v.ws.ID)
	e := fp.edit
	s.applyRemoteSnapshotLocked(&mesh.RemoteClient{DeviceID: "B"}, remoteSnap("b1"))
	if !e.closed {
		t.Fatal("what the file had running goes on without its view")
	}
}

// TestRemovedTaskComesBackWithItsFiles: 撤销 brings back a task whose file
// tabs show their files, edited or not.
func TestRemovedTaskComesBackWithItsFiles(t *testing.T) {
	for name, how := range map[string]struct{ edit, dirty bool }{"preview": {}, "edit": {edit: true}, "unsaved": {true, true}} {
		t.Run(name, func(t *testing.T) {
			s, tt := editorShell(t, app.EditorSettings{})
			v, dir := editWS(t, s, tt, map[string]string{"a.txt": "a\n"})
			s.mu.Lock()
			tk := s.addTask(v, tasks.Task{ID: "chat-undo", Title: "有文件的任务", Runtime: alrt.KindIndex})
			s.openTask(v, "chat-undo")
			s.mu.Unlock()
			file := dir + "/a.txt"
			openTreeFile(t, tt, "a.txt")
			until(t, tt, s, func() bool { return s.previewOf(v) != nil && s.previewOf(v).path == file })
			tt.Frame()
			if how.edit {
				click(t, tt, "编辑")
			}
			fp := tk.side.preview(fileTabID(file))
			if fp == nil || how.edit != (fp.edit != nil) {
				t.Fatalf("the file is not open in the task; texts: %v", tt.Texts())
			}
			if how.dirty {
				put(s, fp, "a1\n")
			}
			s.mu.Lock()
			s.removeTask(v, tk)
			if v.tasks["chat-undo"] != nil || s.pendingUndo == nil {
				t.Fatal("the task did not go")
			}
			s.undoNow()
			s.openTask(v, "chat-undo")
			s.mu.Unlock()
			tt.Frame()
			until(t, tt, s, func() bool { p := s.previewOf(v); return p != nil && p.url != "" })
			tt.Frame()
			click(t, tt, "编辑") // the tab shows the file again
			until(t, tt, s, func() bool { return s.previewOf(v).edit != nil })
			if got := s.previewOf(v).edit.buf.String(); got != "a\n" {
				t.Fatalf("the tab has %q", got)
			}
			if kept := v.homeSide.preview(fileTabID(file)); how.dirty != (kept != nil && kept.edit != nil && kept.edit.buf.String() == "a1\n") {
				t.Fatalf("the unsaved changes: %+v", kept)
			}
		})
	}
}

// TestNotebookRunningWhileSourceChanges: what a cell still prints after the
// notebook was read again from its source goes to no other cell.
func TestNotebookRunningWhileSourceChanges(t *testing.T) {
	if _, ok := editorx.FindPython(t.TempDir(), t.TempDir()); !ok {
		t.Skip("no Python on this computer")
	}
	s, tt := editorShell(t, app.EditorSettings{})
	v, dir := editWS(t, s, tt, map[string]string{"a.ipynb": runNotebook})
	fp := editFile(t, s, tt, v, dir, "a.ipynb")
	ns := fp.edit.nbEdit
	click(t, tt, "全部运行")
	click(t, tt, "信任并运行")
	until(t, tt, s, func() bool { return tt.HasText("on 6") })
	click(t, tt, "源码")

	// Saved from the source, the file has the output so far.
	click(t, tt, "保存")
	if got := onDisk(t, fp); !strings.Contains(got, "on 6") || fp.edit.dirty() {
		t.Fatalf("saved %s", got)
	}

	// A cell before the others: the running one's old place has another now.
	text := strings.Replace(runNotebook, `{"cells": [`, `{"cells": [{"cell_type": "code", "execution_count": null, "metadata": {}, "outputs": [], "source": ["'first'"]},`, 1)
	put(s, fp, text)
	click(t, tt, "笔记本")
	s.mu.Lock()
	first := ns.nb.Cells[0].Key
	s.runCells(fp, fp.edit, first) // asked for since: it runs once the old one stopped
	s.mu.Unlock()
	until(t, tt, s, func() bool { return ns.running == 0 && len(ns.queue) == 0 && ns.nb.Cells[0].Count > 0 })
	time.Sleep(200 * time.Millisecond)
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(ns.nb.Cells) != 3 || len(ns.nb.Cells[0].Outputs) != 1 || ns.nb.Cells[0].Outputs[0].Type != "execute_result" {
		t.Fatalf("the first cell has %+v", ns.nb.Cells[0])
	}
	for i, c := range ns.nb.Cells[1:] {
		if len(c.Outputs) != 0 || c.Count != 0 {
			t.Errorf("cell %d took the old one's output: %+v", i+2, c.Outputs)
		}
	}
}
