package app

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"unicode"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/board"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/bots"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/sidecar"
)

// Bots hand work to each other inside one project group (群里的 Bot 互相
// 派活). While bot X holds card A it may open card B for group member Y
// with cards.create (for = A). The group is read from A, never from what
// the plugin says; B is level with A (no ParentID, no depth), X is B's
// checker, and nobody is asked first. Handing out of the group is refused
// and pointed at Index.
//
// lockHandoffs serializes handing a card on (a.bots.handoffs): the checks
// (cycle, duplicate) read the whole board and the card is written right
// after, so two creates at once can neither go round the cycle nor both
// make the same card.
func (a *App) lockHandoffs() func() {
	a.bots.handoffs.Lock()
	return a.bots.handoffs.Unlock
}

// handoffResult is what cards.create with for answers: the card, and
// whether an open card of the group was reused instead of a new one.
type handoffResult struct {
	Card   board.Card `json:"card"`
	Reused bool       `json:"reused,omitempty"`
}

// handOnCard is cards.create with for: bot (by = bot:<id>) opens a card
// for in.Assignee while doing the card in.For. With in.Blocks the card
// in.For waits for the new one before it goes on.
func (a *App) handOnCard(ctx context.Context, bot string, in sidecar.CardInput) (any, error) {
	unlock := a.lockHandoffs()
	defer unlock()
	if err := board.CheckText(in.Title, in.Body); err != nil {
		return nil, errCard("%v", err)
	}
	if err := board.CheckUserWords(in.UserWords); err != nil {
		return nil, errCard("%v", err)
	}
	if in.Assignee == "" || in.Assignee == bot {
		return nil, errCard("派活要指定接手的群成员，不能是自己")
	}
	if len(in.Needs) > 0 {
		return nil, errCard("群内派活不支持 needs：要等哪张，就为它派活时写 blocks")
	}
	if in.ParentID != "" || in.Room != "" || in.WorkspaceID != "" {
		return nil, errCard("群内派活由宿主决定群、项目和层级，不用再写 room、workspaceId 或 parentId")
	}
	forID := strings.TrimSpace(in.For)
	_, forCard, ok := a.cardStore(forID)
	if !ok {
		return nil, errCard("for 的卡片 %s 不在本机", forID)
	}
	if forCard.Assignee != bot || board.Terminal(forCard.State) {
		return nil, errCard("只有你手上没结束的卡片才能派活：%s 不在你手上", forID)
	}
	// Only a card at work, or one already waiting for cards it handed on,
	// can hand on. One waiting for its checker or its owner, or not yet
	// taken up, would lose that wait (cardWaitHand clears it), so it is
	// refused here, before any card is made.
	switch {
	case forCard.AwaitingHand():
	// Queued with its brain having it: the brain is deciding how to go
	// about it, which is when it hands parts on.
	case forCard.State == board.Running || forCard.State == board.Planning || forCard.State == board.Queued && forCard.Delivered:
		if forCard.Delivered {
			break
		}
		return nil, errCard("卡片 %s 还没到你手上，先接下它再派活", forID)
	case forCard.AwaitingCheck():
		return nil, errCard("卡片 %s 正在等验收，验收完再派活", forID)
	case forCard.State == board.Waiting:
		return nil, errCard("卡片 %s 正在等主人回答，回答后再派活", forID)
	default:
		return nil, errCard("卡片 %s 还没开始做，开始后再派活", forID)
	}
	if forCard.Room == "" {
		return nil, errCard("这张卡片不在群里，不能派给群成员；要交给别人请找 Index")
	}
	if in.Assignee == bots.IndexID {
		return nil, errCard("Index 自己裁决，不接群成员派的卡片；要交给 Index 请在她的对话里说")
	}
	room, err := a.checkGroupCardTarget(forCard.Room, bot)
	if err != nil {
		return nil, err
	}
	if !room.HasMember(in.Assignee) {
		// Out of the group: refused, and told where to go.
		return nil, errCard("「%s」不是群「%s」的成员，不能派给它：群里的事在群里派，群外的事请找 Index", in.Assignee, room.Name)
	}
	to, ok := a.findContact(in.Assignee, "")
	if !ok {
		return nil, errCard("联系人里没有 %q", in.Assignee)
	}
	if to.Home != a.Identity.ID {
		return nil, errCard("群里的卡片只能交给这台设备上的群成员")
	}
	if to.Status == "disabled" {
		return nil, errCard("%s", disabledWhy)
	}
	if isOrgBot(to.ID) {
		return nil, errCard("组织的 bot 不接群成员派的卡片")
	}
	// The group's pause and caps apply to handed-on cards as to any other,
	// refused here in words a brain can act on (what to wait for, or whom
	// to ask). The token pause is settled first so it is seen now.
	a.checkRoomTokenLimit(room.ID)
	room, err = a.checkGroupCardTarget(forCard.Room, bot)
	if err != nil {
		return nil, err
	}
	if reason := a.handoffRoomWhy(room); reason != "" {
		return nil, errCard("%s", reason)
	}
	// No asking twice: an unfinished card of the same group, assignee and
	// title is already there, so A waits for that one instead of a new
	// card. Found first, so the circle check sees the card A would wait for.
	existing, reused := a.handoffDuplicate(room.ID, to.ID, in.Title)
	target := board.Card{ID: board.NewID()}
	if reused {
		target = existing
	}
	// No going round in a circle: the chain above A, and the wait that
	// would come round through the reused card. Both before anything is
	// made or waited for.
	if chain, hit := a.handoffChainHit(forCard, target, to.ID); hit {
		return nil, errCard("「%s」已经在这条链上（%s），不能再派给它：有问题在卡片上直接问它，或者找 Index", to.ID, strings.Join(chain, " → "))
	}
	if reused {
		return a.attachWaiting(forCard, existing, in.Blocks)
	}
	room, err = a.ensureRoomWorkspace(ctx, room.ID)
	if err != nil {
		return nil, err
	}
	// Checked again right before storing, as createCard does: a delete or
	// member removal meanwhile refuses it.
	if latest, err := a.checkGroupCardTarget(room.ID, to.ID); err != nil {
		return nil, err
	} else {
		room = latest
	}
	c := board.Card{
		ID: board.NewID(), Title: strings.TrimSpace(in.Title), Body: in.Body, UserWords: in.UserWords, DoneMeans: in.DoneMeans,
		Assignee: to.ID, Home: a.Identity.ID, Origin: "bot:" + bot, State: board.Queued, Room: room.ID, RulesRev: room.RulesRev,
		WorkspaceID: room.WorkspaceID, Device: "auto", Checker: "bot:" + bot, For: forCard.ID, Blocks: in.Blocks, Depth: 1,
	}
	if in.DoneMeans != "" {
		if err := c.Discuss("criteria", "", in.DoneMeans, a.now()); err != nil {
			return nil, err
		}
	}
	out, err := a.storeCard(ctx, c)
	if err != nil {
		return nil, err
	}
	if in.Blocks {
		if err := a.cardWaitHand(forCard.ID, out.ID); err != nil {
			return nil, err
		}
	}
	a.kickBots()
	return handoffResult{Card: out}, nil
}

