package shell

import (
	"errors"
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
	if fp.starting || fp.plugin || fp.meta.Err != "" || fp.meta.IsDir || s.NewWebView == nil {
		return
	}
	rec, ed := s.webEditor(v, fp.path)
	if ed == nil {
		return
	}
	readOnly := v.ws.OwnerName() != workspace.Personal || tk != nil && s.readOnly(tk)
	label := "用「" + ed.Title + "」编辑"
	if readOnly {
		label = "用「" + ed.Title + "」查看"
	}
	if smallButton(c, btnSecondary, label).Tooltip("由插件 " + rec.Name + " 提供").Clicked() {
		s.beginWebEdit(v, fp, rec, ed, readOnly)
	}
}

func (s *Shell) beginWebEdit(v *wsView, fp *filePreviewState, rec host.Installed, ed *pkg.CustomEditor, readOnly bool) {
	if fp.edit != nil || fp.starting {
		return
	}
	fp.starting = true
	ws, file, dark, entry, title, text := v.ws.ID, fp.path, s.lastDark, ed.Entry, ed.Title, ed.ContentKind != "bytes"
	match := strings.ToLower(filepath.Base(file))
	if !slices.ContainsFunc(ed.Filenames, func(n string) bool { return strings.EqualFold(n, match) }) {
		n := ed.Score(file)
		match = match[len(match)-n:]
	}
	e := &fileEdit{buf: editor.NewBuffer(""), autofocus: true}
	go func() {
		st, err := os.Stat(file)
		var data []byte
		if err == nil && st.Size() > editorhost.MaxDocument {
			err = errTooLarge
		}
		if err == nil {
			data, err = os.ReadFile(file)
		}
		var sess *editorhost.Session
		if err == nil {
			sess, err = editorhost.New(editorhost.Config{Root: rec.StoreDir, Entry: entry, Text: text, FileType: match,
				ReadOnly: readOnly, Dark: dark, Document: data,
				Changed: func() { s.post(func() {}) },
				Save: func() {
					s.post(func() {
						if v := s.views[ws]; v != nil && s.previewOf(v) == fp && fp.edit == e {
							s.saveEdit(v)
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
					s.notice = "打不开编辑器：" + describe(err)
				}
				return
			}
			e.mtime = st.ModTime()
			e.web = &webEdit{sess: sess, title: title, bytes: !text, readOnly: readOnly}
			fp.edit = e
			s.ext.webBases.Store(sess.Base(), true)
			s.extensionEvent("editor.open", v.ws.OwnerName())
			go s.watchWebEdit(ws, fp, e)
		})
	}()
}

// showsPreview reports whether fp still is a tab of workspace ws.
func (s *Shell) showsPreview(ws string, fp *filePreviewState) bool {
	v := s.views[ws]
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
	for range tick.C {
		s.mu.Lock()
		if fp.edit != e || s.quitting.Load() || !s.showsPreview(ws, fp) {
			s.mu.Unlock()
			s.ext.webBases.Delete(e.web.sess.Base())
			e.web.sess.Close()
			return
		}
		known, busy := e.mtime, e.saving
		s.mu.Unlock()
		st, err := os.Stat(fp.path)
		if err != nil || busy || !st.ModTime().After(known) || st.Size() > editorhost.MaxDocument {
			continue
		}
		data, err := os.ReadFile(fp.path)
		if err != nil {
			continue
		}
		s.post(func() {
			switch {
			case fp.edit != e || e.saving || e.mtime != known:
			case e.web.sess.Dirty():
				e.conflict = true
			default:
				e.web.sess.Replace(data)
				e.mtime, e.conflict = st.ModTime(), false
			}
		})
	}
}

// closeWebEdit ends the page of an edit that is over.
func (s *Shell) closeWebEdit(e *fileEdit) {
	if e.web != nil {
		go e.web.sess.Close()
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

var errTooLarge = errors.New("文件超过 64 MiB，网页编辑器打不开")
