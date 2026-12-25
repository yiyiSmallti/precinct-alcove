package app

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/board"
)

// How long a card may wait for its checker before the owner is asked.
const checkTimeout = 30 * time.Minute

const checkTimeoutQuestion = "还没人验收，请你看一下"

// CheckCard is the checker accepting a card that waits for it (待验收).
// by must be the card's checker: "index" or "bot:<id>". pass finishes the
// card; return sends it back to its bot with the note as a comment; ask
// leaves it waiting on the owner with the note as its question.
func (a *App) CheckCard(ctx context.Context, id, by, verdict, note string) (board.Card, error) {
	if verdict != board.CheckPass && verdict != board.CheckReturn && verdict != board.CheckAsk {
		return board.Card{}, errCard("未知的验收结论 %q", verdict)
	}
	note = strings.TrimSpace(note)
	if verdict == board.CheckReturn && note == "" {
		return board.Card{}, errCard("退回必须写明原因")
	}
	store, current, found := a.cardStore(id)
	if !found {
		return board.Card{}, errCard("卡片 %s 不在本机", id)
	}
	if isOrchestrationCard(current) {
		return board.Card{}, errCard("编排卡片不经过验收")
	}
	now := a.now()
	var before board.Card
	var oldJob string
	var deliver, passed, asked, deferIndex bool
	// Read before the board's lock: whether Index is in the card's group.
	toIndexFirst := a.indexInRoom(current.Room)
	out, err := store.Update(id, func(c *board.Card) error {
		if c.Checker == "" {
			return errCard("这张卡片没有验收人")
		}
		if by != c.Checker {
			return errCard("验收人是 %s，不是 %s", c.Checker, by)
		}
		if !c.AwaitingCheck() {
			return errCard("这张卡片现在不在待验收")
		}
		eff := verdict
		if verdict == board.CheckReturn {
			returns := 0
			for _, ck := range c.Checks {
				if ck.Verdict == board.CheckReturn && ck.By == by {
					returns++
				}
			}
			if returns+1 >= 3 {
				eff = board.CheckAsk
			}
		}
		before = *c
		// A group's card that would go to the owner (third return, the
		// checker asking) is first handed to Index when she is in the
		// group: she decides, and only her asking goes on to the owner.
		if eff == board.CheckAsk && by != "index" && c.Room != "" && toIndexFirst {
			if note == "" {
				note = "验收人请你裁决"
			}
			if err := c.AddCheck(board.Check{By: by, Verdict: board.CheckAsk, Note: note, At: now}); err != nil {
				return err
			}
			deferIndex = true
			c.Checker = "index"
			c.CheckRound, c.CheckDelivered = checkRoundOf(*c)+1, false
			c.CheckAt = &now
			return nil
		}
		switch eff {
		case board.CheckPass:
			if err := c.AddCheck(board.Check{By: by, Verdict: board.CheckPass, Note: note, At: now}); err != nil {
				return err
			}
			c.State, c.Review, c.Question = board.Done, false, ""
			c.CheckAt, c.CheckAsked = nil, false
			passed = true
		case board.CheckReturn:
			if err := c.AddCheck(board.Check{By: by, Verdict: board.CheckReturn, Note: note, At: now}); err != nil {
				return err
			}
			if err := c.Discuss("comment", "chk-"+shortRandHex(8), note, now); err != nil {
				return err
			}
			oldJob = cardJob(*c)
			reopenCard(c)
			c.Review = false
			deliver = true
		case board.CheckAsk:
			if err := c.AddCheck(board.Check{By: by, Verdict: board.CheckAsk, Note: note, At: now}); err != nil {
				return err
			}
			c.State, c.Review, c.Question = board.Waiting, false, note
			c.CheckAt, c.CheckAsked = nil, true
			asked = true
		}
		return nil
	})
	if err != nil {
		return out, err
	}
	if deferIndex {
		// Still waiting for acceptance, now Index's: a fresh round and its
		// 30 minutes; the pump hands it to her brain.
		a.boardChanged()
		a.kickBots()
		return out, nil
	}
	previous := before.State
	if before.State == board.Waiting && before.Review {
		previous = board.Running
	}
	a.boardChanged()
	if out.Room != "" {
		a.checkRoomTokenLimit(out.Room)
	}
	if (passed || asked) && !isOrgBot(out.Assignee) && !out.Review {
		a.alertCard(out, previous)
	}
	if passed {
		a.settleCard(out)
		a.handsOnCardEnd(ctx, out, "卡片已结束")
		if out.Origin == "schedule" {
			a.kickBots()
		}
		a.cardDepsChanged(ctx, out)
	}
	if deliver {
		if oldJob != "" {
			a.cancelCardJob(oldJob)
		}
		a.deliverCard(ctx, out)
	}
	return out, nil
}

