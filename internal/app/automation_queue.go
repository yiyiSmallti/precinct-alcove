package app

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"strings"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/board"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/bots"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/fsutil"
)

// autoCursor is how far one rule has read its source. What it decided to run
// is in Queue and is saved together with what it has seen, before anything
// starts: a write that fails starts nothing, and an exit half way leaves the
// rest to be started, each under the card id it was given.
type autoCursor struct {
	// Last is the baseline: nothing that happened up to it starts a run.
	Last time.Time
	// Polled is the last time the source answered.
	Polled time.Time
	Done   bool
	// Seen holds each event's version by its key, At when it happened. A
	// poll reads only a source's latest page, so an event missing from one
	// stays here: it may come back.
	Seen  map[string]string
	At    map[string]time.Time
	Queue []autoQueued
	// Hold marks a file rule whose run has started: until no run of the rule
	// is active the next scan replaces the baseline instead of starting a run,
	// so files the run itself changed do not trigger it again.
	Hold bool
}

// autoQueued is one run decided on. Its card's id is fixed here, so starting
// it again after a crash finds the card that is already there.
type autoQueued struct {
	ID, Note string
	// Due is when it should have run; zero never goes stale.
	Due time.Time
	// Missed is recorded in the history, not run.
	Missed bool
	// Scheduled runs go through the precheck.
	Scheduled bool
}

// autoLate allows for one poll and some delay past the grace, as a run on
// time is up to that late too.
const autoLate = 2 * time.Minute

// autoSeenMax is how many events a cursor keeps before it drops old ones.
const autoSeenMax = 2000

func (r localRule) graceCutoff(now time.Time) time.Time {
	return now.Add(-time.Duration(r.GraceMinutes)*time.Minute - autoLate)
}

// errAutoStart is a run that is saved in the queue and did not start: it is
// tried again at the next tick.
type errAutoStart struct{ error }

// errAutoRepeat is an event that was already accepted.
var errAutoRepeat = errors.New("重复请求")

// updateAuto changes a rule's cursor and starts what is queued. The rule is
// checked again under the edit lock: a poll may end after a pause, an edit, a
// removal or the deadline. change returns whether it changed the cursor.
func (a *App) updateAuto(ctx context.Context, r localRule, change func(*autoCursor) (bool, error)) error {
	a.bots.auto.edit.Lock()
	defer a.bots.auto.edit.Unlock()
	defer a.useBot(r.Bot)() // not removed between the check and its card
	tr, ok := a.findRuleTrigger(r.Bot, r.Trigger.ID)
	if !ok || tr.Paused || tr.LocalRule != r.Revision {
		return ErrNoSuchAutomation
	}
	if r.Bot != bots.IndexID {
		if _, ok := a.localBot(r.Bot); !ok {
			return ErrNoSuchAutomation
		}
	}
	cur, err := a.cursor(r)
	if err != nil {
		return err
	}
	if r.Event == "file" && a.autoFileRunActive(r) {
		if !cur.Hold {
			cur.Hold = true
			if err := a.saveCursor(r, cur); err != nil {
				return err
			}
		}
		return nil
	}
	if !cur.Done && change != nil {
		dirty, err := change(&cur)
		if err != nil {
			return err
		}
		if dirty {
			if err := a.saveCursor(r, cur); err != nil {
				return err
			}
		}
	}
	for len(cur.Queue) > 0 {
		if ctx.Err() != nil {
			return errAutoStart{ctx.Err()}
		}
		if r.Event == "file" && a.autoFileRunActive(r) {
			break
		}
		started, err := a.startQueuedRun(ctx, r, tr, cur.Queue[0])
		if err != nil {
			return errAutoStart{err}
		}
		cur.Queue = cur.Queue[1:]
		if r.Event == "file" && started {
			cur.Hold = true
		}
		if err := a.saveCursor(r, cur); err != nil {
			return errAutoStart{err}
		}
	}
	if cur.Done {
		return a.pauseAutomation(r.Bot, tr.ID, true)
	}
	return nil
}

func (a *App) saveCursor(r localRule, cur autoCursor) error {
	return fsutil.WriteJSON(a.autoPath("events", r.cursorID()), cur, 0600)
}

func (a *App) startQueued(ctx context.Context, r localRule, tr bots.Trigger, q autoQueued) error {
	_, err := a.startQueuedRun(ctx, r, tr, q)
	return err
}

func (a *App) startQueuedRun(ctx context.Context, r localRule, tr bots.Trigger, q autoQueued) (bool, error) {
	switch _, err := a.Board.Get(q.ID); {
	case err == nil:
		return true, nil
	case !errors.Is(err, board.ErrNotFound):
		return false, err
	}
	c := scheduleCard(r.Bot, tr, q.Note)
	c.ID = q.ID
	if len(c.Body) > board.MaxBody {
		c.Body = strings.ToValidUTF8(c.Body[:board.MaxBody-4], "") + "…"
	}
	if q.Missed || !q.Due.IsZero() && q.Due.Before(r.graceCutoff(a.now())) {
		now := a.now()
		c.State, c.Note = board.Cancelled, "超过宽限时间，已跳过"
		c.Runs = []board.Run{{Result: "skipped_grace", Started: now, Ended: now}}
		if err := a.saveAutoRun(r, c); err != nil {
			return false, err
		}
		_, err := a.storeCard(ctx, c)
		return false, err
	}
	_, err := a.startAutomation(ctx, r, c, q.Scheduled)
	return err == nil, err
}

