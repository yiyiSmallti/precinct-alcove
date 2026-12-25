package shell

import (
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	tabs "github.com/yiyiSmallti/precinct-alcove/internal/core/tablayout"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/tasks"
)

// askBox is a question before something is removed, closed or allowed.
type askBox struct {
	title, body, ok string
	// cancel names the way out in the question's own words ("" for 取消).
	cancel string
	run    func()
	// consent is a question that allows something and removes nothing, so its
	// answer is not drawn as a danger.
	consent bool
	// quiet turns the question off for good, when the user ticks 不再询问.
	quiet func(*app.ConfirmOptions)
	never bool
}

// confirms is what asks first in this window: this computer's choice, also
// while it shows another device.
func (s *Shell) confirms() app.ConfirmOptions { return s.deviceSettings().Interface.Confirm }

// setInterface changes this computer's interface settings. change must set
// values, not flip them: it runs on the window's copy and on the file's.
func (s *Shell) setInterface(change func(*app.InterfaceOptions)) {
	s.updateDeviceSettings(func(st *app.Settings) { change(&st.Interface) })
	if s.ApplyPresence != nil {
		s.ApplyPresence(s.deviceSettings().Interface.Presence())
	}
}

// neverAskAgain is the tick that turns a question off.
func neverAskAgain(c *ui.Context, on *bool) {
	ui.Checkbox(c, on, tx("不再询问（可在「设置 › 外观」里恢复）")).FontSize(12)
}

// askDialog draws the question asked. The keyboard starts on 取消, and Esc or
// a click outside gives it up.
func (s *Shell) askDialog(c *ui.Context, pal *palette) {
	q := s.ask
	if q == nil {
		return
	}
	open, run := true, false
	ui.DialogBase(c, &open, func(backdrop, panel ui.Element) {
		backdrop.Background(black.Alpha(0.28)).AlignItems(ui.Center).Justify(ui.Center).Padding(24)
		floatSurface(c, pal, panel.Key("ask").Width(440).MaxWidthPercent(92)).Clip().Label(q.title)
		ui.Column(c).Padding(20, 20, 12).Gap(8).Shrink(0).Children(func() {
			heading(c, q.title, headingCard)
			ui.Text(c, q.body).FontSize(13).TextColor(c.Theme().TextMuted)
			ui.Box(c).Height(4)
			if q.quiet != nil {
				neverAskAgain(c, &q.never)
			}
		})
		ui.Row(c).Shrink(0).Padding(12, 20).Gap(8).Justify(ui.End).BorderWidth(1, 0, 0, 0).BorderColor(pal.hairline).Children(func() {
			giveUp := tx("取消")
			if q.cancel != "" {
				giveUp = q.cancel
			}
			if button(c, btnSecondary, giveUp).AutoFocus().Clicked() {
				open = false
			}
			kind := btnDanger
			if q.consent {
				kind = btnPrimary
			}
			if button(c, kind, q.ok).Clicked() {
				open, run = false, true
			}
		})
	})
	if !open && s.ask == q {
		s.ask = nil
	}
	if !run {
		return
	}
	if q.never && q.quiet != nil {
		s.setInterface(func(o *app.InterfaceOptions) { q.quiet(&o.Confirm) })
	}
	q.run()
	c.Invalidate()
}

// askRemoveTask is removeTask from a menu. A task with a copy of its own has
// a review that asks (reviewSpaceRemoval), and one on another device asks
// there (askRemoteChange).
func (s *Shell) askRemoveTask(v *wsView, t *taskView) {
	if !s.confirms().AskRemoveTask || s.isRemote() || t.meta.Worktree != nil {
		s.removeTask(v, t)
		return
	}
	s.ask = &askBox{
		title: tx("移除这个任务？"),
		body:  "「" + clipRunes(taskTitle(t), 60) + "」" + tx("的对话记录会一起删除。移除后的几秒内还可以撤销。"),
		ok:    tx("移除"),
		quiet: func(o *app.ConfirmOptions) { o.AskRemoveTask = false },
		run: func() {
			if v.tasks[t.meta.ID] == t {
				s.removeTask(v, t)
			}
		},
	}
}

// askRemoveWorkspace is removeWorkspaceUndoable from a menu. A workspace with
// copies in it has a review that asks (reviewWorkspaceRemoval).
func (s *Shell) askRemoveWorkspace(v *wsView) {
	if !s.confirms().AskRemoveWorkspace || !s.isRemote() && hasCopies(s.index[v.ws.ID]) {
		s.removeWorkspaceUndoable(v)
		return
	}
	s.ask = &askBox{
		title: tx("移除这个项目？"),
		body:  "「" + clipRunes(v.ws.Name, 60) + "」" + tx("的任务记录会一起删除，原来的文件夹保留。移除后的几秒内还可以撤销。"),
		ok:    tx("移除"),
		quiet: func(o *app.ConfirmOptions) { o.AskRemoveWorkspace = false },
		run: func() {
			if s.views[v.ws.ID] == v {
				s.removeWorkspaceUndoable(v)
			}
		},
	}
}

func hasCopies(list []tasks.Task) bool {
	for _, t := range list {
		if t.Worktree != nil {
			return true
		}
	}
	return false
}

// askCloseDeskTab closes a tab of the main area; a pinned one asks.
func (s *Shell) askCloseDeskTab(v *wsView, t tabs.Tab) {
	k := t.Key()
	if !t.Pinned || s.confirms().SkipPinnedTab {
		v.desk.edit(func() { s.closeDeskTab(v, k) })
		return
	}
	s.ask = &askBox{
		title: tx("关闭固定的标签？"),
		body:  "「" + clipRunes(s.deskTitle(v, t), 60) + "」" + tx("是固定标签。关闭后可以用「重新打开已关闭的标签」找回。"),
		ok:    tx("关闭"),
		quiet: func(o *app.ConfirmOptions) { o.SkipPinnedTab = true },
		run: func() {
			if v.desk.layout != nil {
				s.closeDeskTab(v, k)
				v.desk.dirty = true
			}
		},
	}
}

// askDeleteAutomation deletes the automation the form edits.
func (s *Shell) askDeleteAutomation(f *autoForm) {
	run := func() { s.deleteAutomation(f) }
	if s.confirms().SkipDeleteAutomation {
		run()
		return
	}
	s.ask = &askBox{
		title: tx("删除这条自动化？"),
		body:  tx("它不会再运行，运行历史也看不到了。这一步不能撤销。"),
		ok:    tx("删除"),
		quiet: func(o *app.ConfirmOptions) { o.SkipDeleteAutomation = true },
		run:   run,
	}
}

func (s *Shell) deleteAutomation(f *autoForm) {
	if f.busy {
		return
	}
	f.busy, f.err = true, ""
	go func() {
		err := s.App.RemoveAutomation(f.bot, f.id)
		s.post(func() {
			f.busy = false
			if err != nil {
				f.err = tx("删除失败：") + describe(err)
				return
			}
			if s.autos.editing == f {
				s.autos.editing = nil
			}
			s.autos.read = time.Time{}
			s.loadAutomations()
		})
	}()
}
