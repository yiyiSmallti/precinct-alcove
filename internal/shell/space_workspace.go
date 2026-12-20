package shell

import (
	"context"
	"fmt"

	"github.com/egoist/mygo/ui"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/tasks"
)

const spaceRemoveWorkspace = "移除工作区前检查"

func (s *Shell) reviewWorkspaceRemoval(v *wsView) bool {
	if s.isRemote() {
		return false // remote requests carry no approval to delete checkouts
	}
	for _, t := range s.index[v.ws.ID] {
		if t.Worktree == nil {
			continue
		}
		s.openSpace(spaceRemoveWorkspace, tasks.Ref{Workspace: v.ws.ID})
		d := s.space.sheet
		d.busy = true
		go func() {
			rows, err := s.App.WorkspaceSpaceFor(context.Background(), d.task.Workspace)
			s.post(func() {
				d.rows, d.busy = rows, false
				if err != nil {
					d.msg = describe(err)
				}
			})
		}()
		return true
	}
	return false
}

func (s *Shell) drawWorkspaceRemoval(c *ui.Context, d *spaceSheet) {
	if d.busy {
		spaceHint(c, tx("正在检查分支和本地文件…"))
		return
	}
	v := s.views[d.task.Workspace]
	if v == nil || d.msg != "" {
		return
	}
	ui.Text(c, fmt.Sprintf(tx("将移除「%s」的任务记录和本地会话快照，解除父子关联。项目原目录保留。"), v.ws.Name)).FontSize(13).TextColor(c.Theme().Danger)
	spaceHint(c, tx("只删除下方标明可删除的副本和已合并分支。含忽略文件、状态不明或确认后有变化的副本留在磁盘上。有归档脚本的副本会先请你逐个确认脚本，取消或脚本失败时不移除工作区。"))
	for _, row := range d.rows {
		action := tx("保留副本和分支")
		if row.DropWithWorkspace() {
			action = tx("删除副本和已合并分支")
		}
		ui.Text(c, row.Title+" · "+action).FontSize(13).FontWeight(600)
		ui.Text(c, row.Info.Branch+" · "+row.Info.Path).FontSize(12).Selectable()
		spaceHint(c, spaceEvidence(row))
		if row.Block != "" || row.Problem != "" {
			spaceHint(c, row.Block+" "+row.Problem)
		}
	}
	if button(c, btnDanger, tx("确认移除工作区")).Clicked() {
		d.open = false
		s.removeReviewedWorkspace(v, d.rows)
	}
}
