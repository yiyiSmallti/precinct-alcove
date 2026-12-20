package shell

import (
	"github.com/yiyiSmallti/precinct-alcove/internal/core/githistory"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/workspace"
)

type gitFilter struct {
	mode githistory.FilterMode
	refs []string
}

func gitReadOnly(s *Shell, v *wsView, tk *taskView) bool {
	return gitReadOnlyWhy(s, v, tk) != ""
}

// gitReadOnlyWhy says why Git cannot be written here, or "".
func gitReadOnlyWhy(s *Shell, v *wsView, tk *taskView) string {
	switch {
	case v.ws.OwnerName() != workspace.Personal:
		return orgFilesManaged()
	case tk != nil && s.readOnly(tk):
		return tx("当前任务为只读，不能执行 Git 写入操作。")
	}
	return ""
}

func (s *Shell) closeGitHistory() {
	if gh := s.gitHistory; gh != nil {
		if gh.cancelPage != nil {
			gh.cancelPage()
		}
		if gh.cancelDiff != nil {
			gh.cancelDiff()
		}
		s.gitHistory = nil
	}
}

// A sidebar navigation or a device switch invalidates the whole view,
// including any pending confirmation for the previous worktree.
func (s *Shell) gitHistoryCurrent() bool {
	gh := s.gitHistory
	if gh == nil {
		return false
	}
	v := s.views[gh.wsID]
	if s.isRemote() || v == nil || v != gh.owner || s.page != pageWS+gh.wsID || v.tasks[v.current] != gh.task || taskDir(v, gh.task) != gh.dir {
		s.closeGitHistory()
		return false
	}
	gh.readOnly = gitReadOnly(s, v, gh.task)
	return true
}

func (gh *gitHistoryOverlayState) blocked() bool { return gh.actionBusy || gh.readOnly || gh.loading }

func (s *Shell) gitActionAllowed(gh *gitHistoryOverlayState) bool {
	if s.gitHistory != gh || !s.gitHistoryCurrent() || gh.blocked() {
		return false
	}
	for _, tk := range gh.owner.tasks {
		if taskDir(gh.owner, tk) == gh.dir && (tk.starting || tk.session.Running()) {
			gh.statusLevel, gh.statusMsg = "warn", tx("助手正在这个目录中执行任务，请等任务结束后再操作。")
			return false
		}
	}
	return true
}
