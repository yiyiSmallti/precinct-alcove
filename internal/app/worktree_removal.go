package app

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/tasks"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/workspace"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/worktree"
)

// hasArchive reports whether removing the checkout has to ask about an
// archive script first. An unreadable configuration counts as one.
func (a *App) hasArchive(root string, info *worktree.Info) bool {
	if !info.ProjectSetup {
		return false
	}
	p, err := worktree.ReadProject(archiveSource(root, info))
	if err == nil {
		p, err = a.withOwnScripts(root, p)
	}
	return err != nil || p != nil && p.Scripts.Archive != ""
}

// archiveSource is the folder whose configuration archives the checkout.
func archiveSource(root string, info *worktree.Info) string {
	for _, name := range []string{"alcove.yaml", "orca.yaml"} {
		if _, err := os.Lstat(filepath.Join(info.Path, name)); !os.IsNotExist(err) {
			return info.Path
		}
	}
	return root
}

// archiveReviewed runs the approved archive script and returns the Git
// evidence to delete by: the script may write files, but a checkout that
// changed before it ran, or that it left with work in, is kept. The caller
// holds the checkout exclusively, and not wtMu: a script can take minutes.
func (a *App) archiveReviewed(root string, row SpaceRow) (worktree.Space, error) {
	if !a.hasArchive(root, &row.Info) {
		return row.Git, nil
	}
	now, err := worktree.InspectSpace(&row.Info, root)
	if err != nil {
		return now, err
	}
	if now != row.Git || now.Dirty {
		return now, errors.New("副本已变化或仍有未提交文件，请刷新")
	}
	if err := a.archiveProject(root, &row.Info); err != nil {
		return now, &archiveError{err}
	}
	after, err := worktree.InspectSpace(&row.Info, root)
	if err != nil {
		return after, err
	}
	if after.Dirty || after.Head != now.Head {
		return after, errors.New("归档脚本改动了副本，已保留")
	}
	return after, nil
}

// archiveError is a script that failed or lost its approval, as opposed to
// a checkout that is simply kept.
type archiveError struct{ err error }

func (e *archiveError) Error() string { return e.err.Error() }
func (e *archiveError) Unwrap() error { return e.err }

// planCopyRemoval picks the reviewed checkouts that may go with the
// workspace. All archive scripts are approved before any runtime stops, the
// first one runs or anything is deleted.
func (a *App) planCopyRemoval(w *workspace.Workspace, reviewed []SpaceRow) ([]SpaceRow, error) {
	var plan []SpaceRow
	for _, row := range reviewed {
		if row.Ref.Workspace != w.ID || !row.DropWithWorkspace() {
			continue
		}
		root, err := worktree.Available(w.Dir)
		if err != nil {
			return nil, nil // no repository to remove them from: all stay
		}
		// One that changed since the review stays: its script is not run,
		// so it is not asked about either.
		if now, err := worktree.InspectSpace(&row.Info, root); err != nil || now != row.Git {
			continue
		}
		if _, err := a.reviewArchive(root, &row.Info); err != nil {
			return nil, err
		}
		plan = append(plan, row)
	}
	return plan, nil
}

// Only a reviewed, still identical checkout can go. Remote callers without
// a review and tasks created during the undo window keep all their files.
// An error means an archive script failed, before anything was deleted.
func (a *App) removeWorkspaceWorktrees(w *workspace.Workspace, plan []SpaceRow) error {
	approved := make(map[tasks.Ref]SpaceRow)
	after := make(map[tasks.Ref]worktree.Space)
	keep := func(level string, info worktree.Info, why any) {
		a.pluginLog("host", level, fmt.Sprintf("workspace %s: keeping task worktree %s: %v", w.ID, info.Path, why))
	}
	for _, row := range plan {
		release, err := a.spaceUse.acquire(row.Info.Path, true)
		if err != nil {
			keep("warn", row.Info, err)
			continue
		}
		defer release()
		root, err := worktree.Available(w.Dir)
		if err != nil {
			keep("warn", row.Info, err)
			continue
		}
		git, err := a.archiveReviewed(root, row)
		var failed *archiveError
		if errors.As(err, &failed) {
			return err
		}
		if err != nil {
			keep("warn", row.Info, err)
			continue
		}
		approved[row.Ref], after[row.Ref] = row, git
	}
	a.wtMu.Lock()
	defer a.wtMu.Unlock()
	inv, err := a.spaceInventory()
	if err != nil {
		return err
	}
	for _, t := range inv.lists[w.ID] {
		if t.Worktree == nil {
			continue
		}
		ref := tasks.Ref{Workspace: w.ID, ID: t.ID}
		row, ok := approved[ref]
		if !ok {
			keep("info", *t.Worktree, "not reviewed for removal")
			continue
		}
		if err := a.dropReviewedCheckout(inv, w, t, row, after[ref]); err != nil {
			keep("warn", *t.Worktree, err)
		}
	}
	return nil
}
