package shell

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/permission"
	alrt "github.com/yiyiSmallti/precinct-alcove/internal/runtime"
	"github.com/yiyiSmallti/precinct-alcove/internal/runtime/events"
)

type recoveryState struct {
	workers               sync.WaitGroup
	beat                  *time.Timer
	store                 *app.RecoveryStore
	turns                 map[*taskView]*turnWatch
	lastBeat, settleUntil time.Time
	offline               bool
	slots                 chan struct{}
}

type recoveryPhase uint8

const (
	observing recoveryPhase = iota
	pendingResume
	openingSession
	submittingResume
	awaitingConsent
	stoppingStall
)

type turnWatch struct {
	timer                    *time.Timer
	record                   app.RecoveryTurn
	phase                    recoveryPhase
	due                      time.Time
	note                     string
	child                    string
	stalled, retry, idleOnly bool
	cancel                   context.CancelFunc
}

func turnRecord(v *wsView, t *taskView) app.RecoveryTurn {
	return app.NewRecoveryTurn(v.ws.ID, v.ws.Dir, v.ws.OwnerName(), t.meta)
}

// StartRecovery runs after the host has reaped orphan processes and loaded
// the workspace index. A window mirroring a resident host must not run it.
func (s *Shell) StartRecovery() {
	store, err := s.App.LoadRecovery()
	offline := !app.NetworkUp()
	s.post(func() {
		if err != nil {
			s.notice = "无法读取回合恢复记录：" + describe(err)
			return
		}
		if s.startErr != "" || s.recovery.store != nil || s.quitting.Load() {
			return
		}
		s.recovery = recoveryState{store: store, offline: offline, turns: map[*taskView]*turnWatch{}, slots: make(chan struct{}, 3), lastBeat: s.nowT()}
		s.withLocalState(func() {
			for _, r := range store.Turns {
				v := s.view(r.Workspace)
				if v == nil {
					continue
				}
				t := v.tasks[r.Session]
				if t == nil || t.session.Running() || t.starting || !r.Matches(turnRecord(v, t)) || !s.App.ManagedTask(t.meta) {
					s.persistTurn(r, false)
					continue
				}
				w := &turnWatch{record: r, phase: pendingResume, due: r.Reset, note: "上次退出时回合中断"}
				s.recovery.turns[t] = w
				if !s.autoAllowed(w) {
					w.phase = awaitingConsent
				}
				s.resumeDue(v, t, w)
				if !w.due.IsZero() {
					s.scheduleTurn(v, t, w)
				}
			}
		})
		s.scheduleBeat()
	})
}

// StopRecovery waits for open requests before App.Close takes its final
// process snapshot. Quitting keeps the turn journal for the next launch.
func (s *Shell) StopRecovery() {
	s.mu.Lock()
	if s.recovery.beat != nil {
		s.recovery.beat.Stop()
	}
	for _, w := range s.recovery.turns {
		w.detach()
	}
	s.mu.Unlock()
	s.recovery.workers.Wait()
}

func (w *turnWatch) detach() {
	if w.timer != nil {
		w.timer.Stop()
		w.timer = nil
	}
	if w.cancel != nil {
		w.cancel()
		w.cancel = nil
	}
}

func (s *Shell) autoAllowed(w *turnWatch) bool {
	store := s.recovery.store
	if w.record.Confirm {
		return false
	}
	if !w.record.Reset.IsZero() {
		return !store.ManualLimit
	}
	return !store.ManualResume && w.record.NetworkFailures <= 3
}

func (s *Shell) persistTurn(r app.RecoveryTurn, keep bool) bool {
	if err := s.recovery.store.Record(r, keep); err != nil {
		s.notice = "无法保存回合恢复记录：" + describe(err)
		return false
	}
	return true
}

func (s *Shell) forgetTurn(t *taskView) {
	if w := s.recovery.turns[t]; w != nil {
		w.detach()
		delete(s.recovery.turns, t)
		if !w.idleOnly {
			s.persistTurn(w.record, false)
		}
	}
}

func (s *Shell) requireConsent(t *taskView) {
	if w := s.recovery.turns[t]; w != nil && !w.record.Confirm && !w.idleOnly {
		w.record.Confirm = true
		s.persistTurn(w.record, true)
	}
}

