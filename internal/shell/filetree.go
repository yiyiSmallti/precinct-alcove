package shell

import (
	"fmt"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/fileops"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/workspace"
)

// The file tree of the right column: all of a workspace's files, however many
// and however deep, with what Git says of them; new, rename, copy, move and
// delete from its context menu and keys; and the search of their text, which
// takes the tree's place while it is on (filesearch.go).

// filesUI is the state of the file tree, the search and Quick Open.
type filesUI struct{ files filesState }

type filesState struct {
	tree    treeState
	search  searchState
	quick   quickState
	git     gitState
	watch   *dirWatch
	confirm *fileConfirm
	editors editorForm

	// busy is set while a change to the files is being made: they go one at a
	// time, so one never acts on what another is moving.
	busy    bool
	history []*treeChange // what ⌘Z in the tree takes back, the latest last
	clip    fileClip
	recent  map[string][]string // files opened, by workspace, the latest first
	// drawn is set by the tree as it is drawn: without it in a frame, the
	// folder is not watched any more.
	drawn bool
	// side is set by the side column's tree as it is drawn, and sideOn says
	// it was in the last frame: a split's tree is then a plain one.
	side, sideOn bool
	desk         *deskTree // the split the tree is in, nil for the side column
	closed       bool      // the app is quitting
	// remote is the column while the window shows another device.
	remote remoteFiles
}

type treeState struct {
	list ui.ListState
	dir  string // the folder it shows
	// gen counts changes of the listings; rows are those of rowsKey.
	gen     uint64
	rows    []treeRow
	rowsKey treeKey
	sel     string // the path the keys act on
	// many are the paths chosen when there are several, sel one of them;
	// anchor is where Shift chooses from, and picks the rows so chosen in
	// this frame (filetree_select.go), drag the paths they are dragged as.
	many   map[string]bool
	anchor string
	picks  []treeRow
	drag   []string
	reveal string // the path to scroll to, once it is listed
	focus  bool   // the tree asks for the keyboard
	edit   *treeEdit
}

type treeKey struct {
	dir        string
	gen        uint64
	hidden     bool
	noLinks    bool
	dirs, open int
	edit       *treeEdit
	// git is set while what git ignores is left out: its answer then
	// decides the rows.
	git *fileops.GitStatusMap
}

// treeRow is a line of the tree: an item, a note in a folder's place (being
// read, or why it cannot be), or the field naming a new item.
type treeRow struct {
	path, name string
	depth      int
	dir, link  bool
	// shut is a link to a folder that the tree is set not to open.
	shut    bool
	open    bool
	loading bool
	note    string
	field   bool
}

// treeEdit is a name being typed in the tree: of a new item in dir, or
// another for the one at path.
type treeEdit struct {
	dir    string
	path   string
	folder bool
	text   string
	focus  bool
	busy   bool
}

// fileClip are the items copied or cut in the tree.
type fileClip struct {
	paths []string
	cut   bool
}

// treeDrag are the items dragged in the tree.
type treeDrag struct{ paths []string }

// takes reports whether dropping on the folder to moves any of them.
func (d treeDrag) takes(to string) bool {
	return slices.ContainsFunc(d.paths, func(p string) bool { return filepath.Dir(p) != to }) &&
		!slices.ContainsFunc(d.paths, func(p string) bool { return pathWithin(to, p) })
}

// localFiles reports whether the workspace shown has its files on this
// computer.
func (s *Shell) localFiles() bool { return !s.elsewhere() }

// orgFilesManaged is why the files of an org workspace are not changed by
// hand anywhere in the window (editor, file tree, Git).
func orgFilesManaged() string {
	return tx("组织工作区的文件由组织同步管理，不能在这里直接改；请让执行者来改")
}

