package shell

import (
	"fmt"
	"path/filepath"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/fileops"
	tabs "github.com/yiyiSmallti/precinct-alcove/internal/core/tablayout"
	"github.com/yiyiSmallti/precinct-alcove/internal/termsess"
)

// deskNode is one pane of the split page, or two with a line between them.
// barH is the height of its tabs' line: the title bar's for the panes at the
// window's top, on one line with the window's own buttons, else a pane
// head's.
func (s *Shell) deskNode(c *ui.Context, pal *palette, v *wsView, n *tabs.Node, weight, barH float32) {
	if n.First == nil {
		s.deskGroup(c, pal, v, n, weight, barH)
		return
	}
	box := ui.Row(c)
	if n.Vertical {
		box.Column()
	}
	box.AlignItems(ui.Stretch).Grow(weight).Basis(0).MinWidth(0).MinHeight(0).Clip().Children(func() {
		s.deskNode(c, pal, v, n.First, n.Ratio, barH)
		// The line between the two is one point wide, so the lines across
		// them meet it on both sides; what drags it lies over it, wider.
		line := ui.Box(c).Shrink(0).Background(pal.hairline)
		if n.Vertical {
			line.Height(1)
			s.deskNode(c, pal, v, n.Second, 1-n.Ratio, paneHeadH)
		} else {
			line.Width(1)
			s.deskNode(c, pal, v, n.Second, 1-n.Ratio, barH)
		}
		r := box.LayoutBounds()
		size := r.W
		edge := ui.Box(c).Absolute().Label(tx("拖动调整分栏，双击均分"))
		if n.Vertical {
			size = r.H
			edge.Left(0).Right(0).TopPercent(n.Ratio*100).Margin(-(sideEdgeW-1)/2, 0, 0).Height(sideEdgeW).Cursor(ui.CursorResizeNS)
		} else {
			edge.Top(0).Bottom(0).LeftPercent(n.Ratio*100).Margin(0, 0, 0, -(sideEdgeW-1)/2).Width(sideEdgeW).Cursor(ui.CursorResizeEW)
		}
		if edge.Hovered() || edge.Dragging() {
			edge.Background(pal.selected)
		}
		if dx, dy, ok := edge.Dragged(); ok && size > 1 {
			if n.Vertical {
				dx = dy
			}
			n.Resize(n.Ratio + dx/(size-1))
		}
		if _, _, ok := edge.DragEnded(); ok {
			v.desk.dirty = true
		}
		if edge.DoubleClicked() {
			n.Ratio = .5
			v.desk.dirty = true
			c.AnimationFrame()
		}
	})
}

