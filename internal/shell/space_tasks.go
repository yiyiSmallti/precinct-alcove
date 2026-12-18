package shell

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/tasks"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/workspace"
)

func spaceRef(v *wsView, t *taskView) tasks.Ref { return tasks.Ref{Workspace: v.ws.ID, ID: t.meta.ID} }

func (s *Shell) spaceTask(ref tasks.Ref) *taskView {
	if v := s.view(ref.Workspace); v != nil {
		return v.tasks[ref.ID]
	}
	return nil
}

func (s *Shell) setPlacement(ref tasks.Ref, p tasks.Placement) {
	t := s.spaceTask(ref)
	if t == nil || s.isRemote() || s.space.cleaning[ref] {
		return
	}
	old := t.meta.Placement
	if old == p {
		return
	}
	s.showPlacement(ref, p)
	s.saves.background(ref.Workspace+"\x00"+ref.ID+"\x00placement", s.saves.next(), func() {
		if err := s.App.Tasks.Place(ref, p); err != nil {
			s.post(func() {
				s.withLocalState(func() {
					if t.meta.Placement == p {
						s.showPlacement(ref, old)
					}
				})
				s.notice = tx("未能更新任务：") + describe(err)
			})
		}
	})
}

func (s *Shell) showPlacement(ref tasks.Ref, p tasks.Placement) {
	if v := s.views[ref.Workspace]; v != nil && v.tasks[ref.ID] != nil {
		v.tasks[ref.ID].meta.Placement = p
	}
	for i, t := range s.index[ref.Workspace] {
		if t.ID == ref.ID {
			s.index[ref.Workspace][i].Placement = p
			break
		}
	}
}

func (s *Shell) detachSpaceChildren(parent tasks.Ref) {
	detach := func(p *tasks.Placement) {
		if p.Parent == parent || parent.ID == "" && p.Parent.Workspace == parent.Workspace {
			p.Parent = tasks.Ref{}
		}
	}
	for _, list := range s.index {
		for i := range list {
			detach(&list[i].Placement)
		}
	}
	for _, v := range s.views {
		for _, t := range v.tasks {
			detach(&t.meta.Placement)
		}
	}
}

func (s *Shell) visitSpaceTask(v *wsView, id string) {
	t := v.tasks[id]
	if s.App == nil || s.isRemote() || t == nil || t.meta.Source != "" || !s.indexed(v.ws.ID, id) {
		return
	}
	p := t.meta.Placement
	if !p.Sleeping && t.meta.Worktree == nil {
		return
	}
	p.Visited = time.Now().UTC()
	p.Sleeping = false
	s.setPlacement(spaceRef(v, t), p)
}

func (s *Shell) spaceTaskMenu(m *ui.Menu, v *wsView, t *taskView) {
	if s.isRemote() || s.App == nil || t.meta.Source != "" || v.ws.OwnerName() != workspace.Personal {
		return
	}
	ref := spaceRef(v, t)
	if m.Item(spaceRepos).Chosen() {
		s.openSpace(spaceRepos, ref)
	}
	if m.Item(spaceParent).Chosen() {
		s.openSpace(spaceParent, ref)
	}
	m.Submenu(spaceStatus, func(menu *ui.Menu) {
		for _, col := range s.space.options.Columns {
			if menu.Item(col.Label).Radio(spaceStatusID(t.meta) == col.ID).Chosen() {
				s.assignSpaceStatus(ref, col.ID)
			}
		}
		menu.Separator()
		if menu.Item(tx("管理状态与休眠任务")).Chosen() {
			s.openSpace(spaceStatus, tasks.Ref{})
		}
	})
	if t.meta.Placement.Sleeping {
		if m.Item(tx("唤醒任务")).Chosen() {
			s.openTask(v, t.meta.ID)
		}
	} else if m.Item(spaceSleep).Disabled(spaceLaunching(t) || t.stopping || t.merging || t.meta.HeldBy != "" || len(t.queued) > 0).Chosen() {
		s.openSpace(spaceSleep, ref)
	}
	m.Separator()
}

func spaceLaunching(t *taskView) bool {
	return t.starting || t.term != nil && t.term.launching
}

func spaceStillRunning(t *taskView) bool {
	return spaceLaunching(t) || t.stopping || t.session.Running() || t.term != nil && t.term.alive()
}

func (s *Shell) drawSpaceSleep(c *ui.Context, d *spaceSheet) {
	t := s.spaceTask(d.task)
	if t == nil {
		spaceHint(c, tx("任务已移除"))
		return
	}
	spaceHint(c, tx("休眠会停止当前回合、自动执行和此任务的终端，释放独占运行时。保留文件与对话，可在侧栏「文件夹 → 任务状态」中唤醒。"))
	ui.Text(c, taskTitle(t)).FontSize(13).FontWeight(600)
	if usableButton(c, btnPrimary, tx("确认休眠"), !d.busy).Clicked() {
		if why := s.beginSpaceSleep(d, t); why != "" {
			d.msg = why
		}
	}
}

