package app

import (
	"bytes"
	"crypto/rand"
	"encoding/json"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/board"
	"github.com/yiyiSmallti/precinct-alcove/internal/mesh"
	alrt "github.com/yiyiSmallti/precinct-alcove/internal/runtime"
)

// Only fixed descriptions leave the host. Never include prompts or tool arguments.
type taskAlerts struct {
	sync.Mutex
	local   func(mesh.TaskAlert)
	history []mesh.TaskAlert
	issues  map[string]issueTold // by Issue id (issuenotice.go)
	push    pushState
}

func (a *App) SetTaskAlertHandler(f func(mesh.TaskAlert)) {
	a.alerts.Lock()
	a.alerts.local = f
	a.alerts.Unlock()
}

func (a *App) alert(message string) { a.alertAbout("", "", message) }

// alertWaiting is an alert of no kind about something that waits for the user.
func (a *App) alertWaiting(message string) {
	a.sendAlert(mesh.TaskAlert{Message: message, NeedsUser: true})
}

// alertAbout is an alert of a kind (mesh.Alert*) about a session.
func (a *App) alertAbout(kind, session, message string) {
	a.sendAlert(mesh.TaskAlert{Message: message, Kind: kind, Session: session})
}

// alertIn is alertAbout for a session whose workspace is known.
func (a *App) alertIn(ws, kind, session, message string) {
	a.sendAlert(mesh.TaskAlert{Message: message, Kind: kind, Session: session, Workspace: ws})
}

// alertAsk is alertIn for an approval or question that waits for an answer.
func (a *App) alertAsk(ws, kind, session, request, message string) {
	a.sendAlert(mesh.TaskAlert{Message: message, Kind: kind, Session: session, Workspace: ws, Request: request})
}

// alertWorkspace finds the workspace of a session: the one its plugin was
// let into, else the only one that lists it. "" when neither tells.
func (a *App) alertWorkspace(session string) string {
	if session == "" || a.Workspaces == nil || a.Tasks == nil {
		return ""
	}
	a.loadGrants()
	a.grantsMu.Lock()
	for _, g := range a.grants {
		if g.Session == session {
			a.grantsMu.Unlock()
			return g.Workspace
		}
	}
	a.grantsMu.Unlock()
	all, _ := a.Workspaces.All()
	found := ""
	for _, w := range all {
		if _, ok := a.Tasks.Get(w.ID, session); ok {
			if found != "" {
				return ""
			}
			found = w.ID
		}
	}
	return found
}

// alertIssue is alertAbout telling a step of the organisation's Issue
// (issuenotice.go); issue "" for a task that is none.
func (a *App) alertIssue(kind, session, issue, step, message string) {
	al := mesh.TaskAlert{Message: message, Kind: kind, Session: session}
	if issue != "" {
		al.Issue, al.IssueStep = issue, step
	}
	a.sendAlert(al)
}

func (a *App) sendAlert(item mesh.TaskAlert) {
	if item.Message == "" {
		return
	}
	item.ID, item.At = rand.Text(), a.now().UnixMilli()
	if item.Workspace == "" {
		item.Workspace = a.alertWorkspace(item.Session)
	}
	a.IssueTold(item.Issue, item.IssueStep)
	a.alerts.Lock()
	a.alerts.history = append([]mesh.TaskAlert{item}, a.alerts.history...)
	if len(a.alerts.history) > 50 {
		a.alerts.history = a.alerts.history[:50]
	}
	f := a.alerts.local
	a.alerts.Unlock()
	if f != nil {
		f(item)
	}
	if a.Mesh != nil {
		a.Mesh.BroadcastNotification(mesh.NotifyTaskAlert, item)
		a.pushAlert(item)
	}
}

func (a *App) RecentAlerts() []mesh.TaskAlert {
	a.alerts.Lock()
	defer a.alerts.Unlock()
	return append([]mesh.TaskAlert(nil), a.alerts.history...)
}

func taskTransition(before, after string) string {
	if before == after {
		return ""
	}
	switch after {
	case board.AwaitingStart:
		return "有任务等你确认开始"
	case board.Waiting:
		return "任务正在等你回复"
	case board.Done:
		return "任务已完成"
	case board.Failed:
		return "任务执行失败"
	case board.Cancelled:
		return "任务已取消"
	case board.Proposed, board.Queued, board.Running, board.Planning:
		if before == "" {
			return "已收到新任务"
		}
	}
	return ""
}

