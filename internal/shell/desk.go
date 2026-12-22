package shell

import (
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"github.com/egoist/mygo/ui"
	tabs "github.com/yiyiSmallti/precinct-alcove/internal/core/tablayout"
)

// workspaceDesk belongs to the workspace view, including when switching devices.
// Edits from a tab strip are committed after traversal so that a dragged native
// control cannot be mounted in two places in the same frame.
type workspaceDesk struct {
	cycle                    []string
	cycleAt                  int
	layout                   *tabs.Layout
	loaded, dirty, secondary bool
	path                     string
	pending                  func()
	rename, name, reveal     string
	lines                    map[string]int // where to open a file's page, by key
	lastGroup                int
	lastKey                  string
	transfer                 bool
	pages                    map[string]*deskPage
	windows                  map[string]*deskWindow
	returnURLs               map[string]string
	glance                   string // the key of the file page the next one clicked replaces
}

func deskTask(id string) tabs.Tab { return tabs.Tab{Kind: tabs.Task, TaskID: id} }

func (d *workspaceDesk) selected() *tabs.Tab {
	if d.layout == nil {
		return nil
	}
	return d.layout.Group(d.layout.Focus).Selected()
}

func (d *workspaceDesk) taskVisible() bool {
	t := d.selected()
	return d.layout == nil || t != nil && t.Kind == tabs.Task
}

// Only the focused task may inherit a request with no known session.
func (d *workspaceDesk) acceptsUnowned(id string) bool {
	if d.layout == nil {
		return true
	}
	t := d.selected()
	return !d.secondary && t != nil && t.Kind == tabs.Task && t.TaskID == id
}

func (d *workspaceDesk) browserVisible() bool {
	l := d.layout
	if l == nil {
		return false
	}
	visible := false
	l.Root.Leaves(func(n *tabs.Node) {
		if t := n.Selected(); t != nil && t.Kind == tabs.Browser && (!l.Zoom || l.Focus == n.ID) {
			visible = true
		}
	})
	return visible
}

func (d *workspaceDesk) load(s *Shell, v *wsView) {
	if d.loaded {
		return
	}
	d.loaded = true
	if s.App == nil || s.App.Layout.Root == "" {
		return
	}
	d.path = tabs.Path(s.App.Layout.Root, s.remote.activeID+"\x00"+v.ws.ID)
	l, err := s.loadDesk(d.path)
	if err != nil {
		s.notice = tx("无法恢复分屏：") + describe(err)
		d.path = ""
		return
	}
	if l == nil {
		return
	}
	d.layout = l
	if v.current != "" {
		d.openTask(v, v.current)
	} else {
		d.sync(v)
	}
}

func (d *workspaceDesk) sync(v *wsView) {
	if d.layout == nil {
		return
	}
	g := d.layout.Group(d.layout.Focus)
	if d.lastGroup != g.ID || d.lastKey != g.Active {
		d.transfer = true
		d.lastGroup, d.lastKey = g.ID, g.Active
	}
	if t := d.selected(); t != nil {
		v.current = t.TaskID
		d.reveal = t.Key()
	} else {
		v.current = ""
	}
}

func (d *workspaceDesk) flush(s *Shell, v *wsView) {
	if !d.dirty {
		return
	}
	d.dirty = false
	d.sync(v)
	if tk := v.tasks[v.current]; tk != nil && tk.meta.Unread && d.taskVisible() && s.views[v.ws.ID] == v && s.page == pageWS+v.ws.ID {
		s.setTaskUnread(v, tk, false)
	}
	if d.path != "" {
		s.saveDesk(d.path, d.snapshot())
	}
}

func (d *workspaceDesk) edit(fn func()) {
	d.pending = fn
}

func (d *workspaceDesk) openTask(v *wsView, id string) {
	l := d.layout
	if l == nil {
		return
	}
	t := deskTask(id)
	if w := d.windows[t.Key()]; w != nil {
		w.focus()
		d.sync(v)
		return
	}
	l.Open(l.Group(l.Focus), t)
	d.dirty = true
}

func (s *Shell) deskNavigate(v *wsView, id string) {
	d := &v.desk
	d.load(s, v)
	d.openTask(v, id)
}

