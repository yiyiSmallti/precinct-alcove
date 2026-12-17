package app

import (
	"context"
	"log"
	"time"

	alrt "github.com/yiyiSmallti/precinct-alcove/internal/runtime"
)

// RestoreBackgroundTasks runs at desktop startup. The preceding window
// may still be disconnecting when an update relaunches the desktop.
func (a *App) RestoreBackgroundTasks(ctx context.Context) {
	for delay := time.Second; ctx.Err() == nil; delay = min(30*time.Second, 2*delay) {
		if err := a.restoreTasks(ctx); err == nil {
			return
		} else if ctx.Err() == nil {
			log.Printf("接回后台任务失败，%v 后重试：%v", delay, err)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(delay):
		}
	}
}

// Restore the workspace identity before delivering buffered notifications.
// A removed workspace or a change of owner invalidates the old process.
func (a *App) restoreTasks(parent context.Context) error {
	ctx, cancel := context.WithTimeout(parent, 10*time.Second)
	defer cancel()
	return a.Runtimes.RestoreTasks(ctx, func(p *alrt.Process) bool {
		w, err := a.Workspaces.Find(p.Spec.Workspace)
		if err != nil || w.Dir != p.Spec.Cwd || w.Profile != p.Spec.Profile || ownerKey(w) != p.Spec.Owner {
			return false
		}
		if p.Spec.Owner != "" && a.orgBlocked(ctx, w) != "" {
			return false
		}
		ws := sidecarView(w)
		if p.Spec.Worktree != "" {
			ws.Worktree = p.Spec.Dir
		}
		a.opened(p, p.Spec.Key(), ws)
		return true
	})
}
