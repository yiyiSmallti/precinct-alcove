package app

import (
	"context"
	"errors"
	"fmt"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/workspace"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/worktree"
)

// Only the local desktop has the destructive confirmation and hook previews.
func (a *App) RemoveWorkspaceConfirmed(ctx context.Context, id string) error {
	return a.removeWorkspace(ctx, id, true)
}

type workspaceCopies struct {
	root  string
	clean []*worktree.Info
}

// Complete all reviews before stopping runtimes, running the first archive
// or deleting anything. Multiple conversations can share one checkout.
func (a *App) planCopyRemoval(w *workspace.Workspace, confirmed bool) (workspaceCopies, error) {
	var plan workspaceCopies
	list, err := a.Tasks.List(w.ID)
	if err != nil {
		return plan, err
	}
	seen := map[string]bool{}
	for _, t := range list {
		info := t.Worktree
		if info == nil || seen[info.Path] {
			continue
		}
		if !confirmed {
			return plan, errors.New("工作区有独立副本，请在本机确认移除工作区和任务分支")
		}
		seen[info.Path] = true
		if plan.root == "" {
			plan.root, _ = worktree.Available(w.Dir)
		}
		if plan.root == "" {
			a.pluginLog("host", "info", fmt.Sprintf("workspace %s: keeping task worktree %s (workspace is no longer a git repository)", w.ID, info.Path))
			continue
		}
		dirty, unmerged, err := worktree.Status(info, plan.root)
		if err != nil || dirty || unmerged != 0 {
			a.pluginLog("host", "info", fmt.Sprintf("workspace %s: keeping task worktree %s (unmerged or unclean)", w.ID, info.Path))
			continue
		}
		if _, err := a.reviewArchive(plan.root, info); err != nil {
			return plan, err
		}
		plan.clean = append(plan.clean, info)
	}
	return plan, nil
}

func (a *App) removeWorkspaceWorktrees(w *workspace.Workspace, plan workspaceCopies) error {
	for _, info := range plan.clean {
		if err := a.stopWorktreeRuntimes(w, info.Name); err != nil {
			return err
		}
		if err := a.archiveProject(plan.root, info); err != nil {
			return err
		}
	}
	for _, info := range plan.clean {
		if err := worktree.Remove(info, plan.root, false); err != nil {
			return err
		}
	}
	return nil
}
