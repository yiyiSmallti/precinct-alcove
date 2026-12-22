package shell

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/editorx"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/workspace"
	"github.com/yiyiSmallti/precinct-alcove/internal/filepreview"
)

// 文件面板的预览里可以编辑文本（第 7 条），Office 文件和任何插件声明了
// previews 的扩展名在预览位置打开插件的编辑器（第 8 条）。编辑用 mygo 的
// 代码编辑器：保留语法高亮与行号，⌘S 保存（fileedit_save.go），写入先落同
// 目录临时文件再改名，保存前比对磁盘内容，文件在编辑期间被改过就问「文件
// 已被修改」。

// maxEditBytes is the largest text file the editor opens; a notebook, whose
// pictures are in it, may be editorx.MaxNotebookBytes.
const maxEditBytes = 2 << 20

// longLineBytes is a line too long to wrap and colour as it is typed in.
const longLineBytes = 50_000

// fileEdit is a file being edited in the 文件 panel.
type fileEdit struct {
	buf  *editor.Buffer
	st   *editor.State
	pin  *filePin // where the edit reads and saves
	root string   // the folder its tools stay in: the task's worktree, else the workspace
	long bool     // has a line of longLineBytes
	// tight is set while the panel is too narrow for panes side by side and
	// for every button in a row.
	tight bool
	// autofocus asks the editor for the keyboard in the coming frame.
	autofocus bool
	// next is what a click asked for while there were unsaved changes: it
	// runs once they are saved or dropped.
	next func()
	// web is set while a plugin's own page edits the file: buf is unused
	// then, and st nil.
	web *webEdit
	saveState
	editExtras
}

// editableFile reports whether the file can be edited here, and why not when
// it cannot.
func (s *Shell) editableFile(v *wsView, tk *taskView, meta filepreview.FileMeta) (bool, string) {
	if meta.Err != "" || meta.IsDir {
		return false, ""
	}
	limit, over := int64(maxEditBytes), tx("只读：文件超过 2 MiB")
	switch meta.Kind {
	case filepreview.KindCode, filepreview.KindMarkdown, filepreview.KindJSON, filepreview.KindCSV:
	case filepreview.KindNotebook:
		limit, over = editorx.MaxNotebookBytes, tx("只读：笔记本超过 16 MiB")
	default:
		return false, tx("只读：这类文件用预览查看，不能在 Alcove 里编辑")
	}
	if meta.Size > limit {
		return false, over
	}
	if v.ws.OwnerName() != workspace.Personal {
		return false, orgFilesManaged()
	}
	if s.elsewhere() {
		return false, tx("只读：另一台设备上的文件不能在这里编辑")
	}
	if tk != nil && s.readOnly(tk) {
		return false, tx("只读：这个任务只能查看")
	}
	return true, ""
}

// aside runs work off the UI thread and then done on it. Without a window to
// post to, both run in place.
func (s *Shell) aside(work, done func()) {
	if s.Post == nil {
		work()
		done()
		return
	}
	go func() {
		work()
		s.post(done)
	}()
}

// beginEdit opens the previewed file in the editor.
func (s *Shell) beginEdit(v *wsView, tk *taskView) {
	s.beginEditAt(v, tk, s.previewOf(v), nil)
}

// beginEditAt opens fp's file in the editor, with the caret at pos.
func (s *Shell) beginEditAt(v *wsView, tk *taskView, fp *filePreviewState, pos *editor.Pos) {
	if fp == nil || fp.edit != nil || fp.starting || fp.opening {
		return
	}
	if ok, _ := s.editableFile(v, tk, fp.meta); !ok {
		return
	}
	fp.opening = true
	var l editLoad
	var err error
	s.aside(func() { l, err = loadEdit(fp.path, fp.pin, fp.meta.Kind) }, func() {
		fp.opening = false
		if err != nil {
			s.notice = tx("读不了这个文件：") + describe(err)
			return
		}
		e := s.newEdit(v, tk, fp, l)
		if pos != nil {
			e.st.GoTo(*pos)
		} else if fp.line > 0 && fp.col > 0 {
			gotoTerminalLine(e.st, fp.line, fp.col)
		} else {
			e.goTo(fp.line)
		}
		fp.edit = e
		s.extensionEvent("editor.open", v.ws.OwnerName())
	})
}