func (s *Shell) deskGroup(c *ui.Context, pal *palette, v *wsView, n *tabs.Node, weight, barH float32) {
	d := &v.desk
	l := d.layout
	col := ui.Column(c).Key(deskKey(n.ID)).Grow(weight).Basis(0).MinHeight(0).MinWidth(0).Clip()
	col.Children(func() {
		bar := ui.Row(c).Height(barH).Shrink(0).Padding(0, 4, 0, max(4, pal.takeHeadRoom())).Gap(4).AlignItems(ui.Center).BorderWidth(0, 0, 1, 0).BorderColor(pal.hairline)
		if l.Focus == n.ID {
			bar.BorderColor(c.Theme().Accent)
		}
		if _, ok := ui.DragOver[deskDrag](bar); ok {
			bar.Background(pal.hover)
		}
		if drag, ok := ui.Drop[deskDrag](bar); ok {
			d.drop(n, len(n.Tabs), tabs.Center, drag)
		}
		bar.Children(func() {
			ui.ScrollHorizontal(c).Grow(1).Shrink(1).MinWidth(0).Children(func() {
				ui.Row(c).Height(barH - 1).AlignItems(ui.Center).Gap(4).Children(func() {
					for i, t := range n.Tabs {
						s.deskCell(c, pal, v, n, i, t)
					}
				})
			})
			iconButton(c, pal, icPlus, tx("新建标签"), false).Menu(func(m *ui.Menu) { s.deskAdd(m, v, n) })
			iconButton(c, pal, icMore, tx("分屏与标签"), false).Menu(func(m *ui.Menu) {
				if t := n.Selected(); t != nil {
					s.deskTabMenu(m, v, n, *t)
					m.Separator()
				}
				s.deskGroupMenu(m, v, n)
			})
		})
		body := ui.Column(c).Key("body:" + n.Active).Grow(1).MinHeight(0).MinWidth(0).Clip()
		// Keep pointer-selected controls (including selection/caret) intact.
		// Programmatic selection must also move native keyboard focus. Focus the
		// body first so a tab without a composer cannot leave the old one live.
		take := d.transfer && n.ID == l.Focus && !body.FocusWithin()
		if take {
			body.Focus()
		} else if !d.transfer && body.FocusWithin() && n.ID != l.Focus && d.pending == nil {
			d.edit(func() { l.Select(n, n.Active) })
		}
		target := func(drag deskDrag) tabs.Edge {
			x, y, _ := body.PointerPosition()
			r := body.LayoutBounds()
			src, _ := l.Find(drag.tab.Key())
			return tabs.DropEdge(x, y, r.W, r.H, src == n)
		}
		if drag, ok := ui.DragOver[deskDrag](body); ok {
			body.BorderColor(c.Theme().Accent)
			switch target(drag) {
			case tabs.Left:
				body.BorderWidth(0, 0, 0, 4)
			case tabs.Right:
				body.BorderWidth(0, 4, 0, 0)
			case tabs.Up:
				body.BorderWidth(4, 0, 0, 0)
			case tabs.Down:
				body.BorderWidth(0, 0, 4, 0)
			default:
				body.BorderWidth(2)
			}
		}
		if drag, ok := ui.Drop[deskDrag](body); ok {
			d.drop(n, len(n.Tabs), target(drag), drag)
		}
		body.Children(func() {
			if t := n.Selected(); t != nil {
				prev := s.deskWidth
				s.deskWidth = max(1, body.LayoutBounds().W)
				if take && t.Kind == tabs.Task {
					input := &v.draft
					if tk := v.tasks[t.TaskID]; tk != nil {
						input = &tk.input
					}
					refocusInput = input
					defer func() {
						if refocusInput == input {
							refocusInput = nil
						}
					}()
				}
				s.deskContent(c, pal, v, n, *t)
				s.deskWidth = prev
				return
			}
			ui.Column(c).Grow(1).AlignItems(ui.Center).Justify(ui.Center).Gap(8).Children(func() {
				ui.Text(c, tx("拖入标签，或在这里打开")).FontSize(13).TextColor(pal.subtle)
				smallButton(c, btnSecondary, tx("打开标签")).Menu(func(m *ui.Menu) { s.deskAdd(m, v, n) })
				if n != l.Root && smallButton(c, btnGhost, tx("关闭分栏")).Clicked() {
					d.edit(func() { l.Collapse(n) })
				}
			})
		})
	})
}

