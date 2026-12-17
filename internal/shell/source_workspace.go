package shell

import (
	"context"
	"errors"
	"slices"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/gitops"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/worktree"
)

// The task directory alone cannot establish which repository to trust.
type sourceLocation struct {
	workspace, root, rel string
	task                 bool
}

func sourceAt(v *wsView, tk *taskView) sourceLocation {
	at := sourceLocation{workspace: v.ws.Dir}
	if tk != nil && tk.meta.Worktree != nil {
		at.task = true
		at.root, at.rel = tk.meta.Worktree.Path, tk.meta.Worktree.Rel
	}
	return at
}

func (at sourceLocation) load(ctx context.Context, dir string) (*gitops.Snapshot, error) {
	if at.task {
		return gitops.LoadWorktree(ctx, at.workspace, worktree.Info{Path: at.root, Rel: at.rel})
	}
	return gitops.Load(ctx, dir)
}

// Copy both the task index (unopened workspaces) and live views (new tasks)
// under the shell lock. Resolve the common Git directories off the UI thread.
type sourceOwners map[string][]string

func (s *Shell) sourceOwners() sourceOwners {
	owners := sourceOwners{}
	for id, list := range s.index {
		for _, t := range list {
			if t.Worktree != nil {
				if w := s.find(id); w != nil {
					owners[w.Dir] = append(owners[w.Dir], t.Worktree.Branch)
				}
			}
		}
	}
	for _, v := range s.views {
		for _, t := range v.tasks {
			if wt := t.meta.Worktree; wt != nil {
				owners[v.ws.Dir] = append(owners[v.ws.Dir], wt.Branch)
			}
		}
	}
	return owners
}

func (owners sourceOwners) protected(ctx context.Context, repo *gitops.Snapshot, only string) map[string]bool {
	managed := map[string]bool{}
	if repo == nil {
		return managed
	}
	branches := map[string]bool{}
	for _, name := range repo.Branches {
		branches[name] = true
	}
	for dir, names := range owners {
		if only == "" && !slices.ContainsFunc(names, func(name string) bool { return branches[name] }) {
			continue
		}
		if only != "" && !slices.Contains(names, only) {
			continue
		}
		// If the owner is unavailable, retain its names until it can be verified.
		if same, err := repo.SharesRepository(ctx, dir); err == nil && !same {
			continue
		}
		for _, name := range names {
			managed[name] = true
		}
	}
	return managed
}

func (owners sourceOwners) execute(ctx context.Context, repo *gitops.Snapshot, q gitops.Request) error {
	switch q.Action {
	case gitops.Rename, gitops.Delete, gitops.ForceDelete:
		if owners.protected(ctx, repo, q.Name)[q.Name] {
			return errors.New("任务合并和清理需要保留这个分支名")
		}
	}
	return repo.Execute(ctx, q)
}