// editLoad is a file read for editing.
type editLoad struct {
	text string
	disk diskMark
	pin  *filePin
	nb   *editorx.Notebook
	err  error // why a notebook does not open as cells
}

// loadEdit reads path, where pin holds it or, without one, where it leads now.
func loadEdit(path string, pin *filePin, kind filepreview.Kind) (editLoad, error) {
	limit := maxEditBytes
	if kind == filepreview.KindNotebook {
		limit = editorx.MaxNotebookBytes
	}
	if pin == nil {
		var err error
		if pin, err = pinFile(path); err != nil {
			return editLoad{}, err
		}
	}
	data, err := pin.read(limit)
	if err != nil {
		return editLoad{}, err
	}
	// Saving text of another encoding as UTF-8 would garble it.
	if !utf8.Valid(data) || strings.ContainsRune(string(data), 0) {
		return editLoad{}, errors.New("它不是 UTF-8 编码的文本")
	}
	l := editLoad{text: string(data), disk: markOf(data), pin: pin}
	if kind == filepreview.KindNotebook {
		l.nb, l.err = editorx.ParseNotebook(l.text)
	}
	return l, nil
}

func (s *Shell) newEdit(v *wsView, tk *taskView, fp *filePreviewState, l editLoad) *fileEdit {
	buf := editor.NewBuffer(l.text)
	e := &fileEdit{
		buf: buf, autofocus: true, pin: l.pin, root: taskDir(v, tk),
		st: &editor.State{Buffer: buf, LineNumbers: editor.LineNumbersOn},
	}
	for rest := l.text; rest != ""; {
		var line string
		line, rest, _ = strings.Cut(rest, "\n")
		if e.long = len(line) > longLineBytes; e.long {
			break
		}
	}
	if !e.long {
		buf.SetLanguage(s.extensionLanguage(v.ws.OwnerName(), fp.path))
	}
	e.disk, e.savedEOL = l.disk, buf.LineEnding()
	s.initEditExtras(v, fp, e, l)
	return e
}

// endEdit leaves the editor for the rendered preview again. It runs on the
// UI thread, under the frame's lock, so it takes no lock itself and reloads
// the preview on its own goroutine.
func (s *Shell) endEdit(v *wsView, fp *filePreviewState) {
	if fp.edit == nil {
		return
	}
	fp.edit.cleanup()
	fp.edit = nil
	ws, path, dark := v.ws.ID, fp.path, s.lastDark
	if s.views[ws] == v && s.previewOf(v) == fp {
		go s.reloadFilePreview(ws, path, dark)
		return
	}
	s.stalePreview(ws, fp)
}

// stalePreview has fp's page load again when its tab comes back to the
// front.
func (s *Shell) stalePreview(ws string, fp *filePreviewState) {
	if s.loaded[ws] == fp.url {
		delete(s.loaded, ws)
	}
	fp.dark = !s.lastDark
}

// reloadEdit throws the changes away for the file as it is on disk now.
func (s *Shell) reloadEdit(v *wsView, tk *taskView, fp *filePreviewState) {
	old := fp.edit
	if old.web != nil {
		s.reloadWebEdit(fp, old)
		return
	}
	var l editLoad
	var err error
	s.aside(func() { l, err = loadEdit(fp.path, old.pin, fp.meta.Kind) }, func() {
		if fp.edit != old {
			return
		}
		if err != nil {
			s.notice = tx("读不了这个文件：") + describe(err)
			return
		}
		old.cleanup()
		fp.edit = s.newEdit(v, tk, fp, l)
	})
}

// webFlushTimeout is how long a page gets to hand over edits it still holds.
const webFlushTimeout = 2 * time.Second

