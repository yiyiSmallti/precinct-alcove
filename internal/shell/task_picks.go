package shell

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/tasks"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/workspace"
)

// Choosing several tasks, in the sidebar and on 看板: a ⌘-click (Ctrl
// elsewhere) adds a task or takes it out, a Shift-click chooses every task
// from the anchor to it. A plain click opens the task as it always did and
// chooses nothing more. What is chosen is acted on together, from the bar
// over the list or from the menu of any chosen task: each task goes through
// the one-task action its own menu uses, and what could not be done is said
// at the end, task by task.

const (
	pickSide  = "side"
	pickBoard = "board"
)

// taskPicks is what is chosen. order is each list's tasks in the order the
// frame before drew them, for Shift; next is the frame being drawn.
type taskPicks struct {
	set         map[tasks.Ref]bool
	anchor      tasks.Ref
	order, next map[string][]tasks.Ref
}

// pickedTask is a chosen task and its workspace.
type pickedTask struct {
	v  *wsView
	tk *taskView
}

// begin starts a list's frame: the rows it drew last time are its order.
func (p *taskPicks) begin(list string) {
	if p.order == nil {
		p.order, p.next = map[string][]tasks.Ref{}, map[string][]tasks.Ref{}
	}
	p.order[list], p.next[list] = p.next[list], nil
}

// seen notes a row the list draws.
func (p *taskPicks) seen(list string, ref tasks.Ref) {
	if p.next != nil {
		p.next[list] = append(p.next[list], ref)
	}
}

func (p *taskPicks) has(ref tasks.Ref) bool { return p.set[ref] }

func (p *taskPicks) clear() { p.set = nil }

// click is a click on ref in list with the keys held; it reports whether it
// only chose, instead of opening the task.
func (p *taskPicks) click(list string, ref tasks.Ref, mods ui.Modifiers) bool {
	mods &= ui.Cmd | ui.Shift
	if mods == 0 {
		p.set, p.anchor = nil, ref
		return false
	}
	order := p.order[list]
	index := func(r tasks.Ref) int { return slices.Index(order, r) }
	set := p.set
	if set == nil {
		set = map[tasks.Ref]bool{}
		// The task opened last is chosen already: a ⌘-click adds to it.
		if p.anchor != ref && index(p.anchor) >= 0 {
			set[p.anchor] = true
		}
	}
	if mods&ui.Shift != 0 {
		if mods&ui.Cmd == 0 {
			set = map[tasks.Ref]bool{}
		}
		from, to := index(p.anchor), index(ref)
		if from < 0 {
			from, p.anchor = to, ref
		}
		set[ref] = true
		if to >= 0 {
			for _, r := range order[min(from, to) : max(from, to)+1] {
				set[r] = true
			}
		}
	} else {
		if set[ref] {
			delete(set, ref)
		} else {
			set[ref] = true
		}
		p.anchor = ref
	}
	p.set = set
	if len(set) == 0 {
		p.set = nil
	}
	return true
}

// pickClick is a click on a task's row in list: true when it chose rather
// than opened.
func (s *Shell) pickClick(list string, v *wsView, tk *taskView, mods ui.Modifiers) bool {
	return s.taskPicks.click(list, spaceRef(v, tk), mods)
}

// pickedTasks are the chosen tasks still there, in the order the lists show
// them.
func (s *Shell) pickedTasks() []pickedTask {
	if len(s.taskPicks.set) == 0 {
		return nil
	}
	var out []pickedTask
	done := map[tasks.Ref]bool{}
	add := func(ref tasks.Ref) {
		if done[ref] || !s.taskPicks.set[ref] {
			return
		}
		done[ref] = true
		if v := s.views[ref.Workspace]; v != nil && v.tasks[ref.ID] != nil {
			out = append(out, pickedTask{v, v.tasks[ref.ID]})
			return
		}
		delete(s.taskPicks.set, ref) // gone
	}
	for _, list := range []string{pickBoard, pickSide} {
		for _, ref := range s.taskPicks.order[list] {
			add(ref)
		}
	}
	rest := make([]tasks.Ref, 0, len(s.taskPicks.set))
	for ref := range s.taskPicks.set {
		rest = append(rest, ref)
	}
	slices.SortFunc(rest, func(a, b tasks.Ref) int { return strings.Compare(a.Workspace+"/"+a.ID, b.Workspace+"/"+b.ID) })
	for _, ref := range rest {
		add(ref)
	}
	if len(s.taskPicks.set) == 0 {
		s.taskPicks.set = nil
	}
	return out
}

// pickedWith is what a menu opened on tk acts on: every chosen task when tk
// is one of several chosen, else nil.
func (s *Shell) pickedWith(v *wsView, tk *taskView) []pickedTask {
	if !s.taskPicks.has(spaceRef(v, tk)) {
		return nil
	}
	if list := s.pickedTasks(); len(list) > 1 {
		return list
	}
	return nil
}

