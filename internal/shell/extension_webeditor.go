package shell

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/workspace"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/editorhost"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/host"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/pkg"
)

// A plugin's own editor page (customEditors.entry) edits a file in place of
// the preview, in the workspace's preview web view. editorhost keeps its
// document; the header, saving and conflicts are the built-in editor's.

type webEdit struct {
	sess            *editorhost.Session
	title           string
	bytes, readOnly bool
}

// webEditor is the plugin page that edits path in v, the closest match.
func (s *Shell) webEditor(v *wsView, path string) (host.Installed, *pkg.CustomEditor) {
	var rec host.Installed
	var found *pkg.CustomEditor
	best := 0
	for _, r := range s.extensionsFor(v.ws.OwnerName()) {
		if r.SignedBy < 0 && !s.unsignedBuild() || r.StoreDir == "" || !r.EnabledFor(v.ws.OwnerName()) {
			continue
		}
		for i := range r.Contributes.Editors {
			e := &r.Contributes.Editors[i]
			if n := e.Score(path); e.Entry != "" && n > best {
				rec, found, best = r, e, n
			}
		}
	}
	return rec, found
}

// webEditorButton opens the file in the plugin's page, from the preview.
func (s *Shell) webEditorButton(c *ui.Context, v *wsView, tk *taskView, fp *filePreviewState) {
	if fp.starting || fp.opening || fp.plugin || fp.meta.Err != "" || fp.meta.IsDir || s.NewWebView == nil {
		return
	}
	rec, ed := s.webEditor(v, fp.path)
	if ed == nil {
		return
	}
	readOnly := v.ws.OwnerName() != workspace.Personal || tk != nil && s.readOnly(tk)
	label := fmt.Sprintf(tx("用「%s」编辑"), ed.Title)
	if readOnly {
		label = fmt.Sprintf(tx("用「%s」查看"), ed.Title)
	}
	if smallButton(c, btnSecondary, label).Tooltip(fmt.Sprintf(tx("由插件 %s 提供"), rec.Name)).Clicked() {
		s.beginWebEdit(v, fp, rec, ed, readOnly)
	}
}

func (s *Shell) beginWebEdit(v *wsView, fp *filePreviewState, rec host.Installed, ed *pkg.CustomEditor, readOnly bool) {
	if fp.edit != nil || fp.starting || fp.opening {
		return
	}
	fp.starting = true
	ws, file, dark, entry, title, text := v.ws.ID, fp.path, s.lastDark, ed.Entry, ed.Title, ed.ContentKind != "bytes"
	match := strings.ToLower(filepath.Base(file))
	if !slices.ContainsFunc(ed.Filenames, func(n string) bool { return strings.EqualFold(n, match) }) {
		n := ed.Score(file)
		match = match[len(match)-n:]
	}
	e := &fileEdit{buf: editor.NewBuffer(""), pin: fp.pin, root: v.ws.Dir}
	go func() {
		var err error
		if e.pin == nil {
			e.pin, err = pinFile(file)
		}
		var data []byte
		if err == nil {
			data, err = e.pin.read(editorhost.MaxDocument)
		}
		var sess *editorhost.Session
		if err == nil {
			sess, err = editorhost.New(editorhost.Config{Root: rec.StoreDir, Entry: entry, Text: text, FileType: match,
				ReadOnly: readOnly, Dark: dark, Document: data,
				Changed: func() { s.post(func() {}) },
				Save: func() {
					s.post(func() {
						if fp.edit == e && !e.closed {
							s.saveFile(v, fp, saveAsk{})
						}
					})
				},
				Log: func(line string) { s.post(func() { s.extensionLog(rec.Name + " · " + line) }) }})
		}
		if err == nil {
			_, err = s.previewWebView(ws, true)
		}
		s.post(func() {
			fp.starting = false
			if err != nil || fp.edit != nil || !s.showsPreview(ws, fp) {
				if sess != nil {
					go sess.Close()
				}
				if err != nil {
					s.notice = tx("打不开编辑器：") + describe(err)
				}
				return
			}
			e.disk = markOf(data)
			e.web = &webEdit{sess: sess, title: title, bytes: !text, readOnly: readOnly}
			fp.edit = e
			s.ext.webBases.Store(sess.Base(), true)
			s.extensionEvent("editor.open", v.ws.OwnerName())
			go s.watchWebEdit(ws, fp, e)
		})
	}()
}

// showsPreview reports whether fp still is a tab of workspace ws, also one
// of this computer's put aside while the window shows another device.
func (s *Shell) showsPreview(ws string, fp *filePreviewState) bool {
	if l := s.remote.local; l != nil && l.views[ws].hasPreview(fp) {
		return true
	}
	return s.views[ws].hasPreview(fp)
}

func (v *wsView) hasPreview(fp *filePreviewState) bool {
	if v == nil {
		return false
	}
	has := func(m map[string]*filePreviewState) bool {
		for _, p := range m {
			if p == fp {
				return true
			}
		}
		return false
	}
	if has(v.homeSide.previews) {
		return true
	}
	for _, tk := range v.tasks {
		if has(tk.side.previews) {
			return true
		}
	}
	return false
}