func (s *Shell) deskCell(c *ui.Context, pal *palette, v *wsView, n *tabs.Node, i int, t tabs.Tab) {
	d := &v.desk
	l := d.layout
	k := t.Key()
	title := s.deskTitle(v, t)
	if d.rename == k {
		in := textField(c, pal, &d.name, btnS, true).Width(152).AutoFocus().Label(tx("标签名称"))
		if in.Submitted() || smallButton(c, btnGhost, tx("保存")).Clicked() {
			n.Tabs[i].Name = strings.TrimSpace(d.name)
			d.rename = ""
			d.dirty = true
		} else if in.Shortcut(0, ui.KeyEscape) || smallIconButton(c, pal, icClose, tx("取消改名")).Clicked() {
			d.rename = ""
		}
		return
	}
	cell := segmentCell(c, pal, "main:"+k, title, n.Active == k).Tooltip(title).Padding(0, 4, 0, 8).Drag(deskDrag{tab: t})
	if d.reveal == k {
		cell.ScrollIntoView()
		d.reveal = ""
	}
	x, _, _ := cell.PointerPosition()
	after := x > cell.LayoutBounds().W/2
	if _, ok := ui.DragOver[deskDrag](cell); ok {
		if after {
			cell.BorderWidth(0, 2, 0, 0)
		} else {
			cell.BorderWidth(0, 0, 0, 2)
		}
		cell.BorderColor(c.Theme().Accent)
	}
	if drag, ok := ui.Drop[deskDrag](cell); ok {
		at := i
		if after {
			at++
		}
		d.drop(n, at, tabs.Center, drag)
	}
	closed := false
	cell.Children(func() {
		colors := []ui.Color{pal.subtle, pal.running, pal.done, pal.waiting, c.Theme().Danger}
		if t.Color > 0 && t.Color < len(colors) {
			ui.Box(c).Size(4, 16).Background(colors[t.Color]).Shrink(0)
		}
		icon := icCompose
		switch t.Kind {
		case tabs.File:
			icon = icFile
		case tabs.Tree:
			icon = icFolder
		case tabs.Changes:
			icon = tabIcon(tabChanges)
		case tabs.Browser:
			icon = tabIcon(tabBrowser)
		case tabs.Terminal:
			icon = icTerminal
		case tabs.Task:
			if v.tasks[t.TaskID].isTerminal() {
				icon = icTerminal
			}
		}
		segmentIcon(c, icon, n.Active == k)
		if t.Pinned {
			ui.Icon(c, icPin).Size(12, 12).TextColor(pal.subtle).Shrink(0).Label(tx("已固定"))
		}
		segmentText(c, title, n.Active == k).SingleLine().MaxWidth(152).Ellipsis("…")
		closed = smallIconButton(c, pal, icClose, fmt.Sprintf(tx("关闭标签「%s」"), title)).Clicked()
	})
	cell.ContextMenu(func(m *ui.Menu) { s.deskTabMenu(m, v, n, t); m.Separator(); s.deskGroupMenu(m, v, n) })
	switch {
	case closed:
		s.askCloseDeskTab(v, t)
	case cell.DoubleClicked():
		d.rename, d.name = k, title
	case cell.Clicked():
		d.edit(func() { l.Select(n, k) })
	}
}

func (s *Shell) closeDeskTab(v *wsView, k string) {
	d := &v.desk
	g, i := d.layout.Find(k)
	if g == nil {
		return
	}
	s.retireDeskBrowser(v, g.Tabs[i], true)
	d.layout.Close(k, true)
	d.release(k)
}

func (s *Shell) deskTabMenu(m *ui.Menu, v *wsView, n *tabs.Node, t tabs.Tab) {
	d := &v.desk
	l := d.layout
	k := t.Key()
	if m.Item(tx("重命名标签")).Chosen() {
		d.rename, d.name = k, s.deskTitle(v, t)
	}
	pin := tx("固定标签")
	if t.Pinned {
		pin = tx("取消固定")
	}
	if m.Item(pin).Chosen() {
		d.edit(func() {
			if g, j := l.Find(k); g != nil {
				g.Tabs[j].Pinned = !t.Pinned
			}
		})
	}
	m.Submenu(tx("标签颜色"), func(m *ui.Menu) {
		for i, name := range []string{"默认", "蓝色", "绿色", "黄色", "红色"} {
			if m.Item(tx(name)).Radio(i == t.Color).Chosen() {
				d.edit(func() { g, j := l.Find(k); g.Tabs[j].Color = i })
			}
		}
	})
	if n != l.Root {
		m.Submenu(tx("移到分栏"), func(m *ui.Menu) {
			l.Root.Leaves(func(g *tabs.Node) {
				if g == n {
					return
				}
				title := tx("空白")
				if t := g.Selected(); t != nil {
					title = s.deskTitle(v, *t)
				}
				if m.Item(fmt.Sprintf("%d · %s", g.ID, title)).Chosen() {
					d.drop(g, len(g.Tabs), tabs.Center, deskDrag{tab: t})
				}
			})
		})
	}
	if s.canDetach(v, t) && m.Item(tx("移到新窗口")).Chosen() {
		d.edit(func() { s.detachDesk(v, n, t) })
	}
	if m.Item(tx("关闭标签")).Chosen() {
		s.askCloseDeskTab(v, t)
	}
}