// Only applied events count. A replayed turn/end or a duplicate status must
// neither settle a new turn nor schedule a second continuation.
func (s *Shell) observeTurn(v *wsView, t *taskView, e alrt.Event, wasRunning bool, prev int) {
	if s.recovery.store == nil || s.quitting.Load() {
		return
	}
	w := s.recovery.turns[t]
	if !wasRunning && t.session.Running() {
		if t.stopping || t.botTurn || !s.App.ManagedTask(t.meta) {
			return
		}
		r := turnRecord(v, t)
		if w != nil {
			if w.phase == submittingResume {
				r.NetworkFailures = w.record.NetworkFailures
			}
			if w.timer != nil {
				w.timer.Stop()
			}
		}
		r.Confirm = v.waiting(t) || t.run != nil
		w = &turnWatch{record: r}
		s.recovery.turns[t] = w
		s.persistTurn(r, true)
		s.saveTranscript(v, t)
	}
	if w == nil {
		return
	}
	if w.phase == stoppingStall {
		if t.session.TurnEnded() && endedShort(t.session) == nil {
			w.retry = false
		}
		if !t.session.Running() {
			s.finishStall(v, t, w)
		}
		return
	}
	if w.phase == observing {
		w.stalled = false
	}
	if (t.session.Running() || w.phase == openingSession) && !w.record.Confirm {
		for _, item := range t.session.Entries[min(prev, len(t.session.Entries)):] {
			if item.Kind == events.Tool {
				s.requireConsent(t)
				break
			}
		}
		if t.session.AgentsRunning() > 0 || v.waiting(t) {
			s.requireConsent(t)
		}
	}
	// A cold resume may deliver the end that was written just before the
	// desktop crashed. Do not continue an already settled turn.
	if w.phase == openingSession && !w.idleOnly && t.session.TurnEnded() && e.Method == "session.event" && w.record.Reset.IsZero() && w.record.NetworkFailures == 0 {
		w.phase = awaitingConsent
		w.note = "会话记录中已有结束事件，请核对后决定是否继续"
		s.requireConsent(t)
		return
	}
	if t.session.TurnEnded() && e.Method == "session.event" && w.phase == observing {
		reset, network := app.TurnFailure(e.Params, s.nowT())
		switch {
		case !reset.IsZero():
			w.record.NetworkFailures = 0
			w.record.Reset, w.due = reset, reset
		case network:
			w.record.NetworkFailures++
			w.due = s.nowT().Add(10 * time.Second << min(w.record.NetworkFailures-1, 3))
			w.note = "模型连接中断，等待重新连接"
		default:
			s.forgetTurn(t)
			return
		}
		w.phase = pendingResume
		if !s.autoAllowed(w) {
			w.phase = awaitingConsent
		}
		if w.record.NetworkFailures > 3 {
			w.note = "多次重连失败，请检查网络和模型服务地址"
		}
		s.persistTurn(w.record, true)
		s.scheduleTurn(v, t, w)
	} else if wasRunning && !t.session.Running() && w.phase == observing {
		s.forgetTurn(t)
	}
}

func (s *Shell) lostTurn(v *wsView, t *taskView, id string, err error) {
	if s.recovery.store == nil || t.runtimeID != id || s.quitting.Load() {
		return
	}
	w := s.recovery.turns[t]
	if w != nil && w.phase == stoppingStall {
		s.finishStall(v, t, w)
		return
	}
	var crash *alrt.Crash
	if !errors.As(err, &crash) || t.stopping {
		if w != nil && w.phase == observing {
			s.forgetTurn(t)
		}
		return
	}
	if w == nil {
		if t.session.Running() || !s.App.ManagedTask(t.meta) || t.botTurn {
			return
		}
		w = &turnWatch{record: turnRecord(v, t), idleOnly: true}
		s.recovery.turns[t] = w
	} else if !w.record.Reset.IsZero() || w.phase == awaitingConsent {
		return
	}
	if w.phase == submittingResume {
		w.record.Confirm = true
	}
	w.detach()
	w.note = crash.Error()
	w.phase = pendingResume
	w.due = s.nowT().Add(crash.Delay)
	if crash.Delay == 0 {
		if w.idleOnly {
			s.notice = w.note
			s.forgetTurn(t)
			return
		}
		w.record.Confirm = true
		s.persistTurn(w.record, true)
		w.phase = awaitingConsent
	} else if !w.idleOnly && !s.autoAllowed(w) {
		w.phase = awaitingConsent
	}
	s.scheduleTurn(v, t, w)
}

func (s *Shell) scheduleTurn(v *wsView, t *taskView, w *turnWatch) {
	if w.phase != pendingResume {
		return
	}
	if w.timer != nil {
		w.timer.Stop()
	}
	w.timer = time.AfterFunc(max(w.due.Sub(s.nowT()), 0), func() {
		s.post(func() { s.withLocalState(func() { s.resumeDue(v, t, w) }) })
	})
}

func (s *Shell) canResume(v *wsView, t *taskView, w *turnWatch) bool {
	return !s.quitting.Load() && s.views[v.ws.ID] == v && v.tasks[t.meta.ID] == t &&
		s.recovery.turns[t] == w && !t.starting && !t.stopping && !t.session.Running() &&
		!t.merging && !v.waiting(t) && !s.readOnly(t) && !s.waitingFor(v, t) &&
		t.meta.HandedTo == "" && t.meta.HeldBy == "" && w.record.Matches(turnRecord(v, t))
}