func (a *App) alertEvent(id string, e alrt.Event) {
	if e.Method != "session.event" || (!bytes.Contains(e.Params, []byte(`"user/message"`)) && !bytes.Contains(e.Params, []byte(`"turn/end"`))) {
		return
	}
	var p struct {
		SessionID string
		Event     struct {
			Type string
			Seq  int64
			Time json.RawMessage
			Data struct {
				Source struct{ Kind string }
				Reason struct{ Kind string }
			}
		}
	}
	if json.Unmarshal(e.Params, &p) != nil {
		return
	}
	ev := p.Event
	if ev.Type != "user/message" && ev.Type != "turn/end" {
		return
	}
	sid := p.SessionID
	if !strings.HasPrefix(sid, "chat-") && !strings.HasPrefix(sid, "task-") && !strings.HasPrefix(sid, "main-") {
		return
	}
	a.lifeMu.Lock()
	l := a.life[id]
	if l == nil || l.closed {
		a.lifeMu.Unlock()
		return
	}
	if l.alertSeq == nil {
		l.alertSeq = map[string]int64{}
	}
	if ev.Seq <= l.alertSeq[sid] {
		a.lifeMu.Unlock()
		return
	}
	// A message after an earlier one in the session is a follow-up, not a
	// new task.
	followUp := l.alertSeq[sid] > 0
	l.alertSeq[sid] = ev.Seq
	index := alrt.NormalizeKind(l.key.Kind) == alrt.KindIndex
	started := l.started
	ws := l.ws.ID
	a.lifeMu.Unlock()
	// Durable Index history may be replayed after a runtime restart.
	if len(ev.Time) > 0 {
		var at time.Time
		if json.Unmarshal(ev.Time, &at) != nil {
			var ms int64
			if json.Unmarshal(ev.Time, &ms) != nil {
				return
			}
			at = time.UnixMilli(ms)
		}
		if at.Before(started.Truncate(time.Millisecond)) {
			return
		}
	}
	// An executor a bot's card started tells the bot, not the user, that
	// it got its message or ended a turn: the card says when it is done or
	// waits on them. Its failures and stops still tell (the window names
	// the bot and the card).
	if (ev.Type == "user/message" || ev.Data.Reason.Kind == "completed") && a.handSession(ws, sid) {
		return
	}
	if ev.Type == "user/message" {
		if ev.Data.Source.Kind != "user" && ev.Data.Source.Kind != "plugin" {
			return
		}
		switch {
		case followUp && index:
			a.alertIn(ws, mesh.AlertFollowUp, sid, "Index：收到补充，接着处理。")
		case followUp:
			a.alertIn(ws, mesh.AlertFollowUp, sid, "任务收到补充")
		case index:
			a.alertIn(ws, mesh.AlertStarted, sid, "Index：已收到任务，我开始处理了。")
		default:
			a.alertIn(ws, mesh.AlertStarted, sid, "已收到新任务")
		}
		return
	}
	switch ev.Data.Reason.Kind {
	case "completed":
		if index {
			a.alertIn(ws, mesh.AlertDone, sid, "Index：这轮处理完了。")
		} else {
			a.alertIn(ws, mesh.AlertDone, sid, "本轮处理已结束")
		}
	case "error":
		a.alertIn(ws, mesh.AlertFailed, sid, "任务执行失败，打开任务查看原因")
	case "aborted":
		a.alertIn(ws, mesh.AlertStopped, sid, "任务已停止")
	}
}

// handSession reports whether session sid of workspace ws is an executor a
// bot's card started: one a card's hand lists here, or one this device runs
// for another device's card (a hosted hand).
func (a *App) handSession(ws, sid string) bool {
	if a.Board == nil {
		return false // no board, no cards to start executors
	}
	is := func(e board.HandExec) bool { return e.SessionID == sid && e.WorkspaceID == ws }
	cards, _ := a.homeCardList()
	for _, c := range cards {
		if c.Hand != nil && slices.ContainsFunc(c.Hand.Executors, is) {
			return true
		}
	}
	a.hands.mu.Lock()
	defer a.hands.mu.Unlock()
	a.handsLoad()
	for _, h := range a.hands.hosted {
		for _, e := range h.Executors {
			if e.SessionID == sid && e.WorkspaceID == ws {
				return true
			}
		}
	}
	return false
}
