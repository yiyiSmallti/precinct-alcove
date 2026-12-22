package shell

import (
	"context"
	"errors"
	"fmt"
	"path"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/fileops"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/githistory"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/workspace"
	"github.com/yiyiSmallti/precinct-alcove/internal/jsonrpc"
	"github.com/yiyiSmallti/precinct-alcove/internal/mesh"
)

// The files column while the window shows another device: its workspace's
// files, read and changed there through the mesh (mesh/tree.go). A file opens
// in the column's own editor; saving checks that nobody changed it there
// since it was read. What the device may do follows the role it gave this
// one: a read-only device only looks.

const remoteCallTimeout = 30 * time.Second

// remoteFiles is the state of the column for each device, workspace and task.
type remoteFiles struct {
	views map[string]*remoteView
}

// unsaved counts the files of other devices with changes not saved there.
func (r *remoteFiles) unsaved() int {
	n := 0
	for _, rv := range r.views {
		if d := rv.doc; d != nil && d.buf != nil && d.buf.Modified() {
			n++
		}
	}
	return n
}

// RemoteEdits counts the files of other devices with unsaved changes.
func (s *Shell) RemoteEdits() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.files.remote.unsaved()
}

type remoteView struct {
	ws, task string // what the requests name
	pane     remotePane
	dir      string // the folder shown, "" the top
	entries  []mesh.TreeEntry
	listed   bool
	listing  bool
	err      string
	gen      uint64 // answers for an older request are dropped
	list     ui.ListState
	name     *remoteName
	busy     bool
	undo     *remoteUndo

	query     string
	focus     bool
	found     *fileops.SearchResult
	searching bool
	searchErr string
	hits      ui.ListState

	doc *remoteDoc

	history  []githistory.Commit
	histMore bool
	histBusy bool
	histErr  string
	histList ui.ListState
	commit   *githistory.CommitDiffResult
	commitOf string
	open     map[string]bool // the files of the commit shown with their lines
}

type remotePane int

const (
	paneTree remotePane = iota
	paneSearch
	paneFile
	paneHistory
	paneCommit
)

// remoteName is a name being typed: of a new item in dir, or another for
// the item at path.
type remoteName struct {
	dir, path string
	folder    bool
	text      string
	focus     bool
}

// remoteUndo is the last change, which can still be taken back.
type remoteUndo struct{ text, token string }

// remoteDoc is a file open in the column.
type remoteDoc struct {
	path     string
	sum      string // of the content as last read or saved
	buf      *editor.Buffer
	st       *editor.State
	loading  bool
	saving   bool
	err      string
	conflict bool // it was changed there since it was read
	blame    *githistory.BlameResult
	blameOn  bool
	blameErr string
	blaming  bool
	lines    ui.ListState
}

// remoteKey names a view: the device, the workspace and the task.
func (s *Shell) remoteKey(v *wsView, tk *taskView) (key, task string) {
	if tk != nil && tk.meta.Worktree != nil {
		task = tk.meta.ID
	}
	return s.remote.activeID + "\x00" + v.ws.ID + "\x00" + task, task
}

func (s *Shell) remoteViewOf(v *wsView, tk *taskView) *remoteView {
	r := &s.files.remote
	key, task := s.remoteKey(v, tk)
	if r.views == nil {
		r.views = map[string]*remoteView{}
	}
	rv := r.views[key]
	if rv == nil {
		rv = &remoteView{ws: v.ws.ID, task: task}
		r.views[key] = rv
	}
	return rv
}

// remoteFilesWhy says why the files of the device cannot be shown, or "".
func (s *Shell) remoteFilesWhy(v *wsView) string {
	switch snap := s.remote.activeSnap; {
	case !clientAlive(s.remote.activeClient):
		return tx("还没连上这台设备")
	case snap == nil || !snap.Trees:
		return tx("那台设备上的 Alcove 版本较旧，还不能在这里查看它的文件。请把它更新到最新版。")
	case v.ws.OwnerName() != workspace.Personal:
		return tx("组织工作区的文件要到那台设备上查看")
	}
	return ""
}

// remoteReadOnly says why the files cannot be changed from here, or "".
func (s *Shell) remoteReadOnly(tk *taskView) string {
	switch {
	case s.remote.activeRole != mesh.RoleFull:
		return tx("只读：那台设备只允许这里查看")
	case tk != nil && s.readOnly(tk):
		return tx("只读：这个任务只能查看")
	}
	return ""
}

// remoteErr is what to say of a failed request.
func remoteErr(err error) string {
	var je *jsonrpc.Error
	if errors.As(err, &je) {
		switch je.Code {
		case jsonrpc.CodeMethodNotFound:
			return tx("那台设备上的 Alcove 版本较旧，不支持这项操作。请把它更新到最新版。")
		case mesh.CodeTreeGone:
			return tx("文件已不在了")
		case mesh.CodeTreeChanged:
			return tx("文件已在那台设备上被修改")
		case -32041:
			return tx("那台设备只允许这里查看")
		}
		return je.Message
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return tx("那台设备没有回应，稍后再试")
	}
	return describe(err)
}

// treeCall asks the device about rv's files, off the UI thread, and gives
// the answer to done under mu, unless the window moved to another device.
func (s *Shell) treeCall(rv *remoteView, method string, r mesh.TreeRequest, done func(*mesh.TreeResponse, error)) {
	rc, device := s.remote.activeClient, s.remote.activeID
	if rc == nil {
		done(nil, errors.New(tx("还没连上这台设备")))
		return
	}
	r.WorkspaceID, r.TaskID = rv.ws, rv.task
	s.aside2(func() (*mesh.TreeResponse, error) {
		ctx, cancel := context.WithTimeout(context.Background(), remoteCallTimeout)
		defer cancel()
		var out mesh.TreeResponse
		err := rc.Call(ctx, method, r, &out)
		return &out, err
	}, func(out *mesh.TreeResponse, err error) {
		if s.remote.activeID != device {
			return
		}
		done(out, err)
	})
}

