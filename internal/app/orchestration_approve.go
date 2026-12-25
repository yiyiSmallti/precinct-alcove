package app

import (
	"strings"

	"github.com/yiyiSmallti/precinct-alcove/internal/mesh"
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

// coordinatorAsk is the request a coordinator answers for its worker: one
// it dispatched, waiting on the request the call names.
func (q *controlCall) coordinatorAsk(v *orchView, c orchCaller) (orchDispatch, alrt.ApprovalRequest, error) {
	d, err := q.dispatch(v)
	if err != nil {
		return d, alrt.ApprovalRequest{}, err
	}
	switch {
	case q.str("from") != "":
		return d, alrt.ApprovalRequest{}, refuse("invalid_argument", "在你自己的会话里执行，不要写 --from", "审批不能替别人做")
	case d.ID == c.Dispatch || c.Address != v.leader[d.Job.Run] && (c.Dispatch == "" || c.Dispatch != d.t.Parent):
		return d, alrt.ApprovalRequest{}, refuse("not_coordinator", "", "只有派它的主控能审批")
	}
	ask, ok := q.a.workerAsks(d)
	if !ok || ask.RequestID != q.str("request") {
		return d, alrt.ApprovalRequest{}, refuse("approval_not_found", "用 check 看最新的消息", "没有等待审批的请求 %s", q.str("request"))
	}
	return d, ask, nil
}

func init() {
	orchWrite("orchestration worker-approve", func(q *controlCall, v *orchView, c orchCaller) (any, error) {
		if !q.a.orchLimits().Approve {
			if _, err := q.dispatch(v); err != nil {
				return nil, err
			}
			return nil, refuse("approval_off", "等用户处理，或请用户在 设置 › 通用 › 命令行与编排 里打开", "用户没有允许主控审批")
		}
		d, ask, err := q.coordinatorAsk(v, c)
		if err != nil {
			return nil, err
		}
		if err := q.a.remote.AnswerApprovalAs(ask.RequestID, alrt.AllowedOnce, "主控"); err != nil {
			return nil, refuse("approval_not_found", "", "%s", err.Error())
		}
		q.a.sendAlert(mesh.TaskAlert{Session: d.Job.Session, Push: "主控允许了任务的一次操作",
			Message: "主控允许了「" + d.Job.Title + "」的一次操作：" + clipText(strings.TrimSpace(q.str("reason")), 300)})
		return map[string]any{"dispatch": d.ID, "request": ask.RequestID, "outcome": "allowed"}, nil
	})
	// Saying no keeps nothing from the user, so it needs no setting; the
	// worker is told why, and goes on another way.
	orchWrite("orchestration worker-deny", func(q *controlCall, v *orchView, c orchCaller) (any, error) {
		reason := strings.TrimSpace(q.str("reason"))
		if err := checkText("--reason ", reason); err != nil {
			return nil, err
		}
		d, ask, err := q.coordinatorAsk(v, c)
		if err != nil {
			return nil, err
		}
		if err := q.a.remote.AnswerApprovalAs(ask.RequestID, alrt.Rejected, "主控"); err != nil {
			return nil, refuse("approval_not_found", "", "%s", err.Error())
		}
		why := clipText(reason, 2000)
		_, err = q.a.mailbox().Send(Mail{ID: requestID("msg_", q.Request), Run: d.Job.Run, From: c.Address, To: "dispatch:" + d.ID,
			Type: mailStatus, Priority: "high", Task: d.Job.Task, Dispatch: d.ID,
			Subject: "主控拒绝了你的一次操作：" + oneLineClip(ask.ToolName, 60),
			Body:    "理由：" + why + "\n换一种在任务范围内的做法继续；做不下去就用 worker_done 说明。"})
		if err != nil {
			return nil, err
		}
		q.a.sendAlert(mesh.TaskAlert{Session: d.Job.Session, Push: "主控拒绝了任务的一次操作",
			Message: "主控拒绝了「" + d.Job.Title + "」的一次操作：" + clipText(reason, 300)})
		return map[string]any{"dispatch": d.ID, "request": ask.RequestID, "outcome": "denied"}, nil
	})
}
