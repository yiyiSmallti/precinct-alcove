package app

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/board"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/bots"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/sched"
	"github.com/yiyiSmallti/precinct-alcove/internal/mesh"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/sidecar"
)

// t18R2Working is a second card the given bot holds and works on, with
// its job running: to hand on from, as the bot would a second card.
func t18R2Working(t *testing.T, a *App, db *sched.Scheduler, bot bots.Bot, room bots.Room, title string) board.Card {
	t.Helper()
	if err := a.SetSchedulerLimits(sched.Limits{Global: 20, Device: 20, Workspace: 20, Executor: 20, Bot: 20}); err != nil {
		t.Fatal(err)
	}
	c, err := a.CreateCard(t.Context(), CardInput{Title: title, Assignee: bot.ID, Room: room.ID})
	if err != nil {
		t.Fatal(err)
	}
	lease := claimCard(t, a, db, c)
	if _, err := a.cardsUpdate(t.Context(), sidecar.CardUpdate{ID: c.ID, Lease: lease, State: board.Running}); err != nil {
		t.Fatal(err)
	}
	out, err := a.homeCardUpdate(c.ID, func(x *board.Card) error { x.Delivered = true; return nil })
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// t18Work puts a card at work in its bot's hands.
func t18Work(t *testing.T, a *App, id string) {
	t.Helper()
	if _, err := a.homeCardUpdate(id, func(c *board.Card) error { c.State, c.Delivered = board.Running, true; return nil }); err != nil {
		t.Fatal(err)
	}
}

// 1. The duplicate check must not go round the cycle check: Y holds P,
// hands A to X for it (P waits for A); X, doing A, asks for P's work by
// name. The duplicate would be P, and A would wait for P while P waits
// for A: refused as a circle instead, and nothing waits.
func TestT18R2DuplicateCannotBypassCycle(t *testing.T) {
	a, list, r, _ := t18Group(t, "策划", "美术", "程序")
	x, y := list[0], list[1]
	db, _ := a.Scheduler()
	p := t18R2Working(t, a, db, y, r, "做素材")
	got, err := t18Hand(t, a, botAndCard{y.ID, p.ID}, x, "定素材清单", true)
	if err != nil {
		t.Fatal(err)
	}
	aCard := got.Card
	if _, err := a.homeCardUpdate(aCard.ID, func(c *board.Card) error { c.State, c.Delivered = board.Running, true; return nil }); err != nil {
		t.Fatal(err)
	}
	_, err = t18Hand(t, a, botAndCard{x.ID, aCard.ID}, y, "做素材", true)
	if err == nil || !strings.Contains(err.Error(), "这条链上") {
		t.Fatalf("duplicate went round the cycle: %v", err)
	}
	if !strings.Contains(err.Error(), p.ID) {
		t.Fatalf("the chain does not name the reused card: %v", err)
	}
	// Nothing is waiting for anything new: P waits for A only, A for nothing.
	pNow, _ := a.homeCardGet(p.ID)
	aNow, _ := a.homeCardGet(aCard.ID)
	if !pNow.AwaitingHand() || len(pNow.Held) != 1 || pNow.Held[0] != aCard.ID || aNow.WaitHand || len(aNow.Held) != 0 {
		t.Fatalf("a deadlock wait was made: P %+v A %+v", pNow, aNow)
	}
	if n := len(a.roomCards(r.ID)); n != 3 {
		t.Fatalf("a card was made: %d cards", n)
	}
}

// 2. The chain is followed through a reused card too: A waits for R
// (reused, For is not A) and R was handed on for P, whose bot is 策划;
// 程序, doing A, asking 策划 again is a circle through Held; so is asking
// 美术, who holds R. Several cards may be above one: all are walked.
func TestT18R2CycleThroughReusedWait(t *testing.T) {
	a, list, r, aCard := t18Group(t, "策划", "美术", "程序")
	planner, artist, coder := list[0], list[1], list[2]
	db, _ := a.Scheduler()
	// 策划 holds P and hands "做素材" (R) to 美术; P waits for R.
	p := aCard
	got, err := t18Hand(t, a, botAndCard{planner.ID, p.ID}, artist, "做素材", true)
	if err != nil {
		t.Fatal(err)
	}
	reused := got.Card
	// 程序 works on Q and asks 美术 for "做素材": reused, so Q waits for R
	// although R.For is P, not Q.
	q := t18R2Working(t, a, db, coder, r, "写导入脚本")
	again, err := t18Hand(t, a, botAndCard{coder.ID, q.ID}, artist, "做素材", true)
	if err != nil || !again.Reused || again.Card.ID != reused.ID {
		t.Fatalf("not reused: %+v %v", again, err)
	}
	qNow, _ := a.homeCardGet(q.ID)
	if !qNow.AwaitingHand() || len(qNow.Held) != 1 || qNow.Held[0] != reused.ID {
		t.Fatalf("Q does not wait for the reused card: %+v", qNow)
	}
	t18Work(t, a, reused.ID)
	// 美术 doing R asks 程序: 程序 is above R, its Q waits for R. A circle.
	_, err = t18Hand(t, a, botAndCard{artist.ID, reused.ID}, coder, "定尺寸", true)
	if err == nil || !strings.Contains(err.Error(), "这条链上") || !strings.Contains(err.Error(), q.ID+" → "+reused.ID) {
		t.Fatalf("circle through a reused wait: %v", err)
	}
	// So is the bot it was handed on by, though only For says so.
	if _, err = t18Hand(t, a, botAndCard{artist.ID, reused.ID}, planner, "定风格", true); err == nil || !strings.Contains(err.Error(), p.ID+" → "+reused.ID) {
		t.Fatalf("circle through For: %v", err)
	}
	// Those Q waits for are below it, not above: 程序 may ask 美术 for
	// something else, and 策划, whose P merely waits for the same card.
	for title, to := range map[string]bots.Bot{"画图标": artist, "定规则": planner} {
		if _, err := t18Hand(t, a, botAndCard{coder.ID, q.ID}, to, title, true); err != nil {
			t.Fatalf("%s refused without a circle: %v", title, err)
		}
	}
}

// A card tried again after it failed ends a second time: whoever waits for
// it by then is told again, and does not wait forever.
func TestT18HandRetriedAndReusedEndsTheWait(t *testing.T) {
	a, list, _, aCard := t18Group(t, "策划", "美术")
	first, err := t18Hand(t, a, botAndCard{list[0].ID, aCard.ID}, list[1], "画图", true)
	if err != nil {
		t.Fatal(err)
	}
	end := func(state string) {
		t.Helper()
		out, err := a.homeCardUpdate(first.Card.ID, func(c *board.Card) error { c.State = state; return nil })
		if err != nil {
			t.Fatal(err)
		}
		a.cardDepsChanged(t.Context(), out)
	}
	end(board.Failed)
	if now, _ := a.homeCardGet(aCard.ID); now.State != board.Running || len(now.Answers) != 1 {
		t.Fatalf("the failure did not end the wait: %+v", now)
	}
	if _, err := a.homeCardUpdate(first.Card.ID, func(c *board.Card) error { reopenCard(c); return nil }); err != nil {
		t.Fatal(err)
	}
	a.reconcileHandoffs(t.Context())
	if now, _ := a.homeCardGet(aCard.ID); now.State != board.Running {
		t.Fatalf("a card that went on was made to wait again: %+v", now)
	}
	again, err := t18Hand(t, a, botAndCard{list[0].ID, aCard.ID}, list[1], "画图", true)
	if err != nil || !again.Reused {
		t.Fatalf("%+v %v", again, err)
	}
	end(board.Done)
	if now, _ := a.homeCardGet(aCard.ID); now.State != board.Running || len(now.Held) != 0 || len(now.Answers) != 2 {
		t.Fatalf("waits forever for a card that ended twice: %+v", now)
	}
}

// The card it waits for ends while its question is with the owner: the
// answer must not send it back to a wait nothing will end.
func TestT18HandEndsDuringQuestion(t *testing.T) {
	a, list, _, aCard := t18Group(t, "策划", "美术")
	db, _ := a.Scheduler()
	b, err := t18Hand(t, a, botAndCard{list[0].ID, aCard.ID}, list[1], "画图", true)
	if err != nil {
		t.Fatal(err)
	}
	q := "主角是男是女？"
	if _, err := a.cardsUpdate(t.Context(), sidecar.CardUpdate{ID: aCard.ID, Lease: t18Lease(t, a, db, aCard.ID), State: board.Waiting, Question: &q}); err != nil {
		t.Fatal(err)
	}
	done, err := a.homeCardUpdate(b.Card.ID, func(c *board.Card) error { c.State = board.Done; return nil })
	if err != nil {
		t.Fatal(err)
	}
	a.cardDepsChanged(t.Context(), done)
	if now, _ := a.homeCardGet(aCard.ID); now.Question != q || now.State != board.Waiting || len(now.Held) != 0 || len(now.Answers) != 1 {
		t.Fatalf("the question was lost, or the end not recorded: %+v", now)
	}
	out, err := a.applyCardAction(t.Context(), mesh.CardUpdateRequest{ID: aCard.ID, Action: "answer", Text: "女主"})
	if err != nil || out.AwaitingHand() {
		t.Fatalf("back to a wait nothing ends: %+v %v", out, err)
	}
}

// 2. Concurrent hands are checked against the board as it stands, under
// the handoff lock: 策划 and 程序 each hold a card and at once hand one
// to the other. Both may go through (neither waits for the other's card
// directly), but once both did, every card of the two bots is on one
// chain, and a reuse of a card either waits for is refused as a circle.
func TestT18R2ConcurrentHandsThenReuseIsCycle(t *testing.T) {
	a, list, r, aCard := t18Group(t, "策划", "美术", "程序")
	planner, artist, coder := list[0], list[1], list[2]
	db, _ := a.Scheduler()
	if err := a.SetSchedulerLimits(sched.Limits{Global: 20, Bot: 20, Workspace: 20, Executor: 20}); err != nil {
		t.Fatal(err)
	}
	p := aCard
	q := t18R2Working(t, a, db, coder, r, "Q")
	// 美术 holds "R", handed on by 策划 for P: P waits for it.
	if _, err := t18Hand(t, a, botAndCard{planner.ID, p.ID}, artist, "R", true); err != nil {
		t.Fatal(err)
	}
	start := make(chan struct{})
	errs := make(chan error, 2)
	var wg sync.WaitGroup
	for i := range 2 {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			if i == 0 {
				_, err := a.cardsCreate(context.Background(), "bot:"+coder.ID, sidecar.CardInput{Title: "定风格", Assignee: planner.ID, For: q.ID, Blocks: true})
				errs <- err
			} else {
				_, err := a.cardsCreate(context.Background(), "bot:"+planner.ID, sidecar.CardInput{Title: "写文档", Assignee: coder.ID, For: p.ID, Blocks: true})
				errs <- err
			}
		}(i)
	}
	close(start)
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	// No two unfinished cards wait for each other.
	cards := a.localDependencyCards()
	byID := map[string]board.Card{}
	for _, c := range cards {
		byID[c.ID] = c
	}
	for _, c := range cards {
		for _, h := range c.Held {
			if other := byID[h]; slices.Contains(other.Held, c.ID) {
				t.Fatalf("%s and %s wait for each other", c.ID, other.ID)
			}
		}
	}
	// 程序 doing Q asks 美术 for "R": it is reused, and Q waits for it too.
	// From then on 美术, doing R, cannot hand anything to 程序.
	reusedQ, err := t18Hand(t, a, botAndCard{coder.ID, q.ID}, artist, "R", true)
	if err != nil || !reusedQ.Reused {
		t.Fatalf("the reuse itself must go through: %+v %v", reusedQ, err)
	}
	t18Work(t, a, reusedQ.Card.ID)
	if _, err := t18Hand(t, a, botAndCard{artist.ID, reusedQ.Card.ID}, coder, "定尺寸", true); err == nil || !strings.Contains(err.Error(), "这条链上") || !strings.Contains(err.Error(), reusedQ.Card.ID) {
		t.Fatalf("a hand into the chain through the reused card was not refused: %v", err)
	}
}