// taskPickBar is the bar over a list while tasks are chosen: how many, the
// actions on them all, and the way to choose none (also Esc).
func (s *Shell) taskPickBar(c *ui.Context, pal *palette, list string) {
	chosen := s.pickedTasks()
	// On 看板 its own bar is the one: not a second in the sidebar.
	if len(chosen) == 0 || list == pickSide && s.page == PageTasks {
		return
	}
	if c.Shortcut(0, ui.KeyEscape) {
		s.taskPicks.clear()
		return
	}
	wrap := ui.Row(c).Padding(4, 8, 4)
	if list == pickBoard {
		wrap.Padding(8, 16, 0)
	}
	wrap.Children(func() {
		ui.Row(c).Key("task-picks").Grow(1).MinWidth(0).Height(32).Padding(0, 4, 0, 8).Gap(4).AlignItems(ui.Center).Radius(radM).Background(pal.selected).Children(func() {
			ui.Text(c, txn("已选 %d 个任务", len(chosen))).FontSize(12.5).FontWeight(600).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
			smallButton(c, btnSecondary, tx("批量操作")).PopoverMenuButton(func(m *ui.Menu) { s.taskBatchMenu(m, chosen) })
			if smallIconButton(c, pal, icClose, tx("清空选择（Esc）")).Clicked() {
				s.taskPicks.clear()
			}
		})
	})
}

// taskBatchMenu is what can be done to the chosen tasks together.
func (s *Shell) taskBatchMenu(m *ui.Menu, chosen []pickedTask) {
	if m.Item(tx("停止")).Chosen() {
		s.runTaskBatch(tx("停止"), chosen, s.batchStop)
	}
	if m.Item(tx("休眠")).Chosen() {
		s.runTaskBatch(tx("休眠"), chosen, s.batchSleep)
	}
	m.Separator()
	for _, it := range []struct {
		label string
		set   func(*wsView, *taskView)
	}{
		{"标记为已读", func(v *wsView, tk *taskView) { s.setTaskUnread(v, tk, false) }},
		{"标记为未读", func(v *wsView, tk *taskView) { s.setTaskUnread(v, tk, true) }},
		{"置顶", func(v *wsView, tk *taskView) { s.setTaskPinned(v, tk, true) }},
		{"取消置顶", func(v *wsView, tk *taskView) { s.setTaskPinned(v, tk, false) }},
	} {
		if m.Item(tx(it.label)).Chosen() {
			s.runTaskBatch(tx(it.label), chosen, func(v *wsView, tk *taskView) (string, func() (bool, string)) {
				it.set(v, tk)
				return "", nil
			})
		}
	}
	m.Separator()
	if m.Item(tx("从列表移除…")).Chosen() {
		s.askTaskBatchRemove(chosen, false)
	}
	if m.Item(tx("删除…")).Chosen() {
		s.askTaskBatchRemove(chosen, true)
	}
	m.Separator()
	if m.Item(tx("清空选择")).Chosen() {
		s.taskPicks.clear()
	}
}

// askTaskBatchRemove asks before the chosen tasks leave the list, saying how
// many: there is no taking it back.
func (s *Shell) askTaskBatchRemove(chosen []pickedTask, discard bool) {
	n := len(chosen)
	names := make([]string, 0, 3)
	for _, p := range chosen[:min(n, 3)] {
		names = append(names, "「"+clipRunes(taskTitle(p.tk), 30)+"」")
	}
	who := strings.Join(names, tx("、"))
	if n > 3 {
		who += txn("等 %d 个", n)
	}
	q := &askBox{
		title: txn("从列表移除 %d 个任务？", n),
		body:  who + tx("的对话记录会一起删除，不能撤销。有未合并改动的任务会保留并说明原因；有自己副本的任务请单独移除。"),
		ok:    txn("移除 %d 个任务", n),
	}
	verb := tx("移除")
	if discard {
		q.title = txn("删除 %d 个任务？", n)
		q.body = who + tx("的对话记录和还没合并的改动会一起删除，不能撤销。有自己副本的任务请单独删除，以便核对副本里的改动。")
		q.ok = txn("删除 %d 个任务", n)
		verb = tx("删除")
	}
	q.run = func() {
		s.runTaskBatch(verb, chosen, func(v *wsView, tk *taskView) (string, func() (bool, string)) {
			return s.batchRemove(v, tk, discard)
		})
	}
	s.ask = q
}

// taskBatch is a batch action under way: how many went, what did not and
// why, and the tasks whose outcome is still to come.
type taskBatch struct {
	verb  string
	ok    int
	fails []string
	waits []batchWait
	until time.Time
}

// batchWait is a task whose outcome comes later: check says when it has
// come, and why it failed if it did.
type batchWait struct {
	title string
	check func() (done bool, why string)
}

