package app

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/board"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/bots"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/sched"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/sidecar"
	alrt "github.com/yiyiSmallti/precinct-alcove/internal/runtime"
	"github.com/yiyiSmallti/precinct-alcove/internal/runtime/events"
)

// The board is the durable submission outbox. A crash after Put but
// before saving the cron cursor must not create a second logical card.
func scheduleOccurrence(key string, at time.Time) string {
	sum := sha256.Sum256([]byte(key + "@" + at.UTC().Format(time.RFC3339Nano)))
	return fmt.Sprintf("card-%x", sum[:12])
}
func cardJob(c board.Card) string {
	return fmt.Sprintf("card/%s/%d", c.ID, c.ScheduleGeneration)
}

func (a *App) deliverCard(_ context.Context, c board.Card) {
	defer a.useBot(c.Assignee)()
	if !a.cardStillDue(c) {
		return
	}
	db, err := a.Scheduler()
	if err != nil {
		a.scheduleError(err)
		return
	}
	id := cardJob(c)
	if _, ok := db.Get(id); ok {
		return
	}
	b, ok := a.localBot(c.Assignee)
	if !ok && c.Assignee != bots.IndexID {
		return
	}
	budget := b.Permissions.Budget
	wall, err := parseWallTime(budget.WallTime)
	if err != nil {
		a.scheduleError(err)
		return
	}
	device := c.Device
	if device == "" || device == "auto" {
		device = c.Home
	}
	spec := sched.Spec{ID: id, Kind: cardKind, Bot: c.Assignee, Card: c.ID, Device: device, Workspace: c.WorkspaceID, Executor: b.Brain.Runtime,
		Concurrency: b.Hands.Concurrency, CardsPerDay: budget.CardsPerDay, TokensPerCard: budget.TokensPerCard, WallTime: wall}
	if spec.Executor == "" {
		spec.Executor = alrt.KindIndex
	}
	if c.Origin == "schedule" {
		spec.Priority = -1
	}
	if c.ParentID != "" {
		// The card that handed this one out may be waiting for it.
		spec.Parent = "card/" + c.ParentID
		if p, err := a.homeCardGet(c.ParentID); err == nil {
			spec.Parent = cardJob(p)
		}
	}
	_, err = db.Submit("submit/"+id, spec)
	a.scheduleError(err)
}

func (a *App) cancelCardJob(id string) {
	db, err := a.Scheduler()
	if err != nil {
		return
	}
	if t, ok := db.Get(id); ok && (t.State == sched.Queued || t.State == sched.Running) {
		_, err = db.Cancel("stop/"+id, id)
		a.scheduleError(err)
	}
}

func (a *App) dispatchCard(db *sched.Scheduler, t sched.Task) {
	defer a.useBot(t.Bot)()
	c, err := a.homeCardGet(t.Card)
	if err != nil || cardJob(c) != t.ID || c.Assignee != t.Bot || c.Home != a.Identity.ID || c.Pending || board.Terminal(c.State) || c.State == board.Proposed {
		a.cancelCardJob(t.ID)
		return
	}
	lease := t.Active().Lease
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	// Do not put worker authority on the persisted board or peer snapshots.
	payload := struct {
		board.Card
		Lease string `json:"lease"`
	}{c.Assignment(), lease}
	if err = a.Sidecars.CardAssigned(ctx, payload); err != nil {
		a.failCardDispatch(db, t, sched.Transient, "Bot 未接收卡片")
		return
	}
	stale := false
	now, err := a.homeCardUpdate(c.ID, func(x *board.Card) error {
		current, _ := db.Get(t.ID)
		if cardJob(*x) == t.ID && x.Assignee == c.Assignee && !board.Terminal(x.State) && current.Active().Lease == lease {
			x.Delivered = true
		} else {
			stale = true
		}
		return nil
	})
	if stale || err != nil {
		_ = a.Sidecars.CardStopped(ctx, c.ID, c.Assignee, "卡片已改派或停止")
		a.scheduleError(err)
	} else {
		a.tellMissed(ctx, c, now)
	}
}

func (a *App) failCardDispatch(db *sched.Scheduler, t sched.Task, f sched.Failure, why string) {
	next, err := db.Finish("failed/"+t.Active().Lease, t.ID, t.Active().Lease, f, why)
	if err == nil {
		a.reflectCardFailure(next)
	}
}