// flushWebEdit asks a plugin's page for the edits it still holds, off the UI
// thread, then runs done on the UI thread if fp still edits with e.
func (s *Shell) flushWebEdit(fp *filePreviewState, done func()) {
	e := fp.edit
	if e == nil || e.web == nil {
		done()
		return
	}
	sess := e.web.sess
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), webFlushTimeout)
		_ = sess.Flush(ctx)
		cancel()
		s.post(func() {
			if fp.edit != e || e.closed {
				return
			}
			done()
		})
	}()
}

// afterUnsaved runs next at once when fp has nothing unsaved, or once it is
// saved or dropped: 自动保存 saves it, else the editor comes to the front and
// asks. A plugin's page is asked for what it still holds first.
func (s *Shell) afterUnsaved(v *wsView, fp *filePreviewState, next func()) {
	if fp == nil || fp.edit == nil {
		next()
		return
	}
	if fp.edit.web != nil {
		s.flushWebEdit(fp, func() { s.afterUnsavedNow(v, fp, next) })
		return
	}
	s.afterUnsavedNow(v, fp, next)
}

func (s *Shell) afterUnsavedNow(v *wsView, fp *filePreviewState, next func()) {
	if fp == nil || fp.edit == nil || !fp.edit.dirty() {
		next()
		return
	}
	e := fp.edit
	if s.ownSettings().Editor.AutoSave && !e.conflict {
		s.saveFile(v, fp, saveAsk{auto: true, then: next})
		return
	}
	e.next = next
	s.switchToFile(v, fp.path)
}

// askUnsaved keeps the editor in front when a click asked for another file
// while the buffer has unsaved changes, and shows the prompt. line is where to
// open the other file, or 0.
func (s *Shell) askUnsaved(v *wsView, next string, line int) bool {
	fp := s.previewOf(v)
	if fp == nil || fp.edit == nil || !fp.edit.dirty() || fp.path == next || s.ownSettings().Editor.AutoSave {
		return false
	}
	fp.edit.next = func() { s.showAt(v, next, line) }
	return true
}

// closeFileTab shuts a file's tab, asking about unsaved changes first.
func (s *Shell) closeFileTab(v *wsView, st *sideState, id string) {
	s.afterUnsaved(v, st.preview(id), func() {
		was := s.browsing(v)
		tab := st.find(id)
		web := tab != nil && tab.kind == tabBrowser
		st.closeTab(id)
		if web {
			s.releaseUnusedWeb(v)
		}
		s.sideChanged(v, was)
	})
}

// allEdits is every file being edited, in every task: also those of this
// computer's views put aside while the window shows another device.
func (s *Shell) allEdits(fn func(*wsView, *filePreviewState)) {
	views := []map[string]*wsView{s.views}
	if s.remote.local != nil {
		views = append(views, s.remote.local.views)
	}
	for _, vs := range views {
		for _, v := range vs {
			v.edits(func(fp *filePreviewState) { fn(v, fp) })
		}
	}
}

// editsHoldDevice reports, and says, that the window cannot leave the device
// it shows yet: the views of a resident host are dropped on the way to
// another device, and unsaved files would go with them. This computer's own
// are put aside and come back.
func (s *Shell) editsHoldDevice() bool {
	if !s.isRemote() {
		return false
	}
	n := 0
	for _, v := range s.views {
		n += v.unsavedFiles()
	}
	if n > 0 {
		s.notice = txn("有 %d 个文件还没保存，先保存或放弃修改再切换设备。", n)
	}
	return n > 0
}

// endPreviews ends what the file tabs of views being discarded have running.
func endPreviews(views map[string]*wsView) {
	for _, v := range views {
		for _, fp := range v.homeSide.previews {
			fp.end()
		}
		for _, tk := range v.tasks {
			for _, fp := range tk.side.previews {
				fp.end()
			}
		}
	}
}

func (v *wsView) edits(fn func(*filePreviewState)) {
	sides := []*sideState{&v.homeSide}
	for _, tk := range v.tasks {
		sides = append(sides, &tk.side)
	}
	for _, st := range sides {
		for _, fp := range st.previews {
			if fp != nil && fp.edit != nil {
				fn(fp)
			}
		}
	}
}