// 3. blocks false on a duplicate: the answer says reused, nothing waits.
func TestT18R2ReuseWithoutBlocksDoesNotWait(t *testing.T) {
	a, list, _, aCard := t18Group(t, "策划", "美术")
	first, err := t18Hand(t, a, botAndCard{list[0].ID, aCard.ID}, list[1], "画主角立绘", false)
	if err != nil {
		t.Fatal(err)
	}
	again, err := t18Hand(t, a, botAndCard{list[0].ID, aCard.ID}, list[1], "画主角立绘", false)
	if err != nil || !again.Reused || again.Card.ID != first.Card.ID {
		t.Fatalf("not reused: %+v %v", again, err)
	}
	if now, _ := a.homeCardGet(aCard.ID); now.WaitHand || len(now.Held) != 0 || now.State != board.Running {
		t.Fatalf("A waited on a non-blocking reuse: %+v", now)
	}
}

// 4. A's state is checked before B is made: one waiting for its check,
// for its owner, or not yet taken up cannot hand on, and no card appears.
func TestT18R2HandOnlyFromWorkingCard(t *testing.T) {
	a, list, r, aCard := t18Group(t, "策划", "美术")
	db, _ := a.Scheduler()
	ctx := t.Context()
	try := func(what string, c board.Card) {
		t.Helper()
		before := len(a.roomCards(r.ID))
		_, err := t18Hand(t, a, botAndCard{list[0].ID, c.ID}, list[1], "画图", true)
		if err == nil {
			t.Fatalf("%s: handed on", what)
		}
		if len(a.roomCards(r.ID)) != before {
			t.Fatalf("%s: a card was made before refusing", what)
		}
		now, _ := a.homeCardGet(c.ID)
		if now.Review != c.Review || now.Question != c.Question || now.State != c.State || now.WaitHand {
			t.Fatalf("%s: A changed: %+v -> %+v", what, c, now)
		}
	}
	// Waiting for the checker: the check must survive.
	if _, err := a.homeCardUpdate(aCard.ID, func(c *board.Card) error { c.Checker, c.State, c.Review = "index", board.Waiting, true; return nil }); err != nil {
		t.Fatal(err)
	}
	try("awaiting check", mustCard(t, a, aCard.ID))
	// Waiting for the owner's answer.
	q := "用哪种风格？"
	if _, err := a.homeCardUpdate(aCard.ID, func(c *board.Card) error { c.Checker, c.Review, c.Question = "", false, q; return nil }); err != nil {
		t.Fatal(err)
	}
	try("waiting for owner", mustCard(t, a, aCard.ID))
	// Queued, not taken up yet.
	queued, err := a.CreateCard(ctx, CardInput{Title: "排队的", Assignee: list[0].ID, Room: r.ID})
	if err != nil {
		t.Fatal(err)
	}
	try("queued", queued)
	// Planning counts as working.
	if _, err := a.homeCardUpdate(aCard.ID, func(c *board.Card) error { c.State, c.Question = board.Planning, ""; return nil }); err != nil {
		t.Fatal(err)
	}
	if _, err := t18Hand(t, a, botAndCard{list[0].ID, aCard.ID}, list[1], "画图", true); err != nil {
		t.Fatalf("planning card could not hand on: %v", err)
	}
	// So does a queued one its brain already has: that is when it decides
	// which parts to hand on, before it starts any work of its own.
	if _, err := a.homeCardUpdate(queued.ID, func(c *board.Card) error { c.Delivered = true; return nil }); err != nil {
		t.Fatal(err)
	}
	if _, err := t18Hand(t, a, botAndCard{list[0].ID, queued.ID}, list[1], "配音", true); err != nil {
		t.Fatalf("a card just taken up could not hand on: %v", err)
	}
	if now := mustCard(t, a, queued.ID); !now.AwaitingHand() {
		t.Fatalf("the card does not wait: %+v", now)
	}
	_ = db
}

