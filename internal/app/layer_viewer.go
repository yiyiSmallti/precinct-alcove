package app

import (
	"context"
	"fmt"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/worktree"
)

func (a *App) LayerViewer(ctx context.Context, wsID, sid string) (*worktree.Viewer, error) {
	w, err := a.Workspaces.Find(wsID)
	if err != nil {
		return nil, err
	}
	paths, err := a.Layers.Changed(ctx, layerWorkspace(w), sid)
	if err != nil {
		return nil, err
	}
	s, ok := a.Layers.Get(wsID, sid)
	if !ok {
		return nil, fmt.Errorf("会话层已关闭")
	}
	return worktree.LayerViewer(w.Dir, s.Mount, paths)
}

// WorkspaceViewer is WorkspaceDiff for the diff viewer: the index and every
// later read of a base file are anchored in the host's workspace record.
func (a *App) WorkspaceViewer(wsID string, wt worktree.Info) (*worktree.Viewer, error) {
	w, err := a.Workspaces.Find(wsID)
	if err != nil {
		return nil, err
	}
	return worktree.OpenLinkedViewer(wt, w.Dir)
}
