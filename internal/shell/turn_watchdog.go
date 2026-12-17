package shell

import (
	"context"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	alrt "github.com/yiyiSmallti/precinct-alcove/internal/runtime"
)

const (
	watchInterval  = 20 * time.Second
	stallThreshold = 5 * time.Minute
)

func (s *Shell) scheduleBeat() {
	s.recovery.beat = time.AfterFunc(watchInterval, func() {
		if s.quitting.Load() {
			return
		}
		ids := map[string]int{}
		var leaders []int
		for _, rt := range s.App.Runtimes.List() {
			if !rt.Busy {
				continue
			}
			if p := s.App.Runtimes.ByID(rt.ID); p != nil {
				ids[rt.ID] = p.Pid()
				leaders = append(leaders, p.Pid())
			}
		}
		samples := alrt.ChildActivity(leaders)
		activity := map[string]string{}
		for id, pid := range ids {
			if value, ok := samples[pid]; ok {
				activity[id] = value
			}
		}
		online := app.NetworkUp()
		s.post(func() {
			if s.quitting.Load() {
				return
			}
			s.withLocalState(func() { s.watchTurns(s.nowT(), online, activity) })
			s.scheduleBeat()
		})
	})
}

// Sample both clocks: Windows can advance the monotonic clock over a
// suspend, while Linux may advance only wall time. Quota resets are wall
// deadlines; silence and elapsed turn clocks count awake time.
func (s *Shell) watchTurns(now time.Time, online bool, activity map[string]string) {
	state := &s.recovery
	gap := now.Sub(state.lastBeat)
	wall := now.Round(0).Sub(state.lastBeat.Round(0))
	wake := !state.lastBeat.IsZero() && (gap > 3*watchInterval || wall-gap > 3*watchInterval)
	reconnect := state.offline && online
	state.lastBeat, state.offline = now, !online
	if wake {
		state.settleUntil = now.Add(2 * time.Minute)
	}
	for t, w := range state.turns {
		v := s.views[w.record.Workspace]
		if v == nil || v.tasks[t.meta.ID] != t {
			s.forgetTurn(t)
			continue
		}
		if w.phase == pendingResume {
			if reconnect && w.record.NetworkFailures > 0 && w.record.Reset.IsZero() {
				w.due = now
			}
			s.resumeDue(v, t, w)
			continue
		}
		if w.phase != observing || !t.session.Running() {
			continue
		}
		if wake && gap > 3*watchInterval {
			correct := func(at time.Time) time.Time {
				if at.IsZero() || at.After(now.Add(-gap)) {
					return at
				}
				return at.Add(gap)
			}
			t.turnAt = correct(t.turnAt)
			for k, at := range t.stepAt {
				t.stepAt[k] = correct(at)
			}
		}
		child, ok := activity[t.runtimeID]
		if wake || reconnect || v.waiting(t) || ok && child != w.child {
			t.lastProgress = now
		}
		if ok {
			w.child = child
		}
		w.stalled = ok && !t.stopping && !t.lastProgress.IsZero() && now.Sub(t.lastProgress) >= stallThreshold
	}
}

// Retry never overlaps a live turn. A shared process receives session.cancel
// only. A dedicated, stuck process can be reaped even if its bridge is hung.
func (s *Shell) stopStall(v *wsView, t *taskView, w *turnWatch, retry bool) {
	if w != s.recovery.turns[t] || !w.stalled || !t.session.Running() || v.waiting(t) {
		return
	}
	rt, sid := t.runtimeID, t.meta.ID
	p := s.App.Runtimes.ByID(rt)
	if p == nil {
		return
	}
	w.retry, w.phase = retry, stoppingStall
	t.stopping = true
	t.endWork("")
	s.persistTurn(w.record, false)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		err := s.App.CancelSession(ctx, rt, sid)
		if err == nil {
			select {
			case <-p.Exited():
				cancel()
				return
			case <-ctx.Done():
			}
		}
		cancel()
		s.post(func() {
			s.withLocalState(func() {
				if s.recovery.turns[t] != w || w.phase != stoppingStall || t.runtimeID != rt {
					return
				}
				go func() {
					err := p.StopStalled(sid)
					if err == nil || p.Stopping() {
						return
					}
					s.post(func() {
						if s.recovery.turns[t] == w && w.phase == stoppingStall {
							t.stopping, t.err = false, describe(err)
							w.phase, w.retry = observing, false
						}
					})
				}()
			})
		})
	}()
}

func (s *Shell) finishStall(v *wsView, t *taskView, w *turnWatch) {
	s.forgetTurn(t)
	if !w.retry || s.quitting.Load() {
		return
	}
	next := &turnWatch{record: w.record, phase: pendingResume, due: s.nowT(), note: "上一轮已停止"}
	if next.record.Confirm {
		next.phase = awaitingConsent
	}
	s.recovery.turns[t] = next
	s.persistTurn(next.record, true)
	s.scheduleTurn(v, t, next)
}