// filesWritable reports why the files shown cannot be changed here, or "":
// the rule the editor goes by (editableFile).
func (s *Shell) filesWritable(v *wsView, tk *taskView) string {
	switch {
	case !s.localFiles():
		return tx("文件在另一台设备上，不能在这里改动")
	case v.ws.OwnerName() != workspace.Personal:
		return orgFilesManaged()
	case tk != nil && s.readOnly(tk):
		return tx("这个任务只能查看")
	}
	return ""
}

// filesDir is the folder whose files the page of v shows: the task's own
// worktree, or the workspace's.
func (s *Shell) filesDir(v *wsView) string { return taskDir(v, v.tasks[v.current]) }

// filesColumn is the column's files: its bar of actions over the tree or the
// search. at is the split it is in, nil in the side column.
func (s *Shell) filesColumn(c *ui.Context, pal *palette, v *wsView, tk *taskView, dir string, at *deskTree) {
	f := &s.files
	if !s.localFiles() {
		s.remoteFilesColumn(c, pal, v, tk)
		return
	}
	f.drawn, f.desk = true, at
	if f.tree.dir != dir {
		f.tree.choose("")
		f.tree.dir, f.tree.edit, f.tree.reveal = dir, nil, ""
		f.clip = fileClip{}
		s.searchDirChanged(dir)
	}
	s.watchFiles(dir)
	readOnly := s.filesWritable(v, tk)
	ui.Row(c).Key("files-bar").Height(paneHeadH).Shrink(0).Padding(0, 8).Gap(2).AlignItems(ui.Center).BorderWidth(0, 0, 1, 0).BorderColor(pal.hairline).Children(func() {
		barButton(c, pal, icSearch, tx("搜索内容"), f.search.on, func() { s.toggleSearch(dir, "") })
		ui.Spacer(c)
		if readOnly == "" {
			barButton(c, pal, icNewFile, tx("新建文件"), false, func() { s.beginNew(s.targetDir(dir), false) })
			barButton(c, pal, icFolder, tx("新建文件夹"), false, func() { s.beginNew(s.targetDir(dir), true) })
		}
		hidden := tx("显示点文件")
		if s.settings.Files.ShowHidden {
			hidden = tx("隐藏点文件")
		}
		barButton(c, pal, icHide, hidden, s.settings.Files.ShowHidden, func() {
			st := s.settings
			st.Files.ShowHidden = !st.Files.ShowHidden
			s.settings = st
			s.saveSettings(st)
		})
		barButton(c, pal, icFold, tx("全部折叠"), false, func() {
			for p := range s.panels.open {
				if pathWithin(p, dir) {
					delete(s.panels.open, p)
				}
			}
			f.tree.gen++
		})
		barButton(c, pal, icReload, tx("刷新文件树"), false, func() { s.staleFiles(dir) })
	})
	if f.search.on {
		s.searchBody(c, pal, v, dir, readOnly)
		return
	}
	s.treeList(c, pal, v, dir, readOnly)
}

// barButton is a small button of the files' bar, lit while on.
func barButton(c *ui.Context, pal *palette, ic *ui.SVG, label string, on bool, pick func()) {
	b := smallIconButton(c, pal, ic, label)
	if on {
		b.Background(pal.selected)
	}
	if b.Clicked() {
		pick()
	}
}

