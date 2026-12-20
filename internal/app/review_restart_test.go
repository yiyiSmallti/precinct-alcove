package app

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/board"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/sched"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/sidecar"
)

// Alcove restarts while a bot's organisation Issue card waits on the review
// of its pull request (12-20: five of 阿桂's cards went back to 阿桂 after a
// restart, lost 组织评审 and showed 等你确认 with nothing to confirm). A real
// Alcove with the coding bot's hand open here on the fake runtime, closed
// and started again on the same data; the brain's reports go through the
// host's cards.update handler. Hands here end with the process, so after
// the restart the pump finds both cards' hands gone.
//
// Ways this could pass while the restart still sends the card back:
//   - the hand check never ran after the restart: the card's hand must be
//     gone, and a card at work, restarted beside it, must go back to the
//     queue as before (its hand went with the process too);
//   - the card goes back later, on a later pump round: it is read again
//     after several rounds, the job still running (parked, its place given
//     up), the card still delivered, never queued;
//   - it stays waiting but loses its review, or its note is replaced with
//     the device's: state, review and note are compared with what they were.
func TestRestartKeepsCardInReview(t *testing.T) {
	h := startHands(t)
	review, work := h.card(t, "等评审"), h.card(t, "在做")
	// The brain took both (dispatchCard marks it so once the bot has it).
	for _, c := range []board.Card{review, work} {
		if _, err := h.homeCardUpdate(c.ID, func(x *board.Card) error {
			x.Delivered = true
			if x.ID == review.ID {
				x.Project = &board.Project{ProjectID: "p", IssueID: "i", Repo: "rc001/gxqt-fdyworkbench"}
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	yes := true
	if _, err := h.Sidecars.Services.Bots.UpdateCard(t.Context(), "@precinct/daily", sidecar.CardUpdate{ID: review.ID, State: board.Waiting, Review: &yes,
		Deliverable: json.RawMessage(`{"kind":"code","repo":"rc001/gxqt-fdyworkbench","pr":15,"url":"https://gitea.example/rc001/gxqt-fdyworkbench/pulls/15"}`)}); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the card under review gives up its place", func() bool {
		v, _ := h.db.Get(cardJob(review))
		return v.State == sched.Running && !v.Parked.IsZero()
	})
	before, _ := h.homeCardGet(review.ID)
	if before.State != board.Waiting || !before.Review || before.Hand == nil {
		t.Fatalf("before the restart: %s review=%v hand=%v", before.State, before.Review, before.Hand != nil)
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
	eventually(t, "the card at work goes back to the queue", func() bool {
		v, _ := db.Get(cardJob(work))
		return v.State == sched.Queued
	})
	eventually(t, "the hand of the card under review is dropped", func() bool {
		c, _ := a.homeCardGet(review.ID)
		return c.Hand == nil
	})
	for range 3 { // several pump rounds later
		a.kickBots()
		time.Sleep(a.botRetry())
	}
	after, _ := a.homeCardGet(review.ID)
	job, _ := db.Get(cardJob(review))
	switch {
	case after.State != board.Waiting || !after.Review || !after.Delivered:
		t.Fatalf("after the restart the card is %s review=%v delivered=%v (note %q)", after.State, after.Review, after.Delivered, after.Note)
	case after.Note != before.Note:
		t.Fatalf("the note went from %q to %q", before.Note, after.Note)
	case job.State != sched.Running || job.Parked.IsZero() || len(job.Runs) != 1:
		t.Fatalf("the job is %s parked=%v after %d runs", job.State, !job.Parked.IsZero(), len(job.Runs))
	case after.Column() != board.ColDoing:
		t.Fatalf("the card is in column %s", after.Column())
	}
}
