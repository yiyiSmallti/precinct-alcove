package app

import (
	"github.com/yiyiSmallti/precinct-alcove/internal/core/worktree"
)

// PanelTaskWorktree resolves a panel task's worktree name to the worktree
// the plugin's task.start created in that workspace, if any — the diff
// view's entry on plugin rows.
func (a *App) PanelTaskWorktree(plugin, wsID, name string) *worktree.Info {
	if name == "" || wsID == "" {
		return nil
	}
	a.loadGrants()
	a.grantsMu.Lock()
	defer a.grantsMu.Unlock()
	for i := len(a.grants) - 1; i >= 0; i-- {
		g := a.grants[i]
		if g.Plugin == plugin && g.Workspace == wsID && g.Worktree == name && g.WorktreeInfo != nil {
			info := *g.WorktreeInfo
			return &info
		}
	}
	return nil
}
