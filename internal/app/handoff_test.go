package app

import (
	"context"
	"encoding/json"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/board"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/bots"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/sched"
	"github.com/yiyiSmallti/precinct-alcove/internal/mesh"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/sidecar"
)

// t18Group is a project group with a goal and the bots named, and a card
// the first bot holds and is working on (delivered, running).
func t18Group(t *testing.T, names ...string) (*App, []bots.Bot, bots.Room, board.Card) {
	t.Helper()
	a, list, _ := t9GroupApp(t, names...)
	members := make([]string, 0, len(list))
	for _, b := range list {
		members = append(members, b.ID)
	}
	r, err := a.CreateRoom("游戏组", members, false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.SetRoomGoal(r.ID, "做出第一关"); err != nil {
		t.Fatal(err)
	}
	aCard, err := a.CreateCard(t.Context(), CardInput{Title: "写关卡逻辑", Assignee: list[0].ID, Room: r.ID})
	if err != nil {
		t.Fatal(err)
	}
	aCard, err = a.homeCardUpdate(aCard.ID, func(c *board.Card) error {
		c.State, c.Delivered = board.Running, true
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	// A is at work: its job claimed and its brain has it (Delivered), as
	// after a dispatch. Its lease is the one a report on A carries.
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
	return a, list, r, aCard
}

// t18Lease is the current lease of a card's job, for a report on it.
func t18Lease(t *testing.T, a *App, db *sched.Scheduler, id string) string {
	t.Helper()
	job, ok := db.Get(cardJob(mustCard(t, a, id)))
	if !ok {
		t.Fatal("no job for", id)
	}
	return job.Active().Lease
}

func t18Hand(t *testing.T, a *App, by botAndCard, to bots.Bot, title string, blocks bool) (handoffResult, error) {
	t.Helper()
	res, err := a.cardsCreate(t.Context(), "bot:"+by.bot, sidecar.CardInput{Title: title, Assignee: to.ID, For: by.card, Blocks: blocks})
	if err != nil {
		return handoffResult{}, err
	}
	return res.(handoffResult), nil
}

type botAndCard struct{ bot, card string }

// 1. A bot holding a group card opens a card for a group member: Room from
// A, Checker the bot, no parent, For remembered, nobody asked.
func TestT18HandOnSameGroup(t *testing.T) {
	a, list, r, aCard := t18Group(t, "策划", "美术", "程序")
	got, err := t18Hand(t, a, botAndCard{list[0].ID, aCard.ID}, list[1], "画主角立绘", false)
	if err != nil {
		t.Fatal(err)
	}
	b := got.Card
	if b.Room != r.ID || b.Checker != "bot:"+list[0].ID || b.ParentID != "" || b.Depth != 1 || b.For != aCard.ID || b.Blocks {
		t.Fatalf("handed-on card: %+v", b)
	}
	if b.State != board.Queued || b.Assignee != list[1].ID || b.Origin != "bot:"+list[0].ID || got.Reused {
		t.Fatalf("handed-on card state: %+v", b)
	}
	if b.WorkspaceID == "" {
		t.Fatal("group card has no project")
	}
	// A goes on as before when blocks is off.
	if now, _ := a.homeCardGet(aCard.ID); now.State != board.Running || now.WaitHand {
		t.Fatalf("A changed without blocks: %+v", now)
	}
	// Out of the group is refused and points at Index.
	if _, err := a.cardsCreate(t.Context(), "bot:"+list[0].ID, sidecar.CardInput{Title: "给我做", Assignee: "outsider", For: aCard.ID}); err == nil || !strings.Contains(err.Error(), "成员") || !strings.Contains(err.Error(), "Index") {
		t.Fatalf("out of group: %v", err)
	}
	// A card the bot does not hold cannot hand on.
	if _, err := a.cardsCreate(t.Context(), "bot:"+list[1].ID, sidecar.CardInput{Title: "抢", Assignee: list[2].ID, For: aCard.ID}); err == nil || !strings.Contains(err.Error(), "不在你手上") {
		t.Fatalf("not holder: %v", err)
	}
	// Index is not handed cards by a member.
	if _, err := a.cardsCreate(t.Context(), "bot:"+list[0].ID, sidecar.CardInput{Title: "帮我看", Assignee: bots.IndexID, For: aCard.ID}); err == nil || !strings.Contains(err.Error(), "Index") {
		t.Fatalf("to Index: %v", err)
	}
	// A card outside any group cannot be handed on.
	solo, _ := a.CreateCard(t.Context(), CardInput{Title: "单独的", Assignee: list[0].ID})
	_, _ = a.homeCardUpdate(solo.ID, func(c *board.Card) error { c.State, c.Delivered = board.Running, true; return nil })
	if _, err := a.cardsCreate(t.Context(), "bot:"+list[0].ID, sidecar.CardInput{Title: "x", Assignee: list[1].ID, For: solo.ID}); err == nil || !strings.Contains(err.Error(), "不在群里") {
		t.Fatalf("solo: %v", err)
	}
	// The plugin's room is not trusted: naming one is refused outright.
	if _, err := a.cardsCreate(t.Context(), "bot:"+list[0].ID, sidecar.CardInput{Title: "x", Assignee: list[1].ID, For: aCard.ID, Room: "somewhere"}); err == nil {
		t.Fatal("room from plugin accepted")
	}
}

// 1 again, by=bot only: index cannot use for.
func TestT18HandOnlyByBot(t *testing.T) {
	a, _, _, _ := t18Group(t, "策划", "美术")
	if _, err := a.cardsCreate(t.Context(), "index", sidecar.CardInput{Title: "x", Assignee: "code", For: "whatever"}); err == nil || !strings.Contains(err.Error(), "for 只能由 bot") {
		t.Fatalf("index used for: %v", err)
	}
}

// 2. The brain is told, per group, whom it may hand work to; the old
// Permissions.Assign is untouched and still no use outside groups.
func TestT18BrainKnowsGroupPeers(t *testing.T) {
	a, list, r, _ := t18Group(t, "策划", "美术", "程序")
	if _, err := a.UpdateRoom(r.ID, r.Name, []string{list[0].ID, list[1].ID, bots.IndexID}, false); err != nil {
		t.Fatal(err)
	}
	infos, err := a.BotInfos()
	if err != nil {
		t.Fatal(err)
	}
	var seen bool
	for _, info := range infos {
		if info.ID != list[0].ID {
			continue
		}
		seen = true
		if len(info.Rooms) != 1 || info.Rooms[0].RoomID != r.ID {
			t.Fatalf("rooms: %+v", info.Rooms)
		}
		p := info.Rooms[0]
		if p.Goal != "做出第一关" || !p.HasIndex || strings.Join(p.Peers, ",") != list[1].ID {
			t.Fatalf("peers: %+v", p)
		}
		if len(info.Permissions.Assign) != 0 {
			t.Fatalf("assign changed: %v", info.Permissions.Assign)
		}
	}
	if !seen {
		t.Fatal("bot not listed")
	}
	// Contacts carry the same for the window.
	for _, ct := range a.Contacts() {
		if ct.ID == list[1].ID && (len(ct.Rooms) != 1 || strings.Join(ct.Rooms[0].Peers, ",") != list[0].ID || !ct.Rooms[0].HasIndex) {
			t.Fatalf("contact rooms: %+v", ct.Rooms)
		}
	}
	// Outside the group nothing changed: an old grant is no use.
	grantAssign(t, a, list[0].ID, list[2].ID)
	if _, err := a.cardsCreate(t.Context(), "bot:"+list[0].ID, sidecar.CardInput{Title: "x", Assignee: list[2].ID}); err == nil {
		t.Fatal("assign grant worked outside a group")
	}
}

// 3. A waits for B: waiting, Delivered kept, not on the owner, gives up
// its place; when B passes, A's brain hears the result through
// onCardAnswer and A goes on.
func TestT18WaitForHandedOnAndContinue(t *testing.T) {
	logPath := filepath.Join(t.TempDir(), "brain.log")
	a, list, _, aCard := t18Group(t, "策划", "美术")
	if err := a.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	startFakeBrain(t, a, logPath)
	res, err := a.cardsCreate(t.Context(), "bot:"+list[0].ID, sidecar.CardInput{Title: "画主角立绘", Body: "带成果", Assignee: list[1].ID, For: aCard.ID, Blocks: true})
	if err != nil {
		t.Fatal(err)
	}
	b := res.(handoffResult).Card
	db, _ := a.Scheduler()
	aNow, _ := a.homeCardGet(aCard.ID)
	if !aNow.AwaitingHand() || !aNow.Delivered || aNow.Review || aNow.Question != "" || len(aNow.Held) != 1 || aNow.Held[0] != b.ID {
		t.Fatalf("A not waiting on the hand: %+v", aNow)
	}
	// Not on the owner: no alert, no panel row that waits on them, the
	// owner's answer is not a rework, 算完成 refused, cancel still allowed.
	if n := t9GroupAlerts(a, "写关卡逻辑"); n != 0 {
		t.Fatalf("A waiting alerted owner %d times", n)
	}
	for _, p := range a.boardPanelTasks() {
		if p.ID == aCard.ID && (p.State == board.Waiting || len(p.Actions) != 1 || p.Actions[0].ID != "cancel") {
			t.Fatalf("A waits on owner in panel: %+v", p)
		}
	}
	if out, err := a.applyCardAction(t.Context(), mesh.CardUpdateRequest{ID: aCard.ID, Action: "answer", Text: "随便"}); err != nil || out.State != board.Waiting || out.ScheduleGeneration != aNow.ScheduleGeneration {
		t.Fatalf("owner's answer on a waiting A: %+v %v", out, err)
	}
	if _, err := a.applyCardAction(t.Context(), mesh.CardUpdateRequest{ID: aCard.ID, Action: "done"}); err == nil {
		t.Fatal("算完成 accepted while waiting on the hand")
	}
	if _, err := a.applyCardAction(t.Context(), mesh.CardUpdateRequest{ID: aCard.ID, Action: "assign", Assignee: list[1].ID}); err == nil {
		t.Fatal("reassigned while waiting on the hand")
	}
	// A brain report of running does not take A out of its wait.
	if _, err := a.cardsUpdate(t.Context(), sidecar.CardUpdate{ID: aCard.ID, Lease: t18Lease(t, a, db, aCard.ID), State: board.Running}); err != nil {
		t.Fatal(err)
	}
	if now, _ := a.homeCardGet(aCard.ID); !now.AwaitingHand() {
		t.Fatalf("report took A out of the wait: %+v", now)
	}
	// Nothing times out: the wait is not a check.
	a.expireCardChecks(time.Now().Add(time.Hour))
	if now, _ := a.homeCardGet(aCard.ID); now.State != board.Waiting || now.CheckAsked {
		t.Fatalf("wait expired as a check: %+v", now)
	}
	// B runs with the real scheduler and fake brain, then passes: A's
	// brain hears the result and conclusion on onCardAnswer, and A goes on
	// under the same job.
	eventually(t, "B waits for its check", func() bool {
		now, _ := a.homeCardGet(b.ID)
		return now.AwaitingCheck() && now.Note == "立绘 v1"
	})
	if _, err := a.CheckCard(t.Context(), b.ID, "bot:"+list[0].ID, "pass", "很好"); err != nil {
		t.Fatal(err)
	}
	eventually(t, "A's brain hears B is done", func() bool {
		log := checkLog(t, logPath)
		return strings.Contains(log, "answer "+aCard.ID) && strings.Contains(log, "立绘 v1") && strings.Contains(log, "blue.png")
	})
	aNow, _ = a.homeCardGet(aCard.ID)
	if aNow.State != board.Running || aNow.WaitHand || len(aNow.Held) != 0 || !aNow.Delivered {
		t.Fatalf("A did not go on: %+v", aNow)
	}
	// Accepted once: no resend. (Wait for the send to be recorded heard
	// before a round by hand: the pump Start runs delivers too.)
	if !strings.Contains(checkLog(t, logPath), "answer "+aCard.ID+" h-"+b.ID) {
		t.Fatalf("answer id not of the hand: %s", checkLog(t, logPath))
	}
	eventually(t, "the answer is recorded heard", func() bool {
		now, _ := a.homeCardGet(aCard.ID)
		return slices.ContainsFunc(now.Answers, func(an board.Answer) bool { return an.ID == "h-"+b.ID && an.Delivered })
	})
	a.deliverLocal(t.Context())
	if n := strings.Count(checkLog(t, logPath), "answer "+aCard.ID+" h-"+b.ID); n != 1 {
		t.Fatalf("answer resent %d times", n)
	}
}

// t18Pending takes a queued card through a run to waiting for its check.
func t18Pending(t *testing.T, a *App, db *sched.Scheduler, id, note, deliverable string) board.Card {
	t.Helper()
	a.maintainSchedule(db) // a card left waiting for its check gives up its place
	c, _ := a.homeCardGet(id)
	lease := claimCard(t, a, db, c)
	if _, err := a.cardsUpdate(t.Context(), sidecar.CardUpdate{ID: id, Lease: lease, State: board.Running}); err != nil {
		t.Fatal(err)
	}
	if _, err := a.homeCardUpdate(id, func(x *board.Card) error { x.Delivered = true; return nil }); err != nil {
		t.Fatal(err)
	}
	_, err := a.cardsUpdate(t.Context(), sidecar.CardUpdate{ID: id, Lease: lease, State: board.Done, Note: note,
		Deliverable: json.RawMessage(`{"kind":"text","summary":"` + deliverable + `"}`)})
	if err != nil {
		t.Fatal(err)
	}
	out, _ := a.homeCardGet(id)
	if !out.AwaitingCheck() {
		t.Fatalf("not pending: %+v", out)
	}
	return out
}

// 3. Waiting for several: A goes on only when the last one is done.
func TestT18WaitForSeveralAllDone(t *testing.T) {
	a, list, _, aCard := t18Group(t, "策划", "美术", "程序")
	b1, err := t18Hand(t, a, botAndCard{list[0].ID, aCard.ID}, list[1], "画主角立绘", true)
	if err != nil {
		t.Fatal(err)
	}
	b2, err := t18Hand(t, a, botAndCard{list[0].ID, aCard.ID}, list[2], "写对话系统", true)
	if err != nil {
		t.Fatal(err)
	}
	db, _ := a.Scheduler()
	t18Pending(t, a, db, b1.Card.ID, "好了", "a.png")
	if _, err := a.CheckCard(t.Context(), b1.Card.ID, "bot:"+list[0].ID, "pass", ""); err != nil {
		t.Fatal(err)
	}
	aNow, _ := a.homeCardGet(aCard.ID)
	if !aNow.AwaitingHand() || len(aNow.Held) != 1 || aNow.Held[0] != b2.Card.ID {
		t.Fatalf("A went on before the last: %+v", aNow)
	}
	t18Pending(t, a, db, b2.Card.ID, "好了", "b.png")
	if _, err := a.CheckCard(t.Context(), b2.Card.ID, "bot:"+list[0].ID, "pass", ""); err != nil {
		t.Fatal(err)
	}
	aNow, _ = a.homeCardGet(aCard.ID)
	if aNow.State != board.Running || aNow.WaitHand || len(aNow.Held) != 0 || len(aNow.Answers) != 2 {
		t.Fatalf("A did not go on after the last: %+v", aNow)
	}
}

// 3. B failed or cancelled: A's brain is told and decides; A stays waiting
// on its other cards, or goes on when none is left, with the say-so.
func TestT18HandFailedOrCancelledTellsA(t *testing.T) {
	a, list, _, aCard := t18Group(t, "策划", "美术", "程序")
	b1, err := t18Hand(t, a, botAndCard{list[0].ID, aCard.ID}, list[1], "画主角立绘", true)
	if err != nil {
		t.Fatal(err)
	}
	b2, err := t18Hand(t, a, botAndCard{list[0].ID, aCard.ID}, list[2], "写对话系统", true)
	if err != nil {
		t.Fatal(err)
	}
	// B1 is rejected by its bot: failed with the reason, before it ran.
	db, _ := a.Scheduler()
	lease := claimCard(t, a, db, b1.Card)
	if _, err := a.cardsUpdate(t.Context(), sidecar.CardUpdate{ID: b1.Card.ID, Lease: lease, State: board.Failed, Note: "拒绝：我现在没有绘图工具"}); err != nil {
		t.Fatal(err)
	}
	aNow, _ := a.homeCardGet(aCard.ID)
	if !aNow.AwaitingHand() || len(aNow.Held) != 1 || aNow.Held[0] != b2.Card.ID || len(aNow.Answers) != 1 {
		t.Fatalf("after a rejected hand: %+v", aNow)
	}
	if an := aNow.Answers[0]; !strings.Contains(an.Text, "拒绝了") || !strings.Contains(an.Text, "绘图工具") || !strings.Contains(an.Text, "由你决定") {
		t.Fatalf("rejection not told: %q", an.Text)
	}
	// B2 is cancelled by the owner: A goes on, told, with the say-so.
	if _, err := a.applyCardAction(t.Context(), mesh.CardUpdateRequest{ID: b2.Card.ID, Action: "cancel"}); err != nil {
		t.Fatal(err)
	}
	aNow, _ = a.homeCardGet(aCard.ID)
	if aNow.State != board.Running || aNow.WaitHand || len(aNow.Answers) != 2 {
		t.Fatalf("after cancel A did not go on: %+v", aNow)
	}
	if an := aNow.Answers[1]; !strings.Contains(an.Text, "被取消") || !strings.Contains(an.Text, "由你决定") {
		t.Fatalf("cancel not told: %q", an.Text)
	}
}

// 3. A restart loses nothing and resends nothing: the wait and the
// answers not yet heard are still there, the one heard is not sent again.
func TestT18WaitSurvivesRestart(t *testing.T) {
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
	r, err := a.CreateRoom("重启组", []string{b1.ID, b2.ID}, false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.SetRoomGoal(r.ID, "重启也不丢"); err != nil {
		t.Fatal(err)
	}
	aCard, err := a.CreateCard(t.Context(), CardInput{Title: "做关卡", Assignee: b1.ID, Room: r.ID})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.homeCardUpdate(aCard.ID, func(c *board.Card) error { c.State, c.Delivered = board.Running, true; return nil }); err != nil {
		t.Fatal(err)
	}
	got, err := t18Hand(t, a, botAndCard{b1.ID, aCard.ID}, b2, "画图", true)
	if err != nil {
		t.Fatal(err)
	}
	// One handed-on card already done and heard, one still open.
	if _, err := a.homeCardUpdate(got.Card.ID, func(c *board.Card) error {
		c.State, c.Deliverable, c.Note = board.Done, &board.Deliverable{Kind: "text", Summary: "图"}, "做完了"
		c.Checks = []board.Check{{By: "bot:" + b1.ID, Verdict: board.CheckPass, At: a.now()}}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	a.handoffEnded(t.Context(), mustCard(t, a, got.Card.ID))
	if _, err := a.cardsCreate(t.Context(), "bot:"+b1.ID, sidecar.CardInput{Title: "配乐", Assignee: b2.ID, For: aCard.ID, Blocks: true}); err != nil {
		t.Fatal(err)
	}
	now, _ := a.homeCardGet(aCard.ID)
	if !now.AwaitingHand() || len(now.Held) != 1 || len(now.Answers) != 1 {
		t.Fatalf("before restart: %+v", now)
	}
	a.Close()

	logPath := filepath.Join(t.TempDir(), "brain.log")
	a, err = New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	if err := a.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	startFakeBrain(t, a, logPath)
	now, _ = a.homeCardGet(aCard.ID)
	if !now.AwaitingHand() || len(now.Held) != 1 || len(now.Answers) != 1 {
		t.Fatalf("wait lost on restart: %+v", now)
	}
	if now.Answers[0].Delivered {
		t.Fatal("an unheard answer was marked delivered by the restart")
	}
	// The unheard answer is delivered once the brain is back (the pump
	// that Start runs, plus a round or two by hand once it is recorded
	// heard), and the wait does not come round again as a check.
	eventually(t, "answer reaches brain after restart and is recorded heard", func() bool {
		now, err := a.homeCardGet(aCard.ID)
		return err == nil && len(now.Answers) == 1 && now.Answers[0].Delivered
	})
	for range 3 {
		a.deliverLocal(t.Context())
	}
	if n := strings.Count(checkLog(t, logPath), "answer "+aCard.ID); n != 1 {
		t.Fatalf("answer sent %d times after restart", n)
	}
	if strings.Contains(checkLog(t, logPath), "check "+aCard.ID) {
		t.Fatal("the wait was sent as a check")
	}
}

func mustCard(t *testing.T, a *App, id string) board.Card {
	t.Helper()
	c, err := a.homeCardGet(id)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// 4. No going round in a circle: Y already on the chain (For/blocks) is
// refused, the error names the chain and says what to do instead.
func TestT18NoCycle(t *testing.T) {
	a, list, _, aCard := t18Group(t, "策划", "美术", "程序")
	// 策划(A) -> 美术(B1); 美术, doing B1, -> 程序(B2); 程序, doing B2, -> 策划 is a circle.
	b1, err := t18Hand(t, a, botAndCard{list[0].ID, aCard.ID}, list[1], "画主角立绘", true)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.homeCardUpdate(b1.Card.ID, func(c *board.Card) error { c.State, c.Delivered = board.Running, true; return nil }); err != nil {
		t.Fatal(err)
	}
	b2, err := t18Hand(t, a, botAndCard{list[1].ID, b1.Card.ID}, list[2], "写立绘导入脚本", true)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.homeCardUpdate(b2.Card.ID, func(c *board.Card) error { c.State, c.Delivered = board.Running, true; return nil }); err != nil {
		t.Fatal(err)
	}
	_, err = t18Hand(t, a, botAndCard{list[2].ID, b2.Card.ID}, list[0], "定立绘的尺寸", true)
	if err == nil || !strings.Contains(err.Error(), "这条链上") || !strings.Contains(err.Error(), aCard.ID+" → "+b1.Card.ID+" → "+b2.Card.ID) || !strings.Contains(err.Error(), "卡片上直接问") || !strings.Contains(err.Error(), "Index") {
		t.Fatalf("circle: %v", err)
	}
	// Handing to itself is refused too.
	if _, err := t18Hand(t, a, botAndCard{list[2].ID, b2.Card.ID}, list[2], "自己做", true); err == nil {
		t.Fatal("self hand accepted")
	}
}

// 4. Concurrent creates cannot go round the circle: with two bots each
// handing the other one at the same moment, at most one gets through.
func TestT18NoCycleConcurrent(t *testing.T) {
	a, list, _, aCard := t18Group(t, "策划", "美术")
	b1, err := t18Hand(t, a, botAndCard{list[0].ID, aCard.ID}, list[1], "画图", false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.homeCardUpdate(b1.Card.ID, func(c *board.Card) error { c.State, c.Delivered = board.Running, true; return nil }); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	start := make(chan struct{})
	errs := make(chan error, 2)
	for i := range 2 {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			var res any
			var err error
			if i == 0 {
				res, err = a.cardsCreate(context.Background(), "bot:"+list[0].ID, sidecar.CardInput{Title: "甲", Assignee: list[1].ID, For: aCard.ID, Blocks: true})
			} else {
				res, err = a.cardsCreate(context.Background(), "bot:"+list[1].ID, sidecar.CardInput{Title: "乙", Assignee: list[0].ID, For: b1.Card.ID, Blocks: true})
			}
			_ = res
			errs <- err
		}(i)
	}
	close(start)
	wg.Wait()
	close(errs)
	ok, refused := 0, 0
	for err := range errs {
		if err == nil {
			ok++
		} else if strings.Contains(err.Error(), "这条链上") {
			refused++
		} else {
			t.Fatal(err)
		}
	}
	if ok != 1 || refused != 1 {
		t.Fatalf("concurrent: %d made, %d refused", ok, refused)
	}
}

// 4. The chain is followed through cards that do not block too: the card
// handed on without blocks still counts as the hander's chain.
func TestT18NoCycleThroughNonBlocking(t *testing.T) {
	a, list, _, aCard := t18Group(t, "策划", "美术", "程序")
	b1, err := t18Hand(t, a, botAndCard{list[0].ID, aCard.ID}, list[1], "画图", false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.homeCardUpdate(b1.Card.ID, func(c *board.Card) error { c.State, c.Delivered = board.Running, true; return nil }); err != nil {
		t.Fatal(err)
	}
	if _, err := t18Hand(t, a, botAndCard{list[1].ID, b1.Card.ID}, list[0], "定尺寸", true); err == nil || !strings.Contains(err.Error(), "这条链上") {
		t.Fatalf("circle through a non-blocking hand: %v", err)
	}
}

// 5. No asking twice: an unfinished card of the same group, assignee and
// normalized title is reused, A waits for it, the answer says reused.
func TestT18NoDuplicateReuse(t *testing.T) {
	a, list, _, aCard := t18Group(t, "策划", "美术")
	first, err := t18Hand(t, a, botAndCard{list[0].ID, aCard.ID}, list[1], "画主角立绘", true)
	if err != nil {
		t.Fatal(err)
	}
	again, err := t18Hand(t, a, botAndCard{list[0].ID, aCard.ID}, list[1], "  画 主角立绘。 ", true)
	if err != nil {
		t.Fatal(err)
	}
	if !again.Reused || again.Card.ID != first.Card.ID {
		t.Fatalf("not reused: %+v", again)
	}
	if now, _ := a.homeCardGet(aCard.ID); len(now.Held) != 1 {
		t.Fatalf("A waits twice for one card: %+v", now.Held)
	}
	// A different assignee or title is a new card.
	third, err := t18Hand(t, a, botAndCard{list[0].ID, aCard.ID}, list[1], "画配角", true)
	if err != nil || third.Reused || third.Card.ID == first.Card.ID {
		t.Fatalf("another title made no card: %+v %v", third, err)
	}
	// Once the first is done, the same title is a new card again.
	if _, err := a.homeCardUpdate(first.Card.ID, func(c *board.Card) error { c.State = board.Done; return nil }); err != nil {
		t.Fatal(err)
	}
	fourth, err := t18Hand(t, a, botAndCard{list[0].ID, aCard.ID}, list[1], "画主角立绘", true)
	if err != nil || fourth.Reused || fourth.Card.ID == first.Card.ID {
		t.Fatalf("finished card reused: %+v %v", fourth, err)
	}
}

// 5. Concurrent identical asks make one card.
func TestT18NoDuplicateConcurrent(t *testing.T) {
	a, list, _, aCard := t18Group(t, "策划", "美术")
	var wg sync.WaitGroup
	start := make(chan struct{})
	results := make(chan handoffResult, 4)
	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			res, err := a.cardsCreate(context.Background(), "bot:"+list[0].ID, sidecar.CardInput{Title: "画主角立绘", Assignee: list[1].ID, For: aCard.ID, Blocks: true})
			if err != nil {
				t.Error(err)
				return
			}
			results <- res.(handoffResult)
		}()
	}
	close(start)
	wg.Wait()
	close(results)
	ids := map[string]int{}
	reused := 0
	for r := range results {
		ids[r.Card.ID]++
		if r.Reused {
			reused++
		}
	}
	if len(ids) != 1 || reused != 3 {
		t.Fatalf("concurrent duplicates: ids %v reused %d", ids, reused)
	}
	if now, _ := a.homeCardGet(aCard.ID); len(now.Held) != 1 {
		t.Fatalf("Held: %v", now.Held)
	}
}

// 7. A group with Index: the third return, the checker's ask and a timed-out
// check go to Index first (Checker "index", a new round, 30 minutes again,
// not CheckAsked); only Index's own ask reaches the owner. Without Index
// the owner hears at once. It is all in Checks.
func TestT18IndexDecidesFirst(t *testing.T) {
	a, list, r, aCard := t18Group(t, "策划", "美术")
	if _, err := a.UpdateRoom(r.ID, r.Name, []string{list[0].ID, list[1].ID, bots.IndexID}, false); err != nil {
		t.Fatal(err)
	}
	db, _ := a.Scheduler()
	if err := a.SetSchedulerLimits(sched.Limits{Global: 20, Bot: 20, Workspace: 20, Executor: 20}); err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	// Third return -> Index, still 待验收, new round, CheckDelivered cleared.
	got, err := t18Hand(t, a, botAndCard{list[0].ID, aCard.ID}, list[1], "画图", false)
	if err != nil {
		t.Fatal(err)
	}
	b := got.Card
	for _, note := range []string{"第一版不行", "第二版不行"} {
		t18Pending(t, a, db, b.ID, "v", "x")
		if _, err := a.homeCardUpdate(b.ID, func(c *board.Card) error { c.CheckDelivered = true; return nil }); err != nil {
			t.Fatal(err)
		}
		if _, err := a.CheckCard(ctx, b.ID, "bot:"+list[0].ID, "return", note); err != nil {
			t.Fatal(err)
		}
	}
	t18Pending(t, a, db, b.ID, "v3", "x")
	if _, err := a.homeCardUpdate(b.ID, func(c *board.Card) error { c.CheckDelivered = true; c.CheckRound = 2; return nil }); err != nil {
		t.Fatal(err)
	}
	before := mustCard(t, a, b.ID)
	out, err := a.CheckCard(ctx, b.ID, "bot:"+list[0].ID, "return", "第三版也不行")
	if err != nil {
		t.Fatal(err)
	}
	if out.Checker != "index" || out.State != board.Waiting || !out.Review || out.CheckAsked || out.Question != "" {
		t.Fatalf("third return did not go to Index: %+v", out)
	}
	if out.CheckRound != 3 || out.CheckDelivered || out.CheckAt == nil || before.CheckAt == nil || !out.CheckAt.After(*before.CheckAt) {
		t.Fatalf("round not restarted for Index: %+v", out)
	}
	last := out.Checks[len(out.Checks)-1]
	if last.Verdict != board.CheckAsk || last.By != "bot:"+list[0].ID {
		t.Fatalf("Checks: %+v", out.Checks)
	}
	if n := t9GroupAlerts(a, "画图"); n != 0 {
		t.Fatalf("owner told before Index decided: %d", n)
	}
	// She may return it herself: the returns of the one before her are not
	// hers, so that is no third return for the owner.
	back, err := a.CheckCard(ctx, b.ID, "index", "return", "按第二版的配色改")
	if err != nil {
		t.Fatal(err)
	}
	if back.State != board.Queued || back.CheckAsked || back.Checker != "index" {
		t.Fatalf("Index could not return it: %+v", back)
	}
	t18Pending(t, a, db, b.ID, "v4", "x")
	// Index asks: now the owner has it.
	if _, err := a.CheckCard(ctx, b.ID, "index", "ask", "你定吧"); err != nil {
		t.Fatal(err)
	}
	if out, _ = a.homeCardGet(b.ID); !out.CheckAsked || out.Question != "你定吧" {
		t.Fatalf("Index's ask did not reach owner: %+v", out)
	}
	// The checker's ask goes to Index first as well.
	got2, err := t18Hand(t, a, botAndCard{list[0].ID, aCard.ID}, list[1], "画场景", false)
	if err != nil {
		t.Fatal(err)
	}
	b2 := got2.Card
	t18Pending(t, a, db, b2.ID, "v", "x")
	out, err = a.CheckCard(ctx, b2.ID, "bot:"+list[0].ID, "ask", "尺寸多大")
	if err != nil {
		t.Fatal(err)
	}
	if out.Checker != "index" || !out.Review || out.CheckAsked {
		t.Fatalf("ask did not go to Index: %+v", out)
	}
	if out.CheckRound != 2 || out.CheckDelivered {
		t.Fatalf("ask round: %+v", out)
	}
	// A check that times out goes to Index first: a fresh 30 minutes.
	got3, err := t18Hand(t, a, botAndCard{list[0].ID, aCard.ID}, list[1], "画道具", false)
	if err != nil {
		t.Fatal(err)
	}
	b3 := got3.Card
	t18Pending(t, a, db, b3.ID, "v", "x")
	a.expireCardChecks(time.Now().Add(31 * time.Minute))
	if out, _ = a.homeCardGet(b3.ID); out.Checker != "index" || !out.Review || out.CheckAsked || out.CheckRound != 2 || out.CheckDelivered || out.CheckAt == nil {
		t.Fatalf("timeout did not go to Index: %+v", out)
	}
	if n := t9GroupAlerts(a, "还没人验收"); n != 0 {
		t.Fatalf("owner told of the timeout: %d", n)
	}
	// Index's own timeout reaches the owner.
	a.expireCardChecks(time.Now().Add(62 * time.Minute))
	if out, _ = a.homeCardGet(b3.ID); !out.CheckAsked || out.Question != checkTimeoutQuestion || out.Review {
		t.Fatalf("Index's timeout did not reach owner: %+v", out)
	}
}

// t18HandChecked is a card of the group the first bot holds, delivered and
// running, ready to be handed on from: the group's own A.
func t18HandChecked(t *testing.T, a *App, list []bots.Bot) board.Card {
	t.Helper()
	aCard, err := a.CreateCard(t.Context(), CardInput{Title: "做关卡", Assignee: list[0].ID, Room: mustRoom(t, a)})
	if err != nil {
		t.Fatal(err)
	}
	aCard, err = a.homeCardUpdate(aCard.ID, func(x *board.Card) error {
		x.State, x.Delivered = board.Running, true
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return aCard
}

func mustRoom(t *testing.T, a *App) string {
	t.Helper()
	rooms, err := a.BotRooms()
	if err != nil || len(rooms) == 0 {
		t.Fatal(rooms, err)
	}
	return rooms[0].ID
}

// 7. Without Index in the group, the owner is asked as before.
func TestT18NoIndexGoesToOwner(t *testing.T) {
	a, list, _, aCard := t18Group(t, "策划", "美术")
	db, _ := a.Scheduler()
	if err := a.SetSchedulerLimits(sched.Limits{Global: 20, Bot: 20, Workspace: 20, Executor: 20}); err != nil {
		t.Fatal(err)
	}
	got, err := t18Hand(t, a, botAndCard{list[0].ID, aCard.ID}, list[1], "画图", false)
	if err != nil {
		t.Fatal(err)
	}
	b := got.Card
	t18Pending(t, a, db, b.ID, "v", "x")
	out, err := a.CheckCard(t.Context(), b.ID, "bot:"+list[0].ID, "ask", "看我一下")
	if err != nil {
		t.Fatal(err)
	}
	if out.Checker != "bot:"+list[0].ID || !out.CheckAsked || out.Question != "看我一下" {
		t.Fatalf("without Index the owner was not asked: %+v", out)
	}
}

// 8. The group's pause and caps refuse a hand in words that say what to do.
func TestT18RoomPauseAndLimitsApply(t *testing.T) {
	a, list, r, aCard := t18Group(t, "策划", "美术", "程序")
	if _, err := a.PauseRoom(r.ID, "主人先看看"); err != nil {
		t.Fatal(err)
	}
	_, err := t18Hand(t, a, botAndCard{list[0].ID, aCard.ID}, list[1], "画图", true)
	if err == nil || !strings.Contains(err.Error(), "已暂停") || !strings.Contains(err.Error(), "主人先看看") || !strings.Contains(err.Error(), "恢复后才能派活") {
		t.Fatalf("paused: %v", err)
	}
	if _, err := a.ResumeRoom(r.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := a.SetRoomLimits(r.ID, bots.RoomLimits{ActiveCards: 1}); err != nil {
		t.Fatal(err)
	}
	// A is running: the limit of one is used up.
	_, err = t18Hand(t, a, botAndCard{list[0].ID, aCard.ID}, list[1], "画图", true)
	if err == nil || !strings.Contains(err.Error(), "上限 1 张") || !strings.Contains(err.Error(), "等前面的做完") {
		t.Fatalf("limit: %v", err)
	}
	if _, err := a.SetRoomLimits(r.ID, bots.RoomLimits{ActiveCards: 5}); err != nil {
		t.Fatal(err)
	}
	// The token cap pauses the group too.
	if _, err := a.SetRoomLimits(r.ID, bots.RoomLimits{ActiveCards: 5, Tokens: 100}); err != nil {
		t.Fatal(err)
	}
	if _, err := a.homeCardUpdate(aCard.ID, func(c *board.Card) error {
		c.Runs = []board.Run{{Device: a.Identity.Device, Started: a.now(), Tokens: 500}}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	_, err = t18Hand(t, a, botAndCard{list[0].ID, aCard.ID}, list[1], "画图", true)
	if err == nil || !strings.Contains(err.Error(), "已暂停") || !strings.Contains(err.Error(), "token") {
		t.Fatalf("token cap: %v", err)
	}
}

// The owner cancels A while it waits: B goes on working, and is accepted by
// Index when she is in the group, else by the owner (no checker).
func TestT18CancelWaitingReleasesHands(t *testing.T) {
	for _, withIndex := range []bool{true, false} {
		a, list, r, aCard := t18Group(t, "策划", "美术")
		if withIndex {
			if _, err := a.UpdateRoom(r.ID, r.Name, []string{list[0].ID, list[1].ID, bots.IndexID}, false); err != nil {
				t.Fatal(err)
			}
		}
		b, err := t18Hand(t, a, botAndCard{list[0].ID, aCard.ID}, list[1], "画图", true)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := a.applyCardAction(t.Context(), mesh.CardUpdateRequest{ID: aCard.ID, Action: "cancel"}); err != nil {
			t.Fatal(err)
		}
		aNow, _ := a.homeCardGet(aCard.ID)
		if aNow.State != board.Cancelled || aNow.WaitHand || len(aNow.Held) != 0 {
			t.Fatalf("A after cancel: %+v", aNow)
		}
		bNow, _ := a.homeCardGet(b.Card.ID)
		if bNow.State != board.Queued {
			t.Fatalf("B did not go on working: %+v", bNow)
		}
		// B is not at a check yet: with Index she accepts it when it gets
		// there; without her the owner does (the card keeps a checker, so
		// 算完成 and 退回重做 stay open to them).
		want := ownerChecker
		if withIndex {
			want = "index"
		}
		if bNow.Checker != want {
			t.Fatalf("withIndex=%v checker %q", withIndex, bNow.Checker)
		}
		// B done later: nothing is told to the cancelled A.
		if _, err := a.homeCardUpdate(b.Card.ID, func(c *board.Card) error { c.State = board.Done; return nil }); err != nil {
			t.Fatal(err)
		}
		a.handoffEnded(t.Context(), mustCard(t, a, b.Card.ID))
		if aNow, _ = a.homeCardGet(aCard.ID); len(aNow.Answers) != 0 || aNow.State != board.Cancelled {
			t.Fatalf("cancelled A heard of B: %+v", aNow)
		}
	}
}

// A card waiting on its hands is not stalled, not blocked, and its job
// is parked (gives up its place) while it waits.
func TestT18WaitingIsNotStalledAndParks(t *testing.T) {
	a, list, _, aCard := t18Group(t, "策划", "美术")
	db, _ := a.Scheduler()
	job, _ := db.Get(cardJob(aCard))
	if job.State != sched.Running || !job.Parked.IsZero() {
		t.Fatalf("A's job is not at work: %+v", job)
	}
	b, err := t18Hand(t, a, botAndCard{list[0].ID, aCard.ID}, list[1], "画图", true)
	if err != nil {
		t.Fatal(err)
	}
	if a.cardStalled(mustCard(t, a, aCard.ID)) {
		t.Fatal("waiting card read as stalled")
	}
	if why := a.cardBlocked(sched.Task{Spec: sched.Spec{Card: aCard.ID, Bot: list[0].ID}}); why != "" {
		t.Fatalf("waiting card blocked: %q", why)
	}
	a.maintainSchedule(db)
	job, _ = db.Get(cardJob(aCard))
	if job.State != sched.Running || job.Parked.IsZero() {
		t.Fatalf("waiting card kept its place: %+v", job)
	}
	// The hand's card is not blocked by A's wait.
	if why := a.cardBlocked(sched.Task{Spec: sched.Spec{Card: b.Card.ID, Bot: list[1].ID}}); why != "" {
		t.Fatalf("handed-on card blocked: %q", why)
	}
}

// 6. End to end: the bot handed to refuses; the hander's brain is told
// through onCardAnswer, and decides.
func TestT18RejectionReachesHandersBrain(t *testing.T) {
	logPath := filepath.Join(t.TempDir(), "brain.log")
	a, list, _, aCard := t18Group(t, "策划", "美术")
	if err := a.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	startFakeBrain(t, a, logPath)
	if _, err := a.cardsCreate(t.Context(), "bot:"+list[0].ID, sidecar.CardInput{Title: "画主角立绘", Body: "接手方拒绝", Assignee: list[1].ID, For: aCard.ID, Blocks: true}); err != nil {
		t.Fatal(err)
	}
	eventually(t, "A's brain hears the refusal", func() bool {
		log := checkLog(t, logPath)
		return strings.Contains(log, "answer "+aCard.ID) && strings.Contains(log, "拒绝了「画主角立绘」") && strings.Contains(log, "没有绘图工具") && strings.Contains(log, "由你决定")
	})
	aNow, _ := a.homeCardGet(aCard.ID)
	if aNow.State != board.Running || aNow.WaitHand {
		t.Fatalf("A did not go on to decide: %+v", aNow)
	}
	for _, c := range a.roomCards(aNow.Room) {
		if c.Assignee == list[1].ID && c.State != board.Failed {
			t.Fatalf("refused card not failed: %+v", c)
		}
	}
	// Told once.
	eventually(t, "the refusal is recorded heard", func() bool {
		now, _ := a.homeCardGet(aCard.ID)
		return len(now.Answers) == 1 && now.Answers[0].Delivered
	})
	a.deliverLocal(t.Context())
	if n := strings.Count(checkLog(t, logPath), "answer "+aCard.ID); n != 1 {
		t.Fatalf("refusal told %d times", n)
	}
}

// The whole way with three fake bots and the real scheduler: the coder
// holds the level card the planner handed on (the planner waits for it);
// half way, the coder asks the artist for assets and waits; the artist
// delivers; the coder returns them once, then passes them; the coder goes
// on to the end, and the planner's wait ends with the level done.
func TestT18WholeFlowPlannerArtistCoder(t *testing.T) {
	logPath := filepath.Join(t.TempDir(), "brain.log")
	a, list, r, aCard := t18Group(t, "策划", "美术", "程序")
	planner, artist, coder := list[0], list[1], list[2]
	if err := a.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	startFakeBrain(t, a, logPath)
	// 策划 hands the level to 程序, and waits for it.
	res, err := a.cardsCreate(t.Context(), "bot:"+planner.ID, sidecar.CardInput{Title: "写第一关", Body: "不自动完成", Assignee: coder.ID, For: aCard.ID, Blocks: true})
	if err != nil {
		t.Fatal(err)
	}
	level := res.(handoffResult).Card
	db, _ := a.Scheduler()
	waitCardIs(t, a, level.ID, func(c board.Card) bool { return c.Delivered && c.State == board.Running })
	if now, _ := a.homeCardGet(aCard.ID); !now.AwaitingHand() {
		t.Fatalf("planner does not wait for the level: %+v", now)
	}
	// 程序, half way, asks 美术 for assets and waits for them.
	res, err = a.cardsCreate(t.Context(), "bot:"+coder.ID, sidecar.CardInput{Title: "画第一关素材", Body: "带成果", Assignee: artist.ID, For: level.ID, Blocks: true})
	if err != nil {
		t.Fatal(err)
	}
	assets := res.(handoffResult).Card
	if assets.Checker != "bot:"+coder.ID || assets.ParentID != "" || assets.Depth != 1 {
		t.Fatalf("assets card: %+v", assets)
	}
	waitCardIs(t, a, level.ID, func(c board.Card) bool { return c.AwaitingHand() })
	// The scheduler's maintenance loop parks it (gives up its place).
	eventually(t, "coder's job parked while it waits", func() bool {
		job, ok := db.Get(cardJob(mustCard(t, a, level.ID)))
		return ok && job.State == sched.Running && !job.Parked.IsZero()
	})
	// 美术 delivers; 程序 returns them once.
	waitCardIs(t, a, assets.ID, func(c board.Card) bool { return c.AwaitingCheck() && c.Note == "立绘 v1" })
	if out, err := a.CheckCard(t.Context(), assets.ID, "bot:"+coder.ID, "return", "颜色太暗"); err != nil {
		t.Fatal(err)
	} else if out.State != board.Queued || len(out.Checks) != 1 {
		t.Fatalf("return: %+v", out)
	}
	if now, _ := a.homeCardGet(level.ID); !now.AwaitingHand() || len(now.Answers) != 0 {
		t.Fatalf("coder heard something on a return: %+v", now)
	}
	// 美术 delivers again; 程序 passes them; 程序 goes on.
	waitCardIs(t, a, assets.ID, func(c board.Card) bool { return c.AwaitingCheck() && c.CheckRound == 2 })
	if _, err := a.CheckCard(t.Context(), assets.ID, "bot:"+coder.ID, "pass", "可以"); err != nil {
		t.Fatal(err)
	}
	waitCardIs(t, a, level.ID, func(c board.Card) bool { return c.State == board.Running && !c.WaitHand && len(c.Held) == 0 })
	eventually(t, "coder's brain hears the assets are done", func() bool {
		log := checkLog(t, logPath)
		return strings.Contains(log, "answer "+level.ID) && strings.Contains(log, "画第一关素材") && strings.Contains(log, "blue.png")
	})
	// 程序 finishes the level: it waits for the planner's check.
	c, _ := a.homeCardGet(level.ID)
	job, _ := db.Get(cardJob(c))
	out, err := a.cardsUpdate(t.Context(), sidecar.CardUpdate{ID: level.ID, Lease: job.Active().Lease, State: board.Done, Note: "第一关好了",
		Deliverable: json.RawMessage(`{"kind":"text","summary":"level1.zip"}`)})
	if err != nil {
		t.Fatal(err)
	}
	if lc := out.(board.Card); !lc.AwaitingCheck() {
		t.Fatalf("level not pending: %+v", lc)
	}
	if _, err := a.CheckCard(t.Context(), level.ID, "bot:"+planner.ID, "pass", "好"); err != nil {
		t.Fatal(err)
	}
	// The planner's wait ends: it hears the level is done and goes on.
	waitCardIs(t, a, aCard.ID, func(c board.Card) bool { return c.State == board.Running && !c.WaitHand })
	eventually(t, "planner's brain hears the level is done", func() bool {
		log := checkLog(t, logPath)
		return strings.Contains(log, "answer "+aCard.ID+" h-"+level.ID) && strings.Contains(log, "第一关好了") && strings.Contains(log, "level1.zip")
	})
	if c, _ := a.homeCardGet(level.ID); c.State != board.Done || len(c.Checks) != 1 || c.Checks[0].Verdict != board.CheckPass {
		t.Fatalf("level: %+v", c)
	}
	if c, _ := a.homeCardGet(assets.ID); c.State != board.Done || len(c.Checks) != 2 || c.Checks[0].Verdict != board.CheckReturn || c.Checks[1].Verdict != board.CheckPass {
		t.Fatalf("assets: %+v", c)
	}
	if room, _ := a.GetRoom(r.ID); room.Paused {
		t.Fatalf("group paused: %+v", room)
	}
}

// waitCardIs polls a card until ok holds.
func waitCardIs(t *testing.T, a *App, id string, ok func(board.Card) bool) {
	t.Helper()
	eventually(t, "card "+id, func() bool {
		c, err := a.homeCardGet(id)
		return err == nil && ok(c)
	})
}