func (s *Shell) deskStart(v *wsView, e tabs.Edge) {
	d := &v.desk
	d.load(s, v)
	if d.layout == nil {
		d.layout = tabs.New(deskTask(v.current))
	}
	if e != tabs.Center {
		d.layout.Split(d.layout.Group(d.layout.Focus), e)
	}
	d.dirty = true
	d.flush(s, v)
}

var deskStarts = []struct {
	title string
	edge  tabs.Edge
}{
	{"启用主区标签", tabs.Center}, {"左右分屏", tabs.Right}, {"上下分屏", tabs.Down},
}

func deskStartTitle(edge tabs.Edge) string {
	switch edge {
	case tabs.Center:
		return tx("启用主区标签")
	case tabs.Right:
		return tx("左右分屏")
	case tabs.Down:
		return tx("上下分屏")
	}
	return ""
}

func (s *Shell) deskEntry(m *ui.Menu, v *wsView) {
	if v.desk.layout != nil {
		return
	}
	for _, item := range deskStarts {
		if m.Item(deskStartTitle(item.edge)).Chosen() {
			s.deskStart(v, item.edge)
		}
	}
	m.Separator()
}

func (s *Shell) deskCommands(v *wsView, add func(command)) {
	for _, item := range deskStarts {
		if item.edge == tabs.Center && v.desk.layout != nil {
			continue
		}
		add(command{key: "desk-" + string(item.edge), title: deskStartTitle(item.edge), icon: icPanel, alias: tx("分屏 标签"), run: func() { s.deskStart(v, item.edge) }})
	}
}

func (s *Shell) deskShortcut(c *ui.Context) bool {
	if s.diff != nil || s.gitReview != nil && !s.isRemote() || s.gitHistory != nil || s.palette.open || !strings.HasPrefix(s.page, pageWS) {
		return false
	}
	v := s.pageView()
	if v == nil {
		return false
	}
	d := &v.desk
	l := d.layout
	if l == nil || d.rename != "" {
		return false
	}
	if c.Modifiers()&ui.Ctrl == 0 {
		d.cycle = nil
	}
	switch {
	case c.Shortcut(ui.Cmd|ui.Shift, ui.KeyT):
		l.Reopen()
	case c.Shortcut(ui.Ctrl, ui.KeyTab):
		d.cycleTabs(1, s.deviceSettings().Interface.TabsInOrder)
	case c.Shortcut(ui.Ctrl|ui.Shift, ui.KeyTab):
		d.cycleTabs(-1, s.deviceSettings().Interface.TabsInOrder)
	default:
		return false
	}
	d.dirty = true
	d.flush(s, v)
	return true
}

func (s *Shell) drawDesk(c *ui.Context, pal *palette, v *wsView) bool {
	d := &v.desk
	d.load(s, v)
	l := d.layout
	if l == nil {
		return false
	}
	was := d.browserVisible()
	// A task may have been removed by another device, or a new session
	// selected by a runtime callback instead of the sidebar.
	var stale []string
	l.Root.Leaves(func(n *tabs.Node) {
		if n.Owner != "" && v.tasks[n.Owner] == nil {
			n.Owner = ""
			d.dirty = true
		}
		for _, t := range n.Tabs {
			if t.TaskID != "" && v.tasks[t.TaskID] == nil {
				stale = append(stale, t.Key())
			}
		}
	})
	for _, k := range stale {
		l.Close(k, false)
		d.release(k)
		d.dirty = true
	}
	l.Closed = slices.DeleteFunc(l.Closed, func(t tabs.ClosedTab) bool { return t.Tab.TaskID != "" && v.tasks[t.Tab.TaskID] == nil })
	if !d.dirty {
		expected := ""
		if t := d.selected(); t != nil {
			expected = t.TaskID
		}
		if expected != v.current {
			d.openTask(v, v.current)
		}
	}
	d.flush(s, v)
	root := l.Root
	if l.Zoom {
		root = l.Group(l.Focus)
	}
	s.deskNode(c, pal, v, root, 1, barHeight(c))
	d.transfer = false
	if fn := d.pending; fn != nil {
		d.pending = nil
		fn()
		d.dirty = true
		c.AnimationFrame()
	}
	d.flush(s, v)
	if was != d.browserVisible() {
		s.paneChanged(v.ws.ID)
	}
	return true
}