func (s *Shell) deskGroupMenu(m *ui.Menu, v *wsView, n *tabs.Node) {
	d := &v.desk
	l := d.layout
	for _, a := range deskStarts[1:] {
		if m.Item(deskStartTitle(a.edge)).Chosen() {
			d.edit(func() { l.Split(n, a.edge) })
		}
	}
	if n != l.Root {
		if m.Item(tx("均分所有分栏")).Chosen() {
			d.edit(l.Root.Equalize)
		}
		label := tx("放大分栏")
		if l.Zoom {
			label = tx("还原分栏")
		}
		if m.Item(label).Chosen() {
			d.edit(func() { l.Select(n, n.Active); l.Zoom = !l.Zoom })
		}
		if m.Item(tx("合并所有分栏")).Chosen() {
			d.edit(func() { l.Merge(n) })
		}
	}
	m.Separator()
	if m.Item(tx("重新打开已关闭的标签")).Shortcut(ui.Cmd|ui.Shift, ui.KeyT).Disabled(len(l.Closed) == 0).Chosen() {
		d.edit(l.Reopen)
	}
	m.Submenu(tx("最近使用的标签"), func(m *ui.Menu) {
		for _, k := range l.Recent {
			g, i := l.Find(k)
			if m.Item(s.deskTitle(v, g.Tabs[i])).Radio(l.Focus == g.ID && g.Active == k).Chosen() {
				d.edit(func() { l.Select(g, k) })
			}
		}
	}).Disabled(len(l.Recent) == 0)
	if len(d.windows) == 0 && m.Item(tx("返回默认单栏")).Chosen() {
		d.edit(func() {
			l.Root.Leaves(func(g *tabs.Node) {
				for _, t := range g.Tabs {
					s.retireDeskBrowser(v, t, false)
				}
			})
			d.returnURLs = nil
			for k := range d.pages {
				d.release(k)
			}
			d.layout = nil
			d.rename = ""
		})
	}
}

func (s *Shell) deskAdd(m *ui.Menu, v *wsView, n *tabs.Node) {
	d := &v.desk
	l := d.layout
	owner := n.ContextTask()
	open := func(t tabs.Tab) {
		d.edit(func() {
			if w := d.windows[t.Key()]; w != nil {
				w.focus()
				return
			}
			l.Open(n, t)
		})
	}
	if m.Item(tx("新任务")).Chosen() {
		open(deskTask(""))
	}
	m.Submenu(tx("已有任务和终端"), func(m *ui.Menu) {
		for _, tk := range ordered(v) {
			if m.Item(taskTitle(tk)).Chosen() {
				open(deskTask(tk.meta.ID))
			}
			if tk.isTerminal() && termsess.Rich(tk.meta.Terminal.Program) && m.Item(tx("终端 · ")+taskTitle(tk)).Chosen() {
				open(deskTerminal(v, tk.meta.ID))
			}
		}
	}).Disabled(len(v.tasks) == 0)
	local := !s.isRemote() || s.showsHost()
	if m.Item(tx("新终端")).Disabled(!s.canControlDesktop()).Chosen() {
		d.edit(func() {
			l.Select(n, n.Active)
			if tk := s.newTerminal(v, termsess.Shell, false, ""); tk != nil {
				l.Open(n, deskTask(tk.meta.ID))
			}
		})
	}
	if m.Item(tx("浏览器")).Chosen() {
		page := l.NewPage()
		if s.newWebScope(v.ws.ID) != "" {
			page.Resource = s.freeWebID(v)
		}
		open(page)
	}
	if local && m.Item(tx("文件")).Chosen() {
		open(tabs.Tab{Kind: tabs.Tree, TaskID: owner})
	}
	if m.Item(tx("改动")).Disabled(owner == "").Chosen() {
		open(tabs.Tab{Kind: tabs.Changes, TaskID: owner})
	}
}