// A stop or timeout fences the lease before any sidecar notification.
// Do not replace the state of a newer assignment or a cancelled card.
func (a *App) reflectCardFailure(t sched.Task) {
	if t.State != sched.Queued && t.State != sched.Human {
		return
	}
	run := t.Runs[len(t.Runs)-1]
	c, err := a.homeCardUpdate(t.Card, func(c *board.Card) error {
		db, err := a.Scheduler()
		if err != nil {
			return err
		}
		current, _ := db.Get(t.ID)
		if current.State != t.State || len(current.Runs) != len(t.Runs) || cardJob(*c) != t.ID || board.Terminal(c.State) {
			return sched.ErrState
		}
		c.Delivered = false
		c.Note = run.Result
		c.State = board.Queued
		if t.State == sched.Human {
			c.State = board.Waiting
			if run.Failure != sched.Budget {
				c.Note = fmt.Sprintf("试了 %d 次都没成，已暂停，等你处理。最后一次：%s", len(t.Runs), run.Result)
			}
		}
		endRun(c, a.now(), c.Note)
		return nil
	})
	if err != nil {
		return
	}
	a.boardChanged()
	if t.State == sched.Human && !isOrgBot(c.Assignee) {
		a.alertWaiting(taskTransition(board.Queued, c.State))
	}
	a.handsOnCardEnd(context.Background(), c, c.Note)
	if run.Failure != sched.Transient {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = a.Sidecars.CardStopped(ctx, t.Card, t.Bot, c.Note)
	}
}

func (a *App) settleCard(c board.Card) {
	db, err := a.Scheduler()
	if err != nil {
		return
	}
	t, ok := db.Get(cardJob(c))
	if !ok {
		return
	}
	if t.State == sched.Queued || c.State == board.Cancelled {
		a.cancelCardJob(t.ID)
		return
	}
	if t.State != sched.Running {
		return
	}
	f := sched.Success
	if c.State == board.Failed {
		f = sched.Permanent
	}
	lease := t.Active().Lease
	if err = a.holdLease(db, t.ID, lease); err == nil {
		_, err = db.Finish("settle/"+lease, t.ID, lease, f, c.State)
	}
	if errors.Is(err, sched.ErrLease) {
		// It used up its time as it ended. The card has its result; only
		// the job's place is left to give back.
		if _, err = db.Reap("expire/"+lease, t.ID, lease); errors.Is(err, sched.ErrLease) {
			err = nil
		}
	}
	a.scheduleError(err)
}

// Called under the board store lock. Never reenter the board synchronously.
// Legacy brains have no lease field. Their reports are accepted only on
// a current, nonterminal assignment.
func (a *App) checkCardReport(c board.Card, u sidecar.CardUpdate) error {
	db, err := a.Scheduler()
	if err != nil {
		return err
	}
	t, ok := db.Get(cardJob(c))
	if c.State == board.Cancelled && u.Lease == "" {
		return nil
	}
	if !ok && u.Lease == "" && u.TokenDelta == 0 {
		return nil
	}
	lease := t.Active().Lease
	if (u.Lease != "" && u.Lease != lease) || board.Terminal(c.State) || a.holdLease(db, t.ID, lease) != nil {
		return sched.ErrLease
	}
	if u.TokenDelta != 0 {
		if u.UsageID == "" || u.Lease == "" {
			return sched.ErrInvalid
		}
		next, err := db.Heartbeat("usage/"+lease+"/"+u.UsageID, t.ID, lease, u.TokenDelta)
		if err != nil {
			return err
		}
		if next.State == sched.Human {
			go a.reflectCardFailure(next)
			return sched.ErrLease
		}
	}
	return nil
}

func (a *App) cardQueueLabels() map[string]string {
	labels := map[string]string{}
	db := a.savedScheduler()
	if db == nil {
		return labels
	}
	for _, e := range db.Queue() {
		if e.Kind == cardKind {
			if e.Reason == "" {
				e.Reason = a.cardBlocked(e.Task)
			}
			if e.Reason == "" && !a.Sidecars.HasBotsBrain() {
				e.Reason = "等待 Bot 连接"
			}
			labels[e.ID] = queueLabel(e)
		}
	}
	return labels
}