// aside2 is aside for work with an answer.
func (s *Shell) aside2(work func() (*mesh.TreeResponse, error), done func(*mesh.TreeResponse, error)) {
	var out *mesh.TreeResponse
	var err error
	if s.Post == nil {
		out, err = work()
		done(out, err)
		return
	}
	go func() {
		out, err = work()
		s.post(func() { done(out, err) })
	}()
}

// remoteFilesColumn is the files column for a workspace of another device.
func (s *Shell) remoteFilesColumn(c *ui.Context, pal *palette, v *wsView, tk *taskView) {
	t := c.Theme()
	if why := s.remoteFilesWhy(v); why != "" {
		ui.Text(c, why).FontSize(12.5).TextColor(t.TextMuted).Padding(12, 12)
		return
	}
	rv := s.remoteViewOf(v, tk)
	readOnly := s.remoteReadOnly(tk)
	switch rv.pane {
	case paneFile:
		if rv.doc != nil {
			s.remoteDocView(c, pal, v, rv, readOnly)
			return
		}
		rv.pane = paneTree
	case paneHistory:
		s.remoteHistoryView(c, pal, rv)
		return
	case paneCommit:
		s.remoteCommitView(c, pal, rv)
		return
	}
	ui.Row(c).Key("remote-files-bar").Height(paneHeadH).Shrink(0).Padding(0, 8).Gap(2).AlignItems(ui.Center).BorderWidth(0, 0, 1, 0).BorderColor(pal.hairline).Children(func() {
		barButton(c, pal, icSearch, tx("搜索内容"), rv.pane == paneSearch, func() {
			if rv.pane == paneSearch {
				rv.pane = paneTree
			} else {
				rv.pane, rv.focus = paneSearch, true
			}
		})
		ui.Spacer(c)
		if readOnly == "" {
			barButton(c, pal, icNewFile, tx("新建文件"), false, func() { rv.name = &remoteName{dir: rv.dir, focus: true} })
			barButton(c, pal, icFolder, tx("新建文件夹"), false, func() { rv.name = &remoteName{dir: rv.dir, folder: true, focus: true} })
		}
		barButton(c, pal, icHistory, tx("提交历史"), false, func() { s.remoteShowHistory(rv) })
		barButton(c, pal, icReload, tx("刷新文件树"), false, func() { s.remoteList(rv) })
	})
	if rv.undo != nil {
		ui.Row(c).Key("remote-undo").Shrink(0).Padding(4, 12).Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Text(c, rv.undo.text).FontSize(12).TextColor(t.TextMuted).SingleLine().Ellipsis("…").Shrink(1).MinWidth(0)
			ui.Spacer(c)
			if smallButton(c, btnSecondary, tx("撤销")).Clicked() {
				s.remoteUndo(rv)
			}
		})
	}
	if rv.pane == paneSearch {
		s.remoteSearchView(c, pal, v, rv)
		return
	}
	s.remoteTreeView(c, pal, v, rv, readOnly)
}

// remoteList lists the folder shown again.
func (s *Shell) remoteList(rv *remoteView) {
	rv.gen++
	gen, dir := rv.gen, rv.dir
	rv.listing = true
	s.treeCall(rv, mesh.MethodTreeRead, mesh.TreeRequest{Op: mesh.TreeList, Path: dir}, func(out *mesh.TreeResponse, err error) {
		if rv.gen != gen {
			return
		}
		rv.listing, rv.listed = false, true
		if err != nil {
			rv.err, rv.entries = remoteErr(err), nil
			return
		}
		rv.err, rv.entries = "", out.Entries
	})
}

// remoteGo shows the folder dir.
func (s *Shell) remoteGo(rv *remoteView, dir string) {
	rv.dir, rv.entries, rv.listed, rv.name = dir, nil, false, nil
	rv.list.ScrollTo(0, ui.Start)
	s.remoteList(rv)
}

func joinRel(dir, name string) string {
	if dir == "" {
		return name
	}
	return dir + "/" + name
}

// parentRel is the folder of p, "" at the top.
func parentRel(p string) string {
	if d := path.Dir(p); d != "." {
		return d
	}
	return ""
}

func (s *Shell) remoteTreeView(c *ui.Context, pal *palette, v *wsView, rv *remoteView, readOnly string) {
	t := c.Theme()
	if !rv.listed && !rv.listing {
		s.remoteList(rv)
	}
	ui.Row(c).Key("remote-where").Height(28).Shrink(0).Padding(0, 8).Gap(4).AlignItems(ui.Center).Children(func() {
		if rv.dir != "" {
			if smallIconButton(c, pal, icBack, tx("上一级")).Clicked() {
				s.remoteGo(rv, parentRel(rv.dir))
			}
		}
		where := rv.dir
		if where == "" {
			where = s.wsName(v.ws)
		}
		ui.Text(c, where).FontSize(12).TextColor(t.TextMuted).SingleLine().Ellipsis("…").Shrink(1).MinWidth(0)
		if rv.listing {
			ui.Spacer(c)
			ui.Spinner(c).Size(12, 12)
		}
	})
	if rv.name != nil {
		s.remoteNameField(c, pal, rv)
	}
	if rv.err != "" {
		ui.Text(c, rv.err).FontSize(12.5).TextColor(t.Danger).Padding(8, 12)
		return
	}
	if rv.listed && len(rv.entries) == 0 {
		ui.Text(c, tx("这个文件夹是空的")).FontSize(12.5).TextColor(t.TextMuted).Padding(8, 12)
		return
	}
	entries := rv.entries
	rv.list.Key = func(i int) any { return entries[i].Name }
	s.fileList(c.Key("remote-tree:"+rv.dir), &rv.list, len(entries), func(i int) {
		s.remoteRow(c, pal, rv, entries[i], readOnly)
	}).Grow(1).MinHeight(0).Padding(4, 4, paneInset).Label(tx("文件树"))
}