// 5. A crash between the two writes of ending a wait: WaitHand with an
// empty Held is found on disk and the card goes on at startup.
func TestT18R2CrashBetweenWritesRecoveredAtStartup(t *testing.T) {
	root := t.TempDir()
	scratch, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	cfg := Config{DataDir: root, ScratchDir: scratch, Secrets: &memSecrets{m: map[string][]byte{}}, MeshListenAddr: "-"}
	a, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	b1, err := a.NewContact(bots.DirectoryBot{Name: "策划", Soul: "策划"})
	if err != nil {
		t.Fatal(err)
	}
	b2, err := a.NewContact(bots.DirectoryBot{Name: "美术", Soul: "美术"})
	if err != nil {
		t.Fatal(err)
	}
	r, err := a.CreateRoom("崩溃组", []string{b1.ID, b2.ID}, false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.SetRoomGoal(r.ID, "崩了也不卡"); err != nil {
		t.Fatal(err)
	}
	aCard, err := a.CreateCard(t.Context(), CardInput{Title: "做关卡", Assignee: b1.ID, Room: r.ID})
	if err != nil {
		t.Fatal(err)
	}
	db, err := a.Scheduler()
	if err != nil {
		t.Fatal(err)
	}
	lease := claimCard(t, a, db, aCard)
	if _, err := a.cardsUpdate(t.Context(), sidecar.CardUpdate{ID: aCard.ID, Lease: lease, State: board.Running}); err != nil {
		t.Fatal(err)
	}
	if _, err := a.homeCardUpdate(aCard.ID, func(c *board.Card) error { c.Delivered = true; return nil }); err != nil {
		t.Fatal(err)
	}
	b, err := a.cardsCreate(t.Context(), "bot:"+b1.ID, sidecar.CardInput{Title: "画图", Assignee: b2.ID, For: aCard.ID, Blocks: true})
	if err != nil {
		t.Fatal(err)
	}
	bCard := b.(handoffResult).Card
	a.Close()

	// On disk: A waits with Held empty (the first write landed, the
	// second, back to running, did not).
	editCard(t, root, aCard.ID, func(c *board.Card) { c.State, c.Delivered, c.WaitHand, c.Held = board.Waiting, true, true, nil })
	a, err = New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	db, _ = a.Scheduler()
	a.restoreSchedule(db)
	if now, _ := a.homeCardGet(aCard.ID); now.State != board.Running || now.WaitHand || !now.Delivered {
		t.Fatalf("stuck forever after the crash: %+v", now)
	}
	_ = bCard
}

// editCard changes a card in the saved file, as a crash would have left
// it, without the App (which is closed).
func editCard(t *testing.T, root, id string, fn func(*board.Card)) {
	t.Helper()
	path := filepath.Join(root, "board", "cards.json")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var list []board.Card
	if err := json.Unmarshal(raw, &list); err != nil {
		t.Fatal(err)
	}
	found := false
	for i := range list {
		if list[i].ID == id {
			fn(&list[i])
			found = true
		}
	}
	if !found {
		t.Fatal("card not on disk:", id, string(raw))
	}
	out, _ := json.Marshal(list)
	if err := os.WriteFile(path, out, 0o600); err != nil {
		t.Fatal(err)
	}
}

// 5. B ended but A was never told (a crash before handoffEnded, or a
// notice that went wrong): A is told at startup and goes on. A Held
// naming a card that is gone ends the same way.
func TestT18R2EndedHandNeverToldRecovered(t *testing.T) {
	a, list, _, aCard := t18Group(t, "策划", "美术")
	b1, err := t18Hand(t, a, botAndCard{list[0].ID, aCard.ID}, list[1], "画图", true)
	if err != nil {
		t.Fatal(err)
	}
	b2, err := t18Hand(t, a, botAndCard{list[0].ID, aCard.ID}, list[1], "配乐", true)
	if err != nil {
		t.Fatal(err)
	}
	// Both ended on disk (done and cancelled), A still waits for both:
	// the notice never came.
	done := mustCard(t, a, b1.Card.ID)
	editCard(t, a.Layout.Root, b1.Card.ID, func(c *board.Card) {
		c.State, c.Deliverable, c.Note = board.Done, &board.Deliverable{Kind: "text", Summary: "图"}, "画好了"
	})
	editCard(t, a.Layout.Root, b2.Card.ID, func(c *board.Card) { c.State, c.Note = board.Cancelled, "不要了" })
	_ = done
	a2 := reopen(t, a)
	db, err := a2.Scheduler()
	if err != nil {
		t.Fatal(err)
	}
	a2.restoreSchedule(db)
	now, _ := a2.homeCardGet(aCard.ID)
	if now.State != board.Running || now.WaitHand || len(now.Held) != 0 || len(now.Answers) != 2 {
		t.Fatalf("A still waits for ended cards: %+v", now)
	}
	if an := now.Answers[0]; !strings.Contains(an.Text, "画好了") || !strings.Contains(an.Text, "图") {
		t.Fatalf("done card not told as done: %q", an.Text)
	}
	if an := now.Answers[1]; !strings.Contains(an.Text, "没有做成") || !strings.Contains(an.Text, "不要了") || !strings.Contains(an.Text, "由你决定") {
		t.Fatalf("cancelled card not told: %q", an.Text)
	}
	// Told once: the pump's round does not tell again.
	a2.reconcileHandoffs(context.Background())
	if now, _ = a2.homeCardGet(aCard.ID); len(now.Answers) != 2 {
		t.Fatalf("told twice: %d answers", len(now.Answers))
	}
	// A Held naming a card that is gone ends the wait the same way.
	b3, err := a2.cardsCreate(t.Context(), "bot:"+list[0].ID, sidecar.CardInput{Title: "画道具", Assignee: list[1].ID, For: aCard.ID, Blocks: true})
	if err != nil {
		t.Fatal(err)
	}
	if now, _ := a2.homeCardGet(aCard.ID); !now.AwaitingHand() {
		t.Fatalf("not waiting: %+v", now)
	}
	root, cfg := a.Layout.Root, reopenConfig(a)
	gone := b3.(handoffResult).Card.ID
	a2.Close()
	editCard(t, root, gone, func(c *board.Card) { c.ID = "card-gone-with-it" })
	a3, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer a3.Close()
	db, _ = a3.Scheduler()
	a3.restoreSchedule(db)
	if now, _ := a3.homeCardGet(aCard.ID); now.State != board.Running || now.WaitHand {
		t.Fatalf("a gone card left A waiting: %+v", now)
	}
}

// 5. B stored but A never recorded the wait (the crash came between the
// two writes of handing on): the pump records it.
func TestT18R2HandStoredWaitNeverRecorded(t *testing.T) {
	a, list, _, aCard := t18Group(t, "策划", "美术")
	got, err := t18Hand(t, a, botAndCard{list[0].ID, aCard.ID}, list[1], "画图", true)
	if err != nil {
		t.Fatal(err)
	}
	// As if cardWaitHand never ran: A works on, B is a blocks card.
	if _, err := a.homeCardUpdate(aCard.ID, func(c *board.Card) error { c.State, c.WaitHand, c.Held = board.Running, false, nil; return nil }); err != nil {
		t.Fatal(err)
	}
	a.reconcileHandoffs(context.Background())
	now, _ := a.homeCardGet(aCard.ID)
	if !now.AwaitingHand() || len(now.Held) != 1 || now.Held[0] != got.Card.ID {
		t.Fatalf("wait not recorded: %+v", now)
	}
	// Recorded once.
	a.reconcileHandoffs(context.Background())
	if now, _ := a.homeCardGet(aCard.ID); len(now.Held) != 1 {
		t.Fatalf("recorded twice: %v", now.Held)
	}
	// A blocks card whose hander ended is left alone.
	if _, err := a.homeCardUpdate(aCard.ID, func(c *board.Card) error { c.State = board.Cancelled; c.WaitHand, c.Held = false, nil; return nil }); err != nil {
		t.Fatal(err)
	}
	a.reconcileHandoffs(context.Background())
	if now, _ := a.homeCardGet(aCard.ID); now.WaitHand || now.State != board.Cancelled {
		t.Fatalf("an ended card was made to wait: %+v", now)
	}
}

// 6. A reports done while waiting on its hands: the wait ends, the card
// goes on to its check as any other, and B ending later changes nothing.
func TestT18R2DoneWhileWaitingEndsTheWait(t *testing.T) {
	a, list, _, aCard := t18Group(t, "策划", "美术")
	db, _ := a.Scheduler()
	// A needs a checker to go to a check: the planner's card is the
	// owner's, so give it one as Index's card would have.
	if _, err := a.homeCardUpdate(aCard.ID, func(c *board.Card) error { c.Checker = "index"; return nil }); err != nil {
		t.Fatal(err)
	}
	b, err := t18Hand(t, a, botAndCard{list[0].ID, aCard.ID}, list[1], "画图", true)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.cardsUpdate(t.Context(), sidecar.CardUpdate{ID: aCard.ID, Lease: t18Lease(t, a, db, aCard.ID), State: board.Done, Note: "先这样"}); err != nil {
		t.Fatal(err)
	}
	now, _ := a.homeCardGet(aCard.ID)
	if now.WaitHand || len(now.Held) != 0 || !now.AwaitingCheck() {
		t.Fatalf("done while waiting did not go on to the check: %+v", now)
	}
	// B ends later: A is told, but its state is the check's, untouched.
	editCard(t, a.Layout.Root, b.Card.ID, func(c *board.Card) { c.State = board.Done })
	a2 := reopen(t, a)
	db2, _ := a2.Scheduler()
	a2.restoreSchedule(db2)
	if now, _ := a2.homeCardGet(aCard.ID); !now.AwaitingCheck() || now.WaitHand || len(now.Held) != 0 {
		t.Fatalf("B ending changed A's check: %+v", now)
	}
}

// reopenConfig is the Config that opens an App on a's data again, as
// after a restart (the same secrets: the device key lives there).
func reopenConfig(a *App) Config {
	return Config{DataDir: a.Layout.Root, ScratchDir: a.cfg.ScratchDir, Secrets: a.cfg.Secrets, MeshListenAddr: "-"}
}

// reopen closes a and opens a new App on its data, as after a restart;
// editCard between the two changes what is on disk as a crash left it.
func reopen(t *testing.T, a *App) *App {
	t.Helper()
	cfg := reopenConfig(a)
	a.Close()
	a2, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return a2
}

// 6. A asks its owner while it waits on its hands: the question reaches
// the owner, and once answered the card comes back to the wait if any
// hand is still open.
func TestT18R2QuestionDuringWaitAndBackToWait(t *testing.T) {
	a, list, _, aCard := t18Group(t, "策划", "美术")
	db, _ := a.Scheduler()
	b1, err := t18Hand(t, a, botAndCard{list[0].ID, aCard.ID}, list[1], "画图", true)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := t18Hand(t, a, botAndCard{list[0].ID, aCard.ID}, list[1], "配乐", true); err != nil {
		t.Fatal(err)
	}
	q := "主角是男是女？"
	if _, err := a.cardsUpdate(t.Context(), sidecar.CardUpdate{ID: aCard.ID, Lease: t18Lease(t, a, db, aCard.ID), State: board.Waiting, Question: &q}); err != nil {
		t.Fatal(err)
	}
	now, _ := a.homeCardGet(aCard.ID)
	if now.WaitHand || now.Question != q || now.State != board.Waiting || len(now.Held) != 2 {
		t.Fatalf("question did not wait on the owner: %+v", now)
	}
	if n := t9GroupAlerts(a, "等你回复"); n == 0 {
		t.Fatalf("the owner was not told of the question: %+v", a.RecentAlerts())
	}
	out, err := a.applyCardAction(t.Context(), mesh.CardUpdateRequest{ID: aCard.ID, Action: "answer", Text: "女主"})
	if err != nil {
		t.Fatal(err)
	}
	if !out.WaitHand || out.State != board.Waiting || out.Question != "" || len(out.Held) != 2 || len(out.Answers) != 1 {
		t.Fatalf("did not come back to the wait: %+v", out)
	}
	// With one hand left, a question answered comes back to the wait too;
	// with none left it stays with its brain.
	editCard(t, a.Layout.Root, b1.Card.ID, func(c *board.Card) { c.State = board.Done })
	a2 := reopen(t, a)
	db2, _ := a2.Scheduler()
	a2.restoreSchedule(db2)
	now, _ = a2.homeCardGet(aCard.ID)
	if !now.AwaitingHand() || len(now.Held) != 1 {
		t.Fatalf("after one ended: %+v", now)
	}
	q2 := "什么色调？"
	if _, err := a2.cardsUpdate(context.Background(), sidecar.CardUpdate{ID: aCard.ID, Lease: t18Lease(t, a2, db2, aCard.ID), State: board.Waiting, Question: &q2}); err != nil {
		t.Fatal(err)
	}
	if out, err := a2.applyCardAction(context.Background(), mesh.CardUpdateRequest{ID: aCard.ID, Action: "answer", Text: "暖色"}); err != nil || !out.WaitHand {
		t.Fatalf("one hand left, answer did not come back to the wait: %+v %v", out, err)
	}
}

// 7. A hand that does not block still tells its hander when the card
// fails or is refused: told once, the hander's state untouched, nothing
// resent after a restart.
func TestT18R2NonBlockingRejectionTellsHander(t *testing.T) {
	logPath := filepath.Join(t.TempDir(), "brain.log")
	a, list, _, aCard := t18Group(t, "策划", "美术")
	if err := a.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	startFakeBrain(t, a, logPath)
	if _, err := a.cardsCreate(t.Context(), "bot:"+list[0].ID, sidecar.CardInput{Title: "画图", Body: "接手方拒绝", Assignee: list[1].ID, For: aCard.ID}); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the hander hears the refusal", func() bool {
		return strings.Contains(checkLog(t, logPath), "answer "+aCard.ID)
	})
	now, _ := a.homeCardGet(aCard.ID)
	if now.State != board.Running || now.WaitHand || len(now.Held) != 0 || len(now.Answers) != 1 {
		t.Fatalf("a non-blocking hand changed A: %+v", now)
	}
	eventually(t, "the refusal is recorded heard", func() bool {
		now, _ := a.homeCardGet(aCard.ID)
		return len(now.Answers) == 1 && now.Answers[0].Delivered
	})
	a.deliverLocal(t.Context())
	if n := strings.Count(checkLog(t, logPath), "answer "+aCard.ID); n != 1 {
		t.Fatalf("told %d times", n)
	}
	// Told again after a restart: never.
	cfg := reopenConfig(a)
	a.Close()
	a2, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer a2.Close()
	log2 := filepath.Join(t.TempDir(), "brain2.log")
	if err := a2.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	startFakeBrain(t, a2, log2)
	a2.pumpBots(t.Context())
	if l := checkLog(t, log2); strings.Contains(l, "answer "+aCard.ID) {
		t.Fatalf("resent after restart: %s", l)
	}
}

