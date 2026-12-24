package app

import (
	"errors"
	"log"
	"os"
	"path/filepath"
	"strings"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/tasks"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/workspace"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/worktree"
)

// WorktreeAvailable reports whether the workspace can grow task worktrees;
// the error text is the user-facing reason when it cannot.
func (a *App) WorktreeAvailable(wsID string) (string, error) {
	w, err := a.Workspaces.Find(wsID)
	if err != nil {
		return "", err
	}
	if w.OwnerName() != workspace.Personal {
		return "", noWorktree(w)
	}
	return worktree.Available(w.Dir)
}

// PrepareWorktree creates the task's worktree (branch alcove/<task id> under
// the data directory) and returns it for the task record.
func (a *App) PrepareWorktree(w *workspace.Workspace, taskID string) (*worktree.Info, error) {
	if w.OwnerName() != workspace.Personal {
		return nil, noWorktree(w)
	}
	root, err := worktree.Available(w.Dir)
	if err != nil {
		return nil, err
	}
	parent, err := a.prepareWorktreeParent(w, root)
	if err != nil {
		return nil, err
	}
	info, err := worktree.Create(root, parent, taskID, "alcove/"+taskID)
	if err != nil {
		return nil, err
	}
	info.Placed = a.placed(parent)
	rel, err := worktree.Rel(root, w.Dir)
	if err != nil {
		return nil, err
	}
	info.Rel = rel
	return info, nil
}

// worktreeWritableEnv is ALCOVE_WORKTREE_GIT_WRITABLE for executors that
// sandbox per path: the git common-dir paths a commit inside the worktree
// writes, joined by os.PathListSeparator.
func worktreeWritableEnv(wt *worktree.Info, repoDir string) (string, error) {
	common, err := worktree.CommonDir(repoDir)
	if err != nil {
		return "", err
	}
	g, err := worktree.WritableForTask(wt, common)
	if err != nil {
		return "", err
	}
	return "ALCOVE_WORKTREE_GIT_WRITABLE=" + strings.Join(g.Paths, string(os.PathListSeparator)), nil
}

// worktreeBusy reports whether any executor in the workspace's worktree
// name has a session running: tasks of one worktree may use different ones.
func (a *App) worktreeBusy(w *workspace.Workspace, name string) bool {
	for _, key := range a.Runtimes.Keys() {
		if key.Cwd == w.Dir && key.Worktree == name {
			if p := a.Runtimes.Get(key); p != nil && p.Busy() {
				return true
			}
		}
	}
	return false
}

// MergeTask merges the task's worktree branch into the workspace's
// checked-out branch.
func (a *App) MergeTask(w *workspace.Workspace, task *tasks.Task) error {
	if task.Worktree == nil {
		return errors.New("这个任务没在独立副本里跑")
	}
	if a.worktreeBusy(w, task.Worktree.Name) {
		return errors.New("任务还在运行，等它结束后再合并")
	}
	a.exportDiff(w, task, "merge")
	root, err := worktree.Available(w.Dir)
	if err != nil {
		return err
	}
	return worktree.Merge(task.Worktree, root, task.Title, a.projectOptions(w.ID).GitConfig()...)
}

// DeleteTask forgets the task. Keep a shared checkout and its processes
// until the last task referencing it is removed.
func (a *App) DeleteTask(w *workspace.Workspace, task *tasks.Task, discard bool) error {
	// A prompt still queued for the task must not run once it is gone.
	a.queueCancelTask(w.ID, task.ID)
	if err := a.deleteTask(w, task, discard); err != nil {
		return err
	}
	a.live.drop(w.ID, task.ID)
	a.exportEnd(w, task)
	if w.Isolation != nil && w.Isolation.Session == task.ID {
		a.Runtimes.StopWorkspace(w.Profile, w.Dir)
		a.removeIsolatedState(w)
	} else {
		a.removeIndexSession(task)
	}
	return nil
}

// removeIndexSession removes the conversation Index kept for the task:
// its session folder under the Index home is named by the task's id, and
// nothing reads it once the task is gone. The task is already removed, so
// a folder that cannot go is only logged.
func (a *App) removeIndexSession(task *tasks.Task) {
	if task.RuntimeKind() != "index" || !filepath.IsLocal(task.ID) || filepath.Base(task.ID) != task.ID {
		return
	}
	if err := os.RemoveAll(filepath.Join(a.Layout.IndexHome(), "sessions", task.ID)); err != nil {
		log.Printf("alcove: removing Index session of deleted task %s: %v", task.ID, err)
	}
}