// beginSpaceSleep stops what t is doing and puts it to sleep once it has
// stopped (finishSpaceSleep), or says why it cannot now.
func (s *Shell) beginSpaceSleep(d *spaceSheet, t *taskView) string {
	v := s.views[d.task.Workspace]
	if spaceLaunching(t) || t.stopping || t.merging || len(t.queued) > 0 || s.App.TaskQueued(d.task.Workspace, d.task.ID) {
		return tx("任务正在切换或有排队消息，请稍后再试")
	}
	d.busy = true
	t.endWork("")
	if t.isTerminal() {
		s.hangUp(v, t)
	} else if t.session.Running() {
		s.stop(v, t)
	}
	s.finishSpaceSleep(d, t, time.Now().Add(30*time.Second))
	return ""
}

func (s *Shell) finishSpaceSleep(d *spaceSheet, t *taskView, deadline time.Time) {
	if s.isRemote() || s.quitting.Load() || s.spaceTask(d.task) != t {
		return
	}
	if spaceStillRunning(t) {
		if time.Now().After(deadline) {
			d.busy = false
			d.msg = tx("任务尚未停止，未休眠")
			return
		}
		time.AfterFunc(200*time.Millisecond, func() { s.post(func() { s.finishSpaceSleep(d, t, deadline) }) })
		return
	}
	go func() {
		err := s.App.SleepTask(d.task)
		s.post(func() {
			d.busy = false
			if err != nil {
				d.msg = describe(err)
				return
			}
			if s.isRemote() || s.spaceTask(d.task) != t {
				return
			}
			if spaceStillRunning(t) || t.merging || len(t.queued) > 0 {
				d.msg = tx("任务已重新启动，未休眠")
				return
			}
			p := t.meta.Placement
			p.Sleeping = true
			s.setPlacement(d.task, p)
			v := s.views[d.task.Workspace]
			if v.current == d.task.ID {
				v.current = ""
			}
			d.open = false
		})
	}()
}

func spaceStatusID(t tasks.Task) string {
	if t.Placement.Status == "" {
		return "in-progress"
	}
	return t.Placement.Status
}

func (s *Shell) assignSpaceStatus(ref tasks.Ref, id string) {
	if t := s.spaceTask(ref); t != nil {
		p := t.meta.Placement
		p.Status = id
		s.setPlacement(ref, p)
	}
}

func spaceColor(c *ui.Context, pal *palette, n int) ui.Color {
	return []ui.Color{pal.subtle, pal.running, pal.waiting, pal.done, c.Theme().Danger, c.Theme().Accent, hueColor(275), hueColor(325)}[n]
}

func (s *Shell) spaceTaskBadge(c *ui.Context, pal *palette, t *taskView) {
	p := t.meta.Placement
	if p.Parent.ID != "" {
		title := p.Parent.ID
		if v := s.views[p.Parent.Workspace]; v != nil && v.tasks[p.Parent.ID] != nil {
			title = taskTitle(v.tasks[p.Parent.ID])
		}
		ui.Icon(c, icBranch).Size(12, 12).TextColor(pal.subtle).Tooltip(fmt.Sprintf(tx("父任务 · %s"), title))
	}
	if p.Status == "" {
		return
	}
	for _, col := range s.space.options.Columns {
		if col.ID == p.Status {
			ui.Box(c).Size(8, 8).Radius(radS).Background(spaceColor(c, pal, col.Color)).Label(col.Label).Tooltip(col.Label)
		}
	}
}

type spaceCard struct {
	ref     tasks.Ref
	meta    tasks.Task
	project string
}

func (s *Shell) spaceCards() []spaceCard {
	var cards []spaceCard
	for _, w := range s.workspaces {
		if w.OwnerName() != workspace.Personal {
			continue
		}
		for _, t := range s.index[w.ID] {
			if t.Source == "" {
				cards = append(cards, spaceCard{tasks.Ref{Workspace: w.ID, ID: t.ID}, t, s.wsName(w)})
			}
		}
	}
	return cards
}

type columnDrag string