func deskDir(v *wsView, owner string) string {
	if t := v.tasks[owner]; t != nil {
		return taskDir(v, t)
	}
	return v.ws.Dir
}

// deskTree is where a split's file tree is: its group, and the task whose
// files it shows.
type deskTree struct {
	group int
	owner string
}

// openTreeFile opens a file chosen in the tree at, beside it, at a line from 1
// unless it is 0. It reports false where there is no such split.
func (d *workspaceDesk) openTreeFile(v *wsView, at *deskTree, path string, line int) bool {
	if at == nil || d.layout == nil {
		return false
	}
	n := d.layout.Group(at.group)
	if n == nil {
		return false
	}
	rel, err := filepath.Rel(deskDir(v, at.owner), path)
	if err != nil || !filepath.IsLocal(rel) {
		return false
	}
	t := tabs.Tab{Kind: tabs.File, TaskID: at.owner, Resource: rel}
	if line > 0 {
		if d.lines == nil {
			d.lines = map[string]int{}
		}
		d.lines[t.Key()] = line
		d.release(t.Key()) // its page is loaded at the line
	}
	if w := d.windows[t.Key()]; w != nil {
		w.focus()
		return true
	}
	d.edit(func() { d.layout.Open(n, t) })
	return true
}

// pathMoved has the pages of an item in the splits and their windows follow it.
func (d *workspaceDesk) pathMoved(v *wsView, follow func(string) (string, bool)) {
	if d.layout == nil {
		return
	}
	renamed := map[string]string{}
	move := func(t *tabs.Tab) {
		if t.Kind != tabs.File {
			return
		}
		dir := deskDir(v, t.TaskID)
		p, ok := follow(filepath.Join(dir, t.Resource))
		if !ok {
			return
		}
		rel, err := filepath.Rel(dir, p)
		if err != nil || !filepath.IsLocal(rel) {
			return
		}
		was := t.Key()
		t.Resource = rel
		renamed[was] = t.Key()
		d.release(was)
	}
	d.layout.Root.Leaves(func(n *tabs.Node) {
		for i := range n.Tabs {
			move(&n.Tabs[i])
		}
		if k, ok := renamed[n.Active]; ok {
			n.Active = k
		}
	})
	for i := range d.layout.Closed {
		move(&d.layout.Closed[i].Tab)
	}
	for i, k := range d.layout.Recent {
		if now, ok := renamed[k]; ok {
			d.layout.Recent[i] = now
		}
	}
	for _, w := range d.windows {
		move(&w.tab)
	}
	for was, now := range renamed {
		if w := d.windows[was]; w != nil {
			delete(d.windows, was)
			d.windows[now] = w
		}
	}
	d.dirty = d.dirty || len(renamed) > 0
}

// pathGone closes the pages of an item that is not there any more.
func (d *workspaceDesk) pathGone(v *wsView, path string) {
	if d.layout == nil {
		return
	}
	var gone []string
	d.layout.Root.Leaves(func(n *tabs.Node) {
		for _, t := range n.Tabs {
			if t.Kind == tabs.File && pathWithin(filepath.Join(deskDir(v, t.TaskID), t.Resource), path) {
				gone = append(gone, t.Key())
			}
		}
	})
	for _, k := range gone {
		d.layout.Close(k, false)
		d.release(k)
		d.dirty = true
	}
}

type deskDrag struct {
	tab  tabs.Tab
	side *sideState
	id   string
}