// checkerBot is who accepts a card in the brain's own id: "index" or a
// bot's bare id (the Checker stores "bot:<id>").
func checkerBot(checker string) string {
	return strings.TrimPrefix(checker, "bot:")
}

// cardCheckNotice is what onCardCheck carries: the card as it waits for
// acceptance, and which time round it is.
type cardCheckNotice struct {
	Bot         string             `json:"bot"`
	CardID      string             `json:"cardId"`
	Round       int                `json:"round"`
	Title       string             `json:"title"`
	Body        string             `json:"body"`
	DoneMeans   string             `json:"doneMeans"`
	UserWords   string             `json:"userWords"`
	Note        string             `json:"note"`
	Deliverable *board.Deliverable `json:"deliverable"`
	Checks      []board.Check      `json:"checks"`
}

// checkRoundOf normalizes the round of a card that waited from before the
// field existed.
func checkRoundOf(c board.Card) int {
	if c.CheckRound > 0 {
		return c.CheckRound
	}
	return len(c.Checks) + 1
}

// deliverCardCheck hands a card waiting for acceptance to its checker's
// brain. A failure leaves it for the pump to retry with the same round; an
// accepted notice is marked so it is not sent again, across restarts too.
func (a *App) deliverCardCheck(ctx context.Context, c board.Card) {
	// The owner as checker waits on no brain (handoff.go).
	if c.Checker == ownerChecker {
		return
	}
	if a.Sidecars == nil || !a.Sidecars.HasBotsBrain() {
		return
	}
	round := checkRoundOf(c)
	key := fmt.Sprintf("check/%s/%d", c.ID, round)
	a.bots.mu.Lock()
	if a.bots.delivering == nil {
		a.bots.delivering = map[string]bool{}
	}
	if a.bots.delivering[key] {
		a.bots.mu.Unlock()
		return
	}
	a.bots.delivering[key] = true
	a.bots.mu.Unlock()
	defer func() {
		a.bots.mu.Lock()
		delete(a.bots.delivering, key)
		a.bots.mu.Unlock()
	}()
	checks := append([]board.Check{}, c.Checks...)
	notice := cardCheckNotice{
		Bot: checkerBot(c.Checker), CardID: c.ID, Round: round, Title: c.Title, Body: c.Body,
		DoneMeans: c.DoneMeans, UserWords: c.UserWords, Note: c.Note, Deliverable: c.Deliverable, Checks: checks,
	}
	cctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if err := a.Sidecars.CardCheck(cctx, notice); err != nil {
		// A failed send, a stopped brain or an older plugin without
		// onCardCheck is retried by the pump; the check timeout asks the
		// owner if it never lands.
		return
	}
	store, _, ok := a.cardStore(c.ID)
	if !ok {
		return
	}
	_, _ = store.Update(c.ID, func(x *board.Card) error {
		if !x.AwaitingCheck() || checkRoundOf(*x) != round {
			return nil
		}
		x.CheckRound, x.CheckDelivered = round, true
		return nil
	})
}

// localDependencyCards are the cards kept on this device that a card may
// depend on: not those waiting to be delivered to another home.
func (a *App) localDependencyCards() []board.Card {
	var out []board.Card
	for _, s := range []*board.Store{a.Board, a.OrgBoard} {
		if s == nil {
			continue
		}
		list, err := s.List()
		if err != nil {
			continue
		}
		for _, c := range list {
			if isOrchestrationCard(c) || c.Pending || (c.Home != "" && c.Home != a.Identity.ID) {
				continue
			}
			out = append(out, c)
		}
	}
	return out
}