// handoffRoomWhy says why the group takes no new card now, "" when it
// does: its pause (any cause) or its limit of cards at once. The token cap
// is a pause cause once settle has run.
func (a *App) handoffRoomWhy(room bots.Room) string {
	if room.Paused {
		reason := room.PauseReason
		if reason == "" {
			reason = "已暂停"
		}
		return fmt.Sprintf("群「%s」已暂停：%s，恢复后才能派活", room.Name, reason)
	}
	if limit, _ := room.EffectiveLimits(); a.roomActiveCards(room.ID) >= limit {
		return fmt.Sprintf("群「%s」同时进行的卡片已达上限 %d 张，等前面的做完再来派", room.Name, limit)
	}
	return ""
}

// handoffChainHit is the circle check for handing on from card to
// assignee, over the graph of who is above whom: above a card are the one
// it was handed on for (its For) and every card that waits for it (it is
// in their Held; a reused card has several). It is a circle when assignee
// already holds one of the cards above, or when target (the new card, or
// the reused one) itself waits, through any number of cards, for card or
// one above it.
//
// It reports the path to the card found, root first, so the error reads
// as the work flowed. Cards that ended are still followed, so a chain
// made before is not forgotten.
func (a *App) handoffChainHit(card board.Card, target board.Card, assignee string) ([]string, bool) {
	if card.Assignee == assignee {
		return []string{card.ID}, true
	}
	cards := a.localDependencyCards()
	byID := make(map[string]board.Card, len(cards))
	for _, c := range cards {
		byID[c.ID] = c
	}
	waiters := map[string][]string{}
	for _, c := range cards {
		for _, h := range c.Held {
			waiters[h] = append(waiters[h], c.ID)
		}
	}
	above := func(id string) []string {
		out := waiters[id]
		if c := byID[id]; c.For != "" && !slices.Contains(out, c.For) {
			out = append(slices.Clone(out), c.For)
		}
		return out
	}
	type node struct {
		id   string
		path []string
	}
	chain := []string{card.ID}
	queue := []node{{card.ID, []string{card.ID}}}
	seen := map[string]bool{card.ID: true}
	for len(queue) > 0 {
		n := queue[0]
		queue = queue[1:]
		for _, id := range above(n.id) {
			if seen[id] {
				continue
			}
			seen[id] = true
			chain = append(chain, id)
			path := append(slices.Clone(n.path), id)
			if up, ok := byID[id]; ok && up.Assignee == assignee {
				slices.Reverse(path)
				return path, true
			}
			queue = append(queue, node{id, path})
		}
	}
	// The wait that would come round: target's "waits for" reaching card
	// or anything above it.
	roots := map[string]bool{}
	for _, id := range chain {
		roots[id] = true
	}
	seen = map[string]bool{}
	todo := slices.Clone(target.Held)
	for len(todo) > 0 {
		id := todo[0]
		todo = todo[1:]
		if roots[id] {
			return []string{id, target.ID, card.ID}, true
		}
		if seen[id] {
			continue
		}
		seen[id] = true
		todo = append(todo, byID[id].Held...)
	}
	return nil, false
}