// The runtime emits a durable sequence number per session. Only charge
// unambiguously attributed replies, never another card's or a chat's.
func (a *App) scheduleUsage(rt string, e alrt.Event) {
	if e.Method != "session.event" || !bytes.Contains(e.Params, []byte(`"assistant/message"`)) {
		return
	}
	var env struct {
		SessionID string
		Event     struct {
			Type string
			Seq  int64
			Data struct{ Usage events.Usage }
		}
	}
	if json.Unmarshal(e.Params, &env) != nil || env.Event.Type != "assistant/message" || env.Event.Data.Usage.Total() <= 0 {
		return
	}
	db, err := a.Scheduler()
	if err != nil {
		return
	}
	bot, _ := a.BotBrain(rt)
	card := ""
	a.hands.mu.Lock()
	for _, h := range a.hands.hosted {
		if h.Home != a.Identity.ID {
			countForHome(h, env.SessionID, env.Event.Seq, env.Event.Data.Usage.Total())
			continue
		}
		for _, ex := range h.Executors {
			if ex.SessionID == env.SessionID {
				card = h.CardID
			}
		}
	}
	a.hands.mu.Unlock()
	if card == "" {
		a.sessions.mu.Lock()
		plugin := ""
		for _, session := range a.sessions.byID {
			if session.id == env.SessionID && session.runtime == rt {
				plugin = session.plugin
				break
			}
		}
		a.sessions.mu.Unlock()
		if plugin != "" {
			if g, ok := a.grantFor(plugin, env.SessionID); ok {
				card = g.ReviewCard
			}
		}
	}
	if card == "" && bot == "" {
		return
	}
	for _, t := range db.RunningTasks(cardKind) {
		if card != "" && card != t.Card || card == "" && (t.Bot != bot || !strings.Contains(env.SessionID, t.Card)) {
			continue
		}
		key := fmt.Sprintf("reply/%s/%s/%d", rt, env.SessionID, env.Event.Seq)
		next, err := db.Heartbeat(key, t.ID, t.Active().Lease, env.Event.Data.Usage.Total())
		if err == nil && next.State == sched.Human {
			go a.reflectCardFailure(next)
		}
		return
	}
}

// maintainSchedule renews, parks and reaps what this host runs. It runs
// every second and writes only on a change or when a lease is half gone.
func (a *App) maintainSchedule(db *sched.Scheduler) {
	now := a.now()
	for _, t := range db.RunningTasks("") {
		d := t.Active()
		live := false
		switch t.Kind {
		case promptKind:
			a.queues.mu.Lock()
			slot := a.queues.holders[promptOf(t).queueSession]
			live = slot != nil && slot.lease == d.Lease
			a.queues.mu.Unlock()
			if a.maintainPrompt(db, t, slot, live) {
				continue
			}
		case cardKind:
			c, err := a.homeCardGet(t.Card)
			if err != nil || cardJob(c) != t.ID {
				a.cancelCardJob(t.ID)
				continue
			}
			if board.Terminal(c.State) {
				a.settleCard(c)
				continue
			}
			live = c.Delivered && a.Sidecars.HasBotsBrain()
			// A card waiting on the owner, or on a device that went away, is
			// not work: it gives up its place, not its lease.
			if waits := c.State == board.Waiting || c.State == board.AwaitingStart || a.mailHolds(c.ID); c.Delivered && t.Want == nil && waits == t.Parked.IsZero() {
				_, err = db.Park(queuedMsgID(), t.ID, d.Lease, waits)
				if err == nil {
					continue
				}
				if !errors.Is(err, sched.ErrLease) { // lapsed: decided below
					a.scheduleError(err)
				}
			}
		default:
			continue // another consumer's
		}
		lapsing := t.Parked.IsZero() && d.Until.Sub(now) <= 30*time.Second
		switch {
		case live && lapsing:
			// Also after the computer slept: this process still holds the work.
			if err := a.holdLease(db, t.ID, d.Lease); err == nil {
				_, err = db.Heartbeat(queuedMsgID(), t.ID, d.Lease, 0)
				a.scheduleError(err)
				continue
			}
			if t.Kind == promptKind {
				continue // out of time: maintainPrompt stops it next
			}
		case !lapsing && t.Timeout == 0 && t.WallTime == 0:
			continue
		}
		next, err := db.Reap("expire/"+d.Lease, t.ID, d.Lease)
		switch {
		case err == nil && t.Kind == cardKind:
			a.reflectCardFailure(next)
		case !errors.Is(err, sched.ErrNotReady) && !errors.Is(err, sched.ErrLease):
			a.scheduleError(err)
		}
	}
}