// treeRows are the tree's lines, worked out again only when something
// changed: a workspace may have tens of thousands open.
func (s *Shell) treeRows(dir string) []treeRow {
	t := &s.files.tree
	key := treeKey{dir: dir, gen: t.gen, hidden: s.settings.Files.ShowHidden, noLinks: s.settings.Files.NoFollowLinks, dirs: len(s.panels.dirs), open: len(s.panels.open), edit: t.edit}
	if s.settings.Files.HideIgnored && s.files.git.dir == dir {
		key.git = s.files.git.files
	}
	if t.rows != nil && key == t.rowsKey {
		return t.rows
	}
	rows := make([]treeRow, 0, len(t.rows))
	var walk func(dir string, depth int)
	walk = func(dir string, depth int) {
		if t.edit != nil && t.edit.path == "" && t.edit.dir == dir {
			rows = append(rows, treeRow{path: filepath.Join(dir, "\x00new"), depth: depth, dir: t.edit.folder, field: true})
		}
		l := s.listing(dir)
		switch {
		case l.loading:
			rows = append(rows, treeRow{path: filepath.Join(dir, "\x00reading"), depth: depth, loading: true})
			return
		case l.err != "":
			rows = append(rows, treeRow{path: filepath.Join(dir, "\x00error"), depth: depth, note: l.err})
			return
		}
		shown := 0
		for _, e := range l.entries {
			if !key.hidden && strings.HasPrefix(e.Name, ".") {
				continue
			}
			p := filepath.Join(dir, e.Name)
			if key.git.StatusOf(p, e.Dir) == fileops.GitIgnored {
				continue
			}
			shown++
			r := treeRow{path: p, name: e.Name, depth: depth, dir: e.Dir, link: e.Link}
			if r.dir && r.link && key.noLinks {
				r.dir, r.shut = false, true
			}
			r.open = r.dir && s.panels.open[p]
			r.field = t.edit != nil && t.edit.path == p
			rows = append(rows, r)
			if r.open {
				walk(p, depth+1)
			}
		}
		if shown == 0 && depth == 0 {
			note := tx("文件夹是空的。")
			if len(l.entries) > 0 {
				note = tx("这里只有点文件，点上面的「显示点文件」可以看到。")
				if key.git != nil {
					note = tx("这里的文件都没有显示。在设置的「外观 › 界面」里可以显示被 Git 忽略的文件。")
				}
			}
			rows = append(rows, treeRow{path: filepath.Join(dir, "\x00empty"), note: note})
		}
	}
	walk(dir, 0)
	// Reading a folder for the first time adds to the listings.
	key.dirs = len(s.panels.dirs)
	t.rows, t.rowsKey = rows, key
	return rows
}

func (s *Shell) treeList(c *ui.Context, pal *palette, v *wsView, dir, readOnly string) {
	t := &s.files.tree
	rows := s.treeRows(dir)
	t.layPicks(rows)
	if t.reveal != "" {
		for i, r := range rows {
			if r.path == t.reveal || t.reveal == t.editRow() && r.field {
				t.list.ScrollIntoView(i)
				t.reveal = ""
				break
			}
		}
	}
	t.list.Key = func(i int) any { return rows[i].path }
	list := s.fileList(c.Key("file-tree:"+dir), &t.list, len(rows), func(i int) { s.treeRow(c, pal, v, dir, rows[i], readOnly) })
	list.Grow(1).MinHeight(0).Padding(4, 4, paneInset).Focusable().FocusRing(false).Label(tx("文件树"))
	list.ContextMenu(func(m *ui.Menu) { s.treeMenu(m, v, dir, treeRow{path: dir, dir: true}, readOnly) })
	if t.focus {
		t.focus = false
		list.Focus()
	}
	if readOnly == "" {
		if d, ok := ui.Drop[treeDrag](list); ok && d.takes(dir) {
			s.moveFiles(v, dir, d.paths, dir)
		}
	}
	if t.edit == nil {
		s.treeKeys(list, v, dir, rows, readOnly)
	}
}

// fileList is a List whose rows read the shell's state. Most are built here,
// in View, which holds mu; those the list finds missing are built as it is
// laid out, after View let go of it.
func (s *Shell) fileList(c *ui.Context, st *ui.ListState, n int, row func(i int)) ui.Element {
	inView := true
	defer func() { inView = false }()
	return ui.List(c, st, n, func(i int) {
		if !inView {
			s.mu.Lock()
			defer s.mu.Unlock()
		}
		row(i)
	})
}

// editRow is the path of the row with the field.
func (t *treeState) editRow() string {
	if t.edit == nil {
		return "\x00"
	}
	if t.edit.path != "" {
		return t.edit.path
	}
	return filepath.Join(t.edit.dir, "\x00new")
}