func (s *Shell) remoteRow(c *ui.Context, pal *palette, rv *remoteView, e mesh.TreeEntry, readOnly string) {
	t := c.Theme()
	p := joinRel(rv.dir, e.Name)
	r := ui.Row(c).Key("row").Height(28).Padding(0, 8).Gap(8).AlignItems(ui.Center).Radius(radL).Cursor(ui.CursorPointer).Label(e.Name)
	if r.Hovered() {
		r.Background(pal.hover)
	}
	r.Children(func() {
		if e.Dir {
			ui.Icon(c, icFolder).Size(14, 14).TextColor(t.Accent.Alpha(0.8)).Shrink(0)
		} else {
			fileTypeIcon(c, pal, e.Name, 14)
		}
		ui.Text(c, e.Name).FontSize(12.5).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
		if e.Link {
			ui.Icon(c, icForward).Size(10, 10).TextColor(pal.subtle).Shrink(0).Tooltip(tx("这是一个链接"))
		}
	})
	writable := readOnly == ""
	r.ContextMenu(func(m *ui.Menu) {
		if !e.Dir && m.Item(tx("打开")).Chosen() {
			s.remoteOpen(rv, p, 0)
		}
		if !e.Dir && m.Item(tx("逐行作者")).Chosen() {
			s.remoteOpen(rv, p, 0)
			if rv.doc != nil {
				s.remoteBlame(rv, rv.doc)
			}
		}
		m.Separator()
		to := rv.dir
		if e.Dir {
			to = p
		}
		if m.Item(tx("新建文件…")).Disabled(!writable).Chosen() {
			rv.name = &remoteName{dir: to, focus: true}
		}
		if m.Item(tx("新建文件夹…")).Disabled(!writable).Chosen() {
			rv.name = &remoteName{dir: to, folder: true, focus: true}
		}
		m.Separator()
		if m.Item(tx("重命名…")).Disabled(!writable).Chosen() {
			rv.name = &remoteName{dir: rv.dir, path: p, text: e.Name, focus: true}
		}
		if m.Item(tx("删除…")).Disabled(!writable).Chosen() {
			s.remoteAskTrash(rv, p, e)
		}
		if s.CopyText != nil {
			m.Separator()
			if m.Item(tx("复制相对路径")).Chosen() {
				s.CopyText(p)
			}
		}
	})
	if r.Clicked() {
		if e.Dir {
			s.remoteGo(rv, p)
		} else {
			s.remoteOpen(rv, p, 0)
		}
	}
}

// remoteNameField is the field naming a new item, or an item anew.
func (s *Shell) remoteNameField(c *ui.Context, pal *palette, rv *remoteView) {
	n := rv.name
	ui.Column(c).Key("remote-name").Shrink(0).Padding(4, 8).Gap(4).Children(func() {
		label := tx("新文件的名字")
		switch {
		case n.path != "":
			label = tx("新的名字")
		case n.folder:
			label = tx("新文件夹的名字")
		}
		in := textField(c, pal, &n.text, btnS, !rv.busy).Placeholder(label).Label(label)
		if n.focus {
			n.focus = false
			in.Focus()
		}
		if in.Shortcut(0, ui.KeyEscape) {
			rv.name = nil
			return
		}
		if n.dir != "" && n.path == "" {
			ui.Text(c, tx("放在 ")+n.dir).FontSize(11.5).TextColor(pal.subtle).SingleLine().Ellipsis("…")
		}
		if in.Submitted() && strings.TrimSpace(n.text) != "" && !rv.busy {
			s.remoteNamed(rv, n)
		}
	})
}

// remoteNamed makes the item the field named, or renames one.
func (s *Shell) remoteNamed(rv *remoteView, n *remoteName) {
	name := strings.TrimSpace(n.text)
	if err := fileops.ValidateEntryName(name); err != nil {
		s.notice = describe(err)
		return
	}
	r := mesh.TreeRequest{Op: mesh.TreeNewFile, Path: n.dir, Name: name}
	text := fmt.Sprintf(tx("已新建「%s」"), name)
	switch {
	case n.path != "":
		r.Op, r.Path = mesh.TreeRename, n.path
		text = fmt.Sprintf(tx("已把「%s」改名为「%s」"), path.Base(n.path), name)
	case n.folder:
		r.Op = mesh.TreeNewFolder
	}
	s.remoteChange(rv, r, tx("没能完成"), text, func(out *mesh.TreeResponse) {
		rv.name = nil
		if d := rv.doc; d != nil && n.path != "" && (d.path == n.path || strings.HasPrefix(d.path, n.path+"/")) {
			d.path = out.Path + strings.TrimPrefix(d.path, n.path)
		}
		if r.Op == mesh.TreeNewFile && out.Path != "" {
			s.remoteOpen(rv, out.Path, 0)
		}
	})
}

// remoteAskTrash asks before an item there goes to its trash.
func (s *Shell) remoteAskTrash(rv *remoteView, p string, e mesh.TreeEntry) {
	if d := rv.doc; d != nil && d.buf != nil && d.buf.Modified() && (d.path == p || strings.HasPrefix(d.path, p+"/")) {
		s.notice = tx("先保存或放弃对这个文件的修改，再删除")
		return
	}
	body := tx("会移到那台设备的废纸篓，可以马上撤销。")
	if e.Dir && !e.Link {
		body = tx("文件夹和里面的所有内容会一起移走。") + body
	}
	s.files.confirm = &fileConfirm{title: fmt.Sprintf(tx("把「%s」移到废纸篓？"), e.Name), body: body, ok: tx("移到废纸篓"), run: func() {
		s.remoteChange(rv, mesh.TreeRequest{Op: mesh.TreeTrash, Path: p}, tx("没能删除"), fmt.Sprintf(tx("已把「%s」移到废纸篓"), e.Name), func(*mesh.TreeResponse) {
			if d := rv.doc; d != nil && (d.path == p || strings.HasPrefix(d.path, p+"/")) {
				rv.doc, rv.pane = nil, paneTree
			}
		})
	}}
}

