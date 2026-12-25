package app

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/board"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/credentials"
	"github.com/yiyiSmallti/precinct-alcove/internal/mesh"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/sidecar"
)

// A question from a bot's brain on a card with a checker is still a normal
// question: answering goes to onCardAnswer and keeps the current run.
func TestCardOrdinaryQuestionAnswerStaysOnSameRun(t *testing.T) {
	root := t.TempDir()
	logPath := t.TempDir() + "/brain.log"
	a, err := New(Config{DataDir: root, Secrets: credentials.FileSecrets{Dir: root}, MeshListenAddr: "-"})
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	startFakeBrain(t, a, logPath)
	ctx := context.Background()
	c, err := a.Board.Put(board.Card{ID: "card-ask-color", Title: "配色", Assignee: "code", Home: a.Identity.ID,
		Origin: "index", State: board.Waiting, Checker: "index", Question: "用什么颜色？", Delivered: true, ScheduleGeneration: 3})
	if err != nil {
		t.Fatal(err)
	}
	out, err := a.applyCardAction(ctx, mesh.CardUpdateRequest{ID: c.ID, Action: "answer", AnswerID: "a-color", Text: "蓝色"})
	if err != nil {
		t.Fatal(err)
	}
	if out.State != board.Waiting || out.ScheduleGeneration != 3 || out.CheckAsked || len(out.Answers) != 1 || out.Answers[0].Text != "蓝色" {
		t.Fatalf("ordinary answer changed the card: %+v", out)
	}
	if _, err := a.applyCardAction(ctx, mesh.CardUpdateRequest{ID: c.ID, Action: "done"}); err == nil || !strings.Contains(err.Error(), "不是在等验收") {
		t.Fatalf("ordinary question accepted owner done: %v", err)
	}
	eventually(t, "onCardAnswer reaches the brain", func() bool {
		return strings.Contains(checkLog(t, logPath), "answer card-ask-color a-color \"蓝色\"")
	})
	eventually(t, "answer delivery recorded", func() bool {
		x, err := a.Board.Get(c.ID)
		return err == nil && len(x.Answers) == 1 && x.Answers[0].Delivered
	})
	log := checkLog(t, logPath)
	if strings.Contains(log, "start card-ask-color") || strings.Contains(log, "refuse card-ask-color") {
		t.Fatalf("ordinary answer dispatched the card again: %s", log)
	}
	db, err := a.Scheduler()
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := db.Get(cardJob(out)); ok {
		t.Fatal("ordinary answer scheduled a new run")
	}
}

func assertReworkAnswer(t *testing.T, a *App, id, reason string) {
	t.Helper()
	before, err := a.Board.Get(id)
	if err != nil {
		t.Fatal(err)
	}
	if !before.CheckAsked || before.State != board.Waiting || before.Review {
		t.Fatalf("card is not waiting on owner for rework: %+v", before)
	}
	out, err := a.applyCardAction(context.Background(), mesh.CardUpdateRequest{ID: id, Action: "answer", AnswerID: "r-" + id, Text: reason})
	if err != nil {
		t.Fatal(err)
	}
	if out.State != board.Queued || out.CheckAsked || out.Review || out.ScheduleGeneration != before.ScheduleGeneration+1 {
		t.Fatalf("answer did not return card for rework: before %+v after %+v", before, out)
	}
	if len(out.Answers) != 1 || out.Answers[0].Text != reason {
		t.Fatalf("rework reason missing: %+v", out.Answers)
	}
	if body := out.Assignment().Body; !strings.Contains(body, "回答\n"+reason) {
		t.Fatalf("assignment misses rework reason: %q", body)
	}
	db, err := a.Scheduler()
	if err != nil {
		t.Fatal(err)
	}
	eventually(t, "rework card scheduled again", func() bool {
		_, ok := db.Get(cardJob(out))
		return ok
	})
}