func (s *Shell) drawSpaceStatus(c *ui.Context, pal *palette, d *spaceSheet) {
	spaceHint(c, tx("将任务拖到目标状态组，拖动组名可调整顺序。休眠任务可在这里唤醒。"))
	ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
		ui.TextInput(c, &d.edit.Label).Placeholder(tx("状态名称")).Label(tx("状态名称")).Grow(1).MinWidth(0)
		for i, name := range []string{"灰色", "运行色", "等待色", "完成色", "警示色", "强调色", "紫色", "玫红"} {
			dot := ui.Box(c).Key(name).Size(20, 20).Radius(radL).Background(spaceColor(c, pal, i)).Focusable().Cursor(ui.CursorPointer).Label(tx(name)).Tooltip(tx(name))
			if d.edit.Color == i {
				dot.Border(2, c.Theme().Text)
			}
			if dot.Clicked() {
				d.edit.Color = i
			}
		}
		label := tx("添加状态")
		if d.edit.ID != "" {
			label = tx("保存状态")
		}
		if usableButton(c, btnPrimary, label, !s.space.saving && strings.TrimSpace(d.edit.Label) != "").Clicked() {
			o := s.space.options
			o.Columns = slices.Clone(o.Columns)
			item := d.edit
			item.Label = strings.Join(strings.Fields(item.Label), " ")
			if item.ID == "" {
				item.ID = newID()
				o.Columns = append(o.Columns, item)
			} else {
				for i, col := range o.Columns {
					if col.ID == item.ID {
						o.Columns[i] = item
					}
				}
			}
			s.saveSpaceOptions(d, o, func() { d.edit = app.SpaceStatus{} })
		}
		if d.edit.ID != "" && smallButton(c, btnGhost, tx("取消")).Clicked() {
			d.edit = app.SpaceStatus{}
		}
	})
	cards := s.spaceCards()
	for i, col := range s.space.options.Columns {
		var group []spaceCard
		for _, card := range cards {
			if spaceStatusID(card.meta) == col.ID {
				group = append(group, card)
			}
		}
		box := ui.Column(c).Key("status:"+col.ID).Padding(8).Gap(4).BorderWidth(1, 0, 0, 0).BorderColor(pal.hairline)
		if _, ok := ui.DragOver[tasks.Ref](box); ok {
			box.Background(pal.selected)
		}
		if ref, ok := ui.Drop[tasks.Ref](box); ok {
			s.assignSpaceStatus(ref, col.ID)
		}
		box.Children(func() {
			ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
				ui.Box(c).Size(12, 12).Radius(radS).Background(spaceColor(c, pal, col.Color))
				name := ui.Row(c).Key(col.ID).Grow(1).MinWidth(0).Drag(columnDrag(col.ID)).Label(fmt.Sprintf(tx("调整顺序 %s"), col.Label))
				name.Children(func() { heading(c, fmt.Sprintf("%s  %d", col.Label, len(group)), headingCard) })
				if _, ok := ui.DragOver[columnDrag](name); ok {
					name.Background(pal.selected)
				}
				if id, ok := ui.Drop[columnDrag](name); ok && string(id) != col.ID {
					o := s.space.options
					for j, other := range o.Columns {
						if other.ID == string(id) {
							o.Columns = slices.Delete(slices.Clone(o.Columns), j, j+1)
							o.Columns = slices.Insert(o.Columns, i, other)
							s.saveSpaceOptions(d, o, func() {})
							break
						}
					}
				}
				if smallButton(c, btnGhost, tx("编辑")).Label(fmt.Sprintf(tx("编辑 %s"), col.Label)).Clicked() {
					d.edit = col
				}
				if col.ID != "in-progress" && len(group) == 0 && removalButton(c, tx("移除状态")).Label(fmt.Sprintf(tx("移除 %s"), col.Label)).Clicked() {
					s.askRemoveStatus(d, col)
				}
			})
			for _, card := range group {
				r := ui.Row(c).Key(card.ref).Gap(8).AlignItems(ui.Center).Padding(4).Radius(radS)
				if r.Hovered() {
					r.Background(pal.hover)
				}
				r.Children(func() {
					ui.Text(c, card.project+" / "+card.meta.Title).FontSize(13).Grow(1).MinWidth(0).SingleLine().Ellipsis("…").Drag(card.ref).Label(fmt.Sprintf(tx("拖动 %s"), card.meta.Title))
					if card.meta.Placement.Sleeping {
						tag(c, pal, tx("已休眠"))
					}
					action := tx("打开")
					if card.meta.Placement.Sleeping {
						action = tx("唤醒")
					}
					if smallButton(c, btnGhost, action).Label(action + " " + card.meta.Title).Clicked() {
						s.openSpaceCard(d, card.ref)
					}
				})
				r.PopoverMenu(func(m *ui.Menu) {
					if t := s.spaceTask(card.ref); t != nil {
						s.spaceTaskMenu(m, s.views[card.ref.Workspace], t)
					}
				})
			}
		})
	}
}

// askRemoveStatus asks before a status leaves the list. What it removes is
// looked up again once answered: the columns, and the tasks in them, can
// change while the question is open.
func (s *Shell) askRemoveStatus(d *spaceSheet, col app.SpaceStatus) {
	s.ask = &askBox{
		title: tx("移除这个状态？"),
		body:  fmt.Sprintf(tx("「%s」会从任务状态里去掉，任务和文件不受影响。这一步不能撤销，要用时得重新添加。"), clipRunes(col.Label, 60)),
		ok:    tx("移除"),
		run: func() {
			if slices.ContainsFunc(s.spaceCards(), func(card spaceCard) bool { return spaceStatusID(card.meta) == col.ID }) {
				d.msg = tx("有任务正在用这个状态，没有移除")
				return
			}
			o := s.space.options
			o.Columns = slices.DeleteFunc(slices.Clone(o.Columns), func(c app.SpaceStatus) bool { return c.ID == col.ID })
			s.saveSpaceOptions(d, o, func() { d.edit = app.SpaceStatus{} })
		},
	}
}

func (s *Shell) openSpaceCard(d *spaceSheet, ref tasks.Ref) {
	if s.spaceTask(ref) == nil {
		return
	}
	d.open = false
	s.openTask(s.views[ref.Workspace], ref.ID)
}
