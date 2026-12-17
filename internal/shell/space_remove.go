package shell

import (
	"fmt"

	"github.com/egoist/mygo/ui"
	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/worktree"
)

// Keep the normal undo window and the existing shared-checkout handling.
// Force deletion always opens a fresh review, never reuses an old approval.
func (s *Shell) reviewSpaceRemoval(v *wsView, t *taskView, discard bool) bool {
	if s.isRemote() || t.meta.Worktree == nil {
		return false
	}
	ref := spaceRef(v, t)
	if s.space.cleaning[ref] {
		return true
	}
	if d := s.space.sheet; d != nil && d.page == spaceRemove && d.task == ref && d.approved && d.discard == discard {
		d.approved = false
		return false
	}
	s.openSpace(spaceRemove, ref)
	d := s.space.sheet
	d.discard, d.busy = discard, true
	wt, dir := *t.meta.Worktree, v.ws.Dir
	go func() {
		row := app.SpaceRow{Ref: ref, Info: wt}
		root, err := worktree.Available(dir)
		if err == nil {
			row.Git, err = worktree.InspectSpace(&wt, root)
		}
		if err != nil {
			row.Problem = describe(err)
		}
		s.post(func() {
			d.rows, d.busy = []app.SpaceRow{row}, false
			// Nothing in the copy would be lost: asked not to ask, go on. Any
			// doubt leaves the review open.
			if !discard && d.open && s.space.sheet == d && s.confirms().SkipCleanCopy && row.DropWithWorkspace() && s.copyRemovable(t, row) {
				d.approved, d.open = true, false
				s.removeTask(v, t)
			}
		})
	}()
	return true
}

// copyRemovable reports whether nothing is using t's copy as row reviewed it.
func (s *Shell) copyRemovable(t *taskView, row app.SpaceRow) bool {
	return !t.session.Running() && !t.starting && !t.merging && t.meta.Worktree != nil && t.meta.Worktree.Path == row.Info.Path
}

func (s *Shell) drawSpaceRemoval(c *ui.Context, d *spaceSheet) {
	if d.busy {
		spaceHint(c, tx("正在检查分支和本地文件…"))
		return
	}
	t := s.spaceTask(d.task)
	if t == nil || t.meta.Worktree == nil {
		return
	}
	v := s.views[d.task.Workspace]
	row := d.rows[0]
	ui.Text(c, taskTitle(t)+" · "+row.Info.Branch).FontSize(13).FontWeight(600)
	ui.Text(c, row.Info.Path).FontSize(12).Selectable()
	spaceHint(c, spaceEvidence(row))
	if row.Problem != "" {
		ui.Text(c, row.Problem).FontSize(12).TextColor(c.Theme().Danger)
	}
	shared := false
	for _, m := range s.index[d.task.Workspace] {
		if m.ID != d.task.ID && m.Worktree != nil && m.Worktree.Path == row.Info.Path {
			shared = true
			break
		}
	}
	for _, card := range s.spaceCards() {
		if card.meta.Placement.Parent == d.task {
			spaceHint(c, fmt.Sprintf(tx("子任务将保留并解除关联：%s"), card.meta.Title))
		}
	}
	warning := tx("将移除任务及本地会话快照，删除独占副本、忽略文件和已合并分支。存在未提交或未合并内容时将拒绝删除。")
	label := tx("确认移除")
	if shared {
		warning = tx("将移除本任务及本地会话快照。仍有其他任务使用这个副本，副本和分支将保留。")
	} else if d.discard {
		warning = tx("将永久删除任务、会话快照、整个副本及本地分支。未提交的文件和未推送的提交可能无法恢复。")
		label = tx("确认丢弃并删除")
	} else if !row.Git.Merged {
		spaceHint(c, tx("想保留分支，可在「工作区空间」中清理干净的副本。"))
	}
	ui.Text(c, warning).FontSize(13).TextColor(c.Theme().Danger)
	clean := !d.discard && row.DropWithWorkspace()
	if clean {
		neverAskAgain(c, &d.never)
	}
	ready := s.copyRemovable(t, row)
	if usableButton(c, btnDanger, label, ready).Clicked() {
		d.approved, d.open = true, false
		if clean && d.never {
			s.setInterface(func(o *app.InterfaceOptions) { o.Confirm.SkipCleanCopy = true })
		}
		if d.discard {
			s.forgetDiscard(v, t, true)
		} else {
			s.removeTask(v, t)
		}
	}
}
