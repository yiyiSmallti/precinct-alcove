package shell

import (
	"strings"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
)

// An approval in 待处理 takes a reason with its 拒绝: what is written on the
// line under it when 拒绝 is pressed. The agent is told the reason once the
// step is refused (App.TellAfterRefusal).

// tellAfterRefusal is App.TellAfterRefusal; tests see what it is told.
var tellAfterRefusal = (*app.App).TellAfterRefusal

func denyDraftKey(a *approval) string { return "opinion:ap:" + a.req.RequestID }

// opinionHint is the line's placeholder: on an approval, what it is with 拒绝.
func opinionHint(key string) string {
	if strings.HasPrefix(key, "ap:") {
		return tx("写一句意见回车发回任务，或写好理由再点拒绝")
	}
	return tx("或写一句意见，回车发回任务")
}

// denyReason sends the reason written for a refused approval, if any.
func (s *Shell) denyReason(a *approval) {
	draft := s.inboxText(denyDraftKey(a))
	reason := strings.TrimSpace(*draft)
	*draft = ""
	if reason == "" || s.App == nil {
		return
	}
	v, tk := s.taskForSession(a.req.SessionID)
	if tk == nil {
		return
	}
	text := tx("我拒绝了刚才那一步，理由：") + reason
	if s.isRemote() {
		s.queueMessage(v, tk, text)
		return
	}
	tellAfterRefusal(s.App, v.ws.ID, tk.meta.ID, text)
}