// autoFileRunActive reports whether this file rule already has a run that
// has not ended, including one started by a trial or a rerun.
func (a *App) autoFileRunActive(r localRule) bool {
	if r.Event != "file" {
		return false
	}
	for _, c := range a.allLocalCards() {
		if c.Assignee == r.Bot && !board.Terminal(c.State) && cardOfTrigger(c, r.Trigger.ID, r.Trigger.Card) {
			return true
		}
	}
	return false
}

// acceptEvents takes one poll's events, read against cur.
func (a *App) acceptEvents(ctx context.Context, r localRule, cur autoCursor, events []autoEvent) error {
	base := cur.Seen
	return a.updateAuto(ctx, r, func(now *autoCursor) (bool, error) {
		if now.Seen != nil && !maps.Equal(now.Seen, base) {
			return false, nil // another poll got here first; the next one compares anew
		}
		queue := now.Queue
		before := now.Polled
		*now = cur
		now.Queue = queue
		dirty := now.take(r, events, a.now())
		// Enough to tell how long the source went unread, without a write
		// for every poll that found nothing.
		every := min(5*time.Minute, time.Duration(r.GraceMinutes)*time.Minute)
		return dirty || before.IsZero() || now.Polled.Sub(before) >= every, nil
	})
}

// take merges events into the cursor and queues what they start.
func (cur *autoCursor) take(r localRule, events []autoEvent, now time.Time) bool {
	if r.Event == "file" && cur.Hold {
		// The files as they are now are the new baseline: what the run just
		// wrote must not start another run, and neither should a deletion.
		seen, at := map[string]string{}, map[string]time.Time{}
		for _, e := range events {
			seen[e.Key] = e.Version
			if !e.At.IsZero() {
				at[e.Key] = e.At
			}
		}
		cur.Seen, cur.At, cur.Polled, cur.Hold = seen, at, now, false
		return true
	}
	polled, cutoff := cur.Polled, r.graceCutoff(now)
	unread := !polled.IsZero() && polled.Before(cutoff)
	first := cur.Seen == nil
	seen, at := maps.Clone(cur.Seen), maps.Clone(cur.At)
	if seen == nil || r.Event == "file" {
		seen = map[string]string{} // a file that is gone must be noticed
	}
	if at == nil {
		at = map[string]time.Time{}
	}
	var fresh, missed []autoEvent
	add := func(e autoEvent, late bool) {
		includeSelf := r.IncludeSelf && (r.Event == "github.pr_opened" || strings.HasPrefix(r.Event, "linear."))
		if e.Self && !includeSelf || !r.matches(e) {
			return
		}
		if late {
			missed = append(missed, e)
		} else {
			fresh = append(fresh, e)
		}
	}
	for _, e := range events {
		version, found := cur.Seen[e.Key]
		seen[e.Key] = e.Version
		if !e.At.IsZero() {
			at[e.Key] = e.At
		}
		if e.Quiet || found && version == e.Version || !found && !e.At.IsZero() && !e.At.After(cur.Last) || first && e.At.IsZero() {
			continue
		}
		when := e.When
		if when.IsZero() {
			when = e.At
		}
		// With no time of its own, it happened at some point since the source
		// was last read.
		late := unread
		if !e.At.IsZero() && !found || when.After(polled) {
			late = when.Before(cutoff)
		}
		add(e, late)
	}
	if r.Event == "file" {
		for name := range cur.Seen {
			if _, ok := seen[name]; !ok {
				add(autoEvent{Subject: name, Text: "删除 " + name}, unread)
			}
		}
	}
	dirty := first || !maps.Equal(cur.Seen, seen)
	cur.Seen, cur.At, cur.Polled = seen, at, now
	if len(seen) > autoSeenMax && r.Event != "file" {
		cur.prune(events, r.graceCutoff(now).Add(-30*24*time.Hour))
	}
	if r.Event == "file" && len(fresh) > 0 {
		// A checkout may touch thousands of files at once: one run per poll.
		cur.queue(autoQueued{Note: foldedNote(r, fresh, "共 %d 个文件变化")})
	} else {
		for _, e := range fresh {
			due := e.When
			if due.IsZero() {
				due = e.At
			}
			if due.Before(cutoff) {
				due = now // an old review given a new state
			}
			cur.queue(autoQueued{Note: eventNote(r, e), Due: due})
			if !r.Once.IsZero() {
				cur.Done = true
				break
			}
		}
	}
	if len(missed) > 0 {
		// What was missed while Alcove was closed reads as one.
		cur.queue(autoQueued{Note: foldedNote(r, missed, "错过 %d 个事件"), Missed: true})
	}
	return dirty || len(fresh)+len(missed) > 0
}

func (cur *autoCursor) queue(q autoQueued) {
	if q.ID == "" {
		q.ID = board.NewID()
	}
	cur.Queue = append(cur.Queue, q)
}

// prune drops events from before floor that the source no longer lists, and
// moves the baseline there, so one that comes back is still not new.
func (cur *autoCursor) prune(listed []autoEvent, floor time.Time) {
	if !floor.After(cur.Last) {
		return
	}
	keep := map[string]bool{}
	for _, e := range listed {
		keep[e.Key] = true
	}
	for k, t := range cur.At {
		if !t.After(floor) && !keep[k] {
			delete(cur.At, k)
			delete(cur.Seen, k)
		}
	}
	cur.Last = floor
}

func foldedNote(r localRule, events []autoEvent, total string) string {
	var notes []string
	for _, e := range events[:min(10, len(events))] {
		notes = append(notes, eventNote(r, e))
	}
	return strings.Join(notes, "\n") + fmt.Sprintf("\n"+total, len(events))
}
