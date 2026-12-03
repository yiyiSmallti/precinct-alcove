package app

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/tasks"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/workspace"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/worktree"
	alrt "github.com/yiyiSmallti/precinct-alcove/internal/runtime"
)

// WorktreeAvailable reports whether the workspace can grow task worktrees;
// the error text is the user-facing reason when it cannot.
func (a *App) WorktreeAvailable(wsID string) (string, error) {
	w, err := a.Workspaces.Find(wsID)
	if err != nil {
		return "", err
	}
	if w.OwnerName() != workspace.Personal {
		return "", errors.New("挂载的工作区不能用独立 worktree")
	}
	return worktree.Available(w.Dir)
}

// PrepareWorktree creates the task's worktree (branch alcove/<task id> under
// the data directory) and returns it for the task record.
func (a *App) PrepareWorktree(w *workspace.Workspace, taskID string) (*worktree.Info, error) {
	if w.OwnerName() != workspace.Personal {
		return nil, errors.New("挂载的工作区不能用独立 worktree")
	}
	root, err := worktree.Available(w.Dir)
	if err != nil {
		return nil, err
	}
	info, err := worktree.Create(root, a.Layout.Worktrees(), taskID, "alcove/"+taskID)
	if err != nil {
		return nil, err
	}
	rel, err := worktree.Rel(root, w.Dir)
	if err != nil {
		return nil, err
	}
	info.Rel = rel
	return info, nil
}

// canonical resolves symlinks; a path that does not exist yet resolves its
// parent instead (the lock file of a commit).
func canonical(path string) string {
	if r, err := filepath.EvalSymlinks(path); err == nil {
		return r
	}
	dir, base := filepath.Split(path)
	if r, err := filepath.EvalSymlinks(strings.TrimSuffix(dir, string(filepath.Separator))); err == nil {
		return filepath.Join(r, base)
	}
	return path
}

// worktreeWritableEnv is ALCOVE_WORKTREE_GIT_WRITABLE for executors that
// sandbox per path: the git common-dir paths a commit inside the worktree
// writes (the spike's narrowest clean set), joined by os.PathListSeparator.
func worktreeWritableEnv(wt *worktree.Info) (string, error) {
	common, err := worktree.CommonDir(wt.Path)
	if err != nil {
		return "", err
	}
	name, err := worktree.GitWorktreeName(wt.Path)
	if err != nil {
		return "", err
	}
	common = canonical(common)
	paths := []string{
		filepath.Join(common, "objects"),
		filepath.Join(common, "refs", "heads", "alcove"),
		filepath.Join(common, "logs", "refs", "heads", "alcove"),
		filepath.Join(common, "worktrees", name),
		filepath.Join(common, "packed-refs.lock"),
	}
	for i, p := range paths {
		paths[i] = canonical(p)
	}
	return "ALCOVE_WORKTREE_GIT_WRITABLE=" + strings.Join(paths, string(os.PathListSeparator)), nil
}

// TaskRuntimeBusy reports whether the task's runtime has a session running.
func (a *App) TaskRuntimeBusy(w *workspace.Workspace, task *tasks.Task) bool {
	k := alrt.Key{Profile: w.Profile, Cwd: w.Dir, Kind: alrt.NormalizeKind(task.RuntimeKind())}
	if task.Worktree != nil {
		k.Worktree = task.Worktree.Name
	}
	p := a.Runtimes.Get(k)
	return p != nil && p.Busy()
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
		return errors.New("这个任务没有独立 worktree")
	}
	if a.worktreeBusy(w, task.Worktree.Name) {
		return errors.New("任务还在运行，等它结束后再合并")
	}
	root, err := worktree.Available(w.Dir)
	if err != nil {
		return err
	}
	return worktree.Merge(task.Worktree, root, task.Title)
}

// DeleteTask forgets the task. Keep a shared checkout and its processes
// until the last task referencing it is removed.
func (a *App) DeleteTask(w *workspace.Workspace, task *tasks.Task, discard bool) error {
	// A prompt still queued for the task must not run once it is gone.
	a.queueCancelTask(w.ID, task.ID)
	if task.Worktree != nil {
		a.wtMu.Lock()
		defer a.wtMu.Unlock()
		list, err := a.Tasks.List(w.ID)
		if err != nil {
			return err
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
			return nil
		}
		if shared {
			return a.Tasks.Remove(w.ID, task.ID)
		}
		// Refuse before stopping anything: a refused delete leaves the
		// task running as it was.
		if err := a.checkTaskWorktree(w, task, discard); err != nil {
			return err
		}
		if err := a.stopWorktreeRuntimes(w, task.Worktree.Name); err != nil {
			return err
		}
		if err := a.removeTaskWorktree(w, task, discard); err != nil {
			return err
		}
	}
	return a.Tasks.Remove(w.ID, task.ID)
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
		return errors.New("这个任务的 worktree 有未合并的改动")
	}
	dirty, unmerged, err := worktree.Status(task.Worktree, root)
	if err != nil {
		return err
	}
	if dirty || unmerged != 0 {
		return errors.New("这个任务的 worktree 有未合并的改动")
	}
	return nil
}

func (a *App) removeTaskWorktree(w *workspace.Workspace, task *tasks.Task, force bool) error {
	root, err := worktree.Available(w.Dir)
	if err != nil {
		// The workspace is no longer a usable repository: nothing to merge
		// into, so the files on disk are all that is left.
		if !force {
			return errors.New("这个任务的 worktree 有未合并的改动")
		}
		return worktree.RemoveFiles(task.Worktree)
	}
	return worktree.Remove(task.Worktree, root, force)
}

// removeWorkspaceWorktrees drops the clean, merged worktrees of the
// workspace's tasks; the rest stay on disk, their paths logged.
func (a *App) removeWorkspaceWorktrees(w *workspace.Workspace) {
	list, err := a.Tasks.List(w.ID)
	if err != nil {
		return
	}
	root, rootErr := worktree.Available(w.Dir)
	for i := range list {
		t := &list[i]
		if t.Worktree == nil {
			continue
		}
		if rootErr != nil {
			a.pluginLog("host", "info", fmt.Sprintf("workspace %s: keeping task worktree %s (workspace is no longer a git repository)", w.ID, t.Worktree.Path))
			continue
		}
		dirty, unmerged, err := worktree.Status(t.Worktree, root)
		if err != nil || dirty || unmerged != 0 {
			a.pluginLog("host", "info", fmt.Sprintf("workspace %s: keeping task worktree %s (unmerged or unclean)", w.ID, t.Worktree.Path))
			continue
		}
		if err := a.stopWorktreeRuntimes(w, t.Worktree.Name); err != nil {
			a.pluginLog("host", "warn", fmt.Sprintf("workspace %s: stopping runtimes in task worktree %s: %v", w.ID, t.Worktree.Path, err))
		}
		if err := worktree.Remove(t.Worktree, root, false); err != nil {
			a.pluginLog("host", "warn", fmt.Sprintf("workspace %s: removing task worktree %s: %v", w.ID, t.Worktree.Path, err))
		}
	}
}
