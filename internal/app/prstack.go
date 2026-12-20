package app

import (
	"context"
	"errors"
	"fmt"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/forge"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/worktree"
)

// RestackPR puts a stacked task back on base once the task under it was
// merged: its open pull request goes to base instead of the merged branch,
// and origin's base is merged into the task's branch (a merge commit, no
// rebase, nothing forced) and pushed when the request is open. base ""
// is the repository's default branch. It answers the base it used.
func (a *App) RestackPR(ctx context.Context, ws, dir string, info *worktree.Info, pr *forge.PR, base string) (string, error) {
	if info == nil {
		return "", errors.New("这个任务没有独立副本")
	}
	open := pr != nil && pr.State == "open"
	var repo forge.Repository
	if base == "" || open {
		var err error
		if repo, err = a.PRRepository(ctx, dir); err != nil && open {
			return "", err
		}
	}
	if base == "" {
		base = repo.Base
	}
	if base == "" {
		var err error
		if base, err = worktree.DefaultBranch(info.Path); err != nil {
			return "", err
		}
	}
	retargeted := false
	if open && pr.Base != base {
		q := forge.Request{Repo: repo, PR: pr, Action: "edit", Title: pr.Title, Body: pr.Body, Base: base}
		if _, err := a.RunPRAction(ctx, ws, dir, q); err != nil {
			return base, fmt.Errorf("目标分支没有改成 %s：%w", base, err)
		}
		retargeted = true
	}
	moved, err := worktree.MergeBranch(info, base)
	if err != nil {
		if retargeted {
			return base, fmt.Errorf("目标分支已改成 %s，但没有合并进来：%w", base, err)
		}
		return base, err
	}
	if moved && open && pr.Branch != "" {
		if err := worktree.Push(info, pr.Branch); err != nil {
			return base, fmt.Errorf("已合并 %s，但推送失败：%w", base, err)
		}
	}
	return base, nil
}
