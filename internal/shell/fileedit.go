package shell

import (
	"context"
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
		return false, "只读：组织托管的工作区不能在这里编辑文件"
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
	e := &fileEdit{buf: buf, st: st, mtime: fp.meta.ModTime, autofocus: true}
	// ⌘S saves, as a code editor's does.
	st.OnInput = func(ev ui.InputEvent) bool {
		if ev.Kind == ui.InputKeyDown && ev.Mods&ui.Cmd != 0 && ev.Key == ui.KeyS {
			s.saveEdit(v)
			return true
		}
		return false
	}
	fp.edit = e
}

// saveEdit writes the buffer over the file, unless it changed on disk since
// the edit began: then it asks.
func (s *Shell) saveEdit(v *wsView) {
	fp := s.previewOf(v)
	if fp == nil || fp.edit == nil {
		return
	}
	e := fp.edit
	if st, err := os.Stat(fp.path); err == nil && st.ModTime().After(e.mtime) {
		e.conflict = true
		return
	}
	if err := writeAtomic(fp.path, e.buf.String()); err != nil {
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

// afterSaved leaves a Markdown edit for its rendered view; a source file
// keeps its editor open.
func (s *Shell) afterSaved(v *wsView, fp *filePreviewState) {
	if fp.meta.Kind == filepreview.KindMarkdown {
		s.endEdit(v)
	}
}

// endEdit leaves the editor for the rendered preview again.
func (s *Shell) endEdit(v *wsView) {
	fp := s.previewOf(v)
	if fp == nil || fp.edit == nil {
		return
	}
	fp.edit = nil
	s.mu.Lock()
	dark := s.lastDark
	s.mu.Unlock()
	s.reloadFilePreview(v.ws.ID, fp.path, dark)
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
	if err := writeAtomic(fp.path, e.buf.String()); err != nil {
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

// writeAtomic writes content to path through a temporary file in the same
// folder, renamed into place, so a half-written file is never read.
func writeAtomic(path, content string) error {
	dir := filepath.Dir(path)
	f, err := os.CreateTemp(dir, ".alcove-*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	_, werr := f.WriteString(content)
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
// while the buffer has unsaved changes, and shows the prompt.
func (s *Shell) askUnsaved(v *wsView, next string) bool {
	fp := s.previewOf(v)
	if fp == nil || fp.edit == nil || !fp.edit.buf.Modified() || fp.path == next {
		return false
	}
	fp.edit.pending, fp.edit.close = next, false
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
		ui.Row(c).Height(44).Shrink(0).Padding(0, 10, 0, 14).Gap(8).AlignItems(ui.Center).BorderWidth(0, 0, 1, 0).BorderColor(pal.hairline).Children(func() {
			ui.Icon(c, icPencil).Size(14, 14).TextColor(t.TextMuted).Shrink(0)
			ui.Text(c, fp.meta.Name).FontSize(13.5).FontWeight(600).SingleLine().Ellipsis("…").Grow(1).MinWidth(0).Tooltip(rel)
			if fp.meta.KindLabel != "" {
				tag(c, pal, fp.meta.KindLabel)
			}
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
		if e.conflict {
			ui.Row(c).Padding(8, 12).Gap(8).AlignItems(ui.Center).Background(pal.waiting.Alpha(0.1)).
				BorderWidth(0, 0, 1, 0).BorderColor(pal.waiting.Alpha(0.3)).Children(func() {
				ui.Icon(c, icAlert).Size(14, 14).TextColor(pal.waiting).Shrink(0)
				ui.Text(c, "文件已被修改").FontSize(12.5).FontWeight(600).TextColor(t.Text).Shrink(0)
				ui.Text(c, "保存会覆盖它").FontSize(12).TextColor(t.TextMuted).Grow(1).SingleLine().Ellipsis("…")
				if smallButton(c, btnSecondary, "重新载入").Clicked() {
					s.reloadEdit(v)
				}
				if smallButton(c, btnPrimary, "覆盖").Clicked() {
					s.overwriteEdit(v)
				}
			})
		}
		if e.pending != "" || e.close {
			ui.Row(c).Padding(8, 12).Gap(8).AlignItems(ui.Center).Background(pal.waiting.Alpha(0.1)).
				BorderWidth(0, 0, 1, 0).BorderColor(pal.waiting.Alpha(0.3)).Children(func() {
				ui.Text(c, "有未保存的修改").FontSize(12.5).FontWeight(600).TextColor(t.Text).Shrink(0)
				ui.Text(c, "要先保存吗").FontSize(12).TextColor(t.TextMuted).Grow(1).SingleLine()
				if smallButton(c, btnPrimary, "保存并继续").Clicked() {
					s.saveEdit(v)
					if fp.edit == nil || !fp.edit.conflict {
						s.applyPending(v, fp, true)
					}
				}
				if smallButton(c, btnSecondary, "放弃修改").Clicked() {
					s.applyPending(v, fp, false)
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

// applyPending carries out a click that waited on unsaved changes: a file to
// open, or closing the preview. save says the buffer was just saved.
func (s *Shell) applyPending(v *wsView, fp *filePreviewState, save bool) {
	pending, close := "", false
	if fp.edit != nil {
		pending, close = fp.edit.pending, fp.edit.close
		fp.edit.pending, fp.edit.close = "", false
	}
	if close {
		if st := s.sideOf(v); st != nil {
			st.filePreview = nil
		}
		return
	}
	if pending == "" {
		return
	}
	if !save {
		// The changes are dropped: the buffer goes back to the file on disk
		// so the next file opens clean.
		s.reloadEdit(v)
	}
	s.openPath(v.ws.ID, pending)
}

// openPluginFile opens a file through the plugin that previews its kind, in
// the 文件 panel's preview position (not the browser). When no plugin does,
// the built-in read-only preview shows the way to install or enable it.
func (s *Shell) openPluginFile(ws, path string) {
	meta := filepreview.Inspect(path)
	if meta.IsDir {
		s.openDefault(path)
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	addr, err := s.previewAddr(ctx, ws, path)
	if err != nil || addr == "" {
		s.openFilePreview(ws, path)
		return
	}
	view, err := s.previewWebView(ws, true)
	if err != nil {
		s.openFilePreview(ws, path)
		return
	}
	if view != nil {
		_ = view.Page().LoadURL(addr)
	}
	s.mu.Lock()
	dark := s.lastDark
	s.mu.Unlock()
	s.now(func() {
		v := s.view(ws)
		if v == nil {
			return
		}
		if st := s.sideOf(v); st != nil {
			st.filePreview = &filePreviewState{path: meta.Path, meta: meta, url: addr, plugin: true, dark: dark}
		}
		s.sideShow(v, sideFiles)
	})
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
