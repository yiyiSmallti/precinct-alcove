package shell

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/workspace"
	"github.com/yiyiSmallti/precinct-alcove/internal/filepreview"
)

// 文件面板的预览里可以编辑文本（第 7 条），Office 文件和任何插件声明了
// previews 的扩展名在预览位置打开插件的编辑器（第 8 条）。编辑用 mygo 的
// 代码编辑器：保留语法高亮与行号，⌘S 保存，写入先落同目录临时文件再改名，
// 保存前比对修改时间，文件在编辑期间被改过就问「文件已被修改」。

// maxEditBytes is the largest text file the editor opens.
const maxEditBytes = 2 << 20

// fileEdit is a file being edited in the 文件 panel.
type fileEdit struct {
	buf   *editor.Buffer
	st    *editor.State
	mtime time.Time // the file's modification time when the edit began
	// conflict is set when the file changed on disk since the edit began:
	// the next save asks to reload or overwrite.
	conflict bool
	// autofocus asks the editor for the keyboard in the coming frame.
	autofocus bool
	// pending is a file a click asked for while this one had unsaved
	// changes; close asks to close the preview instead.
	pending string
	close   bool
	// pendingLine is the line to open pending at, from 1, or 0.
	pendingLine int
}

// editableFile reports whether the file can be edited here, and why not when
// it cannot.
func (s *Shell) editableFile(v *wsView, tk *taskView, meta filepreview.FileMeta) (bool, string) {
	if meta.Err != "" || meta.IsDir {
		return false, ""
	}
	switch meta.Kind {
	case filepreview.KindCode, filepreview.KindMarkdown, filepreview.KindJSON, filepreview.KindCSV:
	default:
		return false, "只读：这类文件用预览查看，不能在 Alcove 里编辑"
	}
	if meta.Size > maxEditBytes {
		return false, "只读：文件超过 2 MiB"
	}
	if v.ws.OwnerName() != workspace.Personal {
		return false, "只读：组织文件夹不能在这里编辑文件"
	}
	if tk != nil && s.readOnly(tk) {
		return false, "只读：这个任务只能查看"
	}
	return true, ""
}

// beginEdit opens the previewed file in the editor.
func (s *Shell) beginEdit(v *wsView, tk *taskView) {
	fp := s.previewOf(v)
	if fp == nil || fp.edit != nil {
		return
	}
	if ok, _ := s.editableFile(v, tk, fp.meta); !ok {
		return
	}
	data, err := os.ReadFile(fp.path)
	if err != nil {
		s.notice = "读不了这个文件：" + describe(err)
		return
	}
	buf := editor.NewBuffer(string(data))
	buf.SetLanguage(editor.LanguageFor(fp.path))
	st := &editor.State{Buffer: buf, LineNumbers: editor.LineNumbersOn}
	mtime := fp.meta.ModTime
	if info, err := os.Stat(fp.path); err == nil {
		mtime = info.ModTime()
	}
	e := &fileEdit{buf: buf, st: st, mtime: mtime, autofocus: true}
	// ⌘S saves, as a code editor's does.
	st.OnInput = func(ev ui.InputEvent) bool {
		if ev.Kind == ui.InputKeyDown && ev.Mods&ui.Cmd != 0 && ev.Key == ui.KeyS {
			s.saveEdit(v)
			return true
		}
		return false
	}
	fp.edit = e
	e.goTo(fp.line)
}

// saveEdit writes the buffer over the file, unless it changed on disk since
// the edit began: then it asks. It reports whether the buffer is on disk now.
func (s *Shell) saveEdit(v *wsView) bool {
	fp := s.previewOf(v)
	if fp == nil || fp.edit == nil {
		return false
	}
	e := fp.edit
	if st, err := os.Stat(fp.path); err == nil && st.ModTime().After(e.mtime) {
		e.conflict = true
		return false
	}
	if err := writeAtomic(fp.path, e.buf); err != nil {
		s.notice = "保存失败：" + describe(err)
		return false
	}
	e.buf.MarkSaved()
	if st, err := os.Stat(fp.path); err == nil {
		e.mtime = st.ModTime()
	}
	e.conflict = false
	s.afterSaved(v, fp)
	return true
}

// afterSaved leaves a Markdown edit for its rendered view; a source file
// keeps its editor open.
func (s *Shell) afterSaved(v *wsView, fp *filePreviewState) {
	if fp.meta.Kind == filepreview.KindMarkdown {
		s.endEdit(v)
	}
}