func (s *Shell) deskContent(c *ui.Context, pal *palette, v *wsView, n *tabs.Node, t tabs.Tab) {
	d := &v.desk
	tk := v.tasks[t.TaskID]
	switch t.Kind {
	case tabs.Task:
		// Existing controls query the task currently being rendered. Restore
		// the workspace selection before processing the next group or event.
		prev := v.current
		v.current = t.TaskID
		if tk != nil && s.isRemote() {
			s.fetchRemoteTranscript(v.ws.ID, t.TaskID)
		}
		if tk == nil {
			s.homeView(c, pal, v)
		} else {
			s.taskView(c, pal, v, tk)
		}
		next := v.current
		v.current = prev
		if next != t.TaskID {
			d.edit(func() { d.layout.Select(n, n.Active); d.openTask(v, next) })
		}
	case tabs.Terminal:
		s.deskTerminalPane(c, pal, v, tk)
	case tabs.Changes:
		s.sideChanges(c, pal, v, tk)
	case tabs.Tree:
		if s.isRemote() && !s.showsHost() {
			ui.Text(c, tx("无法在这台设备上浏览远程目录")).FontSize(13).TextColor(pal.subtle)
			return
		}
		at, dir := &deskTree{n.ID, t.TaskID}, deskDir(v, t.TaskID)
		if s.files.sideOn || s.files.drawn {
			// The whole tree is the side column's, or another split's.
			ui.Scroll(c).Grow(1).Children(func() {
				ui.Column(c).Padding(4, 4, paneInset).Children(func() { s.dirRows(c, pal, v.ws.ID, dir, at, 0) })
			})
			return
		}
		s.filesColumn(c, pal, v, tk, dir, at)
	case tabs.Browser, tabs.File:
		s.deskPageBody(c, pal, v, t)
	}
}

// maxPlainRows is how many items of a folder dirRows lists.
const maxPlainRows = 500

// dirRows is a plain tree of dir, for a split's 文件 tab while the whole one
// (filesColumn) shows elsewhere in the window: there is one of that.
func (s *Shell) dirRows(c *ui.Context, pal *palette, ws, dir string, at *deskTree, depth int) {
	t := c.Theme()
	l := s.listing(dir)
	indent := float32(8 + depth*16)
	switch {
	case l.loading:
		ui.Row(c).Padding(4, indent).Children(func() { ui.Spinner(c).Size(12, 12) })
		return
	case l.err != "":
		ui.Text(c, l.err).FontSize(12).TextColor(t.Danger).Padding(4, indent)
		return
	case len(l.entries) == 0 && depth == 0:
		ui.Text(c, tx("文件夹是空的。")).FontSize(12.5).TextColor(t.TextMuted).Padding(8, 8)
		return
	}
	shown := 0
	for _, e := range l.entries {
		if !s.settings.Files.ShowHidden && strings.HasPrefix(e.Name, ".") {
			continue
		}
		if shown++; shown > maxPlainRows {
			ui.Text(c, fmt.Sprintf(tx("只列出前 %d 项"), maxPlainRows)).FontSize(12).TextColor(t.TextMuted).Padding(4, 8, 4, indent)
			break
		}
		path := filepath.Join(dir, e.Name)
		if s.settings.Files.HideIgnored && s.files.git.files.StatusOf(path, e.Dir) == fileops.GitIgnored {
			continue
		}
		isDir := e.Dir
		open := s.panels.open[path]
		r := ui.Row(c).Key(path).Height(pal.rowSmallH).Gap(8).Padding(0, 8, 0, indent).AlignItems(ui.Center).Radius(7).Cursor(ui.CursorPointer).Focusable().Label(e.Name).Transition(fade)
		switch {
		case s.selectedFile(ws) == path:
			r.Background(pal.selected)
		case r.Hovered():
			r.Background(pal.hover)
		}
		r.Children(func() {
			ui.Row(c).Width(10).Shrink(0).Justify(ui.Center).Children(func() {
				if isDir {
					arrow := ui.Icon(c, icChevron).Size(10, 10).TextColor(pal.subtle)
					target := float32(-90)
					if open {
						target = 0
					}
					arrow.Rotate(arrow.AnimateTo("turn", target, ui.Snappy))
				}
			})
			if isDir {
				ui.Icon(c, icFolder).Size(14, 14).TextColor(t.Accent.Alpha(0.8))
			} else {
				fileTypeIcon(c, pal, path, 14)
			}
			ui.Text(c, e.Name).FontSize(12.5).SingleLine().Grow(1).MinWidth(0)
		})
		if r.Clicked() {
			if isDir {
				s.openFolder(path, !open)
			} else {
				mv := s.views[ws]
				if mv == nil {
					s.openPath(ws, path)
				} else if !mv.desk.openTreeFile(mv, at, path, 0) {
					s.openAt(mv, path, 0)
				}
			}
		}
		if isDir && open && depth < 8 {
			s.dirRows(c, pal, ws, path, at, depth+1)
		}
	}
}