// remoteChange makes a change there, one at a time, and lists the folder
// again.
func (s *Shell) remoteChange(rv *remoteView, r mesh.TreeRequest, failed, text string, then func(*mesh.TreeResponse)) {
	if rv.busy {
		s.notice = tx("上一步还没做完，稍等再试")
		return
	}
	rv.busy = true
	s.treeCall(rv, mesh.MethodTreeWrite, r, func(out *mesh.TreeResponse, err error) {
		rv.busy = false
		if err != nil {
			s.notice = failed + "：" + remoteErr(err)
			return
		}
		s.remoteDropUndo(rv)
		if out.Undo != "" {
			rv.undo = &remoteUndo{text: text, token: out.Undo}
		} else {
			s.notice = text
		}
		then(out)
		s.remoteList(rv)
	})
}

// remoteDropUndo lets the device forget the change that can be taken back.
func (s *Shell) remoteDropUndo(rv *remoteView) {
	if u := rv.undo; u != nil {
		rv.undo = nil
		s.treeCall(rv, mesh.MethodTreeWrite, mesh.TreeRequest{Op: mesh.TreeForget, Token: u.token}, func(*mesh.TreeResponse, error) {})
	}
}

func (s *Shell) remoteUndo(rv *remoteView) {
	u := rv.undo
	if u == nil || rv.busy {
		return
	}
	rv.undo, rv.busy = nil, true
	s.treeCall(rv, mesh.MethodTreeWrite, mesh.TreeRequest{Op: mesh.TreeUndo, Token: u.token}, func(_ *mesh.TreeResponse, err error) {
		rv.busy = false
		if err != nil {
			s.notice = tx("没能撤销：") + remoteErr(err)
		}
		s.remoteList(rv)
	})
}

// remoteOpen opens the file at p in the column, at line unless it is 0.
func (s *Shell) remoteOpen(rv *remoteView, p string, line int) {
	if d := rv.doc; d != nil && d.path == p {
		rv.pane = paneFile
		if line > 0 && d.st != nil {
			d.st.GoTo(editor.Pos{Line: line - 1})
		}
		return
	}
	if d := rv.doc; d != nil && d.buf != nil && d.buf.Modified() {
		s.notice = tx("先保存或放弃当前文件的修改")
		rv.pane = paneFile
		return
	}
	d := &remoteDoc{path: p, loading: true}
	rv.doc, rv.pane = d, paneFile
	s.remoteRead(rv, d, nil, 0, func(data []byte, sum string) {
		if !utf8.Valid(data) || strings.ContainsRune(string(data), 0) {
			d.err = tx("这不是 UTF-8 编码的文本，不能在这里打开")
			return
		}
		if len(data) > maxEditBytes {
			d.err = tx("只读：文件超过 2 MiB")
			return
		}
		d.sum = sum
		d.buf = editor.NewBuffer(string(data))
		d.st = &editor.State{Buffer: d.buf, LineNumbers: editor.LineNumbersOn}
		ed := s.ownSettings().Editor
		d.st.TabSize = ed.EffectiveTabSize()
		d.st.SoftWrap = ed.EffectiveWordWrap()
		if len(data) < longLineBytes {
			d.buf.SetLanguage(s.extensionLanguage(workspace.Personal, p))
		}
		if line > 0 {
			d.st.GoTo(editor.Pos{Line: line - 1})
		}
	})
}

// remoteRead reads the file of d a piece at a time; a file that changes while
// it is read is read again from its start.
func (s *Shell) remoteRead(rv *remoteView, d *remoteDoc, have []byte, tries int, done func(data []byte, sum string)) {
	var sum string
	var read func(data []byte)
	read = func(data []byte) {
		s.treeCall(rv, mesh.MethodTreeRead, mesh.TreeRequest{Op: mesh.TreeFile, Path: d.path, Offset: int64(len(data))}, func(out *mesh.TreeResponse, err error) {
			if rv.doc != d {
				return
			}
			if err != nil {
				d.loading, d.err = false, remoteErr(err)
				return
			}
			if sum != "" && out.Sum != sum {
				if tries >= 3 {
					d.loading, d.err = false, tx("文件在不停地变化，稍后再打开")
					return
				}
				s.remoteRead(rv, d, nil, tries+1, done)
				return
			}
			sum = out.Sum
			if out.Size > maxEditBytes {
				d.loading, d.err = false, tx("只读：文件超过 2 MiB")
				return
			}
			data = append(data, out.Data...)
			if int64(len(data)) < out.Size && len(out.Data) > 0 {
				read(data)
				return
			}
			d.loading = false
			done(data, sum)
		})
	}
	read(have)
}

