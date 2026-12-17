package shell

import (
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/fileops"
)

// Changes to files from the tree. Each runs in the background, one at a time,
// within the folder shown (fileops.Root), and can be taken back. Deleting and
// replacing ask first. What has unsaved edits is never moved from under them.

// maxFileHistory is how many changes ⌘Z in the tree can take back.
const maxFileHistory = 20

// treeChange is a change made that can be taken back.
type treeChange struct {
	text     string // what was done, with the item's name
	ch       fileops.Change
	from, to string // where the item was and is; "" for nowhere
}

// fileConfirm is a question to answer before files change.
type fileConfirm struct {
	title, body string
	lines       []string // what it concerns, one per line
	ok          string
	run         func()
}

// fileOp runs change in the background, with then on its result under mu.
func (s *Shell) fileOp(root, failed string, change func(*fileops.Root) (fileops.Change, error), then func(fileops.Change), undone func()) {
	fail := func(why string) {
		s.notice = failed + "：" + why
		if undone != nil {
			undone()
		}
	}
	if s.files.busy {
		fail("上一步还没做完，稍等再试")
		return
	}
	s.files.busy = true
	go func() {
		var ch fileops.Change
		r, err := fileops.OpenRoot(root)
		if err == nil {
			ch, err = change(r)
		}
		s.post(func() {
			s.files.busy = false
			s.staleFiles(root)
			if err != nil {
				fail(describe(err))
				return
			}
			then(ch)
		})
	}()
}

// keepChange notes a change for ⌘Z, and offers to take it back when toast.
func (s *Shell) keepChange(v *wsView, fc *treeChange, toast bool) {
	if fc.ch.Undo == nil {
		return
	}
	f := &s.files
	f.history = append(f.history, fc)
	if len(f.history) > maxFileHistory {
		s.forgetChange(f.history[0])
		f.history = slices.Delete(f.history, 0, 1)
	}
	if toast {
		s.offerUndo(fc.text, func() { s.takeBack(v, fc) }, func() {})
	}
}

// forgetChange drops what was kept to take a change back.
func (s *Shell) forgetChange(fc *treeChange) {
	if fc.ch.Forget != nil {
		go fc.ch.Forget()
	}
}

// undoFile takes back the last change made in the folder shown: one made in
// another workspace is not taken back out of sight.
func (s *Shell) undoFile(v *wsView) {
	for _, fc := range slices.Backward(s.files.history) {
		if pathWithin(max(fc.to, fc.from), s.files.tree.dir) {
			s.takeBack(v, fc)
			return
		}
	}
}

func (s *Shell) takeBack(v *wsView, fc *treeChange) {
	f := &s.files
	i := slices.Index(f.history, fc)
	if i < 0 || f.busy {
		return
	}
	if fc.to != "" && s.unsavedIn(fc.to) {
		s.notice = "没有撤销：「" + filepath.Base(fc.to) + "」有没保存的修改，先保存或放弃"
		return
	}
	f.history = slices.Delete(f.history, i, i+1)
	f.busy = true
	go func() {
		err := fc.ch.Undo()
		s.post(func() {
			f.busy = false
			for _, p := range []string{fc.from, fc.to} {
				if p != "" {
					s.staleFiles(filepath.Dir(p))
				}
			}
			if err != nil {
				s.notice = "没有撤销：" + describe(err)
				// It can be tried again once what was in its way is gone.
				f.history = append(f.history, fc)
				return
			}
			switch {
			case fc.from != "" && fc.to != "":
				s.pathMoved(fc.to, fc.from)
			case fc.to != "":
				s.pathGone(fc.to)
			}
			if fc.from != "" {
				f.tree.sel, f.tree.reveal = fc.from, fc.from
			}
		})
	}()
}

