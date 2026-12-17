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
	text  string // what was done, with the item's name
	steps []treeStep
	// replaced is set instead of steps for a replacement in the files of
	// the folder dir.
	replaced *fileops.ReplaceUndo
	dir      string
}

// treeStep is what a change did to one item.
type treeStep struct {
	ch       fileops.Change
	from, to string // where the item was and is; "" for nowhere
}

// treeFail is an item a change left as it was, and why.
type treeFail struct{ name, why string }

func oneStep(text string, st treeStep) *treeChange {
	return &treeChange{text: text, steps: []treeStep{st}}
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
		s.notice = fmt.Sprintf(tx("%s：%s"), failed, why)
		if undone != nil {
			undone()
		}
	}
	if s.files.busy {
		fail(tx("上一步还没做完，稍等再试"))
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

// fileBatch runs change on every one of paths, as one change: what fails is
// told and the rest goes on. then has those done, under mu.
func (s *Shell) fileBatch(root, failed string, paths []string, change func(*fileops.Root, string) (fileops.Change, error), then func([]treeStep)) {
	if s.files.busy {
		s.notice = failed + tx("：上一步还没做完，稍等再试")
		return
	}
	s.files.busy = true
	go func() {
		var done []treeStep
		var fails []treeFail
		r, err := fileops.OpenRoot(root)
		for _, p := range paths {
			var ch fileops.Change
			failed := err
			if failed == nil {
				ch, failed = change(r, p)
			}
			if failed != nil {
				fails = append(fails, treeFail{filepath.Base(p), describe(failed)})
				continue
			}
			done = append(done, treeStep{ch: ch, from: p, to: ch.Path})
		}
		s.post(func() {
			s.files.busy = false
			s.staleFiles(root)
			if len(fails) > 0 {
				s.notice = failNote(failed, fails, len(paths))
			}
			if len(done) > 0 {
				then(done)
			}
		})
	}()
}

// failNote says which of n items something failed for.
func failNote(failed string, fails []treeFail, n int) string {
	if n == 1 {
		return fmt.Sprintf(tx("%s：%s"), failed, fails[0].why)
	}
	list := make([]string, 0, 4)
	for i, f := range fails {
		if i == 3 {
			list = append(list, fmt.Sprintf(tx("还有 %d 项"), len(fails)-i))
			break
		}
		list = append(list, f.name+"（"+f.why+"）")
	}
	return fmt.Sprintf(tx("%s %d 项：%s"), failed, len(fails), strings.Join(list, "，"))
}

// keepChange notes a change for ⌘Z, and offers to take it back when toast.
func (s *Shell) keepChange(v *wsView, fc *treeChange, toast bool) {
	fc.steps = slices.DeleteFunc(fc.steps, func(st treeStep) bool { return st.ch.Undo == nil })
	if len(fc.steps) == 0 && fc.replaced == nil {
		return
	}
	f := &s.files
	f.history = append(f.history, fc)
	if len(f.history) > maxFileHistory {
		go f.history[0].forget()
		f.history = slices.Delete(f.history, 0, 1)
	}
	if toast {
		s.offerUndo(fc.text, func() { s.takeBack(v, fc) }, func() {})
	}
}

// forget drops what was kept on disk to take a change back.
func (fc *treeChange) forget() {
	if fc.replaced != nil {
		fc.replaced.Forget()
	}
	for _, st := range fc.steps {
		if st.ch.Forget != nil {
			st.ch.Forget()
		}
	}
}

// in reports whether the change was made in the folder dir.
func (fc *treeChange) in(dir string) bool {
	if fc.replaced != nil {
		return fc.dir == dir
	}
	return slices.ContainsFunc(fc.steps, func(st treeStep) bool { return pathWithin(max(st.to, st.from), dir) })
}

// undoFile takes back the last change made in the folder shown: one made in
// another workspace is not taken back out of sight.
func (s *Shell) undoFile(v *wsView) {
	for _, fc := range slices.Backward(s.files.history) {
		if fc.in(s.files.tree.dir) {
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
	for _, st := range fc.steps {
		if st.to != "" && s.unsavedIn(st.to) {
			s.notice = fmt.Sprintf(tx("没有撤销：「%s」有没保存的修改，先保存或放弃"), filepath.Base(st.to))
			return
		}
	}
	f.history = slices.Delete(f.history, i, i+1)
	f.busy = true
	if fc.replaced != nil {
		s.takeBackReplace(fc)
		return
	}
	go func() {
		var back, left []treeStep
		var fails []treeFail
		// The last first, as a later one may stand on an earlier.
		for _, st := range slices.Backward(fc.steps) {
			if err := st.ch.Undo(); err != nil {
				left = append(left, st)
				fails = append(fails, treeFail{filepath.Base(max(st.from, st.to)), describe(err)})
				continue
			}
			back = append(back, st)
		}
		s.post(func() {
			f.busy = false
			for _, st := range fc.steps {
				for _, p := range []string{st.from, st.to} {
					if p != "" {
						s.staleFiles(filepath.Dir(p))
					}
				}
			}
			if len(left) > 0 {
				s.notice = failNote(tx("没有撤销"), fails, len(fc.steps))
				// It can be tried again once what was in its way is gone.
				slices.Reverse(left)
				fc.steps = left
				f.history = append(f.history, fc)
			}
			var put []string
			for _, st := range back {
				switch {
				case st.from != "" && st.to != "":
					s.pathMoved(st.to, st.from)
				case st.to != "":
					s.pathGone(st.to)
				}
				if st.from != "" {
					put = append(put, st.from)
				}
			}
			slices.Reverse(put)
			f.tree.chooseAll(put)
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
	if e.path != "" && s.refuseUnsaved([]string{e.path}, tx("再改名")) {
		return
	}
	e.busy = true
	again := func() { e.busy, e.focus = false, true }
	if e.path != "" {
		s.fileOp(root, tx("没能改名"), func(r *fileops.Root) (fileops.Change, error) { return r.Rename(e.path, name) }, func(ch fileops.Change) {
			s.endNaming(e)
			s.moved(v, []treeStep{{ch: ch, from: e.path, to: ch.Path}}, fmt.Sprintf(tx("已改名为「%s」"), name))
		}, again)
		return
	}
	s.fileOp(root, tx("没能新建"), func(r *fileops.Root) (fileops.Change, error) {
		if e.folder {
			return r.CreateDir(e.dir, name)
		}
		return r.CreateFile(e.dir, name)
	}, func(ch fileops.Change) {
		s.endNaming(e)
		tree.chooseAll([]string{ch.Path})
		s.keepChange(v, oneStep(fmt.Sprintf(tx("新建「%s」"), name), treeStep{ch: ch, to: ch.Path}), false)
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

// moved follows items that went from one path to another.
func (s *Shell) moved(v *wsView, steps []treeStep, text string) {
	for _, st := range steps {
		s.pathMoved(st.from, st.to)
	}
	s.files.tree.chooseAll(stepsTo(steps))
	s.keepChange(v, &treeChange{text: text, steps: steps}, true)
}

// stepsTo is where the items of steps are now.
func stepsTo(steps []treeStep) []string {
	to := make([]string, len(steps))
	for i, st := range steps {
		to[i] = st.to
	}
	return to
}

// stepsFrom is where the items of steps were.
func stepsFrom(steps []treeStep) []string {
	from := make([]string, len(steps))
	for i, st := range steps {
		from[i] = st.from
	}
	return from
}

// moveFiles moves items into the folder to.
func (s *Shell) moveFiles(v *wsView, root string, paths []string, to string) {
	paths = slices.DeleteFunc(slices.Clone(paths), func(p string) bool { return filepath.Dir(p) == to || p == to })
	if len(paths) == 0 || s.refuseUnsaved(paths, tx("再移动")) {
		return
	}
	s.fileBatch(root, tx("没能移动"), paths, func(r *fileops.Root, p string) (fileops.Change, error) { return r.Move(p, to) }, func(done []treeStep) {
		if to != root {
			s.openFolder(to, true)
		}
		s.moved(v, done, itemsText(stepsFrom(done), tx("已移动「%s」"), tx("已移动 %d 项")))
	})
}

// copyFiles copies items into the folder to, or each beside itself for "".
func (s *Shell) copyFiles(v *wsView, root string, paths []string, to string) {
	trash := s.Trash
	s.fileBatch(root, tx("没能复制"), paths, func(r *fileops.Root, p string) (fileops.Change, error) {
		if to == "" {
			return r.Copy(p, filepath.Dir(p), trash)
		}
		return r.Copy(p, to, trash)
	}, func(done []treeStep) {
		if to != "" && to != root {
			s.openFolder(to, true)
		}
		// The items copied stay where they are.
		for i := range done {
			done[i].from = ""
		}
		made := stepsTo(done)
		s.files.tree.chooseAll(made)
		s.keepChange(v, &treeChange{text: itemsText(made, tx("已复制为「%s」"), tx("已复制 %d 项")), steps: done}, true)
	})
}

// pasteFiles puts the items copied or cut in row's folder.
func (s *Shell) pasteFiles(v *wsView, root string, row treeRow) {
	clip := s.files.clip
	if len(clip.paths) == 0 {
		return
	}
	to := row.path
	if !row.dir || slices.Contains(clip.paths, row.path) {
		// ⌘C ⌘V on a folder copies it beside itself, not into itself.
		to = filepath.Dir(row.path)
	}
	if clip.cut {
		s.files.clip = fileClip{}
		s.moveFiles(v, root, clip.paths, to)
		return
	}
	s.copyFiles(v, root, clip.paths, to)
}

// askTrash asks before items go to the trash.
func (s *Shell) askTrash(v *wsView, root string, rows []treeRow) {
	rows = topRows(rows)
	paths := rowPaths(rows)
	if s.Trash == nil || len(paths) == 0 || slices.Contains(paths, root) || s.refuseUnsaved(paths, tx("再删除")) {
		return
	}
	folder := slices.ContainsFunc(rows, func(r treeRow) bool { return r.dir && !r.link })
	link := slices.ContainsFunc(rows, func(r treeRow) bool { return r.link })
	body := fmt.Sprintf(tx("可以马上撤销，也可以之后从%s里还原。"), tx(trashName()))
	if link && len(rows) > 1 {
		body = tx("其中的链接只移走链接本身，它指向的内容不受影响。") + body
	} else if link {
		body = tx("只移走这个链接，它指向的内容不受影响。") + body
	}
	if folder {
		body = tx("文件夹和里面的所有内容会一起移走。") + body
	}
	q := &fileConfirm{body: body, ok: fmt.Sprintf(tx("移到%s"), tx(trashName()))}
	q.title = itemsText(paths, tx("把「%s」移到%s？"), tx("把 %d 项移到%s？"), tx(trashName()))
	if len(paths) > 1 {
		q.lines = relPaths(root, paths)
		if n := len(q.lines); n > 50 {
			q.lines = append(q.lines[:50:50], fmt.Sprintf(tx("……还有 %d 项"), n-50))
		}
	}
	trash := s.Trash
	q.run = func() {
		// They may have been edited in another task's column meanwhile.
		if s.refuseUnsaved(paths, tx("再删除")) {
			return
		}
		s.fileBatch(root, tx("没能删除"), paths, func(r *fileops.Root, p string) (fileops.Change, error) { return r.Trash(p, trash) }, func(done []treeStep) {
			lost := 0
			for i := range done {
				done[i].to = ""
				s.pathGone(done[i].from)
				if done[i].ch.Undo == nil {
					lost++
				}
			}
			text := itemsText(stepsFrom(done), tx("已把「%s」移到%s"), tx("已把 %d 项移到%s"), tx(trashName()))
			switch {
			case lost == 0:
			case len(done) == 1:
				s.notice = fmt.Sprintf(tx("%s。它太大，没有留副本，要找回请从%s里还原"), text, tx(trashName()))
			default:
				s.notice = fmt.Sprintf(tx("%s。其中 %d 项太大，没有留副本，撤销时不会放回，要找回请从%s里还原"), text, lost, tx(trashName()))
			}
			s.keepChange(v, &treeChange{text: text, steps: done}, true)
		})
	}
	s.files.confirm = q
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
			if button(c, btnSecondary, tx("取消")).AutoFocus().Clicked() {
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

// refuseUnsaved says so when one of paths has edits that are not saved.
func (s *Shell) refuseUnsaved(paths []string, what string) bool {
	for _, p := range paths {
		if s.unsavedIn(p) {
			s.notice = fmt.Sprintf(tx("「%s」有没保存的修改，先保存或放弃%s"), filepath.Base(p), what)
			return true
		}
	}
	return false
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
	s.files.clip.paths = slices.DeleteFunc(slices.Clone(s.files.clip.paths), func(p string) bool { return pathWithin(p, path) })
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
	s.files.clip.paths = slices.Clone(s.files.clip.paths)
	for i, p := range s.files.clip.paths {
		s.files.clip.paths[i], _ = follow(p)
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