// handoffDuplicate finds an unfinished card of the group already given to
// assignee with the same normalized title: the new one is not made, and A
// waits for that one instead.
func (a *App) handoffDuplicate(roomID, assignee, title string) (board.Card, bool) {
	want := handoffTitle(title)
	for _, c := range a.localDependencyCards() {
		if c.Room == roomID && c.Assignee == assignee && !board.Terminal(c.State) && handoffTitle(c.Title) == want {
			return c, true
		}
	}
	return board.Card{}, false
}

// handoffTitle normalizes a title for the duplicate check: case, space and
// the punctuation that does not change what a title says.
func handoffTitle(s string) string {
	return strings.Map(func(r rune) rune {
		switch {
		case unicode.IsSpace(r), unicode.IsPunct(r), unicode.IsSymbol(r):
			return -1
		case r >= 'A' && r <= 'Z':
			return r + ('a' - 'A')
		}
		return r
	}, s)
}

// attachWaiting answers with existing, the card the group already holds
// for that work (reused); with blocks, forCard waits for it, otherwise
// forCard goes on as it was.
func (a *App) attachWaiting(forCard, existing board.Card, blocks bool) (any, error) {
	if existing.ID == forCard.ID {
		return nil, errCard("那张卡片就是你现在做的，不用再派")
	}
	if blocks {
		if err := a.cardWaitHand(forCard.ID, existing.ID); err != nil {
			return nil, err
		}
	}
	return handoffResult{Card: existing, Reused: true}, nil
}

// cardWaitHand makes the card wait for held: waiting, Delivered kept, its
// place given up (maintainSchedule parks a waiting card), not on its owner
// (no question, no alert), and Held remembering which cards it waits for.
func (a *App) cardWaitHand(cardID, held string) error {
	store, _, ok := a.cardStore(cardID)
	if !ok {
		return errCard("卡片 %s 不在本机", cardID)
	}
	_, err := store.Update(cardID, func(c *board.Card) error {
		if board.Terminal(c.State) || c.State == board.Proposed {
			return errCard("卡片 %s 已经结束", c.ID)
		}
		if !c.Delivered {
			return errCard("卡片 %s 还没到你手上，先接下它再派活", c.ID)
		}
		if !slices.Contains(c.Held, held) {
			c.Held = append(slices.Clone(c.Held), held)
		}
		c.WaitHand, c.Review, c.Question = true, false, ""
		c.State = board.Waiting
		return nil
	})
	if err != nil {
		return err
	}
	a.boardChanged()
	a.kickBots()
	return nil
}