// remoteDocView is the file open in the column: a bar of what can be done
// over its editor, or over who last changed each line.
func (s *Shell) remoteDocView(c *ui.Context, pal *palette, v *wsView, rv *remoteView, readOnly string) {
	t := c.Theme()
	d := rv.doc
	pane := ui.Column(c).Key("remote-doc").Grow(1).MinHeight(0).Background(pal.content)
	if readOnly == "" && d.st != nil && pane.Shortcut(ui.Cmd, ui.KeyS) {
		s.remoteSave(rv, d, false)
	}
	pane.Children(func() {
		dirty := d.buf != nil && d.buf.Modified()
		ui.Row(c).Height(paneHeadH).Shrink(0).Padding(0, 8).Gap(4).AlignItems(ui.Center).BorderWidth(0, 0, 1, 0).BorderColor(pal.hairline).Children(func() {
			if smallIconButton(c, pal, icBack, tx("返回文件树")).Clicked() {
				rv.pane = paneTree
				if !dirty {
					rv.doc = nil
				}
			}
			fileTypeIcon(c, pal, d.path, 14)
			name := path.Base(d.path)
			if dirty {
				name += " •"
			}
			ui.Text(c, name).FontSize(12.5).SingleLine().Ellipsis("…").Shrink(1).MinWidth(0).Tooltip(d.path)
			ui.Spacer(c)
			if d.loading || d.saving {
				ui.Spinner(c).Size(12, 12)
			}
			if d.st != nil {
				barButton(c, pal, icPerson, tx("逐行作者"), d.blameOn, func() {
					if d.blameOn {
						d.blameOn = false
					} else {
						s.remoteBlame(rv, d)
					}
				})
			}
			barButton(c, pal, icHistory, tx("提交历史"), false, func() { s.remoteShowHistory(rv) })
			if readOnly == "" && d.st != nil && dirty {
				if smallUsableButton(c, btnSecondary, tx("放弃修改"), !d.saving && !d.loading).Clicked() {
					s.askRemoteDiscard(rv, d)
				}
				if smallUsableButton(c, btnPrimary, tx("保存"), !d.saving).Clicked() {
					s.remoteSave(rv, d, false)
				}
			}
		})
		switch {
		case d.conflict:
			ui.Column(c).Key("remote-conflict").Shrink(0).Padding(8, 12).Gap(8).BorderWidth(0, 0, 1, 0).BorderColor(pal.hairline).Children(func() {
				ui.Text(c, tx("文件已在那台设备上被修改。要用这里的内容覆盖它，还是放弃这里的修改、重新读取？")).FontSize(12.5)
				ui.Row(c).Gap(8).Children(func() {
					if smallButton(c, btnDanger, tx("覆盖")).Clicked() {
						s.remoteSave(rv, d, true)
					}
					if smallButton(c, btnSecondary, tx("重新读取")).Clicked() {
						s.remoteReload(rv, d)
					}
				})
			})
		case readOnly != "" && d.st != nil:
			ui.Text(c, readOnly).FontSize(11.5).TextColor(pal.subtle).Padding(4, 12).Shrink(0)
		}
		if d.err != "" {
			ui.Text(c, d.err).FontSize(12.5).TextColor(t.Danger).Padding(8, 12)
		}
		if d.st == nil {
			return
		}
		d.st.ReadOnly = readOnly != "" || d.saving
		d.st.Font.Family = pal.mono
		if d.blameOn {
			s.remoteBlameView(c, pal, rv, d)
			return
		}
		editor.View(c, d.st).Grow(1).MinHeight(0)
	})
}

// remoteSave saves the file there, over the content it was read as unless
// force is set.
func (s *Shell) remoteSave(rv *remoteView, d *remoteDoc, force bool) {
	if d.saving || d.buf == nil || !d.buf.Modified() && !force {
		return
	}
	text, version := d.buf.String(), d.buf.Version()
	d.saving, d.err = true, ""
	s.treeCall(rv, mesh.MethodTreeWrite, mesh.TreeRequest{Op: mesh.TreeSave, Path: d.path, Data: []byte(text), Base: d.sum, Force: force}, func(out *mesh.TreeResponse, err error) {
		d.saving = false
		var je *jsonrpc.Error
		if errors.As(err, &je) && je.Code == mesh.CodeTreeChanged {
			d.conflict = true
			return
		}
		if err != nil {
			d.err = tx("没能保存：") + remoteErr(err)
			return
		}
		d.sum, d.conflict, d.blame = out.Sum, false, nil
		if d.buf.Version() == version {
			d.buf.MarkSaved()
		}
		s.notice = fmt.Sprintf(tx("已保存「%s」"), path.Base(d.path))
	})
}

// askRemoteDiscard is remoteReload from the bar, which offers it only over
// unsaved edits.
func (s *Shell) askRemoteDiscard(rv *remoteView, d *remoteDoc) {
	s.ask = &askBox{
		title: tx("放弃这里的修改？"),
		body:  fmt.Sprintf(tx("「%s」没保存的内容会丢失。"), path.Base(d.path)),
		ok:    tx("放弃修改"),
		run: func() {
			if rv.doc == d && !d.saving && !d.loading {
				s.remoteReload(rv, d)
			}
		},
	}
}

// remoteReload drops the edits and reads the file again.
func (s *Shell) remoteReload(rv *remoteView, d *remoteDoc) {
	d.loading, d.err, d.conflict = true, "", false
	s.remoteRead(rv, d, nil, 0, func(data []byte, sum string) {
		d.sum, d.blame = sum, nil
		d.buf.Reset(string(data))
		d.buf.MarkSaved()
	})
}

// remoteBlame shows who last changed each line, asking for it the first time.
func (s *Shell) remoteBlame(rv *remoteView, d *remoteDoc) {
	d.blameOn = true
	if d.blame != nil || d.blaming {
		return
	}
	d.blameErr, d.blaming = "", true
	s.treeCall(rv, mesh.MethodTreeRead, mesh.TreeRequest{Op: mesh.TreeBlame, Path: d.path}, func(out *mesh.TreeResponse, err error) {
		d.blaming = false
		if err != nil {
			d.blameErr = remoteErr(err)
			return
		}
		d.blame = out.Blame
	})
}