func (s *Shell) deskSource(e ui.Element, v *wsView, tk *taskView, st *sideState, t sideTab) {
	var owner string
	if tk != nil {
		owner = tk.meta.ID
	}
	tab := tabs.Tab{TaskID: owner}
	switch t.kind {
	case tabTerminal:
		tab = deskTerminal(v, t.task)
	case tabBrowser:
		tab = tabs.Tab{Kind: tabs.Browser, Resource: t.id}
	case tabChanges:
		tab.Kind = tabs.Changes
	case tabFile:
		if fp := st.preview(t.id); fp != nil && (fp.edit != nil || fp.plugin || fp.starting) {
			return
		}
		rel, err := filepath.Rel(deskDir(v, owner), t.path)
		if err != nil || !filepath.IsLocal(rel) || s.isRemote() && !s.showsHost() {
			return
		}
		tab.Kind, tab.Resource = tabs.File, rel
	default:
		return
	}
	drag := deskDrag{tab, st, t.id}
	if v.desk.layout != nil {
		e.Drag(drag)
	}
	e.ContextMenu(func(m *ui.Menu) {
		for _, a := range []struct {
			name string
			edge tabs.Edge
		}{{"移至主区标签", tabs.Center}, {"移至右侧分栏", tabs.Right}, {"移至下方分栏", tabs.Down}} {
			if m.Item(tx(a.name)).Chosen() {
				d := &v.desk
				starting := d.layout == nil
				if starting {
					s.deskStart(v, tabs.Center)
				}
				n := d.layout.Group(d.layout.Focus)
				d.drop(n, len(n.Tabs), a.edge, drag)
				if starting && d.pending != nil {
					// In the default layout no tree traversal is waiting to commit this.
					cmt := d.pending
					d.pending = nil
					cmt()
					d.dirty = true
					d.flush(s, v)
				}
			}
		}
	})
}

func (d *workspaceDesk) drop(n *tabs.Node, at int, e tabs.Edge, drag deskDrag) {
	d.edit(func() {
		l := d.layout
		k := drag.tab.Key()
		if drag.side != nil {
			if fp := drag.side.preview(drag.id); fp != nil && fp.edit != nil {
				return
			}
			if w := d.windows[k]; w != nil {
				w.focus()
				return
			}
			drag.side.closeTab(drag.id)
			if drag.side.front() == nil {
				drag.side.hide()
			}
			if g, _ := l.Find(k); g == nil {
				l.Open(n, drag.tab)
			}
		}
		l.Move(k, n, at, e)
	})
}

func (s *Shell) deskTitle(v *wsView, t tabs.Tab) string {
	if t.Name != "" {
		return t.Name
	}
	switch t.Kind {
	case tabs.Tree:
		return tx("文件")
	case tabs.File:
		return filepath.Base(t.Resource)
	case tabs.Changes:
		return tx("改动")
	case tabs.Browser:
		if b := s.webTabOf(v.ws.ID, t.Resource); b != nil && b.name() != "" {
			return b.name()
		}
		return tx("浏览器")
	}
	if tk := v.tasks[t.TaskID]; tk != nil {
		if t.Kind == tabs.Terminal {
			return fmt.Sprintf(tx("终端 · %s"), taskTitle(tk))
		}
		return taskTitle(tk)
	}
	return tx("新任务")
}

func deskKey(id int) string { return fmt.Sprintf("desk-%d", id) }

// cycleTabs goes to the next tab by last use, or as the tabs stand.
func (d *workspaceDesk) cycleTabs(step int, inOrder bool) {
	if !inOrder {
		d.cycleRecent(step)
		return
	}
	var keys []string
	groups := map[string]*tabs.Node{}
	at, l := 0, d.layout
	l.Root.Leaves(func(n *tabs.Node) {
		for _, t := range n.Tabs {
			k := t.Key()
			if n.ID == l.Focus && n.Active == k {
				at = len(keys)
			}
			keys, groups[k] = append(keys, k), n
		}
	})
	if len(keys) < 2 {
		return
	}
	k := keys[(at+step+len(keys))%len(keys)]
	l.Select(groups[k], k)
}

// Freeze the order for the duration of a held Ctrl key. Otherwise selecting
// the second entry moves it to the front and repeated Tab only toggles two.
func (d *workspaceDesk) cycleRecent(step int) {
	l := d.layout
	if len(l.Recent) < 2 {
		return
	}
	if len(d.cycle) != len(l.Recent) || d.cycle[d.cycleAt] != l.Recent[0] {
		d.cycle = slices.Clone(l.Recent)
		d.cycleAt = 0
	}
	d.cycleAt = (d.cycleAt + step + len(d.cycle)) % len(d.cycle)
	key := d.cycle[d.cycleAt]
	g, _ := l.Find(key)
	l.Select(g, key)
}
