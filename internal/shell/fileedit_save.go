package shell

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"strings"
	"sync/atomic"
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
	asking   bool        // the save waits for plugins, or for a plugin's page
	again    *saveAsk    // a save asked for while another was on its way
	closed   bool        // the edit ended
	aborted  atomic.Bool // the edit was discarded or closed: no save may write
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
	if e.web != nil {
		_, rev := e.web.sess.Content()
		return editStamp{version: rev}
	}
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
	if e.web != nil {
		return e.web.sess.Dirty()
	}
	return e.unsynced || e.buf.Modified() || e.buf.LineEnding() != e.savedEOL ||
		e.nbEdit != nil && e.nbEdit.rev != e.savedRev || e.csvEdit != nil && e.csvEdit.drafting
}

// cleanup ends what an edit has running: timers, searches, a notebook's
// Python, the server of a plugin's page.
func (e *fileEdit) cleanup() {
	e.closed = true
	e.aborted.Store(true)
	e.stopAutoSave()
	if e.nav.cancel != nil {
		e.nav.cancel()
	}
	if e.hoverCancel != nil {
		e.hoverCancel()
	}
	if e.nbEdit != nil {
		e.nbEdit.close()
	}
	if e.web != nil {
		go e.web.sess.Close()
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
	pin          *filePin
	text, eol    string
	nb           *editorx.Notebook // written in place of text
	web          *webEdit          // its page's document is written in place of text
	hook         *saveHook         // the plugins to ask about what is written
	disk         diskMark
	overwrite    bool
	format       *editorx.FormatRequest
	finalNewline bool
	aborted      *atomic.Bool
}

type saveResult struct {
	text           string
	disk           diskMark
	tool           string
	formatErr      error
	conflict, gone bool
	refused        bool // err is why it was not to be saved
	err            error
	webRev         uint64 // the edit of the page's that was written
	webNew         []byte // what plugins made of it
}

// saveFile writes fp's edit over its file, unless the file changed on disk
// since the edit began: then it asks.
func (s *Shell) saveFile(v *wsView, fp *filePreviewState, ask saveAsk) {
	e := fp.edit
	if e == nil || e.web != nil && e.web.readOnly {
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
	e.syncLive()
	if e.csvEdit != nil {
		e.csvEdit.commit(e.buf)
	}
	at := e.stamp()
	job := saveJob{pin: e.pin, eol: at.eol, disk: e.disk, overwrite: ask.overwrite, aborted: &e.aborted}
	prefs := s.ownSettings().ProjectEditor(v.ws.ID)
	if e.web == nil || !e.web.bytes { // the event carries text
		job.hook = s.saveHookFor(v, fp.path)
	}
	if e.web != nil {
		job.web = e.web
	} else if ns := e.nbEdit; ns != nil && !ns.sourceMode {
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
	if prefs.FormatOnSave && e.web == nil && formatsOnSave(fp.meta.Kind) {
		job.format = &editorx.FormatRequest{File: fp.path, Root: e.root, Text: job.text, Command: prefs.FormatCommand}
	}
	e.saving, e.asking = true, job.hook != nil || job.web != nil
	var r saveResult
	done := func() { s.saved(v, fp, e, ask, at, job, r) }
	if s.Post == nil && job.format == nil && !e.asking {
		r = job.run(s)
		done()
		return
	}
	s.saves.pending.Add(1)
	go func() {
		defer s.saves.pending.Done()
		r = job.run(s)
		s.post(done)
	}()
}

func formatsOnSave(k filepreview.Kind) bool {
	return k == filepreview.KindCode || k == filepreview.KindMarkdown || k == filepreview.KindJSON
}

func (j saveJob) canceled() bool {
	return j.aborted != nil && j.aborted.Load()
}

func (j saveJob) run(s *Shell) (r saveResult) {
	if j.web != nil {
		return j.runWeb(s)
	}
	r.text = j.text
	if j.nb != nil {
		r.text = j.nb.Text()
	}
	still := j.still(&r, editorx.MaxNotebookBytes)
	if r.err = still(); r.err != nil {
		return r
	}
	if j.canceled() {
		r.err = errSaveCanceled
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
	if j.canceled() {
		r.err = errSaveCanceled
		return r
	}
	if j.hook != nil {
		// Last, so that the plugins see what is written.
		text, err := j.hook.ask(s, r.text)
		if err != nil {
			r.refused, r.err = true, err
			return r
		}
		if text != r.text {
			r.text = editor.NewBuffer(text).String() // with our line endings
		}
	}
	if j.canceled() {
		r.err = errSaveCanceled
		return r
	}
	data := r.text
	if j.eol == "\r\n" {
		data = strings.ReplaceAll(data, "\n", "\r\n")
	}
	r.disk = markOf([]byte(data))
	r.err = j.pin.write([]byte(data), still)
	return r
}

// still is the check that the file is as the edit knows it, or that the user
// chose to write over it.
func (j saveJob) still(r *saveResult, limit int) func() error {
	return func() error {
		if j.canceled() {
			return errSaveCanceled
		}
		if j.overwrite {
			return nil
		}
		now, err := j.pin.read(limit)
		r.gone = errors.Is(err, fs.ErrNotExist)
		if r.conflict = r.gone || errors.Is(err, errTooLarge) || err == nil && markOf(now) != j.disk; r.conflict {
			return errors.New("文件已被修改")
		}
		return err
	}
}

// saved takes the end of a save on the UI thread.
func (s *Shell) saved(v *wsView, fp *filePreviewState, e *fileEdit, ask saveAsk, at editStamp, job saveJob, r saveResult) {
	e.saving, e.asking = false, false
	again := e.again
	e.again = nil
	if e.web != nil {
		at.version = r.webRev // with what the page still held
	}
	if r.err == nil {
		s.extensionEvent("editor.save.after", v.ws.OwnerName())
	}
	if e.closed {
		if r.err != nil && !errors.Is(r.err, errSaveCanceled) {
			s.notice = fmt.Sprintf(tx("「%s」没有保存：%s"), fp.meta.Name, describe(r.err))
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
		if r.refused {
			s.notice = tx("没有保存：") + describe(r.err)
			return
		}
		s.notice = tx("保存失败：") + describe(r.err)
		return
	}
	e.disk, e.savedEOL, e.savedRev = r.disk, at.eol, at.rev
	e.conflict, e.gone = false, false
	if e.web != nil {
		e.web.saved(r)
	} else if e.stamp() == at {
		if job.nb == nil {
			applyText(e.buf, r.text)
		} else if r.text != job.nb.Text() {
			e.nbEdit.take(e, r.text) // a plugin rewrote it
		}
		e.buf.MarkSaved()
		e.unsynced = false
	} else {
		// Typed on while it was written: the file has an earlier version.
		e.unsynced = true
	}
	switch {
	case r.formatErr != nil:
		e.setStatus(fmt.Sprintf(tx("已保存，没有格式化：%s"), editorx.FirstLine(r.formatErr.Error())))
	case ask.auto:
		e.setStatus(tx("已自动保存"))
	case r.tool != "":
		e.setStatus(fmt.Sprintf(tx("已保存，用 %s 格式化"), r.tool))
	default:
		e.setStatus(tx("已保存"))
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
	if !ask.auto && !e.dirty() && e.web == nil && !e.mdSplit && !e.liveOn() && fp.meta.Kind == filepreview.KindMarkdown {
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

// errSaveCanceled is a save whose edit was discarded or closed meanwhile.
var errSaveCanceled = errors.New("保存已作废")

func readUpTo(path string, limit int) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return readLimited(f, limit)
}

func readLimited(f io.Reader, limit int) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(f, int64(limit)+1))
	if err == nil && len(data) > limit {
		return nil, fmt.Errorf("%w（超过 %d MiB）", errTooLarge, limit>>20)
	}
	return data, err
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
			return left + s.RemoteEdits()
		}
	}
}

// EditsUnsaved reports whether a file being edited has unsaved changes.
func (s *Shell) EditsUnsaved() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	unsaved := false
	s.allEdits(func(_ *wsView, fp *filePreviewState) { unsaved = unsaved || fp.edit.dirty() })
	return unsaved || s.files.remote.unsaved() > 0
}

// EditsAside reports whether the window shows another device, so that the
// files being edited are not on screen.
func (s *Shell) EditsAside() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.elsewhere()
}

// CloseEdits ends the notebooks' Pythons and the language servers before Alcove quits.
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
	s.closeServers()
}