func (s *Shell) remoteBlameView(c *ui.Context, pal *palette, rv *remoteView, d *remoteDoc) {
	t := c.Theme()
	b := d.blame
	note := ""
	switch {
	case d.blameErr != "":
		note = d.blameErr
	case b == nil:
		note = tx("正在读取每一行的作者")
	case b.Kind == githistory.BlameUntracked:
		note = tx("这个文件还没加入 Git")
	case b.Kind == githistory.BlameTooLarge:
		note = tx("文件太大，看不了逐行作者")
	case b.Kind != githistory.BlameReady:
		note = tx("这里看不了逐行作者")
	}
	if note != "" {
		ui.Text(c, note).FontSize(12.5).TextColor(t.TextMuted).Padding(8, 12)
		return
	}
	if d.buf.Modified() {
		ui.Text(c, tx("按保存前的内容显示")).FontSize(11.5).TextColor(pal.subtle).Padding(4, 12).Shrink(0)
	}
	lines := b.Lines
	d.lines.Key = func(i int) any { return i }
	s.fileList(c.Key("remote-blame"), &d.lines, len(lines), func(i int) {
		l := lines[i]
		who, id, when := tx("未提交的修改"), "", ""
		if !l.Uncommitted && l.CommitIndex >= 0 && l.CommitIndex < len(b.Commits) {
			cm := b.Commits[l.CommitIndex]
			who, id, when = cm.Author, cm.ShortOID, time.Unix(cm.AuthorTime, 0).Local().Format("2006-01-02")
		}
		text := ""
		if l.Line-1 < d.buf.LineCount() && !d.buf.Modified() {
			text = d.buf.Line(l.Line - 1)
		}
		r := ui.Row(c).Key("line").Height(20).Padding(0, 8).Gap(8).AlignItems(ui.Center)
		r.Children(func() {
			ui.Text(c, fmt.Sprint(l.Line)).FontSize(11).Font(pal.mono).TextColor(pal.subtle).Width(36).Shrink(0)
			ui.Text(c, who).FontSize(11.5).TextColor(t.TextMuted).Width(96).Shrink(0).SingleLine().Ellipsis("…").Tooltip(who + " " + when)
			ui.Text(c, id).FontSize(11).Font(pal.mono).TextColor(pal.link).Width(56).Shrink(0)
			ui.Text(c, text).FontSize(12).Font(pal.mono).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
		})
		if id != "" && r.Clicked() {
			s.remoteShowCommit(rv, b.Commits[l.CommitIndex].OID)
		}
	}).Grow(1).MinHeight(0).Padding(4, 0, paneInset)
}

// remoteShowHistory shows the commits of the workspace there.
func (s *Shell) remoteShowHistory(rv *remoteView) {
	rv.pane = paneHistory
	if rv.history == nil && !rv.histBusy {
		s.remoteMoreHistory(rv)
	}
}

func (s *Shell) remoteMoreHistory(rv *remoteView) {
	rv.histBusy, rv.histErr = true, ""
	opts := githistory.HistoryOptions{Filter: githistory.FilterHead, Limit: 50, Skip: len(rv.history)}
	s.treeCall(rv, mesh.MethodTreeRead, mesh.TreeRequest{Op: mesh.TreeHistory, History: &opts}, func(out *mesh.TreeResponse, err error) {
		rv.histBusy = false
		if err != nil {
			rv.histErr = remoteErr(err)
			return
		}
		if out.History == nil || out.History.HistoryResult == nil {
			rv.history = []githistory.Commit{}
			return
		}
		rv.history = append(rv.history, out.History.Items...)
		if rv.history == nil {
			rv.history = []githistory.Commit{}
		}
		rv.histMore = out.History.HasMore
	})
}

func (s *Shell) remoteHistoryView(c *ui.Context, pal *palette, rv *remoteView) {
	t := c.Theme()
	ui.Row(c).Height(paneHeadH).Shrink(0).Padding(0, 8).Gap(4).AlignItems(ui.Center).BorderWidth(0, 0, 1, 0).BorderColor(pal.hairline).Children(func() {
		if smallIconButton(c, pal, icBack, tx("返回")).Clicked() {
			rv.pane = paneTree
			if rv.doc != nil {
				rv.pane = paneFile
			}
		}
		ui.Text(c, tx("提交历史")).FontSize(12.5).FontWeight(600)
		ui.Spacer(c)
		if rv.histBusy {
			ui.Spinner(c).Size(12, 12)
		}
		barButton(c, pal, icReload, tx("刷新"), false, func() {
			rv.history = nil
			s.remoteMoreHistory(rv)
		})
	})
	if rv.histErr != "" {
		ui.Text(c, rv.histErr).FontSize(12.5).TextColor(t.Danger).Padding(8, 12)
	}
	if rv.history != nil && len(rv.history) == 0 && rv.histErr == "" {
		ui.Text(c, tx("还没有提交")).FontSize(12.5).TextColor(t.TextMuted).Padding(8, 12)
		return
	}
	items := rv.history
	n := len(items)
	if rv.histMore {
		n++
	}
	rv.histList.Key = func(i int) any {
		if i < len(items) {
			return items[i].ID
		}
		return "more"
	}
	s.fileList(c.Key("remote-history"), &rv.histList, n, func(i int) {
		if i == len(items) {
			if smallUsableButton(c, btnSecondary, tx("更早的提交"), !rv.histBusy).Key("more").Clicked() {
				s.remoteMoreHistory(rv)
			}
			return
		}
		it := items[i]
		r := ui.Column(c).Key("commit").Padding(4, 8).Gap(2).Radius(radL).Cursor(ui.CursorPointer).Label(it.Subject)
		if r.Hovered() {
			r.Background(pal.hover)
		}
		r.Children(func() {
			ui.Text(c, it.Subject).FontSize(12.5).SingleLine().Ellipsis("…")
			ui.Row(c).Gap(8).Children(func() {
				ui.Text(c, it.ShortID).FontSize(11).Font(pal.mono).TextColor(pal.link)
				ui.Text(c, it.Author).FontSize(11).TextColor(pal.subtle).SingleLine().Ellipsis("…").Shrink(1).MinWidth(0)
				if !it.Timestamp.IsZero() {
					ui.Text(c, when(it.Timestamp)).FontSize(11).TextColor(pal.subtle).Shrink(0)
				}
			})
		})
		if r.Clicked() {
			s.remoteShowCommit(rv, it.ID)
		}
	}).Grow(1).MinHeight(0).Padding(4, 4, paneInset)
}