// commitName makes the item named in the tree's field, or renames it.
func (s *Shell) commitName(v *wsView, root string, e *treeEdit) {
	name := strings.TrimSpace(e.text)
	tree := &s.files.tree
	if name == "" || e.path != "" && name == filepath.Base(e.path) {
		tree.edit, tree.focus = nil, true
		return
	}
	if e.path != "" && s.refuseUnsaved(e.path, "改名") {
		return
	}
	e.busy = true
	again := func() { e.busy, e.focus = false, true }
	if e.path != "" {
		s.fileOp(root, "没能改名", func(r *fileops.Root) (fileops.Change, error) { return r.Rename(e.path, name) }, func(ch fileops.Change) {
			s.endNaming(e)
			s.moved(v, e.path, ch, "已改名为「"+name+"」")
		}, again)
		return
	}
	s.fileOp(root, "没能新建", func(r *fileops.Root) (fileops.Change, error) {
		if e.folder {
			return r.CreateDir(e.dir, name)
		}
		return r.CreateFile(e.dir, name)
	}, func(ch fileops.Change) {
		s.endNaming(e)
		tree.sel, tree.reveal = ch.Path, ch.Path
		s.keepChange(v, &treeChange{text: "新建「" + name + "」", ch: ch, to: ch.Path}, false)
		if !e.folder {
			s.openAt(v, ch.Path, 0)
		}
	}, again)
}

func (s *Shell) endNaming(e *treeEdit) {
	if s.files.tree.edit == e {
		s.files.tree.edit, s.files.tree.focus = nil, true
	}
}

// moved follows an item that went from one path to another.
func (s *Shell) moved(v *wsView, from string, ch fileops.Change, text string) {
	s.pathMoved(from, ch.Path)
	s.files.tree.sel, s.files.tree.reveal = ch.Path, ch.Path
	s.keepChange(v, &treeChange{text: text, ch: ch, from: from, to: ch.Path}, true)
}

// moveFile moves an item into the folder to.
func (s *Shell) moveFile(v *wsView, root, path, to string) {
	if filepath.Dir(path) == to || path == to || s.refuseUnsaved(path, "移动") {
		return
	}
	s.fileOp(root, "没能移动", func(r *fileops.Root) (fileops.Change, error) { return r.Move(path, to) }, func(ch fileops.Change) {
		if to != root {
			s.openFolder(to, true)
		}
		s.moved(v, path, ch, "已移动「"+filepath.Base(path)+"」")
	}, nil)
}

// copyFile copies an item into the folder to.
func (s *Shell) copyFile(v *wsView, root, path, to string) {
	trash := s.Trash
	s.fileOp(root, "没能复制", func(r *fileops.Root) (fileops.Change, error) { return r.Copy(path, to, trash) }, func(ch fileops.Change) {
		if to != root {
			s.openFolder(to, true)
		}
		s.files.tree.sel, s.files.tree.reveal = ch.Path, ch.Path
		s.keepChange(v, &treeChange{text: "已复制为「" + filepath.Base(ch.Path) + "」", ch: ch, to: ch.Path}, true)
	}, nil)
}

// pasteFile puts the item copied or cut in row's folder.
func (s *Shell) pasteFile(v *wsView, root string, row treeRow) {
	clip := s.files.clip
	if clip.path == "" {
		return
	}
	to := row.path
	if !row.dir {
		to = filepath.Dir(row.path)
	}
	if clip.path == row.path && row.dir {
		// ⌘C ⌘V on a folder copies it beside itself, not into itself.
		to = filepath.Dir(row.path)
	}
	if clip.cut {
		s.files.clip = fileClip{}
		s.moveFile(v, root, clip.path, to)
		return
	}
	s.copyFile(v, root, clip.path, to)
}

