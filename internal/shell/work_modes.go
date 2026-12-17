package shell

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/permission"
	"github.com/yiyiSmallti/precinct-alcove/internal/runtime/events"
)

const (
	workGoal = "目标模式"
	workLoop = "循环模式"
	workPlan = "计划模式"
)

// A selection belongs to one composer and is consumed by its next send.
// Plan is derived from the real permission so approvals and device changes
// remain authoritative. Automatic work lives only in the desktop process.
type workOptions struct {
	mode       string
	limit      int
	interval   time.Duration
	beforePlan string
}

func (v *wsView) workOptions(t *taskView) *workOptions {
	if t != nil {
		return &t.work
	}
	return &v.work
}

func (s *Shell) workMode(v *wsView, t *taskView) string {
	if s.taskPermission(v, t) == permission.Plan {
		return workPlan
	}
	return v.workOptions(t).mode
}

func (s *Shell) chooseWorkMode(v *wsView, t *taskView, mode string) {
	o := v.workOptions(t)
	if mode == workPlan {
		s.setPermission(v, t, permission.Plan)
		return
	}
	if s.taskPermission(v, t) == permission.Plan {
		s.setPermission(v, t, o.afterPlan())
	}
	*o = workOptions{mode: mode, limit: 5, interval: 5 * time.Minute}
}

func (o workOptions) afterPlan() string {
	// Never silently restore unrestricted access after planning.
	switch o.beforePlan {
	case permission.ReadOnly, permission.Workspace, permission.AcceptEdits:
		return o.beforePlan
	}
	return permission.Ask
}

type workRun struct {
	workOptions
	text     string
	round    int
	received bool
	next     time.Time
	timer    *time.Timer
}

const goalNote = "\n\n【目标模式】在当前权限内推进上述目标，结合已有进展，避免重复已完成的操作。先验证结果，再说明证据和剩余工作。最后单独一行写【目标达成】、【需要协助】或【继续推进】。仅在仍有具体可执行的下一步时写【继续推进】。需要用户决定、受阻或没有新进展时写【需要协助】。"

// loopNote asks each round of a Loop to say how it went, so a failed round
// stands out in the transcript; it never stops the Loop.
const loopNote = "\n\n【循环执行】最后单独一行写【正常】或【异常】。结果失败、报错或需要用户关注时写【异常】。"

func (r *workRun) note() string {
	switch r.mode {
	case workGoal:
		return goalNote
	case workLoop:
		return loopNote
	}
	return ""
}

func (r *workRun) prompt() string { return r.text + r.note() }

// workMarkers are the lines a round's reply ends on for Alcove, not for the
// user: the round's divider says what they mean.
var workMarkers = []string{"【目标达成】", "【需要协助】", "【继续推进】", "【正常】", "【异常】"}

// workMarker splits a reply into its text and the marker its last line is
// ("" without one).
func workMarker(reply string) (text, marker string) {
	t := strings.TrimRight(reply, " \n")
	last := strings.TrimSpace(t[strings.LastIndexByte(t, '\n')+1:])
	if !slices.Contains(workMarkers, last) {
		return reply, ""
	}
	return strings.TrimRight(t[:len(t)-len(last)], " \n"), last
}

// A new user message from any other source supersedes automatic work.
// Workspace pins may precede the first prompt. Keep the model instructions
// out of the user's message in the transcript.
func (t *taskView) observeWork(entries []*events.Entry) {
	r := t.run
	if r == nil {
		return
	}
	for _, e := range entries {
		if e.Kind != events.User {
			continue
		}
		prompt := r.prompt()
		pinned := r.round == 1 && app.IsPinIntroTitle(e.Text) && strings.HasSuffix(e.Text, "\n\n"+prompt)
		if r.received || (e.Text != prompt && !pinned) {
			t.endWork("")
			return
		}
		r.received = true
		e.WorkRound, e.WorkMode = r.round, r.mode
		e.Text = strings.TrimSuffix(e.Text, r.note())
	}
}

func (t *taskView) endWork(note string) {
	if t.run != nil && t.run.timer != nil {
		t.run.timer.Stop()
	}
	t.run = nil
	t.workNote = note
	t.workStopped = note != ""
}

// Only the final answer of this turn can ask to continue. Tool results,
// partial streams, quotations and previous turns cannot schedule more work.
func (r *workRun) outcome(sess *events.Session) (note string, done bool) {
	if r.mode == workGoal {
		var last string
		for i := len(sess.Entries) - 1; i >= 0; i-- {
			e := sess.Entries[i]
			if e.Kind == events.User || e.Kind == events.Tool {
				break
			}
			if e.Kind == events.Assistant && !e.Streaming {
				reply := strings.TrimSpace(e.Text)
				last = strings.TrimSpace(reply[strings.LastIndexByte(reply, '\n')+1:])
				break
			}
		}
		switch last {
		case "【目标达成】":
			return tx("目标达成"), true
		case "【需要协助】":
			return tx("目标需要你协助"), false
		case "【继续推进】":
		default:
			return tx("未收到明确进度，已停止自动推进"), false
		}
	}
	if r.round >= r.limit {
		if r.mode == workGoal {
			return tx("目标未确认达成，已到轮数上限"), false
		}
		return fmt.Sprintf(tx("循环已跑完 %d 轮"), r.round), true
	}
	return "", false
}

func (s *Shell) workBlocked(v *wsView, t *taskView) bool {
	return s.quitting.Load() || s.views[v.ws.ID] != v || v.tasks[t.meta.ID] != t ||
		t.merging || t.stopping || t.err != "" || t.meta.HeldBy != "" || t.meta.HandedTo != "" ||
		t.meta.Permission == permission.Plan || t.session.AgentsRunning() > 0 || v.waiting(t) ||
		len(t.queued) > 0 || t.pendingImmediate != "" || len(t.steering) > 0 ||
		s.waitingFor(v, t) || s.App.TaskQueued(v.ws.ID, t.meta.ID)
}

func (s *Shell) workIdle(v *wsView, t *taskView) {
	r := t.run
	if r == nil {
		return
	}
	if !r.received || !t.session.TurnEnded() || endedShort(t.session) != nil || s.workBlocked(v, t) {
		t.endWork(tx("已停止自动执行"))
		return
	}
	if note, done := r.outcome(t.session); note != "" {
		t.endWork(note)
		t.workStopped = !done
		return
	}
	delay := r.interval
	if r.mode == workGoal {
		delay = 2 * time.Second
	}
	r.next = time.Now().Add(delay)
	r.timer = time.AfterFunc(delay, func() {
		s.post(func() {
			s.withLocalState(func() { s.nextWorkRound(v, t, r) })
		})
	})
}

func (s *Shell) nextWorkRound(v *wsView, t *taskView, r *workRun) {
	// Stop may race an already-posted timer. Each round has a new identity.
	if t.run != r || r.timer == nil {
		return
	}
	if t.starting || t.session.Running() || s.workBlocked(v, t) {
		t.endWork(tx("已停止自动执行"))
		return
	}
	next := &workRun{workOptions: r.workOptions, text: r.text, round: r.round + 1}
	s.sendLocalWithMode(v, t, r.text, "", false, next)
}

func (s *Shell) sendComposer(v *wsView, t *taskView, text string) {
	mode := s.workMode(v, t)
	if (mode == workGoal || mode == workLoop) && s.showsWorkMode(v, t) {
		o := v.workOptions(t)
		s.sendLocalWithMode(v, t, text, "", false, &workRun{workOptions: *o, text: text, round: 1})
		return
	}
	s.send(v, t, text)
}