// unsavedFiles counts the files of v with unsaved changes.
func (v *wsView) unsavedFiles() int {
	n := 0
	v.edits(func(fp *filePreviewState) {
		if fp.edit.dirty() {
			n++
		}
	})
	return n
}

// unsavedHoldWorkspace reports, and says, that v cannot be removed yet for
// files with unsaved changes.
func (s *Shell) unsavedHoldWorkspace(v *wsView) bool {
	n := v.unsavedFiles()
	if n > 0 {
		s.notice = fmt.Sprintf(tx("工作区「%s」里有 %d 个文件还没保存，先保存或放弃修改再移除。"), clipRunes(v.ws.Name, 30), n)
	}
	return n > 0
}

// taskEditLost reports whether fp's unsaved changes would go with the task
// tk: its file is in the task's worktree, or the workspace's own column has
// unsaved changes to the same file.
func taskEditLost(v *wsView, tk *taskView, fp *filePreviewState) bool {
	if fp == nil || fp.edit == nil || !fp.edit.dirty() {
		return false
	}
	held := v.homeSide.preview(fileTabID(fp.path))
	return tk.meta.Worktree != nil || held != nil && held.edit != nil && held.edit.dirty()
}

// holdsEdits reports, and says, that tk cannot be removed yet for files in
// it with unsaved changes that have nowhere else to go.
func (s *Shell) holdsEdits(v *wsView, tk *taskView) bool {
	for _, fp := range tk.side.previews {
		if taskEditLost(v, tk, fp) {
			s.notice = fmt.Sprintf(tx("「%s」还没保存，先保存或放弃修改再移除这个任务。"), fp.meta.Name)
			return true
		}
	}
	return false
}