// watchWebEdit follows the file on disk for as long as the page edits it,
// and ends the page's server once its tab is gone.
func (s *Shell) watchWebEdit(ws string, fp *filePreviewState, e *fileEdit) {
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	var seen os.FileInfo // the file when it last was what the edit knows
	for range tick.C {
		s.mu.Lock()
		if fp.edit != e || e.closed || s.quitting.Load() || !s.showsPreview(ws, fp) {
			s.mu.Unlock()
			s.retireWebEdit(ws, e)
			return
		}
		known, busy := e.disk, e.saving || e.conflict
		s.mu.Unlock()
		if busy {
			continue
		}
		st, err := e.pin.stat()
		if err != nil || seen != nil && st.ModTime().Equal(seen.ModTime()) && st.Size() == seen.Size() {
			continue
		}
		data, err := e.pin.read(editorhost.MaxDocument)
		if err != nil {
			continue
		}
		mark := markOf(data)
		if mark == known {
			seen = st
			continue
		}
		s.post(func() {
			switch {
			case fp.edit != e || e.closed || e.saving || e.disk != known:
			case e.web.sess.Dirty():
				e.conflict, e.gone = true, false
			default:
				e.web.sess.Replace(data)
				e.disk = mark
			}
		})
	}
}

// editorPageView is what retires an editor page from its preview WebView.
type editorPageView interface {
	IsDestroyed() bool
	URL() string
	Destroy()
}

type mygoEditorView struct{ view *mygo.WebView }

func (v mygoEditorView) IsDestroyed() bool { return v.view.IsDestroyed() }
func (v mygoEditorView) URL() string       { return v.view.Page().URL() }
func (v mygoEditorView) Destroy()          { v.view.Destroy() }

// retireWebPage closes view when it is still on the editor's base, before
// the base stops being confined.
func (s *Shell) retireWebPage(base, loaded string, view editorPageView) bool {
	if view == nil || view.IsDestroyed() {
		return false
	}
	at := view.URL()
	if !strings.HasPrefix(at, base) && !(at == "" && strings.HasPrefix(loaded, base)) {
		return false
	}
	// Destroy closes the page now, so the base can go once it returns.
	view.Destroy()
	return true
}

// retireWebEdit takes an ended editor page off the workspace's preview
// WebView before its address stops being confined: the page held the user's
// file, so it must not stay there able to navigate out.
func (s *Shell) retireWebEdit(ws string, e *fileEdit) {
	base := e.web.sess.Base()
	s.mu.Lock()
	view := s.previewViews[ws]
	loaded := s.loaded[ws]
	s.mu.Unlock()
	if view != nil && s.retireWebPage(base, loaded, mygoEditorView{view}) {
		s.mu.Lock()
		if s.previewViews[ws] == view {
			delete(s.previewViews, ws)
		}
		if strings.HasPrefix(s.loaded[ws], base) {
			delete(s.loaded, ws)
		}
		s.mu.Unlock()
	}
	s.mu.Lock()
	if strings.HasPrefix(s.loaded[ws], base) {
		delete(s.loaded, ws)
	}
	s.mu.Unlock()
	s.ext.webBases.Delete(base)
	e.web.sess.Close()
}

// reloadWebEdit gives the page the file as it is on disk now.
func (s *Shell) reloadWebEdit(fp *filePreviewState, e *fileEdit) {
	var data []byte
	var err error
	s.aside(func() { data, err = e.pin.read(editorhost.MaxDocument) }, func() {
		if fp.edit != e || e.closed {
			return
		}
		if err != nil {
			s.notice = tx("读不了这个文件：") + describe(err)
			return
		}
		e.web.sess.Replace(data)
		e.disk, e.conflict, e.gone = markOf(data), false, false
	})
}

// runWeb saves what the plugin's page holds, as it is: no formatter and no
// line ending of ours.
func (j saveJob) runWeb(s *Shell) (r saveResult) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	err := j.web.sess.Flush(ctx)
	cancel()
	data, rev := j.web.sess.Content()
	r.webRev = rev
	if err == nil && j.canceled() {
		r.err = errSaveCanceled
		return r
	}
	still := j.still(&r, editorhost.MaxDocument)
	if err != nil {
		r.refused, r.err = true, err
		return r
	}
	if r.err = still(); r.err != nil {
		return r
	}
	if j.hook != nil {
		text, err := j.hook.ask(s, string(data))
		if err != nil {
			r.refused, r.err = true, err
			return r
		}
		if text != string(data) {
			data = []byte(text)
			r.webNew = data
		}
	}
	if j.canceled() {
		r.err = errSaveCanceled
		return r
	}
	r.disk = markOf(data)
	r.err = j.pin.write(data, still)
	return r
}

// saved marks what was written as saved. A page that changed it meanwhile
// keeps its own, still unsaved.
func (w *webEdit) saved(r saveResult) {
	if w.sess.MarkSaved(r.webRev) && r.webNew != nil {
		w.sess.Replace(r.webNew)
	}
}

func (s *Shell) webEditView(c *ui.Context, v *wsView, e *fileEdit) {
	view := s.previewViews[v.ws.ID]
	if view == nil {
		ui.Spinner(c)
		return
	}
	e.web.sess.SetDark(c.Theme().Dark)
	s.previewLoad(v.ws.ID, e.web.sess.URL())
	ui.WebView(c, view).Grow(1)
}

// webEditBase is the editor page url belongs to, "" for any other page.
func (s *Shell) webEditBase(url string) string {
	found := ""
	s.ext.webBases.Range(func(k, _ any) bool {
		if base := k.(string); strings.HasPrefix(url, base) {
			found = base
		}
		return found == ""
	})
	return found
}

// confineWebEdits keeps a plugin's editor page, which has the user's file,
// on its own address: an address it went to could carry the text away. It
// returns whether such a page is showing.
func (s *Shell) confineWebEdits(page *mygo.Page) func() bool {
	var at atomic.Value
	at.Store("")
	page.OnDidNavigate(func(url string) { at.Store(url) })
	page.OnWillNavigate(func(e *mygo.NavigateEvent) {
		if base := s.webEditBase(at.Load().(string)); base != "" && !strings.HasPrefix(e.URL, base) {
			e.PreventDefault()
		}
	})
	return func() bool { return s.webEditBase(at.Load().(string)) != "" }
}
