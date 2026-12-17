package app

import (
	"strings"

	alrt "github.com/yiyiSmallti/precinct-alcove/internal/runtime"
)

// Workers stop when a tool needs the user's word. With Orchestration.Approve
// the coordinator may give it: once, for one request, with a reason the user
// gets to read.

// workerAsks is what a worker waits for the user to allow.
func (a *App) workerAsks(d orchDispatch) (alrt.ApprovalRequest, bool) {
	approvals, _ := a.remote.pending()
	for _, p := range approvals {
		if p.Request.SessionID == d.Job.Session {
			return p.Request, true
		}
	}
	return alrt.ApprovalRequest{}, false
}

func askWords(req alrt.ApprovalRequest) string {
	why := req.DisplayReason.Text("zh")
	if why == "" {
		why = req.Reason
	}
	return clipText(strings.TrimSpace(req.ToolName+"\n"+why), 2000)
}

func init() {
	orchWrite("orchestration worker-approve", func(q *controlCall, v *orchView, c orchCaller) (any, error) {
		d, err := q.dispatch(v)
		if err != nil {
			return nil, err
		}
		switch {
		case !q.a.orchLimits().Approve:
			return nil, refuse("approval_off", "等用户处理，或请用户在 设置 › 通用 › 命令行与编排 里打开", "用户没有允许主控审批")
		case q.str("from") != "":
			return nil, refuse("invalid_argument", "在你自己的会话里执行，不要写 --from", "审批不能替别人做")
		case d.ID == c.Dispatch || c.Address != v.leader[d.Job.Run] && (c.Dispatch == "" || c.Dispatch != d.t.Parent):
			return nil, refuse("not_coordinator", "", "只有派它的主控能审批")
		}
		ask, ok := q.a.workerAsks(d)
		if !ok || ask.RequestID != q.str("request") {
			return nil, refuse("approval_not_found", "用 check 看最新的消息", "没有等待审批的请求 %s", q.str("request"))
		}
		if err := q.a.remote.AnswerApprovalAs(ask.RequestID, alrt.AllowedOnce, "主控"); err != nil {
			return nil, refuse("approval_not_found", "", "%s", err.Error())
		}
		q.a.alertAbout("", d.Job.Session, "主控允许了「"+d.Job.Title+"」的一次操作："+clipText(strings.TrimSpace(q.str("reason")), 300))
		return map[string]any{"dispatch": d.ID, "request": ask.RequestID, "outcome": "allowed"}, nil
	})
}
