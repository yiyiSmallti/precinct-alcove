package app

import (
	"time"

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
	for i := len(a.grants) - 1; i >= 0; i-- {
		g := a.grants[i]
		if g.Plugin == plugin && g.Workspace == wsID && g.Worktree == name && g.WorktreeInfo != nil {
			info := *g.WorktreeInfo
			a.grantsMu.Unlock()
			return &info
		}
	}
	a.grantsMu.Unlock()
	// Grants are capped; the task records keep the worktree for longer.
	list, err := a.Tasks.List(wsID)
	if err != nil {
		return nil
	}
	want := pluginSlug(plugin) + "--" + name
	var found *worktree.Info
	var at time.Time
	for _, t := range list {
		if t.Source == plugin && t.Worktree != nil && t.Worktree.Name == want && (found == nil || t.UpdatedAt.After(at)) {
			info := *t.Worktree
			found, at = &info, t.UpdatedAt
		}
	}
	return found
}