// remoteShowCommit shows what the commit id changed.
func (s *Shell) remoteShowCommit(rv *remoteView, id string) {
	rv.pane = paneCommit
	if rv.commitOf == id && rv.commit != nil {
		return
	}
	rv.commitOf, rv.commit, rv.histErr, rv.open = id, nil, "", map[string]bool{}
	s.treeCall(rv, mesh.MethodTreeRead, mesh.TreeRequest{Op: mesh.TreeCommit, Query: id}, func(out *mesh.TreeResponse, err error) {
		if rv.commitOf != id {
			return
		}
		if err != nil {
			rv.histErr = remoteErr(err)
			return
		}
		rv.commit = out.Commit
	})
}

// maxDiffLines is how many lines of one file's change are shown.
const maxDiffLines = 2000

func (s *Shell) remoteCommitView(c *ui.Context, pal *palette, rv *remoteView) {
	t := c.Theme()
	ui.Row(c).Height(paneHeadH).Shrink(0).Padding(0, 8).Gap(4).AlignItems(ui.Center).BorderWidth(0, 0, 1, 0).BorderColor(pal.hairline).Children(func() {
		if smallIconButton(c, pal, icBack, tx("返回")).Clicked() {
			rv.pane = paneHistory
			if rv.history == nil && rv.doc != nil {
				rv.pane = paneFile
			}
		}
		title := tx("提交的改动")
		if rv.commit != nil {
			title = fmt.Sprintf(tx("提交 %s 的改动"), rv.commit.ShortOID)
		}
		ui.Text(c, title).FontSize(12.5).FontWeight(600).SingleLine().Ellipsis("…").Shrink(1).MinWidth(0)
	})
	cm := rv.commit
	switch {
	case rv.histErr != "":
		ui.Text(c, rv.histErr).FontSize(12.5).TextColor(t.Danger).Padding(8, 12)
		return
	case cm == nil:
		ui.Row(c).Padding(8, 12).Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Spinner(c).Size(12, 12)
			ui.Text(c, tx("正在读取改动")).FontSize(12.5).TextColor(t.TextMuted)
		})
		return
	case len(cm.Files) == 0:
		ui.Text(c, tx("这个提交没有改动文件")).FontSize(12.5).TextColor(t.TextMuted).Padding(8, 12)
		return
	}
	ui.Scroll(c).Key("remote-commit").Grow(1).MinHeight(0).Children(func() {
		ui.Column(c).Padding(4, 4, paneInset).Gap(2).Children(func() {
			for _, f := range cm.Files {
				f := f
				r := ui.Row(c).Key(f.Path).Height(28).Padding(0, 8).Gap(8).AlignItems(ui.Center).Radius(radL).Cursor(ui.CursorPointer).Label(f.Path)
				if r.Hovered() {
					r.Background(pal.hover)
				}
				r.Children(func() {
					fileTypeIcon(c, pal, f.Path, 14)
					ui.Text(c, f.Path).FontSize(12.5).SingleLine().Ellipsis("…").Grow(1).MinWidth(0).Tooltip(f.Path)
					ui.Text(c, fmt.Sprintf("+%d", f.Added)).FontSize(11).TextColor(pal.done).Shrink(0)
					ui.Text(c, fmt.Sprintf("-%d", f.Removed)).FontSize(11).TextColor(t.Danger).Shrink(0)
				})
				if r.Clicked() {
					rv.open[f.Path] = !rv.open[f.Path]
				}
				if !rv.open[f.Path] {
					continue
				}
				switch {
				case f.Binary:
					ui.Text(c, tx("二进制文件")).Key(f.Path+":note").FontSize(12).TextColor(t.TextMuted).Padding(4, 12)
					continue
				case f.TooBig || f.Text == "":
					ui.Text(c, tx("改动太大，这里不显示")).Key(f.Path+":note").FontSize(12).TextColor(t.TextMuted).Padding(4, 12)
					continue
				}
				ui.Column(c).Key(f.Path+":lines").Padding(4, 8).Children(func() {
					lines := strings.Split(strings.TrimRight(f.Text, "\n"), "\n")
					for i, l := range lines {
						if i == maxDiffLines {
							ui.Text(c, tx("后面还有，太长不显示")).FontSize(11.5).TextColor(pal.subtle)
							break
						}
						line := ui.Text(c, l).Key(i).FontSize(11.5).Font(pal.mono).SingleLine().Ellipsis("…")
						switch {
						case strings.HasPrefix(l, "+") && !strings.HasPrefix(l, "+++"):
							line.TextColor(pal.done)
						case strings.HasPrefix(l, "-") && !strings.HasPrefix(l, "---"):
							line.TextColor(t.Danger)
						case strings.HasPrefix(l, "@@"):
							line.TextColor(pal.link)
						}
					}
				})
			}
		})
	})
}

