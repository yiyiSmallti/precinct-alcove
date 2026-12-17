package shell

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/egoist/mygo/ui/editor"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/editorx"
	"github.com/yiyiSmallti/precinct-alcove/internal/filepreview"
)

// 保存：手动和自动走同一条路。先把要写的内容定格，在界面线程外核对磁盘、
// 格式化、写入；写的时候又打了字，就只认写下去的那份，其余仍算未保存。

// formatTimeout is how long a formatter may take.
const formatTimeout = 10 * time.Second

// diskMark tells one content of a file from another.
type diskMark [sha256.Size]byte

func markOf(data []byte) diskMark { return sha256.Sum256(data) }

// saveState is what an edit knows of its file on disk.
type saveState struct {
	disk     diskMark // the file as it was read or last written
	savedEOL string
	savedRev int // the notebook's revision written
	// unsynced is set when the file has a version older than the buffer's
	// that the buffer does not know as saved.
	unsynced bool
	saving   bool
	again    *saveAsk // a save asked for while another was on its way
	closed   bool     // the edit ended
	// conflict is set when the file changed on disk since the edit began:
	// saving asks to reload or overwrite. gone says it was deleted.
	conflict, gone bool

	autoTimer *time.Timer
	autoAt    editStamp // what the timer saves
	autoStuck editStamp // what 自动保存 could not save
}

// editStamp is a state of an edit's content.
type editStamp struct {
	version uint64
	rev     int
	eol     string
	draft   string
}

func (e *fileEdit) stamp() editStamp {
	st := editStamp{version: e.buf.Version(), eol: e.buf.LineEnding()}
	if e.nbEdit != nil {
		st.rev = e.nbEdit.rev
	}
	if e.csvEdit != nil && e.csvEdit.drafting {
		st.draft = "=" + e.csvEdit.draft
	}
	return st
}

// dirty reports whether the edit has what its file does not.
func (e *fileEdit) dirty() bool {
	return e.unsynced || e.buf.Modified() || e.buf.LineEnding() != e.savedEOL ||
		e.nbEdit != nil && e.nbEdit.rev != e.savedRev || e.csvEdit != nil && e.csvEdit.drafting
}

// cleanup ends what an edit has running: timers, searches, a notebook's
// Python.
func (e *fileEdit) cleanup() {
	e.closed = true
	e.stopAutoSave()
	if e.nav.cancel != nil {
		e.nav.cancel()
	}
	if e.nbEdit != nil {
		e.nbEdit.close()
	}
}

func (e *fileEdit) stopAutoSave() {
	if e.autoTimer != nil {
		e.autoTimer.Stop()
		e.autoTimer = nil
	}
}

// scheduleAutoSave sets the save that follows the last change after the
// pause of the settings.
func (s *Shell) scheduleAutoSave(v *wsView, fp *filePreviewState) {
	e := fp.edit
	at := e.stamp()
	if !s.ownSettings().Editor.AutoSave || e.conflict || e.saving || !e.dirty() || at == e.autoStuck {
		e.stopAutoSave()
		return
	}
	if e.autoTimer != nil && e.autoAt == at {
		return
	}
	e.stopAutoSave()
	e.autoAt = at
	e.autoTimer = time.AfterFunc(s.ownSettings().Editor.EffectiveAutoSaveDelay(), func() {
		s.post(func() {
			// The tab may be behind another by now: it is saved all the same.
			if e.closed || e.conflict || !s.ownSettings().Editor.AutoSave || !e.dirty() {
				return
			}
			s.saveFile(v, fp, saveAsk{auto: true})
		})
	})
}

// saveAsk is how to save.
type saveAsk struct {
	auto      bool   // by 自动保存: what is on screen stays
	overwrite bool   // the user chose to write over what changed on disk
	then      func() // runs once everything is saved
}

// saveJob is a save as it runs off the UI thread.
type saveJob struct {
	path, text, eol string
	nb              *editorx.Notebook // written in place of text
	disk            diskMark
	overwrite       bool
	format          *editorx.FormatRequest
	finalNewline    bool
}

type saveResult struct {
	text           string
	disk           diskMark
	tool           string
	formatErr      error
	conflict, gone bool
	err            error
}