// 8. Cancelling A while a blocks card of its is already waiting for its
// check: with Index in the group she gets it (a new round, told again);
// without Index the owner gets it as a check handed to them, able to
// finish it or return it. A blocks=false card is released as well, and
// A failing releases them too.
func TestT18R2CancelReleasesPendingCheck(t *testing.T) {
	for _, withIndex := range []bool{true, false} {
		a, list, r, aCard := t18Group(t, "策划", "美术")
		if withIndex {
			if _, err := a.UpdateRoom(r.ID, r.Name, []string{list[0].ID, list[1].ID, bots.IndexID}, false); err != nil {
				t.Fatal(err)
			}
		}
		db, _ := a.Scheduler()
		got, err := t18Hand(t, a, botAndCard{list[0].ID, aCard.ID}, list[1], "画图", true)
		if err != nil {
			t.Fatal(err)
		}
		t18Pending(t, a, db, got.Card.ID, "v1", "a.png")
		if _, err := a.homeCardUpdate(got.Card.ID, func(c *board.Card) error { c.CheckRound, c.CheckDelivered = 1, true; return nil }); err != nil {
			t.Fatal(err)
		}
		before := mustCard(t, a, got.Card.ID)
		if _, err := a.applyCardAction(t.Context(), mesh.CardUpdateRequest{ID: aCard.ID, Action: "cancel"}); err != nil {
			t.Fatal(err)
		}
		after, _ := a.homeCardGet(got.Card.ID)
		if withIndex {
			if after.Checker != "index" || !after.AwaitingCheck() || after.CheckRound != 2 || after.CheckDelivered || after.CheckAt == nil || !after.CheckAt.After(*before.CheckAt) {
				t.Fatalf("withIndex: B not re-armed for Index: %+v", after)
			}
			if n := t9GroupAlerts(a, "画图"); n != 0 {
				t.Fatalf("withIndex: owner told %d", n)
			}
		} else {
			if after.Checker != ownerChecker || !after.CheckAsked || after.Review || after.State != board.Waiting || after.Question != checkOwnerQuestion {
				t.Fatalf("without Index: B not handed to the owner: %+v", after)
			}
			if last := after.Checks[len(after.Checks)-1]; last.Verdict != board.CheckAsk {
				t.Fatalf("Checks: %+v", after.Checks)
			}
			if _, err := a.applyCardAction(t.Context(), mesh.CardUpdateRequest{ID: got.Card.ID, Action: "done"}); err != nil {
				t.Fatalf("owner could not finish it: %v", err)
			}
		}
	}
}

