package app

import (
	"errors"
	"slices"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/tasks"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/workspace"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/worktree"
)

func (row SpaceRow) DropWithWorkspace() bool {
	g := row.Git
	return row.Block == "" && row.Problem == "" && g.Head != "" && g.Merged && !g.Dirty && !g.Ignored && g.Unpushed == 0
}

// dropReviewedCheckout deletes the checkout if its task is still as reviewed
// and its files match git. The caller holds wtMu and the checkout.
func (a *App) dropReviewedCheckout(inv spaceInventory, w *workspace.Workspace, t tasks.Task, row SpaceRow, git worktree.Space) error {
	now := a.spaceRow(inv, *w, t)
	if !row.matches(now, t) {
		return errors.New("任务信息已变化")
	}
	after := row
	if after.Git = git; !after.DropWithWorkspace() {
		return errors.New("归档后有需要保留的本地内容")
	}
	root, err := worktree.Available(w.Dir)
	if err != nil {
		return err
	}
	warning, err := worktree.Reclaim(t.Worktree, root, git)
	if warning != "" {
		a.pluginLog("host", "warn", warning)
	}
	if err == nil {
		a.clearChatFiles(t.Worktree.Dir(), w.Dir)
	}
	return err
}

func (row SpaceRow) matches(now SpaceRow, t tasks.Task) bool {
	// A previously approved association may have disappeared because its
	// other end was just cleaned. Never accept a new association.
	if now.parent.ID != "" && now.parent != row.parent {
		return false
	}
	for _, child := range now.children {
		if !slices.Contains(row.children, child) {
			return false
		}
	}
	return row.Ref == now.Ref && row.Block == "" && row.Problem == "" && now.Block == "" &&
		(!now.Linked || row.Linked) && row.Info.Path == now.Info.Path && row.Info.Name == now.Info.Name &&
		row.Info.Branch == now.Info.Branch && row.Info.Base == now.Info.Base && slices.Equal(row.Info.Links, now.Info.Links) &&
		!row.Active.Before(now.Active) && !row.Active.Before(t.Placement.Visited) && !row.Active.Before(t.CreatedAt)
}