// treeKeys are the tree's keys while it has the keyboard.
func (s *Shell) treeKeys(list ui.Element, v *wsView, dir string, rows []treeRow, readOnly string) {
	t := &s.files.tree
	at := -1
	for i, r := range rows {
		if r.path == t.sel {
			at = i
			break
		}
	}
	goTo := func(i, d int, extend bool) {
		for ; i >= 0 && i < len(rows); i += d {
			if rows[i].name == "" {
				continue
			}
			if extend {
				t.extend(rows, rows[i].path, false)
			} else {
				t.choose(rows[i].path)
			}
			t.list.ScrollIntoView(i)
			return
		}
	}
	move := func(d int, extend bool) {
		if at < 0 && d < 0 {
			at = len(rows)
		}
		goTo(at+d, d, extend)
	}
	down, up := list.Shortcut(0, ui.KeyDown), list.Shortcut(0, ui.KeyUp)
	moreDown, moreUp := list.Shortcut(ui.Shift, ui.KeyDown), list.Shortcut(ui.Shift, ui.KeyUp)
	home, end := list.Shortcut(0, ui.KeyHome), list.Shortcut(0, ui.KeyEnd)
	moreHome, moreEnd := list.Shortcut(ui.Shift, ui.KeyHome), list.Shortcut(ui.Shift, ui.KeyEnd)
	all := list.Shortcut(ui.Cmd, ui.KeyA)
	left, right := list.Shortcut(0, ui.KeyLeft), list.Shortcut(0, ui.KeyRight)
	enter, rename := list.Shortcut(0, ui.KeyEnter), list.Shortcut(0, ui.KeyF2)
	del := list.Shortcut(0, ui.KeyDelete)
	if runtime.GOOS == "darwin" {
		del = list.Shortcut(ui.Cmd, ui.KeyBackspace) || del
	}
	cp, cut, paste := list.Shortcut(ui.Cmd, ui.KeyC), list.Shortcut(ui.Cmd, ui.KeyX), list.Shortcut(ui.Cmd, ui.KeyV)
	undo, find := list.Shortcut(ui.Cmd, ui.KeyZ), list.Shortcut(ui.Cmd, ui.KeyF)
	switch {
	case down, moreDown:
		move(1, moreDown)
		return
	case up, moreUp:
		move(-1, moreUp)
		return
	case home, moreHome:
		goTo(0, 1, moreHome)
		return
	case end, moreEnd:
		goTo(len(rows)-1, -1, moreEnd)
		return
	case all:
		t.chooseRows(rows)
		return
	case len(t.picks) > 1 && list.Shortcut(0, ui.KeyEscape):
		t.choose(t.sel)
		return
	case find:
		s.toggleSearch(dir, "")
		return
	case undo:
		if s.pendingUndo != nil {
			s.undoNow()
		} else {
			s.undoFile(v)
		}
		return
	}
	row := treeRow{path: dir, dir: true}
	if at >= 0 {
		row = rows[at]
	}
	writable := readOnly == ""
	if paste && writable {
		s.pasteFiles(v, dir, row)
		return
	}
	if at < 0 || row.name == "" {
		return
	}
	switch {
	case enter:
		s.pickRow(v, row)
	case right && row.dir && !row.open:
		s.openFolder(row.path, true)
	case right:
		move(1, false)
	case left && row.dir && row.open:
		s.openFolder(row.path, false)
	case left:
		for i := at - 1; i >= 0; i-- {
			if rows[i].name != "" && rows[i].depth < row.depth {
				t.choose(rows[i].path)
				t.list.ScrollIntoView(i)
				break
			}
		}
	case cp:
		s.files.clip = fileClip{paths: topPaths(t.actOn(row))}
	case cut && writable:
		s.files.clip = fileClip{paths: topPaths(t.actOn(row)), cut: true}
	case rename && writable:
		s.beginRename(row.path)
	case del && writable && s.Trash != nil:
		s.askTrash(v, dir, t.actOn(row))
	}
}

