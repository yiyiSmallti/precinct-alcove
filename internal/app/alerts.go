package app

import (
	"bytes"
	"crypto/rand"
	"encoding/json"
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
	targets map[string]pushTarget
	slots   chan struct{}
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

func (a *App) sendAlert(item mesh.TaskAlert) {
	if item.Message == "" {
		return
	}
	item.ID, item.At = rand.Text(), a.now().UnixMilli()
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
	if ev.Type == "user/message" {
		if ev.Data.Source.Kind != "user" && ev.Data.Source.Kind != "plugin" {
			return
		}
		switch {
		case followUp && index:
			a.alertAbout(mesh.AlertFollowUp, sid, "Index：收到补充，接着处理。")
		case followUp:
			a.alertAbout(mesh.AlertFollowUp, sid, "任务收到补充")
		case index:
			a.alertAbout(mesh.AlertStarted, sid, "Index：已收到任务，我开始处理了。")
		default:
			a.alertAbout(mesh.AlertStarted, sid, "已收到新任务")
		}
		return
	}
	switch ev.Data.Reason.Kind {
	case "completed":
		if index {
			a.alertAbout(mesh.AlertDone, sid, "Index：这轮处理完了。")
		} else {
			a.alertAbout(mesh.AlertDone, sid, "本轮处理已结束")
		}
	case "error":
		a.alertAbout(mesh.AlertFailed, sid, "任务执行失败，打开任务查看原因")
	case "aborted":
		a.alertAbout(mesh.AlertStopped, sid, "任务已停止")
	}
}