func TestCardCheckAskedAnswerReturnsForRework(t *testing.T) {
	t.Run("ask", func(t *testing.T) {
		a, _ := scheduledApp(t, t.TempDir())
		defer a.Close()
		ctx := context.Background()
		c, err := a.Board.Put(board.Card{ID: "card-rework-ask", Title: "验收转交", Assignee: "code", Home: a.Identity.ID,
			Origin: "index", State: board.Running, Checker: "index", Delivered: true})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := a.cardsUpdate(ctx, sidecar.CardUpdate{ID: c.ID, State: board.Done, Note: "做好了"}); err != nil {
			t.Fatal(err)
		}
		if _, err := a.CheckCard(ctx, c.ID, "index", "ask", "这个地方请你定"); err != nil {
			t.Fatal(err)
		}
		assertReworkAnswer(t, a, c.ID, "换成蓝色")
	})
	t.Run("third return", func(t *testing.T) {
		a, _ := scheduledApp(t, t.TempDir())
		defer a.Close()
		ctx := context.Background()
		c, err := a.Board.Put(board.Card{ID: "card-rework-third", Title: "第三次退回", Assignee: "code", Home: a.Identity.ID,
			Origin: "index", State: board.Waiting, Review: true, Checker: "index", Delivered: true,
			Checks: []board.Check{
				{By: "index", Verdict: board.CheckReturn, Note: "第一次"},
				{By: "index", Verdict: board.CheckReturn, Note: "第二次"},
			}})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := a.CheckCard(ctx, c.ID, "index", "return", "第三次退回"); err != nil {
			t.Fatal(err)
		}
		assertReworkAnswer(t, a, c.ID, "按第三版改")
	})
	t.Run("timeout", func(t *testing.T) {
		root := t.TempDir()
		now := time.Now().UTC()
		a, err := New(Config{DataDir: root, Secrets: credentials.FileSecrets{Dir: root}, MeshListenAddr: "-", Clock: func() time.Time { return now }})
		if err != nil {
			t.Fatal(err)
		}
		defer a.Close()
		ctx := context.Background()
		c, err := a.Board.Put(board.Card{ID: "card-rework-timeout", Title: "超时转交", Assignee: "code", Home: a.Identity.ID,
			Origin: "index", State: board.Running, Checker: "index", Delivered: true})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := a.cardsUpdate(ctx, sidecar.CardUpdate{ID: c.ID, State: board.Done, Note: "做好了"}); err != nil {
			t.Fatal(err)
		}
		now = now.Add(31 * time.Minute)
		db, err := a.Scheduler()
		if err != nil {
			t.Fatal(err)
		}
		a.maintainSchedule(db)
		assertReworkAnswer(t, a, c.ID, "太久了，先用现在这版改")
	})
}

// After a rework answer reopens the card, a later ordinary question on the
// new run is a normal question again.
func TestCardQuestionAfterReworkIsOrdinary(t *testing.T) {
	a, _ := scheduledApp(t, t.TempDir())
	defer a.Close()
	ctx := context.Background()
	c, err := a.Board.Put(board.Card{ID: "card-rework-then-q", Title: "重做后提问", Assignee: "code", Home: a.Identity.ID,
		Origin: "index", State: board.Waiting, Checker: "index", Question: "请确认", Delivered: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.Board.Update(c.ID, func(x *board.Card) error { x.CheckAsked = true; return nil }); err != nil {
		t.Fatal(err)
	}
	out, err := a.applyCardAction(ctx, mesh.CardUpdateRequest{ID: c.ID, Action: "answer", Text: "换个做法"})
	if err != nil || out.State != board.Queued || out.CheckAsked {
		t.Fatalf("rework answer: %+v %v", out, err)
	}
	db, err := a.Scheduler()
	if err != nil {
		t.Fatal(err)
	}
	eventually(t, "rework card scheduled", func() bool {
		_, ok := db.Get(cardJob(out))
		return ok
	})
	lease := claimCard(t, a, db, out)
	if _, err := a.cardsUpdate(ctx, sidecar.CardUpdate{ID: c.ID, Lease: lease, State: board.Running}); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Board.Update(c.ID, func(x *board.Card) error { x.Delivered = true; return nil }); err != nil {
		t.Fatal(err)
	}
	question := "重做后你想用什么字体？"
	if _, err := a.cardsUpdate(ctx, sidecar.CardUpdate{ID: c.ID, Lease: lease, State: board.Waiting, Question: &question}); err != nil {
		t.Fatal(err)
	}
	gen := out.ScheduleGeneration
	after, err := a.applyCardAction(ctx, mesh.CardUpdateRequest{ID: c.ID, Action: "answer", AnswerID: "a-font", Text: "宋体"})
	if err != nil || after.State != board.Waiting || after.ScheduleGeneration != gen || after.CheckAsked {
		t.Fatalf("question after rework was not ordinary: %+v %v", after, err)
	}
}
