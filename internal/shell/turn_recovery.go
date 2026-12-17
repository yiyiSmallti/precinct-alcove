package shell

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/permission"
	alrt "github.com/yiyiSmallti/precinct-alcove/internal/runtime"
)

type recoveryState struct {
	workers               sync.WaitGroup
	beat                  *time.Timer
	store                 *app.RecoveryStore
	turns                 map[*taskView]*turnWatch
	lastBeat, settleUntil time.Time
	offline               bool
	slots                 chan struct{}
	// ctx ends when Alcove quits (StopRecovery), quit ends it.
	ctx  context.Context
	quit context.CancelFunc
}

const (
	// maxRepeats is how many continuations in a row may end the same way
	// before the user is asked.
	maxRepeats = 3
	// maxLimitRepeats is the same for a usage limit that had not lifted.
	maxLimitRepeats = 4
	// workedLongEnough is a continuation that got somewhere before it
	// ended: what came before it no longer counts.
	workedLongEnough = 10 * time.Minute
	maxOpens         = 3
)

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
	from                     int       // the turn's first entry in the session
	began                    time.Time // when the turn was seen running
	opens                    int       // failed attempts to reopen the session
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
			s.notice = tx("无法读取回合恢复记录：") + describe(err)
			return
		}
		if s.startErr != "" || s.recovery.store != nil || s.quitting.Load() {
			return
		}
		if store.Damaged != "" {
			s.notice = damagedText(store.Damaged)
		}
		ctx, quit := context.WithCancel(context.Background())
		s.recovery = recoveryState{ctx: ctx, quit: quit, store: store, offline: offline, turns: map[*taskView]*turnWatch{}, slots: make(chan struct{}, 3), lastBeat: s.nowT()}
		s.withLocalState(func() {
			for _, r := range store.Turns {
				v := s.view(r.Workspace)
				if v == nil {
					continue
				}
				t := v.tasks[r.Session]
				// An executor's plugin may register long after the window is up,
				// or on its third try: until then nothing is known to be wrong.
				if t == nil || t.session.Running() || t.starting || !s.App.ManagedTask(t.meta) && !s.App.AwaitsProvider(t.meta) {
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
				s.freshRecord(v, t, w)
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
	for t, w := range s.recovery.turns {
		w.detach()
		if v := s.views[w.record.Workspace]; v != nil && w.phase == observing && t.session.Running() {
			// The runtime is still alive until App.Close stops it, so the
			// model may start a write that quitting would never record.
			// Require confirmation when the turn is continued.
			s.requireConsent(t)
		}
	}
	if s.recovery.quit != nil {
		s.recovery.quit()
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
	if w.record.Approved {
		return true
	}
	if w.record.Confirm {
		return false
	}
	if !w.record.Reset.IsZero() {
		return !store.ManualLimit && w.record.LimitFailures <= maxLimitRepeats
	}
	return !store.ManualResume && w.record.NetworkFailures <= maxRepeats && w.record.Crashes <= maxRepeats
}

func (s *Shell) persistTurn(r app.RecoveryTurn, keep bool) bool {
	if err := s.recovery.store.Record(r, keep); err != nil {
		s.notice = tx("无法保存回合恢复记录：") + describe(err)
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
				r.NetworkFailures, r.LimitFailures, r.Crashes = w.record.NetworkFailures, w.record.LimitFailures, w.record.Crashes
			}
			if w.timer != nil {
				w.timer.Stop()
			}
		}
		w = &turnWatch{record: r, from: prev, began: s.nowT()}
		w.record.Confirm = s.unsettled(v, t, w)
		s.recovery.turns[t] = w
		s.persistTurn(w.record, true)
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
	// Saved as soon as a step may have an effect, for Alcove itself may be
	// the next to go; that it is over is saved with the next beat.
	if w.phase == observing && !w.record.Confirm && t.session.Running() && !t.session.TurnEnded() &&
		(e.Method != "session.live" || len(t.session.Entries) != prev) && s.unsettled(v, t, w) {
		s.requireConsent(t)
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
		if reset.IsZero() && !network {
			s.forgetTurn(t)
			return
		}
		// The turn ended by itself: the session holds every result that
		// came, and only a step without one is in doubt.
		w.record.Confirm = s.unsettled(v, t, w)
		s.forgiveOld(w)
		switch {
		case !reset.IsZero():
			w.record.LimitFailures++
			w.record.Reset, w.due = reset, reset
			// The limit had not lifted when its own time came: ask the
			// service less and less often.
			if n := w.record.LimitFailures; n > 1 {
				if at := s.nowT().Round(0).Add(time.Minute << min(n-2, 5)); at.After(reset) {
					w.record.Reset, w.due = at, at
				}
			}
		case network:
			w.record.NetworkFailures++
			w.due = s.nowT().Add(10 * time.Second << min(w.record.NetworkFailures-1, 3))
			w.note = "模型连接中断，等待重新连接"
		}
		w.phase = pendingResume
		if !s.autoAllowed(w) {
			w.phase = awaitingConsent
		}
		switch {
		case !reset.IsZero() && w.record.LimitFailures > maxLimitRepeats:
			w.note = "多次到点后仍受限额限制，已暂停自动继续"
		case reset.IsZero() && w.record.NetworkFailures > maxRepeats:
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
	switch {
	case w.phase == submittingResume:
		w.record.Confirm = true
	case w.phase == observing && !w.idleOnly:
		w.record.Confirm = s.unsettled(v, t, w)
		s.forgiveOld(w)
		w.record.Crashes++
	}
	w.detach()
	w.note = crash.Error()
	w.phase = pendingResume
	w.due = s.nowT().Add(crash.Delay)
	if crash.Delay == 0 {
		if w.idleOnly {
			s.notice = recoveryNoteText(w.note)
			s.forgetTurn(t)
			return
		}
		w.record.Confirm = true
		s.persistTurn(w.record, true)
		w.phase = awaitingConsent
	} else if !w.idleOnly {
		if !s.autoAllowed(w) {
			w.phase = awaitingConsent
		}
		s.persistTurn(w.record, true)
	}
	s.scheduleTurn(v, t, w)
}

func (s *Shell) scheduleTurn(v *wsView, t *taskView, w *turnWatch) {
	// A turn that needs the user's word says so when its limit lifts.
	waits := w.phase == awaitingConsent && !w.record.Reset.IsZero() && w.due.After(s.nowT())
	if w.phase != pendingResume && !waits {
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
		!v.waiting(t) && s.resumeBlocked(v, t) == ""
}

// resumeBlocked is why a turn cannot go on now, in the user's words.
func (s *Shell) resumeBlocked(v *wsView, t *taskView) string {
	switch {
	case s.App.AwaitsProvider(t.meta):
		return "等待执行者就绪，可在插件设置里查看它的状态"
	case t.merging:
		return "正在合并改动"
	case s.readOnly(t) || t.meta.HandedTo != "" || t.meta.HeldBy != "":
		return "这个对话现在由别处使用"
	case s.waitingFor(v, t):
		return "已有消息在等待运行时"
	}
	return ""
}

// freshRecord takes up a permission tier, executor or folder changed since
// the turn was cut off. It then goes on under the new ones, which the user
// confirms; false says so.
func (s *Shell) freshRecord(v *wsView, t *taskView, w *turnWatch) bool {
	now := turnRecord(v, t)
	if w.record.Matches(now) {
		return true
	}
	w.record = w.record.Rebase(now)
	if w.idleOnly {
		return true
	}
	if w.phase == pendingResume || w.phase == awaitingConsent {
		w.record.Confirm, w.record.Approved = true, false
		w.phase, w.note = awaitingConsent, "权限或执行者已更改，将按新的设置继续"
	}
	s.persistTurn(w.record, true)
	return w.phase == observing
}

// forgiveOld starts the counts over when the turn worked for a while.
func (s *Shell) forgiveOld(w *turnWatch) {
	if !w.began.IsZero() && s.nowT().Sub(w.began) >= workedLongEnough {
		w.record.NetworkFailures, w.record.LimitFailures, w.record.Crashes = 0, 0, 0
	}
}

// A local executor can work without a network interface. Delay only
// reconnections after a confirmed transport error.
func (s *Shell) waitingForNetwork(w *turnWatch) bool {
	return s.recovery.offline && w.record.NetworkFailures > 0
}

func (s *Shell) resumeDue(v *wsView, t *taskView, w *turnWatch) {
	if w.phase == awaitingConsent && s.recovery.turns[t] == w && !w.record.Reset.IsZero() && !w.due.IsZero() && !s.nowT().Before(w.due) {
		w.due = time.Time{}
		if t.meta.ID != v.current || s.page != pageWS+v.ws.ID {
			t.meta.Unread = true
		}
		go s.App.RecoveryAlert(t.meta.ID, "用量已重置，有任务等你确认继续")
		return
	}
	if w.phase != pendingResume || !s.canResume(v, t, w) || !s.freshRecord(v, t, w) {
		return
	}
	if !s.App.ManagedTask(t.meta) {
		s.forgetTurn(t) // its executor came back as a native one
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

// confirmResume is the user's word to go on: at once, or when the limit has
// lifted, for asking sooner only runs into it again.
func (s *Shell) confirmResume(v *wsView, t *taskView, w *turnWatch) {
	if s.recovery.turns[t] != w || w.phase != awaitingConsent && w.phase != pendingResume {
		return
	}
	s.freshRecord(v, t, w)
	w.opens = 0
	w.record.NetworkFailures, w.record.LimitFailures, w.record.Crashes = 0, 0, 0
	if w.record.Reset.After(s.nowT()) {
		w.record.Confirm, w.record.Approved = false, true
		w.phase, w.note, w.due = pendingResume, "", w.record.Reset
		s.persistTurn(w.record, true)
		s.scheduleTurn(v, t, w)
		return
	}
	s.openForResume(v, t, w, true)
}

func (s *Shell) openForResume(v *wsView, t *taskView, w *turnWatch, manual bool) {
	if !s.canResume(v, t, w) {
		return
	}
	w.detach()
	w.phase = openingSession
	w.from = len(t.session.Entries)
	ctx, cancel := context.WithTimeout(s.recovery.ctx, 90*time.Second)
	w.cancel = cancel
	r, slots, flush := w.record, s.recovery.slots, t.flush
	s.recovery.workers.Add(1)
	go func() {
		defer s.recovery.workers.Done()
		defer cancel()
		// ReopenTurn reads the task from disk: a permission changed a moment
		// ago must be there.
		if flush != nil {
			flush()
		}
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
				if s.quitting.Load() {
					return
				}
				if !r.Matches(turnRecord(v, t)) {
					w.phase = awaitingConsent
					s.freshRecord(v, t, w)
					return
				}
				if err != nil || !s.canResume(v, t, w) || p.Stopping() || s.App.Runtimes.ByID(p.ID) != p {
					if s.reopenLater(v, t, w, err, manual) {
						return
					}
					w.phase, w.note = awaitingConsent, "无法恢复原会话，请检查执行者后重试"
					if err != nil {
						w.note += "（" + describe(err) + "）"
					}
					if w.idleOnly {
						s.notice = recoveryNoteText(w.note)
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
				// The replay may show a step the last run never saw the end of.
				if !r.Confirm && s.unsettled(v, t, w) {
					s.requireConsent(t)
				}
				if !r.Confirm && w.record.Confirm {
					w.phase = awaitingConsent
					return
				}
				if !manual && (!s.autoAllowed(w) || s.waitingForNetwork(w) || s.nowT().Before(s.recovery.settleUntil)) {
					w.phase = pendingResume
					if !s.autoAllowed(w) {
						w.phase = awaitingConsent
					}
					return
				}
				s.submitResume(v, t, w, p)
			})
		})
	}()
}

// reopenLater tries a session that could not be reopened again, a few times:
// the executor's first start after an update or a wake often fails.
func (s *Shell) reopenLater(v *wsView, t *taskView, w *turnWatch, err error, manual bool) bool {
	if err == nil || manual || errors.Is(err, app.ErrTurnChanged) || errors.Is(err, alrt.ErrLocalDisabled) {
		return false
	}
	if w.opens++; w.opens > maxOpens {
		return false
	}
	w.phase, w.due = pendingResume, s.nowT().Add(5*time.Second<<(w.opens-1))
	w.note = "启动失败，稍后重试（" + describe(err) + "）"
	s.scheduleTurn(v, t, w)
	return true
}

// Persist the claim before writing. A crash between the write and its
// acknowledgement is ambiguous and must never result in a second send.
func (s *Shell) submitResume(v *wsView, t *taskView, w *turnWatch, p *alrt.Process) {
	claim := w.record
	claim.Confirm, claim.Approved = true, false
	if !s.persistTurn(claim, true) {
		w.phase = awaitingConsent
		return
	}
	w.phase = submittingResume
	w.record.Approved = false
	t.startTurn(s.nowT())
	t.err = ""
	sid := t.meta.ID
	opts := alrt.PromptOptions{}
	if t.meta.RuntimeKind() == alrt.KindIndex {
		opts.PermissionMode = permission.Norm(t.meta.Permission)
	}
	s.recovery.workers.Add(1)
	// Not w.cancel: the request is out. A stop pressed meanwhile waits for
	// its answer (startEnded) and then cancels the turn; giving up on the
	// answer would leave the turn running.
	ctx, cancel := context.WithTimeout(s.recovery.ctx, time.Minute)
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
				if err != nil && t.stopOnStart {
					// It may have arrived all the same: stop it without
					// waiting for a turn that may never report its end.
					go func() {
						ctx, cancel := context.WithTimeout(context.Background(), callTimeout)
						defer cancel()
						_ = s.App.CancelSession(ctx, p.ID, sid)
					}()
				}
				s.startEnded(v, t, err == nil)
				if s.recovery.turns[t] != w || w.phase != submittingResume {
					return
				}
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