// handoffEnded is called whenever a card that may have been handed on
// reached a terminal state (done through its checker, failed, cancelled).
// The card it was handed on for hears how it went through the answer
// channel: if it waits for this one (Held), that is the end of its wait,
// and it goes on once nothing is left to wait for; if it does not wait
// (blocks false), it is only told, its state untouched. The answer is
// kept on the card and marked delivered only once the brain took it, so
// a restart resends what was not heard and never what was.
func (a *App) handoffEnded(ctx context.Context, held board.Card) {
	if !board.Terminal(held.State) {
		return
	}
	for _, c := range a.localDependencyCards() {
		if board.Terminal(c.State) || c.ID == held.ID {
			continue
		}
		// Told: the card it was handed on for, and any card that waits
		// for it (a reused one, whose For is another card).
		if c.ID != held.For && !slices.Contains(c.Held, held.ID) {
			continue
		}
		a.tellHandoffEnded(ctx, c, held)
	}
}

// handoffAnswerID names the notice of one ending of a handed-on card: a
// card that failed and was tried again ends again, and that is news.
func handoffAnswerID(held board.Card) string {
	if held.ScheduleGeneration == 0 {
		return "h-" + held.ID
	}
	return fmt.Sprintf("h-%s-%d", held.ID, held.ScheduleGeneration)
}

func toldHandoff(c, held board.Card) bool {
	id := handoffAnswerID(held)
	return slices.ContainsFunc(c.Answers, func(an board.Answer) bool { return an.ID == id })
}

// tellHandoffEnded stores on waiter what became of held (done with its
// result, or failed/cancelled with why) as an answer the brain gets
// through onCardAnswer, in one write with the end of the wait it may
// bring: held leaves Held, and when nothing is left to wait for the card
// goes back to running under the same job (Delivered kept, no new
// dispatch), so its brain continues. A card that asked its owner meanwhile
// stays with them, with one card less to go back to. A card not waiting
// (blocks false) only gets the answer. One write, so a crash leaves either
// the whole step or none of it.
func (a *App) tellHandoffEnded(ctx context.Context, waiter, held board.Card) {
	store, _, ok := a.cardStore(waiter.ID)
	if !ok {
		return
	}
	an := board.Answer{ID: handoffAnswerID(held), Text: a.handoffAnswer(waiter, held), At: a.now()}
	changed, told := false, false
	out, err := store.Update(waiter.ID, func(c *board.Card) error {
		waits := slices.Contains(c.Held, held.ID)
		if board.Terminal(c.State) || c.ID != held.For && !waits {
			return nil // ended, or neither handed it on nor waits for it
		}
		if told = toldHandoff(*c, held); !told {
			c.Answers = append(c.Answers, an)
			changed = true
		}
		if !waits {
			return nil
		}
		changed = true
		c.Held = slices.DeleteFunc(slices.Clone(c.Held), func(h string) bool { return h == held.ID })
		if !c.WaitHand {
			return nil // its owner's to answer first
		}
		if held.State != board.Done {
			c.Note = "派出去的「" + held.Title + "」没有做成"
		}
		if len(c.Held) == 0 {
			// All handed-on cards ended, well or badly: the card goes on
			// and its brain decides with what it heard. Its job is still
			// running (parked), so the brain is only told.
			c.WaitHand, c.State, c.Review, c.Question = false, board.Running, false, ""
			if held.State != board.Done {
				c.Note += "，等它决定下一步"
			}
		}
		return nil
	})
	if err != nil || !changed {
		return
	}
	a.boardChanged()
	if out.Delivered && !told {
		a.deliverAnswer(ctx, waiter.ID, an)
	}
}

