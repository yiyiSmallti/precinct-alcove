package app

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/board"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/sched"
	"github.com/yiyiSmallti/precinct-alcove/internal/mesh"
	alrt "github.com/yiyiSmallti/precinct-alcove/internal/runtime"
)

// hostedStarted records which runtime a card's executor got: one that
// waited in the queue had none when it was listed (hostCodeTaskStart), and
// a stop finds its process by this.
func (a *App) hostedStarted(ws, sid string, p *alrt.Process) {
	k := p.Spec.Key()
	a.hands.mu.Lock()
	defer a.hands.mu.Unlock()
	for _, h := range a.hands.hosted {
		for i := range h.Executors {
			if ex := &h.Executors[i]; ex.WorkspaceID == ws && ex.SessionID == sid {
				ex.Profile, ex.Cwd, ex.Worktree = k.Profile, k.Cwd, k.Worktree
				ex.Executor, ex.Permission, ex.BotMemory = k.Kind, k.Permission, k.BotMemory
			}
		}
	}
}

// stopStarting keeps what is queued for a card's executor from starting. One
// on its way to the runtime is stopped before its prompt leaves, or waited
// for until the runtime has it and can be told to stop. It answers the
// executor as it is known after that, and whether it is still on its way.
func (a *App) stopStarting(card string, ex mesh.HostExec, wait time.Duration) (mesh.HostExec, bool) {
	starting := true
	for end := time.Now().Add(wait); ; time.Sleep(20 * time.Millisecond) {
		a.queueCancelTask(ex.WorkspaceID, ex.SessionID)
		starting = a.abortUnsent(ex.WorkspaceID, ex.SessionID) || a.TaskQueued(ex.WorkspaceID, ex.SessionID)
		if !starting || time.Now().After(end) {
			break
		}
	}
	a.hands.mu.Lock()
	defer a.hands.mu.Unlock()
	if h := a.hands.hosted[card]; h != nil {
		for _, now := range h.Executors {
			if now.SessionID == ex.SessionID {
				return now, starting
			}
		}
	}
	return ex, starting
}

// abortUnsent reports whether a prompt of the session is between its
// admission and the runtime's acceptance. One not sent yet loses its lease,
// so it never is (queueSend).
func (a *App) abortUnsent(ws, sid string) bool {
	q := &a.queues
	unsent := false
	q.mu.Lock()
	for _, slot := range q.holders {
		if slot.owner.ws != ws || slot.owner.session != sid {
			continue
		}
		t, _ := q.db.Get(slot.id)
		if n := len(t.Runs); n == 0 || t.Runs[n-1].Sent {
			continue
		}
		unsent = true
		if t.State == sched.Running {
			_, err := q.db.Cancel("stop/"+slot.lease, slot.id)
			a.scheduleError(err)
		}
	}
	q.mu.Unlock()
	a.sessions.mu.Lock()
	defer a.sessions.mu.Unlock()
	s := a.sessions.get(ws, sid)
	return unsent || s != nil && s.starting > 0
}

// maintainPrompt settles a running prompt nobody watches any more, keeps
// the clock of a live one (it stands still while the session waits for the
// owner) and stops the turn at its end. It reports whether this tick is
// done with the prompt; if not, only its lease is left to renew. A prompt
// the runtime took is never left to Reap, which would send it again.
func (a *App) maintainPrompt(db *sched.Scheduler, t sched.Task, slot *queueSlot, live bool) bool {
	q, d, now := &a.queues, t.Active(), a.now()
	sent := t.Runs[len(t.Runs)-1].Sent
	if !live {
		q.mu.Lock()
		defer q.mu.Unlock()
		if failure, ok := q.unsettled[d.Lease]; ok {
			a.settleRun(t.ID, d.Lease, failure)
			return true
		}
		if sent {
			_, err := db.Interrupt("lost/"+d.Lease, t.ID, d.Lease, sched.Permanent, "运行中断")
			if !errors.Is(err, sched.ErrLease) { // it ended since t was read
				a.scheduleError(err)
			}
		}
		return sent
	}
	if t.Timeout == 0 {
		return false
	}
	if waits := a.sessionAsks(t.Session); waits == t.Parked.IsZero() {
		if _, err := db.Park(queuedMsgID(), t.ID, d.Lease, waits); err == nil {
			return true
		}
	}
	lapsed := t.Parked.IsZero() && !now.Before(d.Until)
	if lapsed || !errors.Is(db.CheckLease(t.ID, d.Lease), sched.ErrLease) {
		// Asleep meanwhile, or fine.
		return !lapsed && (!t.Parked.IsZero() || d.Until.Sub(now) > 30*time.Second)
	}
	why := fmt.Sprintf("这一轮超过了 %s 的时长上限，已停下", limitWait(t.Timeout))
	q.mu.Lock()
	_, err := db.Interrupt("timeout/"+d.Lease, t.ID, d.Lease, sched.Permanent, why)
	if err == nil {
		slot.timedOut = why
	}
	q.mu.Unlock()
	if err != nil {
		a.scheduleError(err)
		return true
	}
	go a.stopTurn(t.Workspace, t.Session)
	return true
}