// askTrash asks before an item goes to the trash.
func (s *Shell) askTrash(v *wsView, root string, row treeRow) {
	if s.Trash == nil || row.path == root || s.refuseUnsaved(row.path, "删除") {
		return
	}
	body := "可以马上撤销，也可以之后从" + trashName() + "里还原。"
	if row.dir && !row.link {
		body = "文件夹和里面的所有内容会一起移走。" + body
	}
	if row.link {
		body = "只移走这个链接，它指向的内容不受影响。" + body
	}
	path, trash := row.path, s.Trash
	s.files.confirm = &fileConfirm{title: "把「" + row.name + "」移到" + trashName() + "？", body: body, ok: "移到" + trashName(), run: func() {
		// It may have been edited in another task's column meanwhile.
		if s.refuseUnsaved(path, "删除") {
			return
		}
		s.fileOp(root, "没能删除", func(r *fileops.Root) (fileops.Change, error) { return r.Trash(path, trash) }, func(ch fileops.Change) {
			s.pathGone(path)
			text := "已把「" + filepath.Base(path) + "」移到" + trashName()
			if ch.Undo == nil {
				s.notice = text + "。它太大，没有留副本，要找回请从" + trashName() + "里还原"
				return
			}
			s.keepChange(v, &treeChange{text: text, ch: ch, from: path}, true)
		}, nil)
	}}
}

// confirmDialog is the question before files change. Only its button goes on:
// the keyboard starts on 取消, and Esc or a click outside gives it up.
func (s *Shell) confirmDialog(c *ui.Context, pal *palette) {
	q := s.files.confirm
	if q == nil {
		return
	}
	t := c.Theme()
	open, run := true, false
	ui.DialogBase(c, &open, func(backdrop, panel ui.Element) {
		backdrop.Background(black.Alpha(0.28)).AlignItems(ui.Center).Justify(ui.Center).Padding(24)
		floatSurface(c, pal, panel.Key("file-confirm").Width(440).MaxWidthPercent(92).MaxHeightPercent(80)).Clip().Label(q.title)
		ui.Column(c).Padding(20, 20, 12).Gap(8).Shrink(0).Children(func() {
			heading(c, q.title, headingCard)
			ui.Text(c, q.body).FontSize(13).TextColor(t.TextMuted)
		})
		if len(q.lines) > 0 {
			ui.Scroll(c).Shrink(1).MinHeight(0).MaxHeight(280).Children(func() {
				ui.Column(c).Padding(0, 20, 12).Gap(4).Children(func() {
					for i, l := range q.lines {
						ui.Text(c, l).Key(i).FontSize(12).Font(pal.mono).SingleLine().Ellipsis("…").Tooltip(l)
					}
				})
			})
		}
		ui.Row(c).Shrink(0).Padding(12, 20).Gap(8).Justify(ui.End).BorderWidth(1, 0, 0, 0).BorderColor(pal.hairline).Children(func() {
			if button(c, btnSecondary, "取消").AutoFocus().Clicked() {
				open = false
			}
			if button(c, btnDanger, q.ok).Clicked() {
				open, run = false, true
			}
		})
	})
	if !open && s.files.confirm == q {
		s.files.confirm = nil
	}
	if run {
		q.run()
	}
}

// eachSide calls f with the column of every task, and of every new-task page,
// on this computer.
func (s *Shell) eachSide(f func(v *wsView, st *sideState)) {
	s.eachView(func(v *wsView) {
		f(v, &v.homeSide)
		for _, tk := range v.tasks {
			f(v, &tk.side)
		}
	})
}

// eachView calls f with every workspace's view on this computer.
func (s *Shell) eachView(f func(v *wsView)) {
	all := []map[string]*wsView{s.views}
	if s.remote.local != nil {
		all = append(all, s.remote.local.views)
	}
	for _, views := range all {
		for _, v := range views {
			f(v)
		}
	}
}

// unsavedIn reports whether the file at path, or one in the folder there, has
// edits that are not saved.
func (s *Shell) unsavedIn(path string) bool {
	found := false
	s.allEdits(func(_ *wsView, fp *filePreviewState) {
		found = found || (fp.edit.dirty() || fp.edit.saving) && pathWithin(fp.path, path)
	})
	return found
}

func (s *Shell) refuseUnsaved(path, what string) bool {
	if !s.unsavedIn(path) {
		return false
	}
	s.notice = fmt.Sprintf("「%s」有没保存的修改，先保存或放弃再%s", filepath.Base(path), what)
	return true
}