func (a *App) localCard(id string) (board.Card, bool) {
	for _, s := range []*board.Store{a.Board, a.OrgBoard} {
		if s == nil {
			continue
		}
		c, err := s.Get(id)
		if err == nil && !c.Pending && (c.Home == "" || c.Home == a.Identity.ID) {
			return c, true
		}
	}
	return board.Card{}, false
}

// needsState splits a card's dependencies into the ones still in progress
// and the ones that failed, were cancelled or are gone.
func (a *App) needsState(c board.Card) (pending, bad []string) {
	for _, id := range c.Needs {
		dep, ok := a.localCard(id)
		if !ok {
			bad = append(bad, id)
			continue
		}
		switch dep.State {
		case board.Done:
		case board.Failed, board.Cancelled:
			bad = append(bad, id)
		default:
			pending = append(pending, id)
		}
	}
	return pending, bad
}

// needStopped reports whether c waits on a failed, cancelled or missing
// dependency and can be continued by the owner: it never reached its bot.
func (a *App) needStopped(c board.Card) (keep []string, ok bool) {
	if c.State != board.Waiting || c.Review || c.Delivered || len(c.Needs) == 0 {
		return nil, false
	}
	pending, bad := a.needsState(c)
	if len(bad) == 0 {
		return nil, false
	}
	return pending, true
}

func needsWaitNote(pending []string) string {
	return "等待依赖：" + strings.Join(pending, "、")
}

func needsBlockedQuestion(bad []string) string {
	return fmt.Sprintf("依赖的卡片 %s 已失败或取消，请告诉我怎么办", strings.Join(bad, "、"))
}

func (a *App) cardNeedsWaiting(c board.Card, pending []string) {
	note := needsWaitNote(pending)
	if c.State == board.Queued && c.Note == note {
		return
	}
	store, _, ok := a.cardStore(c.ID)
	if !ok {
		return
	}
	out, err := store.Update(c.ID, func(x *board.Card) error {
		if x.State != board.Queued {
			return nil
		}
		x.Note = note
		return nil
	})
	if err == nil && out.Note != c.Note {
		a.boardChanged()
	}
}

// cardNeedsBlocked stops a card on a failed dependency and asks its owner
// what to do: waiting, with a question, never silently cancelled.
func (a *App) cardNeedsBlocked(c board.Card, bad []string) {
	q := needsBlockedQuestion(bad)
	if c.State == board.Waiting && !c.Review && c.Question == q {
		return
	}
	store, _, ok := a.cardStore(c.ID)
	if !ok {
		return
	}
	previous := c.State
	if c.State == board.Waiting && c.Review {
		previous = board.Running
	}
	changed := false
	out, err := store.Update(c.ID, func(x *board.Card) error {
		if board.Terminal(x.State) || x.State == board.Running || x.State == board.Planning || x.State == board.AwaitingStart {
			return nil
		}
		if x.State == board.Waiting && !x.Review && x.Question == q {
			return nil
		}
		x.State, x.Review, x.Question = board.Waiting, false, q
		x.CheckAt, x.CheckAsked = nil, false
		if strings.HasPrefix(x.Note, "等待依赖：") {
			x.Note = ""
		}
		changed = true
		return nil
	})
	if err != nil || !changed {
		return
	}
	a.boardChanged()
	if !isOrgBot(out.Assignee) && !out.Review {
		a.alertCard(out, previous)
	}
}