// keepTaskEdits moves the unsaved files of a task that goes to the
// workspace's own column, and ends its other edits. The files of its
// worktree went with it. Its tabs show the files as they are on disk from
// then on: 撤销 may bring the task back.
func (s *Shell) keepTaskEdits(v *wsView, tk *taskView) {
	for id, fp := range tk.side.previews {
		if fp == nil {
			continue
		}
		if fp.edit == nil || !fp.edit.dirty() || taskEditLost(v, tk, fp) {
			fp.end()
			if fp.edit != nil {
				fp.edit = nil
				s.stalePreview(v.ws.ID, fp)
			}
			continue
		}
		shown := &filePreviewState{path: fp.path, meta: fp.meta, pin: fp.pin}
		s.stalePreview(v.ws.ID, shown)
		tk.side.previews[id] = shown
		v.homeSide.preview(id).end()
		v.homeSide.open(sideTab{kind: tabFile, id: id, path: fp.path})
		v.homeSide.ensurePreviews()
		v.homeSide.previews[id] = fp
		s.notice = fmt.Sprintf(tx("「%s」还没保存，已移到工作区首页的右栏"), fp.meta.Name)
	}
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
	pane := ui.Column(c).Key("file-edit").Grow(1).MinHeight(0).Background(pal.content)
	if w := pane.Bounds().W; w > 0 && e.tight != (w < tightEditW) {
		e.tight = !e.tight
		c.After(0) // what was built before this is of the old width
	}
	e.syncLive()
	if pane.Shortcut(ui.Cmd, ui.KeyS) {
		s.saveFile(v, fp, saveAsk{})
	}
	pane.Children(func() {
		ui.Row(c).Height(paneHeadH).Shrink(0).Padding(0, 8, 0, 12).Gap(8).AlignItems(ui.Center).BorderWidth(0, 0, 1, 0).BorderColor(pal.hairline).Children(func() {
			// As in the preview, what the file is gives way to the buttons.
			ui.Row(c).Gap(8).Grow(1).Shrink(1).Basis(0).MinWidth(0).Clip().AlignItems(ui.Center).Children(func() {
				if !e.tight {
					ui.Icon(c, icPencil).Size(14, 14).TextColor(t.TextMuted).Shrink(0)
				}
				ui.Text(c, fp.meta.Name).FontSize(13.5).FontWeight(600).SingleLine().Ellipsis("…").Shrink(1).MinWidth(0).Tooltip(relDisplay(e.root, fp.path))
				if fp.meta.KindLabel != "" && !e.tight {
					tag(c, pal, fp.meta.KindLabel)
				}
			})
			if e.dirty() {
				ui.Text(c, tx("未保存")).FontSize(11.5).TextColor(pal.waiting).Shrink(0)
			}
			if e.asking {
				ui.Spinner(c).Size(14, 14)
			}
			if (e.web == nil || !e.web.readOnly) && smallButton(c, btnPrimary, tx("保存")).Tooltip(withKey(tx("保存到磁盘"), "S")).Clicked() {
				s.saveFile(v, fp, saveAsk{})
			}
			if smallButton(c, btnGhost, s.extensionText("done", tx("完成"))).Tooltip(tx("回到渲染的预览")).Clicked() {
				s.afterUnsaved(v, fp, func() { s.endEdit(v, fp) })
			}
		})
		if fp.edit != e {
			return
		}
		ask := func(title, note string, buttons func()) { askBar(c, pal, title, note, buttons) }
		if e.conflict {
			title, note := tx("文件已被修改"), tx("保存会覆盖它")
			if e.gone {
				title, note = tx("文件已被删除"), tx("覆盖会重新写一份")
			}
			ask(title, note, func() {
				if !e.gone && smallButton(c, btnSecondary, tx("重新载入")).Tooltip(tx("放弃这里的修改，读入磁盘上的内容")).Clicked() {
					s.reloadEdit(v, tk, fp)
				}
				if smallButton(c, btnPrimary, tx("覆盖")).Clicked() {
					s.saveFile(v, fp, saveAsk{overwrite: true, then: e.next})
				}
			})
		}
		if e.next != nil {
			ask(tx("有未保存的修改"), tx("要先保存吗"), func() {
				if smallButton(c, btnPrimary, tx("保存并继续")).Clicked() {
					s.saveFile(v, fp, saveAsk{then: e.next})
				}
				if smallButton(c, btnSecondary, tx("放弃修改")).Clicked() {
					next := e.next
					s.endEdit(v, fp)
					next()
				}
				if smallButton(c, btnGhost, tx("取消")).Clicked() {
					e.next = nil
				}
			})
		}
		if fp.edit != e {
			return // saved, or dropped, by a button above
		}
		s.scheduleAutoSave(v, fp)
		if e.web != nil {
			s.webEditView(c, v, e)
			return
		}
		e.st.Font.Family = pal.mono // a plugin's font is the window's alone
		s.applyEditorLook(e, pal)
		if e.csvEdit != nil {
			s.csvToolbar(c, pal, fp, e)
			if e.csvEdit.tableMode {
				s.csvTableBody(c, pal, e)
				return
			}
		}
		if e.nbEdit != nil {
			s.notebookToolbar(c, pal, fp, e)
			if !e.nbEdit.sourceMode {
				s.notebookBody(c, pal, fp, e)
				return
			}
		}
		if fp.meta.Kind == filepreview.KindMarkdown {
			s.markdownModeBar(c, pal, e)
			if e.liveOn() {
				if !e.tight {
					s.markdownFormatToolbar(c, pal, e)
				}
				s.markdownLiveBody(c, pal, fp, e)
				return
			}
		}
		s.trustBar(c, pal, v, fp, e)
		s.editorToolsRow(c, pal, v, fp, e)
		s.extensionEditorBar(c, v, fp)
		if fp.meta.Kind == filepreview.KindMarkdown && !e.tight {
			s.markdownFormatToolbar(c, pal, e)
		}
		s.editPlusFrame(c, pal, v, fp, e)
		panes := ui.Row(c).AlignItems(ui.Stretch)
		if e.tight {
			panes = ui.Column(c)
		}
		panes.Key("edit-panes").Grow(1).MinHeight(0).Children(func() {
			pane := ui.Column(c).Key("edit-text").Grow(1).Basis(0).MinWidth(0).MinHeight(0)
			e.overText = pane.Hovered()
			pane.Children(func() {
				el := editor.View(c, e.st).Grow(1)
				if e.autofocus {
					el.Focus()
					e.autofocus = false
				}
			})
			s.minimapView(c, pal, e, pane.Bounds().W)
			if fp.meta.Kind == filepreview.KindMarkdown && e.mdSplit {
				s.markdownPreviewPane(c, pal, fp, e)
			}
			s.editorOutlineSidebar(c, pal, v, fp, e)
		})
		s.notesPanel(c, pal, v, tk, fp, e)
		s.editorNavResultsPanel(c, pal, v, e)
		s.editorStatusBar(c, pal, v, fp, e)
	})
}