// pathGone closes what shows an item that is not there any more.
func (s *Shell) pathGone(path string) {
	s.eachView(func(v *wsView) { v.desk.pathGone(v, path) })
	s.eachSide(func(_ *wsView, st *sideState) {
		for _, t := range slices.Clone(st.tabs) {
			if (t.kind == tabFile || t.kind == tabOffice) && pathWithin(t.path, path) {
				st.closeTab(t.id)
			}
		}
	})
	for p := range s.panels.open {
		if pathWithin(p, path) {
			delete(s.panels.open, p)
		}
	}
	for ws, list := range s.files.recent {
		s.files.recent[ws] = slices.DeleteFunc(list, func(p string) bool { return pathWithin(p, path) })
	}
	if pathWithin(s.files.clip.path, path) {
		s.files.clip = fileClip{}
	}
	s.files.tree.gen++
}

// pathMoved has the tabs and open folders of an item follow it.
func (s *Shell) pathMoved(from, to string) {
	follow := func(p string) (string, bool) {
		if !pathWithin(p, from) {
			return p, false
		}
		return to + p[len(from):], true
	}
	s.eachView(func(v *wsView) { v.desk.pathMoved(v, follow) })
	s.eachSide(func(v *wsView, st *sideState) {
		// Tabs close on the way, so it goes by a copy.
		for _, old := range slices.Clone(st.tabs) {
			t := st.find(old.id)
			if t == nil {
				continue
			}
			if t.kind != tabFile && t.kind != tabOffice {
				continue
			}
			p, ok := follow(t.path)
			if !ok {
				continue
			}
			was, fp := t.id, st.previews[t.id]
			t.path, t.id = p, fileTabID(p)
			if st.cur == was {
				st.cur = t.id
			}
			if fp == nil {
				continue
			}
			delete(st.previews, was)
			st.previews[t.id] = fp
			kept := filepath.Ext(fp.path) == filepath.Ext(p)
			fp.path, fp.meta.Path, fp.meta.Name = p, p, filepath.Base(p)
			s.repin(v, fp, kept)
			s.refreshPreview(v, st, fp)
		}
	})
	for p := range s.panels.open {
		if q, ok := follow(p); ok {
			delete(s.panels.open, p)
			s.panels.open[q] = true
		}
	}
	for _, list := range s.files.recent {
		for i, p := range list {
			list[i], _ = follow(p)
		}
	}
	if p, ok := follow(s.files.clip.path); ok {
		s.files.clip.path = p
	}
	s.files.tree.gen++
}

// repin has fp, whose file was moved here, read and save at the new place. An
// editor of the old name that the new one may not have ends: nothing in it is
// unsaved, or the file would not have moved.
func (s *Shell) repin(v *wsView, fp *filePreviewState, sameKind bool) {
	if fp.pin == nil && fp.edit == nil {
		return
	}
	pin, err := pinFile(fp.path)
	if err != nil {
		return // the old pin refuses to read or save, and says so
	}
	if fp.pin != nil {
		fp.pin = pin
	}
	if e := fp.edit; e != nil {
		e.pin = pin
		if !sameKind || e.web != nil {
			s.endEdit(v, fp)
		}
	}
}

// refreshPreview shows the file of a tab anew, as it is on disk now.
func (s *Shell) refreshPreview(v *wsView, st *sideState, fp *filePreviewState) {
	ws, path := v.ws.ID, fp.path
	if fp.plugin || fp.starting {
		// The plugin's page has the file by its old name.
		st.closeTab(fileTabID(path))
		return
	}
	u := s.previewURL(fp, 0)
	if u == "" {
		return
	}
	// A tab behind loads it as it comes to the front (previewLoad).
	fp.url = u
	if s.previewOf(s.views[ws]) == fp {
		go s.reloadFilePreview(ws, path, fp.dark)
	}
}
