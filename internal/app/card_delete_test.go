package app

import (
	"errors"
	"testing"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/board"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/sched"
	"github.com/yiyiSmallti/precinct-alcove/internal/mesh"
)

// The owner deletes a bot's card (12-20: Alcove could only cancel one, and a
// trial's cancelled cards stayed on the board for good). A real Alcove with
// the coding bot's hands open here on the fake runtime, whose turns run until
// they are stopped; the delete goes through CardAction, as the board's
// 确认删除 and another device's do.
//
// Ways this could pass while the delete is wrong, each checked:
//   - the card leaves the board while its executor runs on unseen: the
//     executor's turn is read running before and stopped after, and the
//     card is gone only once its hand is;
//   - its job stays queued or running and is dispatched again: the job is
//     read, and read again after a restart and some pump rounds;
//   - another card goes with it, or stops: the card beside it keeps its
//     hand, its turn and its running job;
//   - it is gone only from memory: Alcove restarts on the same data and
//     the card is still gone, from the board and from the panel;
//   - only a card under way can go, or an unknown id deletes something: a
//     cancelled card is deleted too, and an unknown id is refused.
func TestDeleteCardStopsItsWork(t *testing.T) {
	// Both cards' executors share one runtime process, as cards in one
	// workspace do: a stop cancels its own session over the bridge.
	h := startHands(t, "FAKE_RUNTIME_BRIDGE=1")
	gone, beside := h.card(t, "删掉的"), h.card(t, "旁边的")
	start := func(c board.Card) string {
		res, err := h.CardTaskStart(t.Context(), "code", c.ID, CardTaskRequest{Executor: "fake", Brief: "做事", TaskID: "t-" + c.ID})
		if err != nil {
			t.Fatal(err)
		}
		return res.SessionID
	}
	sid, other := start(gone), start(beside)
	eventually(t, "both executors run", func() bool { return h.turnRuns(sid) && h.turnRuns(other) })

	if _, err := h.CardAction(t.Context(), mesh.CardUpdateRequest{ID: gone.ID, Action: "delete"}); err != nil {
		t.Fatal(err)
	}
	if c, err := h.homeCardGet(gone.ID); !errors.Is(err, board.ErrNotFound) {
		t.Fatalf("the card is still kept: %s hand=%v %v", c.State, c.Hand != nil, err)
	}
	if h.turnRuns(sid) {
		t.Fatal("the card went while its executor still runs")
	}
	if v, _ := h.db.Get(cardJob(gone)); v.State == sched.Queued || v.State == sched.Running {
		t.Fatalf("the deleted card's job is still %s", v.State)
	}
	for _, p := range h.boardPanelTasks() {
		if p.ID == gone.ID {
			t.Fatal("the deleted card keeps its panel row")
		}
	}
	c, err := h.homeCardGet(beside.ID)
	if err != nil || c.Hand == nil || board.Terminal(c.State) {
		t.Fatalf("the card beside it changed: %s hand=%v %v", c.State, c.Hand != nil, err)
	}
	if !h.turnRuns(other) {
		t.Fatal("the executor beside it stopped")
	}
	if v, _ := h.db.Get(cardJob(beside)); v.State != sched.Running {
		t.Fatalf("the job beside it is %s", v.State)
	}

	ended, err := h.createCard(t.Context(), CardInput{Title: "取消了的", Assignee: "code", WorkspaceID: h.ws}, "me")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = h.CardAction(t.Context(), mesh.CardUpdateRequest{ID: ended.ID, Action: "cancel"}); err != nil {
		t.Fatal(err)
	}
	if _, err = h.CardAction(t.Context(), mesh.CardUpdateRequest{ID: ended.ID, Action: "delete"}); err != nil {
		t.Fatalf("a cancelled card: %v", err)
	}
	if _, err = h.homeCardGet(ended.ID); !errors.Is(err, board.ErrNotFound) {
		t.Fatalf("the cancelled card is still kept: %v", err)
	}
	if _, err = h.CardAction(t.Context(), mesh.CardUpdateRequest{ID: "card-none", Action: "delete"}); err == nil {
		t.Fatal("an unknown card was deleted")
	}

	// Alcove restarts on the same data.
	cfg := h.cfg
	h.Close()
	a, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(a.Close)
	if err = a.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	db, err := a.Scheduler()
	if err != nil {
		t.Fatal(err)
	}
	// Restarted, the card beside it goes back to the queue (its hand went
	// with the process): by then the pump has run over the deleted one too.
	eventually(t, "the card beside it is queued again", func() bool {
		v, _ := db.Get(cardJob(beside))
		return v.State == sched.Queued || v.State == sched.Running
	})
	for i := 0; i < 3; i++ {
		a.kickBots()
	}
	for _, id := range []string{gone.ID, ended.ID} {
		if _, err := a.homeCardGet(id); !errors.Is(err, board.ErrNotFound) {
			t.Fatalf("%s came back after the restart: %v", id, err)
		}
		for _, p := range a.boardPanelTasks() {
			if p.ID == id {
				t.Fatalf("%s is on the panel after the restart", id)
			}
		}
	}
	if v, _ := db.Get(cardJob(gone)); v.State == sched.Queued || v.State == sched.Running {
		t.Fatalf("after the restart the deleted card's job is %s", v.State)
	}
}