func (s *Shell) openFolder(path string, open bool) {
	if s.panels.open == nil {
		s.panels.open = map[string]bool{}
	}
	if open {
		s.panels.open[path] = true
	} else {
		delete(s.panels.open, path)
	}
	s.files.tree.gen++
}

// pickRow opens a file, or opens and closes a folder.
func (s *Shell) pickRow(v *wsView, r treeRow) {
	if r.dir {
		s.openFolder(r.path, !r.open)
		return
	}
	if r.shut {
		s.openDefault(r.path)
		return
	}
	s.openGlance(v, r.path)
}

// openPicked opens a file chosen in the tree or the search: in a split beside
// the tree when that is in one, else in the side column.
func (s *Shell) openPicked(v *wsView, path string, line int) {
	s.keepGlance(v, path)
	if v.desk.openTreeFile(v, s.files.desk, path, line) {
		s.noteRecent(v.ws.ID, path)
		return
	}
	s.openAt(v, path, line)
}

// treeIndent is how far in a line starts. Past eight folders it grows slowly,
// so the names of a deep tree still fit the column.
func treeIndent(depth int) float32 {
	return float32(8 + min(depth, 8)*16 + min(max(depth-8, 0), 16)*4)
}

func (s *Shell) treeRow(c *ui.Context, pal *palette, v *wsView, dir string, row treeRow, readOnly string) {
	t, tree := c.Theme(), &s.files.tree
	indent := treeIndent(row.depth)
	switch {
	case row.loading:
		ui.Row(c).Height(28).Padding(0, 8, 0, indent).AlignItems(ui.Center).Children(func() { ui.Spinner(c).Size(12, 12) })
		return
	case row.note != "":
		ui.Text(c, row.note).FontSize(12.5).TextColor(t.TextMuted).Padding(8, 8, 8, indent)
		return
	}
	var status fileops.GitFileStatus
	if row.name != "" {
		status = s.files.git.of(dir, row.path, row.dir)
	}
	r := ui.Row(c).Key("row").Height(28).Gap(8).Padding(0, 8, 0, indent).AlignItems(ui.Center).Radius(7).Transition(fade)
	if !row.field {
		r.Cursor(ui.CursorPointer).Label(row.name)
	}
	over := false
	if readOnly == "" && row.name != "" && !row.field {
		r.Drag(treeDrag{tree.dragOf(row)})
		to := row.path
		if !row.dir {
			to = filepath.Dir(row.path)
		}
		if d, ok := ui.DragOver[treeDrag](r); ok && d.takes(to) {
			over = true
		}
		if d, ok := ui.Drop[treeDrag](r); ok && d.takes(to) {
			s.moveFiles(v, dir, d.paths, to)
		}
	}
	switch {
	case over:
		r.Background(t.Accent.Alpha(0.14))
	case tree.chosen(row.path), len(tree.picks) < 2 && s.selectedFile(v.ws.ID) == row.path:
		// Among several chosen, the file open is not lit as if it were one.
		r.Background(pal.selected)
	case r.Hovered():
		r.Background(pal.hover)
	}
	if s.files.clip.cut && slices.Contains(s.files.clip.paths, row.path) {
		r.Opacity(0.5)
	}
	r.Children(func() {
		ui.Row(c).Width(10).Shrink(0).Justify(ui.Center).Children(func() {
			if row.dir {
				arrow := ui.Icon(c, icChevron).Size(10, 10).TextColor(pal.subtle)
				target := float32(-90)
				if row.open {
					target = 0
				}
				arrow.Rotate(arrow.AnimateTo("turn", target, ui.Snappy))
			}
		})
		if row.dir || row.shut {
			ui.Icon(c, icFolder).Size(14, 14).TextColor(t.Accent.Alpha(0.8)).Shrink(0)
		} else {
			fileTypeIcon(c, pal, row.path, 14)
		}
		if row.field {
			s.treeField(c, v, dir)
			return
		}
		name := ui.Text(c, row.name).FontSize(12.5).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
		if col, ok := gitColor(c, pal, status); ok {
			name.TextColor(col)
			if b := status.Badge(); b != "" && !row.dir {
				ui.Text(c, b).FontSize(10.5).FontWeight(600).TextColor(col).Shrink(0).Tooltip(tx(gitWord(status)))
			}
		}
		if row.link {
			ui.Icon(c, icForward).Size(10, 10).TextColor(pal.subtle).Shrink(0).Tooltip(tx("这是一个链接"))
		}
		if n := len(tree.picks); n > 1 && r.Dragging() && tree.chosen(row.path) {
			ui.Text(c, fmt.Sprintf(tx("共 %d 项"), n)).FontSize(11).FontWeight(600).TextColor(pal.link).Shrink(0)
		}
	})
	if row.field {
		return
	}
	r.ContextMenu(func(m *ui.Menu) { s.treeMenu(m, v, dir, row, readOnly) })
	if r.RightClicked() && !tree.chosen(row.path) {
		tree.choose(row.path)
	}
	mods := r.ClickModifiers() & (ui.Cmd | ui.Shift)
	if r.Clicked() {
		tree.focus = true
		if !tree.clickRow(tree.rows, row.path, mods) {
			s.pickRow(v, row)
		}
	}
	if r.DoubleClicked() && mods == 0 && !row.dir && !row.shut {
		s.keepGlance(v, row.path)
	}
}