// saveFile writes fp's edit over its file, unless the file changed on disk
// since the edit began: then it asks.
func (s *Shell) saveFile(v *wsView, fp *filePreviewState, ask saveAsk) {
	e := fp.edit
	if e == nil {
		return
	}
	if e.saving {
		if p := e.again; p != nil && ask.then == nil {
			ask.then = p.then
		}
		e.again = &ask
		return
	}
	e.stopAutoSave()
	if e.csvEdit != nil {
		e.csvEdit.commit(e.buf)
	}
	at := e.stamp()
	job := saveJob{path: fp.path, eol: at.eol, disk: e.disk, overwrite: ask.overwrite}
	prefs := s.ownSettings().Editor
	if ns := e.nbEdit; ns != nil && !ns.sourceMode {
		ns.pull()
		at = e.stamp()
		job.nb = ns.nb.Clone()
	} else {
		if ns != nil && ns.nb != nil && e.buf.Version() == ns.bufAt {
			// A cell that went on running behind the source has new output.
			ns.toSource(e)
			at = e.stamp()
		}
		job.text = e.buf.String()
		job.finalNewline = prefs.InsertFinalNewline
	}
	if prefs.FormatOnSave && formatsOnSave(fp.meta.Kind) {
		job.format = &editorx.FormatRequest{File: fp.path, Root: e.root, Text: job.text, Command: prefs.FormatCommand}
	}
	e.saving = true
	var r saveResult
	done := func() { s.saved(v, fp, e, ask, at, job, r) }
	if s.Post == nil && job.format == nil {
		r = job.run()
		done()
		return
	}
	s.saves.pending.Add(1)
	go func() {
		defer s.saves.pending.Done()
		r = job.run()
		s.post(done)
	}()
}

func formatsOnSave(k filepreview.Kind) bool {
	return k == filepreview.KindCode || k == filepreview.KindMarkdown || k == filepreview.KindJSON
}

func (j saveJob) run() (r saveResult) {
	r.text = j.text
	if j.nb != nil {
		r.text = j.nb.Text()
	}
	still := func() error {
		if j.overwrite {
			return nil
		}
		now, err := readUpTo(j.path, editorx.MaxNotebookBytes)
		r.gone = errors.Is(err, fs.ErrNotExist)
		if r.conflict = r.gone || errors.Is(err, errTooLarge) || err == nil && markOf(now) != j.disk; r.conflict {
			return errors.New("文件已被修改")
		}
		return err
	}
	if r.err = still(); r.err != nil {
		return r
	}
	if j.format != nil {
		ctx, cancel := context.WithTimeout(context.Background(), formatTimeout)
		out, err := editorx.Format(ctx, *j.format)
		cancel()
		if r.tool = out.Tool; err != nil {
			r.formatErr = err // the text is saved as it was typed
		} else if out.Tool != "" {
			r.text = out.Text
		}
	}
	if j.finalNewline {
		r.text = editorx.EnsureFinalNewline(r.text)
	}
	data := r.text
	if j.eol == "\r\n" {
		data = strings.ReplaceAll(data, "\n", "\r\n")
	}
	r.disk = markOf([]byte(data))
	r.err = writeAtomic(j.path, []byte(data), still)
	return r
}

// saved takes the end of a save on the UI thread.
func (s *Shell) saved(v *wsView, fp *filePreviewState, e *fileEdit, ask saveAsk, at editStamp, job saveJob, r saveResult) {
	e.saving = false
	again := e.again
	e.again = nil
	if e.closed {
		if r.err != nil {
			s.notice = "「" + fp.meta.Name + "」没有保存：" + describe(r.err)
		}
		return
	}
	if (r.conflict || r.err != nil) && ask.then != nil {
		// What waited on the save waits on the user now.
		e.next = ask.then
		s.switchToFile(v, fp.path)
	}
	if r.conflict {
		e.conflict, e.gone = true, r.gone
		return
	}
	if r.err != nil {
		e.autoStuck = at
		s.notice = "保存失败：" + describe(r.err)
		return
	}
	e.disk, e.savedEOL, e.savedRev = r.disk, at.eol, at.rev
	e.conflict, e.gone = false, false
	if e.stamp() == at {
		if job.nb == nil {
			applyText(e.buf, r.text)
		}
		e.buf.MarkSaved()
		e.unsynced = false
	} else {
		// Typed on while it was written: the file has an earlier version.
		e.unsynced = true
	}
	switch {
	case r.formatErr != nil:
		e.setStatus("已保存，没有格式化：" + editorx.FirstLine(r.formatErr.Error()))
	case ask.auto:
		e.setStatus("已自动保存")
	case r.tool != "":
		e.setStatus("已保存，用 " + r.tool + " 格式化")
	default:
		e.setStatus("已保存")
	}
	if again != nil {
		if again.then == nil {
			again.then = ask.then
		}
		s.saveFile(v, fp, *again)
		return
	}
	if ask.then != nil {
		if e.dirty() {
			s.saveFile(v, fp, saveAsk{auto: ask.auto, then: ask.then})
			return
		}
		e.next = nil
		ask.then()
		return
	}
	// A Markdown edit goes back to its rendered view.
	if !ask.auto && !e.dirty() && !e.mdSplit && fp.meta.Kind == filepreview.KindMarkdown {
		s.endEdit(v, fp)
	}
}