// A local executor can work without a network interface. Delay only
// reconnections after a confirmed transport error.
func (s *Shell) waitingForNetwork(w *turnWatch) bool {
	return s.recovery.offline && w.record.NetworkFailures > 0
}

func (s *Shell) resumeDue(v *wsView, t *taskView, w *turnWatch) {
	if w.phase != pendingResume || !s.canResume(v, t, w) {
		return
	}
	now := s.nowT()
	if now.Before(w.due) || now.Before(s.recovery.settleUntil) || s.waitingForNetwork(w) {
		return
	}
	if !w.idleOnly && (!s.autoAllowed(w) || len(t.queued) > 0 || t.pendingImmediate != "" || len(t.steering) > 0) {
		w.phase = awaitingConsent
		return
	}
	s.openForResume(v, t, w, false)
}

func (s *Shell) openForResume(v *wsView, t *taskView, w *turnWatch, manual bool) {
	if !s.canResume(v, t, w) {
		return
	}
	w.detach()
	w.phase = openingSession
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	w.cancel = cancel
	r, slots := w.record, s.recovery.slots
	s.recovery.workers.Add(1)
	go func() {
		defer s.recovery.workers.Done()
		defer cancel()
		var p *alrt.Process
		var err error
		select {
		case slots <- struct{}{}:
			p, err = s.App.ReopenTurn(ctx, r)
			<-slots
		case <-ctx.Done():
			err = ctx.Err()
		}
		if err == nil {
			err = ctx.Err()
		}
		// CatchUp in ReopenTurn queued replay before this callback. A live
		// turn, user send, deletion or another process wins the race.
		s.post(func() {
			s.withLocalState(func() {
				if s.recovery.turns[t] != w || w.phase != openingSession {
					return
				}
				w.cancel = nil
				if err != nil || !s.canResume(v, t, w) || p.Stopping() || s.App.Runtimes.ByID(p.ID) != p {
					if s.quitting.Load() {
						return
					}
					w.phase, w.note = awaitingConsent, "无法恢复原会话，请检查执行者后重试"
					if err != nil {
						w.note += "（" + describe(err) + "）"
					}
					if w.idleOnly {
						s.notice = w.note
						s.forgetTurn(t)
					}
					return
				}
				t.runtimeID = p.ID
				s.byRuntime[p.ID] = v.ws.ID
				if p.Spec.Worktree == "" {
					v.runtimeID = p.ID
				}
				if w.idleOnly {
					s.forgetTurn(t)
					return
				}
				if !manual && (!s.autoAllowed(w) || s.waitingForNetwork(w) || s.nowT().Before(s.recovery.settleUntil)) || !r.Confirm && w.record.Confirm {
					w.phase = awaitingConsent
					return
				}
				s.submitResume(v, t, w, p)
			})
		})
	}()
}

// Persist the claim before writing. A crash between the write and its
// acknowledgement is ambiguous and must never result in a second send.
func (s *Shell) submitResume(v *wsView, t *taskView, w *turnWatch, p *alrt.Process) {
	claim := w.record
	claim.Confirm = true
	if !s.persistTurn(claim, true) {
		w.phase = awaitingConsent
		return
	}
	w.phase = submittingResume
	t.startTurn(s.nowT())
	t.err = ""
	sid := t.meta.ID
	opts := alrt.PromptOptions{}
	if t.meta.RuntimeKind() == alrt.KindIndex {
		opts.PermissionMode = permission.Norm(t.meta.Permission)
	}
	s.recovery.workers.Add(1)
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	w.cancel = cancel
	go func() {
		defer s.recovery.workers.Done()
		defer cancel()
		_, err := p.PromptWith(ctx, sid, []any{map[string]string{"type": "text", "text": "请从上一轮中断处继续。先核对已完成的步骤和当前状态，不要重复执行已完成的操作。"}}, opts)
		s.post(func() {
			s.withLocalState(func() {
				if t.runtimeID != p.ID && t.runtimeID != "" {
					return
				}
				t.starting = false
				s.startEnded(v, t, err == nil)
				if s.recovery.turns[t] != w || w.phase != submittingResume {
					return
				}
				w.cancel = nil
				if err == nil {
					w.timer = time.AfterFunc(time.Minute, func() {
						s.post(func() {
							if s.recovery.turns[t] == w && w.phase == submittingResume {
								w.phase = awaitingConsent
								w.note = "运行时已接收继续指令，但未报告回合开始，请核对后再试"
								w.record.Confirm = true
							}
						})
					})
				} else {
					w.phase = awaitingConsent
					w.record.Confirm = true
					w.note = "无法确认继续指令是否送达，请检查对话后再试（" + describe(err) + "）"
				}
			})
		})
	}()
}