// endEdit leaves the editor for the rendered preview again. It runs on the
// UI thread, under the frame's lock, so it takes no lock itself and reloads
// the preview on its own goroutine.
func (s *Shell) endEdit(v *wsView) {
	fp := s.previewOf(v)
	if fp == nil || fp.edit == nil {
		return
	}
	fp.edit = nil
	ws, path, dark := v.ws.ID, fp.path, s.lastDark
	go s.reloadFilePreview(ws, path, dark)
}

// reloadEdit throws the buffer away for the file as it is on disk now.
func (s *Shell) reloadEdit(v *wsView) {
	fp := s.previewOf(v)
	if fp == nil || fp.edit == nil {
		return
	}
	data, err := os.ReadFile(fp.path)
	if err != nil {
		s.notice = "读不了这个文件：" + describe(err)
		return
	}
	e := fp.edit
	e.buf.Set(string(data))
	e.buf.MarkSaved()
	if st, err := os.Stat(fp.path); err == nil {
		e.mtime = st.ModTime()
	}
	e.conflict = false
}

// overwriteEdit writes the buffer over a file that changed on disk since the
// edit began, as the user chose.
func (s *Shell) overwriteEdit(v *wsView) {
	fp := s.previewOf(v)
	if fp == nil || fp.edit == nil {
		return
	}
	e := fp.edit
	if err := writeAtomic(fp.path, e.buf); err != nil {
		s.notice = "保存失败：" + describe(err)
		return
	}
	e.buf.MarkSaved()
	if st, err := os.Stat(fp.path); err == nil {
		e.mtime = st.ModTime()
	}
	e.conflict = false
	s.afterSaved(v, fp)
}

