package shell

import (
	"fmt"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/mesh"
)

// showTaskAlert takes an alert of the app's (or of the device shown): the
// desktop hears its fixed words, and the window keeps it a few seconds for
// taskAlertToast, which says it in the task's state of the moment.
func (s *Shell) showTaskAlert(alert mesh.TaskAlert) {
	s.showTaskAlertFrom(alert, "")
}

// showTaskAlertFrom takes an alert from device ("": this computer). Local
// alerts are resolved against the local device even while the window shows
// another one; a remote device's alert is resolved against its own views.
func (s *Shell) showTaskAlertFrom(alert mesh.TaskAlert, device string) {
	if alert.Message == "" {
		return
	}
	noise := false
	if device != "" {
		if s.App != nil {
			// Told here too: this device's Index says no more of that step.
			s.App.IssueTold(alert.Issue, alert.IssueStep)
		}
		noise = s.execNoise(alert)
	} else {
		s.withLocalState(func() { noise = s.execNoise(alert) })
	}
	if noise {
		return
	}
	alert.Message = clipRunes(alert.Message, 100)
	s.taskAlert = alert
	s.alertVersion++
	version := s.alertVersion
	time.AfterFunc(7*time.Second, func() {
		s.post(func() {
			if s.alertVersion == version {
				s.taskAlert = mesh.TaskAlert{}
			}
		})
	})
	if device != "" {
		s.notifyTaskAlertFrom(alert, device)
	} else {
		s.withLocalState(func() { s.notifyTaskAlert(alert) })
	}
	s.syncDockBadge(false)
}

// alertTask is the task an alert is about, when the window has it.
func (s *Shell) alertTask(sid string) (*wsView, *taskView) {
	if sid == "" {
		return nil, nil
	}
	for _, v := range s.views {
		if tk, _, ok := v.owner(sid); ok {
			return v, tk
		}
	}
	return nil, nil
}

// execNoise reports an alert that tells only of a step of an executor a
// bot's card started: it got its message, a follow-up came, a turn ended.
// The bot carries on and nothing waits on the user; what does (a request, a
// failure, the card's own end) still tells.
func (s *Shell) execNoise(alert mesh.TaskAlert) bool {
	switch alert.Kind {
	case mesh.AlertStarted, mesh.AlertFollowUp, mesh.AlertDone:
	default:
		return false
	}
	ws, sid := "", alert.Session
	if v, tk := s.alertTask(sid); tk != nil {
		ws, sid = v.ws.ID, tk.meta.ID
	}
	_, ok := s.handCard(ws, sid)
	return ok
}

// alertMarks is the state an alert of each kind tells of: once the task is
// in another, the alert is stale and goes.
var alertMarks = map[string]mark{
	mesh.AlertStarted: markRun, mesh.AlertFollowUp: markRun, mesh.AlertApproval: markWait,
	mesh.AlertQuestion: markWait, mesh.AlertDone: markDone, mesh.AlertFailed: markFail, mesh.AlertStopped: markStop,
}

// taskAlertNow is what the alert says now, in the tone of its state, and the
// task it opens. A task the window has speaks through its status (statusOf),
// so the alert never says more or other than the task's own row: a turn that
// ended on a plan says 等你确认, not that it is done. Nothing is said for a
// task already in front of the user, on 看板 where every task's state is
// listed, or once the task has moved on to another state.
func (s *Shell) taskAlertNow() (text string, m mark, v *wsView, tk *taskView, ok bool) {
	a := s.taskAlert
	if a.Message == "" || s.page == PageTasks || s.page == PageWaiting {
		return "", 0, nil, nil, false
	}
	want, typed := alertMarks[a.Kind]
	if v, tk = s.alertTask(a.Session); tk != nil {
		st, has := s.statusOf(v, tk)
		shown := s.page == pageWS+v.ws.ID && v.current == tk.meta.ID
		if shown || !has || typed && st.mark != want && !(a.Kind == mesh.AlertDone && st.mark == markWait) {
			s.taskAlert = mesh.TaskAlert{}
			return "", 0, nil, nil, false
		}
		name := clipRunes(taskTitle(tk), 24)
		if o, owned := s.ownerOf(v, tk); owned && o.ofBot() {
			name = ownerTitle(o, tk, 20)
		}
		return fmt.Sprintf(tx("「%s」%s"), name, tx(st.word)), st.mark, v, tk, true
	}
	if !typed {
		want = markRest
	}
	// An executor's task the window has not loaded: named after its card.
	if it, owned := s.handCard("", a.Session); owned && want == markWait && s.cardWaits()[it.ID] > 0 {
		return fmt.Sprintf(tx("「%s」%s"), ownerTitle(s.cardOwner(it), nil, 20), tx(wordWaits)), want, nil, nil, true
	}
	if want == markWait && s.waitingSummary("").n == 0 {
		s.taskAlert = mesh.TaskAlert{}
		return "", 0, nil, nil, false
	}
	return tx(a.Message), want, nil, nil, true
}

// taskAlertToast is an alert over the page, under the title bar at the top
// right where the undo notice sits (below it when both are up): it covers
// nothing that moves, and the page under it never shifts.
func (s *Shell) taskAlertToast(c *ui.Context, pal *palette) {
	text, m, v, tk, ok := s.taskAlertNow()
	if !ok {
		return
	}
	top := float32(gutter + 72)
	if s.pendingUndo != nil {
		top += 52
	}
	t := c.Theme()
	floatSurface(c, pal, ui.Row(c).Key("task-alert").Absolute().Right(gutter+16).Top(top).Width(360).Gap(8).Padding(8, 8, 8, 12).AlignItems(ui.Center)).
		Border(1, markColor(c, pal, m).Alpha(0.28)).
		Transition(ui.ElementTransition{Enter: &ui.Motion{Opacity: 0, Y: -8}}).Children(func() {
		if m == markRest {
			ui.Icon(c, icInbox).Size(14, 14).TextColor(t.TextMuted).Shrink(0)
		} else {
			stateMark(c, pal, m)
		}
		ui.Text(c, text).FontSize(13).SingleLine().Ellipsis("…").Grow(1).MinWidth(0).Tooltip(text)
		if tk != nil && smallButton(c, btnGhost, tx("查看")).Clicked() {
			s.taskAlert = mesh.TaskAlert{}
			s.openTask(v, tk.meta.ID)
		}
		if smallIconButton(c, pal, icClose, tx("关闭")).Clicked() {
			s.taskAlert = mesh.TaskAlert{}
		}
	})
}
