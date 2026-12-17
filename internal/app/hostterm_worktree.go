package app

import (
	"errors"
	"path/filepath"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/tasks"
	"github.com/yiyiSmallti/precinct-alcove/internal/termsess"
)

// Keep the worktree on the terminal's own task for resume and for the
// reference check when the originating task is removed.
func (h *HostTerminals) terminalWorkDir(wsID, root, source string, meta *tasks.Task) (string, error) {
	if source != "" {
		parent, ok := h.a.Tasks.Get(wsID, source)
		if meta.Terminal.Program != termsess.Shell || !ok || parent.Worktree == nil {
			return "", errors.New("找不到当前任务的独立副本，无法打开终端")
		}
		meta.Worktree = parent.Worktree
	}
	if meta.Worktree == nil {
		return root, nil
	}
	if !filepath.IsAbs(meta.Worktree.Path) {
		return "", errors.New("任务的独立副本路径无效")
	}
	return meta.Worktree.Dir(), nil
}