// gitColor is the color of a name by what Git says of it.
func gitColor(c *ui.Context, pal *palette, st fileops.GitFileStatus) (ui.Color, bool) {
	switch st {
	case fileops.GitModified:
		return pal.waiting, true
	case fileops.GitAdded, fileops.GitUntracked, fileops.GitCopied:
		return pal.done, true
	case fileops.GitRenamed:
		return pal.link, true
	case fileops.GitDeleted:
		return c.Theme().Danger, true
	case fileops.GitIgnored:
		return pal.subtle, true
	}
	return ui.Color{}, false
}

func gitWord(st fileops.GitFileStatus) string {
	return map[fileops.GitFileStatus]string{
		fileops.GitModified: "已修改", fileops.GitAdded: "已加入", fileops.GitUntracked: "还没加入 Git",
		fileops.GitCopied: "已复制", fileops.GitRenamed: "已改名", fileops.GitDeleted: "已从 Git 删除",
	}[st]
}

// treeMenu is the context menu of an item, or of the folder shown for a click
// on no item.
func (s *Shell) treeMenu(m *ui.Menu, v *wsView, root string, row treeRow, readOnly string) {
	top := row.path == root
	writable := readOnly == ""
	if rows := s.files.tree.actOn(row); !top && len(rows) > 1 {
		s.manyMenu(m, v, root, row, rows, writable)
		return
	}
	to := row.path
	if !row.dir {
		to = filepath.Dir(row.path)
	}
	if !row.dir && m.Item(tx("打开")).Chosen() {
		if row.shut {
			s.openDefault(row.path)
		} else {
			s.openPicked(v, row.path, 0)
		}
	}
	s.openWithMenu(m, row.path, 0, row.dir)
	m.Separator()
	if m.Item(tx("新建文件…")).Disabled(!writable).Chosen() {
		s.beginNew(to, false)
	}
	if m.Item(tx("新建文件夹…")).Disabled(!writable).Chosen() {
		s.beginNew(to, true)
	}
	m.Separator()
	if !top {
		if m.Item(tx("剪切")).Disabled(!writable).Shortcut(ui.Cmd, ui.KeyX).Chosen() {
			s.files.clip = fileClip{paths: []string{row.path}, cut: true}
		}
		if m.Item(tx("复制")).Shortcut(ui.Cmd, ui.KeyC).Chosen() {
			s.files.clip = fileClip{paths: []string{row.path}}
		}
	}
	if m.Item(tx("粘贴")).Disabled(!writable || len(s.files.clip.paths) == 0).Shortcut(ui.Cmd, ui.KeyV).Chosen() {
		s.pasteFiles(v, root, row)
	}
	if !top && m.Item(tx("创建副本")).Disabled(!writable).Chosen() {
		s.copyFiles(v, root, []string{row.path}, "")
	}
	m.Separator()
	if s.CopyText != nil {
		if m.Item(tx("复制路径")).Chosen() {
			s.CopyText(row.path)
		}
		if rel, err := filepath.Rel(root, row.path); err == nil && !top && m.Item(tx("复制相对路径")).Chosen() {
			s.CopyText(filepath.ToSlash(rel))
		}
	}
	if s.Reveal != nil && m.Item(tx("在文件夹中显示")).Chosen() {
		go s.Reveal(row.path)
	}
	if row.dir && m.Item(tx("在这里搜索…")).Chosen() {
		rel := ""
		if r, err := filepath.Rel(root, row.path); err == nil && r != "." {
			rel = filepath.ToSlash(r)
		}
		s.files.search.on = false
		s.toggleSearch(root, rel)
	}
	if top {
		return
	}
	m.Separator()
	if m.Item(tx("重命名…")).Disabled(!writable).Shortcut(0, ui.KeyF2).Chosen() {
		s.beginRename(row.path)
	}
	if m.Item(fmt.Sprintf(tx("移到%s…"), tx(trashName()))).Disabled(!writable || s.Trash == nil).Chosen() {
		s.askTrash(v, root, []treeRow{row})
	}
}

