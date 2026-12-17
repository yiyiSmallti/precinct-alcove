package shell

import (
	"bytes"
	"context"
	"io"
	"os"
	"time"

	"github.com/egoist/mygo/ui/editor"
)

// modified reports whether the edit holds changes not yet on disk.
func (e *fileEdit) modified() bool {
	if e.web != nil {
		return e.web.sess.Dirty()
	}
	return e.buf.Modified()
}

// commitEdit saves the edit in front, over a file changed meanwhile only
// when force is set, and runs done once it is on disk. A plugin's page and
// the plugins' hooks are waited for off the UI thread; without either the
// save happens at once.
func (s *Shell) commitEdit(v *wsView, force bool, done func()) {
	fp := s.previewOf(v)
	if fp == nil || fp.edit == nil || fp.edit.saving {
		return
	}
	e := fp.edit
	if e.web != nil && e.web.readOnly {
		return
	}
	if then := done; then != nil {
		// By the time plugins answered, another tab may be in front.
		done = func() {
			if s.previewOf(v) == fp {
				then()
			}
		}
	}
	if !force && e.changedOnDisk(fp.path) {
		e.conflict = true
		return
	}
	hook := s.saveHookFor(v, fp.path)
	if e.web != nil {
		if e.web.bytes {
			hook = nil // the event carries text
		}
		e.saving = true
		go s.saveWebEdit(v, fp, e, hook, force, done)
		return
	}
	if hook == nil {
		s.writeEdit(v, fp, e, e.buf, e.buf.Version(), force, done)
		return
	}
	e.saving = true
	before, version := e.buf.String(), e.buf.Version()
	go func() {
		text, err := hook.ask(s, before)
		s.post(func() {
			e.saving = false
			if fp.edit != e {
				return
			}
			if err != nil {
				s.refuseSave(e, err)
				return
			}
			if e.buf.Version() == version {
				if text != before {
					e.buf.Set(text)
				}
				s.writeEdit(v, fp, e, e.buf, e.buf.Version(), force, done)
				return
			}
			// What was typed while the plugins decided stays unsaved.
			out := editor.NewBuffer(text)
			out.SetLineEnding(e.buf.LineEnding())
			s.writeEdit(v, fp, e, out, version, force, done)
		})
	}()
}

func (e *fileEdit) changedOnDisk(path string) bool {
	st, err := os.Stat(path)
	return err == nil && st.ModTime().After(e.mtime)
}

// refuseSave leaves the edit as it was, with the file it was to make way
// for not opened.
func (s *Shell) refuseSave(e *fileEdit, err error) {
	e.pending, e.close = "", false
	s.notice = "没有保存：" + describe(err)
}

// writeEdit puts out on disk as what the buffer held at version (UI thread).
func (s *Shell) writeEdit(v *wsView, fp *filePreviewState, e *fileEdit, out io.WriterTo, version uint64, force bool, done func()) {
	if !force && e.changedOnDisk(fp.path) {
		e.conflict = true
		return
	}
	if err := writeAtomic(fp.path, out); err != nil {
		s.notice = "保存失败：" + describe(err)
		return
	}
	if st, err := os.Stat(fp.path); err == nil {
		e.mtime = st.ModTime()
	}
	e.conflict = false
	if e.buf.Version() != version {
		s.extensionEvent("editor.save.after", v.ws.OwnerName())
		return // newer typing is still to be saved: nothing is closed
	}
	e.buf.MarkSaved()
	s.afterSaved(v, fp)
	if done != nil {
		done()
	}
}

// saveWebEdit collects what the plugin's page holds, asks the hooks about
// text and writes it, off the UI thread: a file may be large.
func (s *Shell) saveWebEdit(v *wsView, fp *filePreviewState, e *fileEdit, hook *saveHook, force bool, done func()) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	err := e.web.sess.Flush(ctx)
	cancel()
	data, rev := e.web.sess.Content()
	out := data
	if err == nil && hook != nil {
		var text string
		if text, err = hook.ask(s, string(data)); err == nil {
			out = []byte(text)
		}
	}
	conflict, failed := false, false
	var mtime time.Time
	if err == nil {
		s.mu.Lock()
		current := fp.edit == e
		conflict = !force && e.changedOnDisk(fp.path)
		s.mu.Unlock()
		if !current {
			return
		}
		if !conflict {
			if err = writeAtomic(fp.path, bytes.NewReader(out)); err != nil {
				failed = true
			} else if st, serr := os.Stat(fp.path); serr == nil {
				mtime = st.ModTime()
			}
		}
	}
	s.post(func() {
		e.saving = false
		if fp.edit != e {
			return
		}
		switch {
		case failed:
			s.notice = "保存失败：" + describe(err)
			return
		case err != nil:
			s.refuseSave(e, err)
			return
		case conflict:
			e.conflict = true
			return
		}
		e.mtime, e.conflict = mtime, false
		saved := e.web.sess.MarkSaved(rev)
		if saved && !bytes.Equal(out, data) {
			e.web.sess.Replace(out)
		}
		s.extensionEvent("editor.save.after", v.ws.OwnerName())
		if saved && done != nil {
			done()
		}
	})
}