// runTaskBatch does act to each chosen task. act returns why it could not,
// or a check for an outcome that comes later, or neither when it is done.
func (s *Shell) runTaskBatch(verb string, chosen []pickedTask, act func(*wsView, *taskView) (string, func() (bool, string))) {
	b := &taskBatch{verb: verb, until: time.Now().Add(40 * time.Second)}
	for _, p := range chosen {
		if p.v.tasks[p.tk.meta.ID] != p.tk {
			continue
		}
		title := taskTitle(p.tk)
		why, wait := act(p.v, p.tk)
		switch {
		case why != "":
			b.fail(title, why)
		case wait != nil:
			b.waits = append(b.waits, batchWait{title, wait})
		default:
			b.ok++
		}
	}
	s.pollTaskBatch(b)
}

func (b *taskBatch) fail(title, why string) {
	b.fails = append(b.fails, "「"+clipRunes(title, 30)+"」"+tx("：")+strings.TrimSpace(why))
}

// pollTaskBatch looks again at what is still to come, then says how the
// batch went.
func (s *Shell) pollTaskBatch(b *taskBatch) {
	left := b.waits[:0]
	for _, w := range b.waits {
		done, why := w.check()
		switch {
		case !done && time.Now().Before(b.until):
			left = append(left, w)
		case !done:
			b.fail(w.title, tx("还没有结果，请稍后再看"))
		case why != "":
			b.fail(w.title, why)
		default:
			b.ok++
		}
	}
	b.waits = left
	if len(b.waits) > 0 {
		time.AfterFunc(150*time.Millisecond, func() { s.post(func() { s.pollTaskBatch(b) }) })
		return
	}
	s.pickedTasks() // let go of the tasks that left the list
	if len(b.fails) == 0 {
		return
	}
	s.notice = fmt.Sprintf(tx("批量%s：%d 个完成，%d 个没有完成。"), b.verb, b.ok, len(b.fails)) + "\n" + strings.Join(b.fails, "\n")
}

// batchStop stops one task as its menu does: a turn is cancelled, a copy
// still being made stops being made, a terminal's program is interrupted.
func (s *Shell) batchStop(v *wsView, tk *taskView) (string, func() (bool, string)) {
	if tk.isTerminal() {
		busy := tk.term != nil && tk.term.alive() && s.sidebarSession(v, tk).status.mark == markRun
		if tk.copyCancel == nil && !busy {
			return tx("没有在运行"), nil
		}
		s.terminalStop(tk)
		return "", nil
	}
	if !tk.stopping {
		if !tk.session.Running() && !tk.starting && tk.copyCancel == nil {
			return tx("没有在运行"), nil
		}
		s.stop(v, tk)
	}
	return "", func() (bool, string) {
		if tk.stopping {
			return false, ""
		}
		if tk.err != "" {
			return true, tk.err
		}
		return true, ""
	}
}

// batchSleep puts one task to sleep as its 休眠任务 sheet does, without
// showing the sheet.
func (s *Shell) batchSleep(v *wsView, tk *taskView) (string, func() (bool, string)) {
	switch {
	case s.isRemote() || s.App == nil || tk.meta.Source != "" || v.ws.OwnerName() != workspace.Personal:
		return tx("这个任务不能休眠"), nil
	case tk.meta.Placement.Sleeping:
		return tx("已经在休眠"), nil
	case tk.meta.HeldBy != "":
		return tx("任务正在别处使用"), nil
	}
	d := &spaceSheet{open: true, page: spaceSleep, task: spaceRef(v, tk)}
	if why := s.beginSpaceSleep(d, tk); why != "" {
		return why, nil
	}
	return "", func() (bool, string) {
		if d.busy {
			return false, ""
		}
		if d.msg != "" {
			return true, d.msg
		}
		return true, ""
	}
}

// batchRemove takes one task off the list as its menu's 从列表移除 does
// (forget), or with discard as 丢弃改动并删除 does, once the batch was
// confirmed: no undo window for each. A task with a copy of its own is left
// to its own review.
func (s *Shell) batchRemove(v *wsView, tk *taskView, discard bool) (string, func() (bool, string)) {
	switch {
	case s.isRemote():
		return tx("其他设备上的任务请逐个处理"), nil
	case tk.meta.Worktree != nil:
		return tx("有自己的副本，请单独操作以核对副本里的改动"), nil
	case tk.copyCancel != nil || tk.starting || tk.term != nil && tk.term.launching:
		return tx("任务正在启动，请先停止"), nil
	case tk.session.Running() || tk.term != nil && tk.term.alive():
		return tx("任务正在运行，请先停止"), nil
	case tk.branch != nil && tk.branch.saving:
		return tx("正在回退或分叉，请稍后再试"), nil
	}
	notice := s.notice
	if s.holdsEdits(v, tk) {
		why := s.notice
		s.notice = notice
		return why, nil
	}
	tk.endWork("")
	tk.confirmDiscard, tk.err = false, ""
	s.forgetDiscard(v, tk, discard)
	return "", func() (bool, string) {
		switch {
		case v.tasks[tk.meta.ID] != tk:
			return true, ""
		case tk.confirmDiscard:
			return true, tk.err
		}
		return false, ""
	}
}