// applyText makes buf's text text, touching only what differs, so that the
// carets stay where they were.
func applyText(buf *editor.Buffer, text string) {
	from, to, put := editorx.Delta(buf.String(), text)
	if from != to || put != "" {
		buf.Edit(editor.Edit{Start: from, End: to, Text: put})
	}
}

// errTooLarge is a file larger than the editor takes.
var errTooLarge = errors.New("文件太大")

func readUpTo(path string, limit int) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, int64(limit)+1))
	if err == nil && len(data) > limit {
		return nil, fmt.Errorf("%w（超过 %d MiB）", errTooLarge, limit>>20)
	}
	return data, err
}

// writeAtomic writes data to path through a temporary file in the same
// folder, renamed into place, so a half-written file is never read. It
// follows a link to its target, syncs before the rename, and asks still once
// more right before it.
func writeAtomic(path string, data []byte, still func() error) error {
	// Write over what a link points at, not the link.
	if target, err := filepath.EvalSymlinks(path); err == nil {
		path = target
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".alcove-*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	mode := fs.FileMode(0o644)
	if info, err := os.Stat(path); err == nil {
		mode = info.Mode()
	}
	_, err = f.Write(data)
	err = errors.Join(err, f.Sync(), f.Close(), os.Chmod(tmp, mode))
	if err == nil {
		err = still()
	}
	if err == nil {
		err = os.Rename(tmp, path)
	}
	if err != nil {
		_ = os.Remove(tmp)
	}
	return err
}

// SaveEdits saves the open files when 自动保存 is on, and returns how many
// are left with unsaved changes. Quitting asks about those. Call it off the
// UI thread.
func (s *Shell) SaveEdits() int {
	s.mu.Lock()
	if s.ownSettings().Editor.AutoSave {
		s.allEdits(func(v *wsView, fp *filePreviewState) {
			if fp.edit.dirty() && !fp.edit.conflict {
				s.saveFile(v, fp, saveAsk{auto: true})
			}
		})
	}
	s.mu.Unlock()
	for until := time.Now().Add(formatTimeout + 5*time.Second); ; time.Sleep(20 * time.Millisecond) {
		saving, left := false, 0
		s.mu.Lock()
		s.allEdits(func(_ *wsView, fp *filePreviewState) {
			saving = saving || fp.edit.saving
			if fp.edit.dirty() {
				left++
			}
		})
		s.mu.Unlock()
		if !saving || time.Now().After(until) {
			return left
		}
	}
}

// EditsUnsaved reports whether a file being edited has unsaved changes.
func (s *Shell) EditsUnsaved() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	unsaved := false
	s.allEdits(func(_ *wsView, fp *filePreviewState) { unsaved = unsaved || fp.edit.dirty() })
	return unsaved
}

// EditsAside reports whether the window shows another device, so that the
// files being edited are not on screen.
func (s *Shell) EditsAside() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.elsewhere()
}

// CloseEdits ends the notebooks' Pythons before Alcove quits.
func (s *Shell) CloseEdits() {
	var kernels []*editorx.Kernel
	s.mu.Lock()
	s.allEdits(func(_ *wsView, fp *filePreviewState) {
		if ns := fp.edit.nbEdit; ns != nil && ns.kernel != nil {
			kernels = append(kernels, ns.kernel)
		}
	})
	s.mu.Unlock()
	for _, k := range kernels {
		k.Close()
	}
}