func (a *App) deleteTask(w *workspace.Workspace, task *tasks.Task, discard bool) error {
	if err := a.removeTaskLayer(w, task.ID, discard); err != nil {
		return err
	}
	if task.Worktree != nil {
		// What the worktree holds goes with the conversation before it
		// is removed (ADR 0013 §3).
		a.exportDiff(w, task, "end")
	}
	if task.Worktree != nil {
		a.wtMu.Lock()
		defer a.wtMu.Unlock()
		if done, err := a.removeTaskReference(w, task); done || err != nil {
			return err
		}
		// Refuse before stopping anything: a refused delete leaves the
		// task running as it was.
		if err := a.checkTaskWorktree(w, task, discard); err != nil {
			return err
		}
		if err := a.stopWorktreeRuntimes(w, task.Worktree.Name); err != nil {
			return err
		}
		// An archive script can run for minutes: other repositories' tasks
		// must not wait for it. Another task may have taken this checkout
		// meanwhile, so look again before deleting anything.
		a.wtMu.Unlock()
		err := a.archiveTask(w, task)
		a.wtMu.Lock()
		if err != nil {
			return err
		}
		if done, err := a.removeTaskReference(w, task); done || err != nil {
			return err
		}
		if err := a.stopWorktreeRuntimes(w, task.Worktree.Name); err != nil {
			return err
		}
		if err := a.removeTaskWorktree(w, task, discard); err != nil {
			return err
		}
		a.clearChatFiles(task.Worktree.Dir(), w.Dir)
	}
	return a.Tasks.Remove(w.ID, task.ID)
}

// removeTaskReference is done when the task's checkout is not to be removed:
// the record is gone already, or another task still uses the checkout and
// only this record goes. The caller holds wtMu.
func (a *App) removeTaskReference(w *workspace.Workspace, task *tasks.Task) (done bool, err error) {
	list, err := a.Tasks.List(w.ID)
	if err != nil {
		return false, err
	}
	found, shared := false, false
	for _, other := range list {
		if other.Worktree == nil || other.Worktree.Path != task.Worktree.Path {
			continue
		}
		if other.ID == task.ID {
			found = true
		} else {
			shared = true
		}
	}
	if !found {
		return true, nil
	}
	if shared {
		return true, a.Tasks.Remove(w.ID, task.ID)
	}
	return false, nil
}

// archiveTask runs the approved archive script, if the project has one.
func (a *App) archiveTask(w *workspace.Workspace, task *tasks.Task) error {
	root, err := worktree.Available(w.Dir)
	if err != nil {
		return nil // removeTaskWorktree decides about the files left
	}
	return a.archiveProject(root, task.Worktree)
}

// stopWorktreeRuntimes stops every runtime running in the workspace's
// worktree name, whatever task, kind or profile started it: a process left
// in the folder keeps it from being removed (on Windows it cannot be).
func (a *App) stopWorktreeRuntimes(w *workspace.Workspace, name string) error {
	var errs []error
	for _, key := range a.Runtimes.Keys() {
		if key.Cwd == w.Dir && key.Worktree == name {
			errs = append(errs, a.Runtimes.Stop(key))
		}
	}
	return errors.Join(errs...)
}

func (a *App) checkTaskWorktree(w *workspace.Workspace, task *tasks.Task, force bool) error {
	if force {
		return nil
	}
	root, err := worktree.Available(w.Dir)
	if err != nil {
		return errors.New("这个任务还有没合并的改动")
	}
	dirty, unmerged, err := worktree.Status(task.Worktree, root)
	if err != nil {
		return err
	}
	if dirty || unmerged != 0 {
		return errors.New("这个任务还有没合并的改动")
	}
	return nil
}

func (a *App) removeTaskWorktree(w *workspace.Workspace, task *tasks.Task, force bool) error {
	root, err := worktree.Available(w.Dir)
	if err != nil {
		// The workspace is no longer a usable repository: nothing to merge
		// into, so the files on disk are all that is left.
		if !force {
			return errors.New("这个任务还有没合并的改动")
		}
		return worktree.RemoveFiles(task.Worktree)
	}
	return worktree.Remove(task.Worktree, root, force)
}