// trashName is what the system calls its trash.
func trashName() string {
	if runtime.GOOS == "windows" {
		return "回收站"
	}
	return "废纸篓"
}

// targetDir is the folder a new item from the bar goes to: the one chosen in
// the tree, or the one of the file chosen.
func (s *Shell) targetDir(dir string) string {
	for _, r := range s.files.tree.rows {
		if r.path == s.files.tree.sel && r.name != "" {
			if r.dir {
				return r.path
			}
			return filepath.Dir(r.path)
		}
	}
	return dir
}

func (s *Shell) beginNew(dir string, folder bool) {
	s.files.search.on = false
	if dir != s.files.tree.dir {
		s.openFolder(dir, true)
	}
	s.files.tree.edit = &treeEdit{dir: dir, folder: folder, focus: true}
	s.files.tree.reveal = s.files.tree.editRow()
}

func (s *Shell) beginRename(path string) {
	s.files.tree.edit = &treeEdit{dir: filepath.Dir(path), path: path, text: filepath.Base(path), focus: true}
	s.files.tree.reveal = path
}

// treeField is the name being typed: ↵ keeps it, Esc or leaving gives it up.
func (s *Shell) treeField(c *ui.Context, v *wsView, root string) {
	tree := &s.files.tree
	e := tree.edit
	if e == nil {
		return
	}
	label := tx("重命名")
	switch {
	case e.path == "" && e.folder:
		label = tx("新文件夹的名称")
	case e.path == "":
		label = tx("新文件的名称")
	}
	in := ui.TextInput(c, &e.text).Height(24).Grow(1).MinWidth(0).FontSize(12.5).Label(label).Disabled(e.busy)
	if e.focus {
		stem := len([]rune(e.text))
		if ext := filepath.Ext(e.text); ext != "" && ext != e.text {
			stem -= len([]rune(ext))
		}
		in.Focus().SetTextSelection(0, stem)
		e.focus = false
		return
	}
	switch {
	case e.busy:
	case in.Submitted():
		s.commitName(v, root, e)
	case in.Shortcut(0, ui.KeyEscape):
		tree.edit, tree.focus = nil, true
	case !in.Focused():
		tree.edit = nil
	}
}

// pathWithin reports whether p is dir or in it.
func pathWithin(p, dir string) bool {
	return p == dir || strings.HasPrefix(p, strings.TrimSuffix(dir, string(filepath.Separator))+string(filepath.Separator))
}