// reconcileHandoffs settles what a crash between two writes, or a notice
// that went wrong, left behind; it runs at startup and in the pump, and
// reads only what is saved, so every window closes by itself:
//   - a card whose Held names a card that ended, or is gone, is told of
//     that one as if it ended now; so is the hander of an ended card that
//     has not heard of it;
//   - a card waiting with nothing left to wait for goes on;
//   - a blocks card handed on whose hander still works and never recorded
//     the wait (the crash came between the two writes) is recorded now.
func (a *App) reconcileHandoffs(ctx context.Context) {
	type notice struct{ to, held board.Card }
	var notices []notice
	unlock := a.lockHandoffs()
	cards := a.localDependencyCards()
	byID := make(map[string]board.Card, len(cards))
	for _, c := range cards {
		byID[c.ID] = c
	}
	for _, w := range cards {
		if board.Terminal(w.State) {
			continue
		}
		for _, id := range w.Held {
			held, ok := byID[id]
			if !ok { // deleted: the wait ends and the brain decides
				held = board.Card{ID: id, Title: id, State: board.Cancelled, Note: "卡片已经不在了"}
			}
			if board.Terminal(held.State) {
				notices = append(notices, notice{w, held})
			}
		}
		if w.WaitHand && len(w.Held) == 0 {
			if store, _, ok := a.cardStore(w.ID); ok {
				_, err := store.Update(w.ID, func(c *board.Card) error {
					if c.AwaitingHand() && len(c.Held) == 0 {
						c.WaitHand, c.State = false, board.Running
					}
					return nil
				})
				if err == nil {
					a.boardChanged()
				}
			}
		}
	}
	for _, b := range cards {
		hander, ok := byID[b.For]
		if !ok || board.Terminal(hander.State) || slices.Contains(hander.Held, b.ID) {
			continue
		}
		if board.Terminal(b.State) {
			if !toldHandoff(hander, b) {
				notices = append(notices, notice{hander, b})
			}
			continue
		}
		// The hander is at work: a wait not recorded is recorded now. Not
		// for a card tried again after the hander heard it had failed: that
		// one went on without it.
		heard := slices.ContainsFunc(hander.Answers, func(an board.Answer) bool { return strings.HasPrefix(an.ID, "h-"+b.ID) })
		if b.Blocks && !heard && (hander.State == board.Running || hander.State == board.Planning) {
			_ = a.cardWaitHand(hander.ID, b.ID)
		}
	}
	unlock()
	// Without the lock: the brain hears of it here, and may hand on again
	// before it answers.
	for _, n := range notices {
		a.tellHandoffEnded(ctx, n.to, n.held)
	}
}

// handoffAnswer is what the waiting brain hears of a card it handed on:
// that it is done with what it delivered and concluded, or that it failed
// or was cancelled and why, leaving the next step to the brain.
func (a *App) handoffAnswer(waiter, held board.Card) string {
	name := a.cardOriginName("bot:" + held.Assignee)
	title := held.Title
	switch held.State {
	case board.Done:
		s := fmt.Sprintf("你为「%s」派给 %s 的「%s」（%s）做完了。", waiter.Title, name, title, held.ID)
		if d := held.Deliverable; d != nil {
			s += "\n成果：" + d.Summary
			if d.URL != "" {
				s += "\n" + d.URL
			}
			if len(d.Paths) > 0 {
				s += "\n文件：" + strings.Join(d.Paths, "、")
			}
		}
		if held.Note != "" {
			s += "\n结论：" + held.Note
		}
		if len(held.Checks) > 0 {
			s += "\n验收：" + checkSummary(held)
		}
		return s
	case board.Failed, board.Cancelled:
		why := held.Note
		if why == "" {
			why = map[string]string{board.Failed: "没做成", board.Cancelled: "被取消了"}[held.State]
		}
		if rejectedHandoff(held) {
			return fmt.Sprintf("%s 拒绝了「%s」（%s）：%s\n要不要换个做法、派给别人或自己做，由你决定。", name, title, held.ID, why)
		}
		return fmt.Sprintf("你为「%s」派给 %s 的「%s」（%s）没有做成：%s\n接下来怎么办由你决定。", waiter.Title, name, title, held.ID, why)
	}
	return ""
}

// checkSummary is the acceptance record of a finished card in a line.
func checkSummary(c board.Card) string {
	var parts []string
	for _, ck := range c.Checks {
		parts = append(parts, ck.Verdict+"："+ck.Note)
	}
	return strings.Join(parts, "；")
}

// rejectedHandoff reports whether a handed-on card ended because its bot
// refused it: failed, saying so.
func rejectedHandoff(c board.Card) bool {
	return c.State == board.Failed && strings.HasPrefix(c.Note, "拒绝：")
}

// ownerChecker names the owner as a card's checker (a card handed on
// whose hander ended, in a group without Index): the card then waits on
// them as a check handed over does, and no brain is told of it.
const ownerChecker = "me"

// checkOwnerQuestion is what such a card asks its owner.
const checkOwnerQuestion = "派活的 Bot 的卡片已结束，请你看一下"