func limitWait(d time.Duration) string {
	if d%time.Hour == 0 {
		return fmt.Sprintf("%d 小时", d/time.Hour)
	}
	if d%time.Minute == 0 {
		return fmt.Sprintf("%d 分钟", d/time.Minute)
	}
	return humanWait(d)
}

// timedOut is why a turn holding slots was stopped for its time, or "".
func (a *App) timedOut(slots []*queueSlot) string {
	a.queues.mu.Lock()
	defer a.queues.mu.Unlock()
	for _, slot := range slots {
		if slot.timedOut != "" {
			return slot.timedOut
		}
	}
	return ""
}

// sessionAsks reports whether the session waits for an approval or an
// answer of the owner.
func (a *App) sessionAsks(sid string) bool {
	if a.remote == nil {
		return false
	}
	approvals, questions := a.remote.pending()
	return slices.ContainsFunc(approvals, func(p mesh.PendingApproval) bool { return p.Request.SessionID == sid }) ||
		slices.ContainsFunc(questions, func(p mesh.PendingQuestion) bool { return p.Request.SessionID == sid })
}

// stopTurn asks the session's runtime to stop its turn, and ends the
// runtime when it has not after the stop wait.
func (a *App) stopTurn(ws, sid string) {
	a.sessions.mu.Lock()
	id := ""
	if s := a.sessions.get(ws, sid); s != nil {
		id = s.runtime
	}
	a.sessions.mu.Unlock()
	p := a.Runtimes.ByID(id)
	if p == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	_ = a.CancelSession(ctx, id, sid)
	cancel()
	for end := time.Now().Add(a.handStopWait()); time.Now().Before(end); time.Sleep(100 * time.Millisecond) {
		if !slices.Contains(p.Running(), sid) {
			return
		}
	}
	_ = p.Stop(0)
}

// countForHome adds a reply's usage to the executor of another device's
// card; hands.mu is held.
func countForHome(h *mesh.HostedHand, sid string, seq int64, tokens int) {
	for i := range h.Executors {
		if ex := &h.Executors[i]; ex.SessionID == sid && seq > ex.UsageSeq {
			ex.Tokens, ex.UsageSeq = ex.Tokens+tokens, seq
		}
	}
}

func (a *App) hostedTokens(card, sid string) int {
	a.hands.mu.Lock()
	defer a.hands.mu.Unlock()
	if h := a.hands.hosted[card]; h != nil && h.Home != a.Identity.ID {
		for _, ex := range h.Executors {
			if ex.SessionID == sid {
				return ex.Tokens
			}
		}
	}
	return 0
}

// chargeHand charges a card kept here for what its executor on device used:
// total is everything so far, as the device reports it with every list of
// its hands, every turn's end and the stop, so a lost report costs nothing.
func (a *App) chargeHand(card, device, sid string, total int) {
	if total <= 0 || device == a.Identity.ID {
		return
	}
	db, err := a.Scheduler()
	if err != nil {
		return
	}
	a.queues.usage.Lock()
	defer a.queues.usage.Unlock()
	c, err := a.homeCardGet(card)
	if err != nil || c.Hand == nil || c.Hand.Device != device {
		return
	}
	i := slices.IndexFunc(c.Hand.Executors, func(e board.HandExec) bool { return e.SessionID == sid })
	if i < 0 || total <= c.Hand.Executors[i].Tokens {
		return // not on the card yet: the next report has it all
	}
	t, _ := db.Get(cardJob(c))
	if t.State != sched.Running {
		return
	}
	lease := t.Active().Lease
	if err := a.holdLease(db, t.ID, lease); err != nil {
		return
	}
	next, err := db.Heartbeat(fmt.Sprintf("hand/%s/%s/%s/%d", lease, device, sid, total), t.ID, lease, total-c.Hand.Executors[i].Tokens)
	if err != nil {
		a.scheduleError(err)
		return
	}
	_, err = a.homeCardUpdate(card, func(x *board.Card) error {
		if x.Hand != nil && x.Hand.Device == device {
			for i := range x.Hand.Executors {
				if e := &x.Hand.Executors[i]; e.SessionID == sid {
					e.Tokens = max(e.Tokens, total)
				}
			}
		}
		return nil
	})
	a.scheduleError(err)
	if cc, gerr := a.homeCardGet(card); gerr == nil && cc.Room != "" {
		a.checkRoomTokenLimit(cc.Room)
	}
	if next.State == sched.Human {
		go a.reflectCardFailure(next)
	}
}