func (s *Shell) remoteSearchView(c *ui.Context, pal *palette, v *wsView, rv *remoteView) {
	t := c.Theme()
	ui.Column(c).Key("remote-search").Shrink(0).Padding(8, 8).Gap(4).BorderWidth(0, 0, 1, 0).BorderColor(pal.hairline).Children(func() {
		in := textField(c, pal, &rv.query, btnM, true).Placeholder(tx("搜索文件内容")).Label(tx("搜索文件内容"))
		if rv.focus {
			rv.focus = false
			in.Focus().SetTextSelection(0, len([]rune(rv.query)))
		}
		if in.Shortcut(0, ui.KeyEscape) {
			rv.pane = paneTree
		}
		if in.Submitted() && strings.TrimSpace(rv.query) != "" {
			s.remoteSearch(rv)
		}
		switch {
		case rv.searching:
			ui.Row(c).Gap(8).AlignItems(ui.Center).Height(20).Children(func() {
				ui.Spinner(c).Size(12, 12)
				ui.Text(c, tx("正在搜索")).FontSize(12).TextColor(t.TextMuted)
			})
		case rv.searchErr != "":
			ui.Text(c, rv.searchErr).FontSize(12).TextColor(t.Danger)
		case rv.found != nil:
			text := fmt.Sprintf(tx("%d 处，在 %d 个文件里"), rv.found.Total, len(rv.found.Files))
			if rv.found.Truncated {
				text += tx("（太多了，只列出一部分）")
			}
			ui.Text(c, text).FontSize(12).TextColor(t.TextMuted)
		default:
			ui.Text(c, tx("按回车开始搜索")).FontSize(12).TextColor(t.TextMuted)
		}
	})
	if rv.found == nil {
		return
	}
	type hit struct {
		path string
		m    fileops.SearchMatch
		head bool
	}
	var hits []hit
	for _, f := range rv.found.Files {
		hits = append(hits, hit{path: f.RelPath, head: true})
		for _, m := range f.Matches {
			hits = append(hits, hit{path: f.RelPath, m: m})
		}
	}
	rv.hits.Key = func(i int) any { return fmt.Sprintf("%s\x00%d\x00%d", hits[i].path, hits[i].m.Line, hits[i].m.Column) }
	s.fileList(c.Key("remote-hits"), &rv.hits, len(hits), func(i int) {
		h := hits[i]
		r := ui.Row(c).Key("hit").Height(24).Padding(0, 8).Gap(8).AlignItems(ui.Center).Radius(radL).Cursor(ui.CursorPointer)
		if r.Hovered() {
			r.Background(pal.hover)
		}
		r.Children(func() {
			if h.head {
				fileTypeIcon(c, pal, h.path, 14)
				ui.Text(c, h.path).FontSize(12.5).FontWeight(600).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
				return
			}
			ui.Text(c, fmt.Sprint(h.m.Line)).FontSize(11).Font(pal.mono).TextColor(pal.subtle).Width(36).Shrink(0)
			ui.Text(c, h.m.Before+h.m.Text+h.m.After).FontSize(12).Font(pal.mono).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
		})
		if r.Clicked() {
			s.remoteOpen(rv, h.path, h.m.Line)
		}
	}).Grow(1).MinHeight(0).Padding(4, 4, paneInset)
}

func (s *Shell) remoteSearch(rv *remoteView) {
	rv.gen++
	gen := rv.gen
	rv.searching, rv.searchErr = true, ""
	opts := fileops.SearchOptions{Query: rv.query, MaxResults: 2000}
	s.treeCall(rv, mesh.MethodTreeRead, mesh.TreeRequest{Op: mesh.TreeSearch, Search: &opts}, func(out *mesh.TreeResponse, err error) {
		if rv.gen != gen {
			return
		}
		rv.searching = false
		if err != nil {
			rv.searchErr, rv.found = remoteErr(err), nil
			return
		}
		rv.found = out.Search
		rv.hits.ScrollTo(0, ui.Start)
	})
}

// openRemoteSearch shows the search of the device's files in the column.
func (s *Shell) openRemoteSearch(v *wsView) {
	if why := s.remoteFilesWhy(v); why != "" {
		s.notice = why
		return
	}
	s.showRemoteColumn(v)
	rv := s.remoteViewOf(v, v.tasks[v.current])
	rv.pane, rv.focus = paneSearch, true
}

// showRemoteColumn opens the files column of v.
func (s *Shell) showRemoteColumn(v *wsView) {
	s.diff = nil
	s.page = pageWS + v.ws.ID
	was := s.browsing(v)
	if st := s.sideOf(v); st != nil {
		st.folded, st.treeOn = false, true
		st.float = st.narrow
	}
	s.sideChanged(v, was)
}

// openRemoteQuick is Quick Open over the files of the device.
func (s *Shell) openRemoteQuick(v *wsView) {
	if why := s.remoteFilesWhy(v); why != "" {
		s.notice = why
		return
	}
	s.stopQuick()
	was := s.files.quick
	q := &s.files.quick
	*q = quickState{open: true, ws: v.ws.ID, seq: was.seq + 1, remote: true}
	if was.remote && was.ws == q.ws {
		q.files, q.cut = was.files, was.cut
	}
	rv := s.remoteViewOf(v, v.tasks[v.current])
	seq := q.seq
	s.treeCall(rv, mesh.MethodTreeRead, mesh.TreeRequest{Op: mesh.TreeFiles}, func(out *mesh.TreeResponse, err error) {
		if !q.open || !q.remote || q.seq < seq || q.listed {
			return
		}
		q.listed = true
		if err != nil {
			q.err = remoteErr(err)
			return
		}
		q.files, q.cut = out.Files, out.Cut
		s.matchQuick()
	})
	s.matchQuick()
}

// pickRemoteQuick opens what Quick Open picked among the device's files.
func (s *Shell) pickRemoteQuick(v *wsView, rel string, line int) {
	s.showRemoteColumn(v)
	s.remoteOpen(s.remoteViewOf(v, v.tasks[v.current]), rel, line)
}

// openRemoteLink opens a file of the device named by its path there, from a
// link in a conversation. It reports whether the path was the device's.
func (s *Shell) openRemoteLink(ws, p string, line int) bool {
	opened := false
	s.now(func() {
		if !s.elsewhere() {
			return
		}
		opened = true
		v := s.views[ws]
		if v == nil {
			return
		}
		if why := s.remoteFilesWhy(v); why != "" {
			s.notice = why
			return
		}
		rel, ok := remoteRel(s.filesDir(v), p)
		if !ok {
			s.notice = tx("这个文件不在工作区里，要到那台设备上打开")
			return
		}
		s.pickRemoteQuick(v, rel, line)
	})
	return opened
}

// remoteRel is p from dir with slashes; both are paths of the other device,
// which may name them either way.
func remoteRel(dir, p string) (string, bool) {
	norm := func(s string) string { return strings.TrimRight(strings.ReplaceAll(s, "\\", "/"), "/") }
	d, f := norm(dir), norm(p)
	if d == "" || !strings.HasPrefix(f, d+"/") {
		return "", false
	}
	rel := strings.TrimPrefix(f, d+"/")
	for _, part := range strings.Split(rel, "/") {
		if part == "" || part == "." || part == ".." {
			return "", false
		}
	}
	return rel, true
}