// handoffsReleased is what becomes of the cards a card that failed or was
// cancelled handed on (their For names it) while they are unfinished: they go on working,
// and with their checker gone Index accepts them when she is in the
// group, else the owner does, as a card the checker handed to them
// (CheckAsked: 算完成 or 退回重做). One already waiting for a check is
// told again: a new round, CheckDelivered cleared and the 30 minutes
// restarted, so the new checker hears of it; Index gets it through her
// brain, the owner through the alert a check handed to them brings.
func (a *App) handoffsReleased(ctx context.Context, gone board.Card) {
	if gone.State == board.Done {
		return // its bot is still there to check what it handed on
	}
	room, inRoom := bots.Room{}, false
	if gone.Room != "" {
		if r, ok, err := a.roomByID(gone.Room); err == nil && ok {
			room, inRoom = r, true
		}
	}
	toIndex := inRoom && room.HasMember(bots.IndexID)
	now := a.now()
	for _, b := range a.localDependencyCards() {
		if b.For != gone.ID || board.Terminal(b.State) || b.Checker != "bot:"+gone.Assignee {
			continue
		}
		store, _, ok := a.cardStore(b.ID)
		if !ok {
			continue
		}
		var out board.Card
		changed, asked := false, false
		_, err := store.Update(b.ID, func(x *board.Card) error {
			if x.Checker != "bot:"+gone.Assignee || board.Terminal(x.State) {
				return nil
			}
			if x.AwaitingCheck() {
				if toIndex {
					// Index takes it over: a new round, told again, the
					// 30 minutes restarted.
					x.Checker = "index"
					x.CheckRound, x.CheckDelivered = checkRoundOf(*x)+1, false
					x.CheckAt = &now
				} else {
					// Handed to the owner as a checker's ask would: they
					// may finish it (算完成) or return it (退回重做).
					x.Checker = ownerChecker
					x.State, x.Review, x.Question, x.CheckAt = board.Waiting, false, checkOwnerQuestion, nil
					x.CheckAsked = true
					_ = x.AddCheck(board.Check{By: "bot:" + gone.Assignee, Verdict: board.CheckAsk, Note: checkOwnerQuestion, At: now})
					asked = true
				}
			} else {
				// Not at a check yet: the owner accepts it when it gets
				// there, as a card with a checker does.
				if toIndex {
					x.Checker = "index"
				} else {
					x.Checker = ownerChecker
				}
			}
			out, changed = *x, true
			return nil
		})
		if err != nil || !changed {
			continue
		}
		a.boardChanged()
		if asked && !isOrgBot(out.Assignee) {
			a.alertCard(out, board.Running)
		}
		if out.AwaitingCheck() {
			a.deliverCardCheck(ctx, out)
		}
	}
}

// botRooms is what the brain of bot is told of the groups it is in: for
// each one, the members it may hand work to while it holds a card there
// (every other member but Index, who takes no card this way). It changes
// nothing outside the groups: Permissions.Assign is left as it was.
func (a *App) botRooms(bot string) []sidecar.RoomPeers {
	rooms, err := a.BotRooms()
	if err != nil {
		return nil
	}
	var out []sidecar.RoomPeers
	for _, r := range rooms {
		if !r.HasMember(bot) {
			continue
		}
		p := sidecar.RoomPeers{RoomID: r.ID, Name: r.Name, Goal: r.Goal, Paused: r.Paused, Members: []string{}}
		for _, m := range r.Members {
			p.Members = append(p.Members, m.ID)
			if m.ID == bot || m.ID == bots.IndexID {
				continue
			}
			p.Peers = append(p.Peers, m.ID)
		}
		p.HasIndex = r.HasMember(bots.IndexID)
		out = append(out, p)
	}
	return out
}

// handWaitDetail is the panel row of a card waiting for cards it handed
// on: it says so, and which ones.
func (a *App) handWaitDetail(c board.Card) string {
	if len(c.Held) == 0 {
		return "等群里派出去的活"
	}
	return "等群里派出去的活：" + a.heldTitles(c)
}

// heldTitles names the cards c waits for as their titles, as the owner
// knows them.
func (a *App) heldTitles(c board.Card) string {
	var titles []string
	for _, id := range c.Held {
		if h, err := a.homeCardGet(id); err == nil {
			titles = append(titles, "「"+h.Title+"」")
		}
	}
	return strings.Join(titles, "、")
}