// On startup the runtime ledger has reaped local processes. A prompt that
// had not left yet is queued again; one the runtime already took is not
// sent twice, its conversation is kept for the user to continue. Brains
// resume their own cards, so those keep their lease. Then reconcile both
// crash windows between the card store and the scheduling journal.
func (a *App) restoreSchedule(db *sched.Scheduler) {
	for _, t := range db.RunningTasks(promptKind) {
		lease := t.Active().Lease
		a.queues.mu.Lock()
		slot := a.queues.holders[promptOf(t).queueSession]
		a.queues.mu.Unlock()
		if slot != nil && slot.lease == lease {
			continue
		}
		failure := sched.Interrupted
		if t.Runs[len(t.Runs)-1].Sent {
			failure = sched.Permanent
		}
		_, err := db.Interrupt("restart/"+lease, t.ID, lease, failure, "Alcove 重启，运行中断")
		a.scheduleError(err)
	}
	for _, t := range db.RunningTasks(cardKind) {
		lease := t.Active().Lease
		c, err := a.homeCardGet(t.Card)
		if err != nil || cardJob(c) != t.ID || board.Terminal(c.State) {
			continue // settled by maintainSchedule
		}
		if c.Delivered {
			_, err = db.Adopt("restart/"+lease, t.ID, lease)
			if err == nil && t.Want != nil { // who waited for the place is gone
				_, err = db.Await("restart/want/"+lease, t.ID, lease, "", "")
			}
		} else {
			_, err = db.Interrupt("restart/"+lease, t.ID, lease, sched.Interrupted, "Alcove 重启，运行中断")
		}
		a.scheduleError(err)
	}
	for _, c := range a.allLocalCards() {
		if c.Pending || c.Home != a.Identity.ID || c.State == board.Proposed {
			continue
		}
		t, ok := db.Get(cardJob(c))
		switch {
		case board.Terminal(c.State):
			if ok {
				a.settleCard(c)
			}
		case !ok && !c.Delivered:
			a.deliverCard(context.Background(), c)
		case t.State == sched.Human && c.State != board.Waiting:
			a.reflectCardFailure(t)
		case t.State == sched.Queued && c.Delivered && len(t.Runs) > 0:
			a.reflectCardFailure(t)
		}
	}
}

// A stopped hand must be confirmed gone before dispatching a retry.
func (a *App) cardBlocked(t sched.Task) string {
	c, err := a.homeCardGet(t.Card)
	if err == nil && c.Hand != nil && c.Hand.State == board.HandStopping {
		return "等待执行设备确认停止"
	}
	if t.Bot != bots.IndexID {
		if _, ok := a.localBot(t.Bot); !ok {
			return "等待 Bot 可用"
		}
	}
	return ""
}

// lostCardHand requeues a card whose hand is gone for certain. Hands on
// this device go with every restart, which is no failure of the card.
func (a *App) lostCardHand(c board.Card, device string) {
	db, err := a.Scheduler()
	if err != nil {
		return
	}
	t, ok := db.Get(cardJob(c))
	if !ok || t.State != sched.Running {
		return
	}
	failure := sched.Lost
	if device == a.Identity.ID {
		failure = sched.Interrupted
	}
	go a.failCardDispatch(db, t, failure, "执行设备已不再持有这张卡片")
}

// cardStalled reports a card the scheduler has given up on, or that was
// stopped, while its owner has not ended it: only a person moves it on.
func (a *App) cardStalled(c board.Card) bool {
	if board.Terminal(c.State) || c.State == board.Proposed || c.Pending {
		return false
	}
	db := a.savedScheduler()
	if db == nil {
		return false
	}
	t, _ := db.Get(cardJob(c))
	return t.State == sched.Human || t.State == sched.Cancelled || t.State == sched.Failed
}

// reopenCard starts the card over as a new job: its failures and usage so
// far no longer count, its daily place does not count twice.
func reopenCard(c *board.Card) {
	c.ScheduleGeneration++
	c.State, c.Delivered, c.Question, c.Note = board.Queued, false, "", ""
}

func (a *App) placeCard(c board.Card, device, executor string) error {
	db, err := a.Scheduler()
	if err != nil {
		return err
	}
	t, ok := db.Get(cardJob(c))
	if !ok {
		return nil
	} // already delivered by an older host
	if t.State != sched.Running {
		return errCard("这张卡片还没有获准运行或已经停下")
	}
	lease := t.Active().Lease
	if t.Want != nil {
		// Another of its calls waits: one at a time.
		return &placeFull{job: t.ID, lease: lease, device: device, executor: executor, err: errCard("这张卡片在等另一个位置")}
	}
	_, err = db.Place(queuedMsgID(), t.ID, lease, device, executor)
	if errors.Is(err, sched.ErrNotReady) {
		return &placeFull{job: t.ID, lease: lease, device: device, executor: executor, err: err}
	}
	return err
}
