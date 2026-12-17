package shell

import (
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
		s.post(func() { d.rows = []app.SpaceRow{row}; d.busy = false })
	}()
	return true
}

func (s *Shell) drawSpaceRemoval(c *ui.Context, d *spaceSheet) {
	if d.busy {
		spaceHint(c, "正在检查分支和本地文件…")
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
			spaceHint(c, "子任务将保留并解除关联："+card.meta.Title)
		}
	}
	warning := "将移除任务及本地会话快照，删除独占副本、忽略文件和已合并分支。存在未提交或未合并内容时将拒绝删除。"
	label := "确认移除"
	if shared {
		warning = "将移除本任务及本地会话快照。仍有其他任务使用这个副本，副本和分支将保留。"
	} else if d.discard {
		warning = "将永久删除任务、会话快照、整个副本及本地分支。未提交的文件和未推送的提交可能无法恢复。"
		label = "确认丢弃并删除"
	} else if !row.Git.Merged {
		spaceHint(c, "想保留分支，可在「工作区空间」中清理干净的副本。")
	}
	ui.Text(c, warning).FontSize(13).TextColor(c.Theme().Danger)
	ready := !t.session.Running() && !t.starting && !t.merging && t.meta.Worktree.Path == row.Info.Path
	if usableButton(c, btnDanger, label, ready).Clicked() {
		d.approved, d.open = true, false
		if d.discard {
			s.forgetDiscard(v, t, true)
		} else {
			s.removeTask(v, t)
		}
	}
}