// writeAtomic writes buf's text to path through a temporary file in the same
// folder, renamed into place, so a half-written file is never read. It writes
// with the buffer's line ending (a CRLF file stays CRLF), follows a link to
// its target, and syncs before the rename.
func writeAtomic(path string, buf *editor.Buffer) error {
	// Write over what a link points at, not the link.
	if target, err := filepath.EvalSymlinks(path); err == nil && target != path {
		path = target
	}
	dir := filepath.Dir(path)
	f, err := os.CreateTemp(dir, ".alcove-*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	_, werr := buf.WriteTo(f)
	if werr == nil {
		werr = f.Sync()
	}
	cerr := f.Close()
	if werr == nil {
		werr = cerr
	}
	if werr != nil {
		_ = os.Remove(tmp)
		return werr
	}
	if info, err := os.Stat(path); err == nil {
		_ = os.Chmod(tmp, info.Mode())
	}
	return os.Rename(tmp, path)
}

// askUnsaved keeps the editor in front when a click asked for another file
// while the buffer has unsaved changes, and shows the prompt. line is where to
// open the other file, or 0.
func (s *Shell) askUnsaved(v *wsView, next string, line int) bool {
	fp := s.previewOf(v)
	if fp == nil || fp.edit == nil || !fp.edit.buf.Modified() || fp.path == next {
		return false
	}
	fp.edit.pending, fp.edit.pendingLine, fp.edit.close = next, line, false
	return true
}

// askCloseUnsaved does the same for closing the preview.
func (s *Shell) askCloseUnsaved(v *wsView) bool {
	fp := s.previewOf(v)
	if fp == nil || fp.edit == nil || !fp.edit.buf.Modified() {
		return false
	}
	fp.edit.close, fp.edit.pending = true, ""
	return true
}

// fileEditBody is the 文件 panel while a file is being edited: the editor
// with its header, the 文件已被修改 bar, and the unsaved-changes prompt.
func (s *Shell) fileEditBody(c *ui.Context, pal *palette, v *wsView, tk *taskView) {
	fp := s.previewOf(v)
	if fp == nil || fp.edit == nil {
		return
	}
	e := fp.edit
	t := c.Theme()
	rel := fp.path
	if r, err := filepath.Rel(v.ws.Dir, fp.path); err == nil && !filepath.IsAbs(r) && r != ".." {
		rel = filepath.ToSlash(r)
	}
	ui.Column(c).Key("file-edit").Grow(1).MinHeight(0).Background(pal.content).Children(func() {
		ui.Row(c).Height(44).Shrink(0).Padding(0, 8, 0, 12).Gap(8).AlignItems(ui.Center).BorderWidth(0, 0, 1, 0).BorderColor(pal.hairline).Children(func() {
			// As in the preview, what the file is gives way to the buttons.
			ui.Row(c).Gap(8).Grow(1).Shrink(1).Basis(0).MinWidth(0).Clip().AlignItems(ui.Center).Children(func() {
				ui.Icon(c, icPencil).Size(14, 14).TextColor(t.TextMuted).Shrink(0)
				ui.Text(c, fp.meta.Name).FontSize(13.5).FontWeight(600).SingleLine().Ellipsis("…").Shrink(1).MinWidth(0).Tooltip(rel)
				if fp.meta.KindLabel != "" {
					tag(c, pal, fp.meta.KindLabel)
				}
			})
			if e.buf.Modified() {
				ui.Text(c, "未保存").FontSize(11.5).TextColor(pal.waiting).Shrink(0)
			}
			if smallButton(c, btnPrimary, "保存").Tooltip("保存到磁盘（⌘S）").Clicked() {
				s.saveEdit(v)
			}
			if smallButton(c, btnGhost, "完成").Tooltip("回到渲染的预览").Clicked() {
				if !s.askCloseUnsaved(v) {
					s.endEdit(v)
				}
			}
		})
		// Beside the tree the editor can be narrower than a bar's buttons, so
		// the bars wrap.
		if e.conflict {
			ui.Row(c).Wrap().Shrink(0).Padding(8, 12).Gap(8).AlignItems(ui.Center).Background(pal.waitFill).
				BorderWidth(0, 0, 1, 0).BorderColor(pal.waitEdge).Children(func() {
				ui.Icon(c, icAlert).Size(14, 14).TextColor(pal.waiting).Shrink(0)
				ui.Text(c, "文件已被修改").FontSize(12.5).FontWeight(600).TextColor(t.Text).Shrink(0)
				ui.Text(c, "保存会覆盖它").FontSize(12).TextColor(t.TextMuted).Grow(1).SingleLine()
				if smallButton(c, btnSecondary, "重新载入").Clicked() {
					s.reloadEdit(v)
				}
				if smallButton(c, btnPrimary, "覆盖").Clicked() {
					s.overwriteEdit(v)
				}
			})
		}
		if e.pending != "" || e.close {
			ui.Row(c).Wrap().Shrink(0).Padding(8, 12).Gap(8).AlignItems(ui.Center).Background(pal.waitFill).
				BorderWidth(0, 0, 1, 0).BorderColor(pal.waitEdge).Children(func() {
				ui.Text(c, "有未保存的修改").FontSize(12.5).FontWeight(600).TextColor(t.Text).Shrink(0)
				ui.Text(c, "要先保存吗").FontSize(12).TextColor(t.TextMuted).Grow(1).SingleLine()
				if smallButton(c, btnPrimary, "保存并继续").Clicked() {
					// Capture the target before a Markdown save clears the editor.
					pending, line, isClose := e.pending, e.pendingLine, e.close
					// Not saved: the changes stay here, and the question with them.
					if s.saveEdit(v) {
						s.finishPending(v, pending, line, isClose, true)
					}
				}
				if smallButton(c, btnSecondary, "放弃修改").Clicked() {
					s.finishPending(v, e.pending, e.pendingLine, e.close, false)
				}
				if smallButton(c, btnGhost, "取消").Clicked() {
					fp.edit.pending, fp.edit.close = "", false
				}
			})
		}
		ui.Column(c).Grow(1).MinHeight(0).Children(func() {
			el := editor.View(c, e.st).Grow(1)
			if e.autofocus {
				el.AutoFocus()
				e.autofocus = false
			}
		})
	})
}

// finishPending carries out a click that waited on unsaved changes: a file
// to open, at line unless it is 0, or closing the preview. saved says the buffer was just saved.
func (s *Shell) finishPending(v *wsView, pending string, line int, close, saved bool) {
	if close {
		if st := s.sideOf(v); st != nil {
			if t := st.front(); t != nil && (t.kind == tabFile || t.kind == tabOffice) {
				st.closeTab(t.id)
			}
		}
		return
	}
	if pending == "" {
		return
	}
	if !saved {
		// The changes are dropped: the buffer goes back to the file on disk
		// so the next file opens clean.
		s.reloadEdit(v)
	}
	if fp := s.previewOf(v); fp != nil && fp.edit != nil {
		// Answered: coming back to the tab does not ask again.
		fp.edit.pending, fp.edit.pendingLine = "", 0
	}
	s.showAt(v, pending, line)
}

// openPluginFile opens a file through the plugin that previews its kind, in
// the 文件 panel's preview position (not the browser). When no plugin does,
// the built-in read-only preview shows the way to install or enable it, at
// line unless it is 0.
func (s *Shell) openPluginFile(ws, path string, line int) {
	meta := filepreview.Inspect(path)
	if meta.IsDir {
		s.openDefault(path)
		return
	}
	// Show that the plugin's editor is starting (the runtime may have to
	// start first), and remember the request so a newer one supersedes it.
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	var seq uint64
	ok := false
	s.now(func() {
		v := s.view(ws)
		if v == nil {
			return
		}
		st := s.sideOf(v)
		if st == nil {
			return
		}
		if st.previewCancel != nil {
			st.previewCancel()
		}
		st.previewSeq++
		seq = st.previewSeq
		st.previewCancel = cancel
		tab := sideTab{kind: tabOffice, id: fileTabID(meta.Path), path: meta.Path}
		st.tab(tab)
		st.ensurePreviews()
		st.previews[tab.id] = &filePreviewState{path: meta.Path, meta: meta, starting: true, line: line}
		ok = true
	})
	if !ok {
		cancel()
		return
	}
	addr, err := s.previewAddr(ctx, ws, path)
	if err != nil || addr == "" {
		s.pluginPreviewFailed(ws, path, meta, seq, err)
		return
	}
	view, verr := s.previewWebView(ws, true)
	if verr != nil {
		s.pluginPreviewFailed(ws, path, meta, seq, verr)
		return
	}
	shown := false
	s.now(func() {
		v := s.view(ws)
		if v == nil {
			return
		}
		st := s.sideOf(v)
		if st == nil || st.previewSeq != seq {
			return // a newer open superseded this one
		}
		st.previewCancel = nil
		if fp := st.previewByPath(meta.Path); fp == nil || !fp.starting {
			return // closed, or the file was moved, while it started
		}
		shown = true
		st.previews[fileTabID(meta.Path)] = &filePreviewState{path: meta.Path, meta: meta, url: addr, plugin: true, dark: s.lastDark, line: line}
		// Loaded below, outside mu: a page's methods wait for the UI
		// thread, which takes mu to draw.
		s.markLoaded(ws, addr)
	})
	if shown && view != nil {
		_ = view.Page().LoadURL(addr)
	}
}

// pluginPreviewFailed says why a plugin's editor did not open: an unhandled
// file falls back to the built-in preview (with the way to the plugin), a
// plugin that failed to start opens with its default application and the
// notice says why, and a superseded request says nothing.
func (s *Shell) pluginPreviewFailed(ws, path string, meta filepreview.FileMeta, seq uint64, err error) {
	ours, line := false, 0
	s.now(func() {
		v := s.view(ws)
		if v == nil {
			return
		}
		st := s.sideOf(v)
		if st == nil || st.previewSeq != seq {
			return
		}
		st.previewCancel = nil
		fp := st.previewByPath(meta.Path)
		if fp == nil || !fp.starting {
			return
		}
		line = fp.line
		st.closeTab(fileTabID(meta.Path))
		ours = true
	})
	if !ours {
		return
	}
	switch {
	case err == nil || errors.Is(err, app.ErrNoPreview):
		// No plugin edits this kind here: the built-in preview, and the way
		// to install or enable the plugin.
		s.openFilePreview(ws, path, line)
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		// A newer open or the user's own action superseded it: nothing to say.
	default:
		name := meta.Name
		s.post(func() {
			s.notice = "预览没有打开：" + describePreview(err) + "。已改用默认程序打开 " + name
		})
		s.openDefault(meta.Path)
	}
}

// previewAddr asks the plugin that previews path for its page's address.
func (s *Shell) previewAddr(ctx context.Context, ws, path string) (string, error) {
	if s.OpenPreview != nil {
		return s.OpenPreview(ctx, ws, path)
	}
	if s.App == nil {
		return "", app.ErrNoPreview
	}
	return s.App.OpenPreview(ctx, ws, path)
}

// officeKind reports whether a file is an Office document a plugin may edit.
func officeKind(k filepreview.Kind) bool {
	switch k {
	case filepreview.KindDocx, filepreview.KindXlsx, filepreview.KindPptx:
		return true
	}
	return false
}