// cardDepsChanged lets the cards that need dep move on when it ends:
// done releases what waited for it, failed or cancelled asks its owner.
func (a *App) cardDepsChanged(ctx context.Context, dep board.Card) {
	if !board.Terminal(dep.State) {
		return
	}
	// A card handed on by a card that waits for it tells that card's brain
	// how it went (handoff.go), before the Needs fan-out below.
	a.handoffEnded(ctx, dep)
	for _, d := range a.localDependencyCards() {
		if d.Pending || board.Terminal(d.State) || !slices.Contains(d.Needs, dep.ID) {
			continue
		}
		pending, bad := a.needsState(d)
		if len(bad) > 0 {
			a.cardNeedsBlocked(d, bad)
			continue
		}
		if d.State == board.Waiting && !d.Review && !d.Delivered && len(d.Needs) > 0 {
			// The dependency that stopped this card is done now: continue,
			// still waiting if other dependencies are unfinished.
			store, _, ok := a.cardStore(d.ID)
			if !ok {
				continue
			}
			out, err := store.Update(d.ID, func(x *board.Card) error {
				if x.State != board.Waiting || x.Review || x.Delivered || len(x.Needs) == 0 {
					return nil
				}
				x.State, x.Review, x.Question, x.Note = board.Queued, false, "", ""
				if len(pending) > 0 {
					x.Note = needsWaitNote(pending)
				}
				return nil
			})
			if err != nil {
				continue
			}
			a.boardChanged()
			if len(pending) == 0 {
				a.deliverCard(ctx, out)
			}
			continue
		}
		if len(pending) > 0 {
			if d.State == board.Queued {
				a.cardNeedsWaiting(d, pending)
			}
			continue
		}
		if d.State != board.Queued || d.Delivered {
			continue
		}
		store, _, ok := a.cardStore(d.ID)
		if !ok {
			continue
		}
		updated := d
		if strings.HasPrefix(d.Note, "等待依赖：") {
			out, err := store.Update(d.ID, func(x *board.Card) error {
				if x.State == board.Queued && strings.HasPrefix(x.Note, "等待依赖：") {
					x.Note = ""
				}
				return nil
			})
			if err != nil {
				continue
			}
			updated = out
		}
		a.boardChanged()
		a.deliverCard(ctx, updated)
	}
}

// checkPendingSince is when the card entered waiting for its checker. The
// saved CheckAt uses a.now and does not move when the owner comments; older
// cards without it fall back to the last run's end, then their last change.
func checkPendingSince(c board.Card) time.Time {
	if c.CheckAt != nil && !c.CheckAt.IsZero() {
		return *c.CheckAt
	}
	if n := len(c.Runs); n > 0 && !c.Runs[n-1].Ended.IsZero() {
		return c.Runs[n-1].Ended
	}
	if !c.UpdatedAt.IsZero() {
		return c.UpdatedAt
	}
	return c.CreatedAt
}

// expireCardChecks handles cards that waited for acceptance too long: they
// are treated as ask and the owner is told. It runs in the maintenance loop
// and reads persisted state, so a restart does not reset the wait.
func (a *App) expireCardChecks(now time.Time) {
	for _, c := range a.localDependencyCards() {
		if !c.AwaitingCheck() {
			continue
		}
		since := checkPendingSince(c)
		if since.IsZero() || now.Sub(since) < checkTimeout {
			continue
		}
		store, _, ok := a.cardStore(c.ID)
		if !ok {
			continue
		}
		previous := c.State
		if c.State == board.Waiting && c.Review {
			previous = board.Running
		}
		changed := false
		deferIndex := false
		// Read before the board's lock: whether Index is in the card's group.
		toIndexFirst := a.indexInRoom(c.Room)
		out, err := store.Update(c.ID, func(x *board.Card) error {
			if !x.AwaitingCheck() {
				return nil
			}
			// A group's card whose checker did not answer in time goes to
			// Index first when she is in the group (a fresh round, its own
			// 30 minutes); only when she too lets it time out does the owner
			// hear of it.
			if x.Checker != "index" && c.Room != "" && toIndexFirst {
				_ = x.AddCheck(board.Check{By: "timeout", Verdict: board.CheckAsk, Note: checkTimeoutQuestion, At: now})
				x.Checker = "index"
				x.CheckRound, x.CheckDelivered = checkRoundOf(*x)+1, false
				x.CheckAt = &now
				deferIndex = true
				changed = true
				return nil
			}
			x.State, x.Review, x.Question = board.Waiting, false, checkTimeoutQuestion
			x.CheckAt, x.CheckAsked = nil, true
			_ = x.AddCheck(board.Check{By: "timeout", Verdict: board.CheckAsk, Note: checkTimeoutQuestion, At: now})
			changed = true
			return nil
		})
		if err != nil || !changed {
			continue
		}
		a.boardChanged()
		if deferIndex {
			a.kickBots()
			continue
		}
		if !isOrgBot(out.Assignee) && !out.Review {
			a.alertCard(out, previous)
		}
	}
}