// 8. A failing releases what it handed on, blocks or not.
func TestT18R2FailedReleasesHands(t *testing.T) {
	a, list, r, aCard := t18Group(t, "策划", "美术")
	if _, err := a.UpdateRoom(r.ID, r.Name, []string{list[0].ID, list[1].ID, bots.IndexID}, false); err != nil {
		t.Fatal(err)
	}
	db, _ := a.Scheduler()
	blocking, err := t18Hand(t, a, botAndCard{list[0].ID, aCard.ID}, list[1], "画图", true)
	if err != nil {
		t.Fatal(err)
	}
	plain, err := t18Hand(t, a, botAndCard{list[0].ID, aCard.ID}, list[1], "配乐", false)
	if err != nil {
		t.Fatal(err)
	}
	lease := t18Lease(t, a, db, aCard.ID)
	if _, err := a.cardsUpdate(t.Context(), sidecar.CardUpdate{ID: aCard.ID, Lease: lease, State: board.Failed, Note: "做不下去"}); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{blocking.Card.ID, plain.Card.ID} {
		now, _ := a.homeCardGet(id)
		if now.Checker != "index" {
			t.Fatalf("B still checked by the failed hander: %+v", now)
		}
		if now.State != board.Queued {
			t.Fatalf("B did not go on: %+v", now)
		}
	}
}