// tightEditW is the panel's width under which an edit stacks its panes and
// folds its buttons into menus; the file tree takes its part of the column.
const tightEditW float32 = 460

// askBar is a question over an edit, its buttons on a line of their own: the
// column is narrow.
func askBar(c *ui.Context, pal *palette, title, note string, buttons func()) {
	t := c.Theme()
	ui.Column(c).Shrink(0).Padding(8, 12).Gap(8).Background(pal.waitFill).
		BorderWidth(0, 0, 1, 0).BorderColor(pal.waitEdge).Children(func() {
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Icon(c, icAlert).Size(14, 14).TextColor(pal.waiting).Shrink(0)
			ui.Text(c, title).FontSize(12.5).FontWeight(600).TextColor(t.Text).Grow(1).MinWidth(0)
		})
		if note != "" {
			ui.Text(c, note).FontSize(12).TextColor(t.TextMuted)
		}
		ui.Row(c).Gap(8).AlignItems(ui.Center).Wrap().Children(buttons)
	})
}

// relDisplay is path as dir's files are written, or its name outside dir.
func relDisplay(dir, path string) string {
	if r, err := filepath.Rel(dir, path); dir != "" && err == nil && filepath.IsLocal(r) {
		return filepath.ToSlash(r)
	}
	return filepath.Base(path)
}

// openPluginFile opens a file through the plugin that previews its kind, in
// the 文件 panel's preview position (not the browser). When no plugin does,
// the built-in read-only preview shows the way to install or enable it, at
// line unless it is 0.
func (s *Shell) openPluginFile(ws, path string, pin *filePin, line int) {
	if pin != nil {
		if _, err := pin.stat(); err != nil {
			s.post(func() { s.notice = tx("无法打开文件：") + describe(err) })
			return
		}
	}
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
		if st.keepEdit(meta.Path) {
			st.preview(fileTabID(meta.Path)).edit.goTo(line)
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
		st.previews[tab.id].end()
		st.previews[tab.id] = &filePreviewState{path: meta.Path, meta: meta, starting: true, pin: pin, line: line}
		ok = true
	})
	if !ok {
		cancel()
		return
	}
	addr, err := s.previewAddr(ctx, ws, path)
	if err != nil || addr == "" {
		s.pluginPreviewFailed(ws, path, meta, seq, pin, err)
		return
	}
	view, verr := s.previewWebView(ws, true)
	if verr != nil {
		s.pluginPreviewFailed(ws, path, meta, seq, pin, verr)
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
		st.previews[fileTabID(meta.Path)] = &filePreviewState{path: meta.Path, meta: meta, url: addr, plugin: true, dark: s.lastDark, pin: pin, line: line}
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
func (s *Shell) pluginPreviewFailed(ws, path string, meta filepreview.FileMeta, seq uint64, pin *filePin, err error) {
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
		s.openFilePreview(ws, path, pin, line)
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		// A newer open or the user's own action superseded it: nothing to say.
	default:
		name := meta.Name
		s.post(func() {
			s.notice = fmt.Sprintf(tx("预览没有打开：%s。已改用默认程序打开 %s"), describePreview(err), name)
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