// Its brain reporting that it waits, with no question, is the wait it is in
// already; with one, the card is its owner's to answer first.
func TestT18WaitingWithoutQuestionKeepsTheWait(t *testing.T) {
	a, list, _, aCard := t18Group(t, "策划", "美术")
	if _, err := t18Hand(t, a, botAndCard{list[0].ID, aCard.ID}, list[1], "画图", true); err != nil {
		t.Fatal(err)
	}
	report := func(q *string) board.Card {
		t.Helper()
		now := mustCard(t, a, aCard.ID)
		db, err := a.Scheduler()
		if err != nil {
			t.Fatal(err)
		}
		job, ok := db.Get(cardJob(now))
		if !ok {
			t.Fatal("the card has no job")
		}
		if _, err := a.cardsUpdate(t.Context(), sidecar.CardUpdate{ID: aCard.ID, Lease: job.Active().Lease, State: board.Waiting, Question: q}); err != nil {
			t.Fatal(err)
		}
		return mustCard(t, a, aCard.ID)
	}
	none, ask := "", "用哪种风格？"
	for _, q := range []*string{nil, &none} {
		if now := report(q); !now.AwaitingHand() || len(now.Held) != 1 {
			t.Fatalf("the wait was lost: %+v", now)
		}
	}
	if now := report(&ask); now.AwaitingHand() || now.Question != ask || len(now.Held) != 1 {
		t.Fatalf("a question did not reach the owner: %+v", now)
	}
}
