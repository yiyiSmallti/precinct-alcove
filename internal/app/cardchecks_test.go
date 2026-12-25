package app

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/board"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/credentials"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/sched"
	"github.com/yiyiSmallti/precinct-alcove/internal/mesh"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/sidecar"
)

func claimCard(t *testing.T, a *App, db *sched.Scheduler, c board.Card) string {
	t.Helper()
	v, err := db.Claim("claim/"+cardJob(c), cardJob(c), "test")
	if err != nil {
		t.Fatal(err)
	}
	return v.Active().Lease
}

func checkPendingCard(t *testing.T, a *App, db *sched.Scheduler, id string) board.Card {
	t.Helper()
	store, c, ok := a.cardStore(id)
	if !ok {
		t.Fatal("card missing", id)
	}
	lease := claimCard(t, a, db, c)
	if _, err := a.cardsUpdate(t.Context(), sidecar.CardUpdate{ID: id, Lease: lease, State: board.Running}); err != nil {
		t.Fatal(err)
	}
	_, err := a.cardsUpdate(t.Context(), sidecar.CardUpdate{ID: id, Lease: lease, State: board.Done,
		Deliverable: json.RawMessage(`{"kind":"text","text":"成果"}`), Note: "做好了"})
	if err != nil {
		t.Fatal(err)
	}
	out, err := store.Get(id)
	if err != nil {
		t.Fatal(err)
	}
	if !out.AwaitingCheck() || out.Deliverable == nil {
		t.Fatalf("not awaiting check: %+v", out)
	}
	return out
}

func TestCardCreateFieldsAndChecker(t *testing.T) {
	a, db := scheduledApp(t, t.TempDir())
	defer a.Close()
	ctx := t.Context()
	if _, err := a.Board.Put(board.Card{ID: "dep", Title: "前置", Assignee: "code", Home: a.Identity.ID, Origin: "me", State: board.Queued}); err != nil {
		t.Fatal(err)
	}
	got, err := a.cardsCreate(ctx, "index", sidecar.CardInput{Title: "写脚本", Body: "正文", DoneMeans: "有测试", UserWords: "原话", Needs: []string{"dep", "dep"}, Assignee: "code"})
	if err != nil {
		t.Fatal(err)
	}
	c := got.(board.Card)
	if c.Checker != "index" || c.UserWords != "原话" || c.DoneMeans != "有测试" || len(c.Needs) != 1 || c.Needs[0] != "dep" {
		t.Fatalf("fields not passed: %+v", c)
	}
	if c.State != board.Queued || !strings.Contains(c.Note, "dep") {
		t.Fatalf("dependent should wait queued: %+v", c)
	}
	if _, ok := db.Get(cardJob(c)); ok {
		t.Fatal("dependent entered scheduler before its dependency was done")
	}
	if body := c.Assignment().Body; !strings.Contains(body, "完成标准\n有测试") || !strings.Contains(body, "用户原话\n原话") {
		t.Fatal(body)
	}
	// An Index card without DoneMeans is the old daily assistant: no checker.
	got, err = a.cardsCreate(ctx, "index", sidecar.CardInput{Title: "旧卡片", Assignee: "code"})
	if err != nil {
		t.Fatal(err)
	}
	if c := got.(board.Card); c.Checker != "" {
		t.Fatalf("old daily card got a checker: %+v", c)
	}
	// Only Index cards get the automatic checker.
	if c, err := a.CreateCard(ctx, CardInput{Title: "主人派的", DoneMeans: "完成", Assignee: "code"}); err != nil || c.Checker != "" {
		t.Fatalf("owner card got a checker: %+v %v", c, err)
	}
}

func TestCardNeedsReleaseAndFailure(t *testing.T) {
	a, db := scheduledApp(t, t.TempDir())
	defer a.Close()
	ctx := t.Context()
	dep, err := a.Board.Put(board.Card{ID: "dep", Title: "前置", Assignee: "code", Home: a.Identity.ID, Origin: "me", State: board.Queued})
	if err != nil {
		t.Fatal(err)
	}
	child, err := a.CreateCard(ctx, CardInput{Title: "后置", Assignee: "code", Needs: []string{dep.ID}})
	if err != nil {
		t.Fatal(err)
	}
	if child.State != board.Queued || !strings.Contains(child.Note, dep.ID) {
		t.Fatalf("child should be queued waiting: %+v", child)
	}
	if _, ok := db.Get(cardJob(child)); ok {
		t.Fatal("child entered scheduler")
	}
	if _, err := a.cardsUpdate(ctx, sidecar.CardUpdate{ID: dep.ID, State: board.Done}); err != nil {
		t.Fatal(err)
	}
	child, _ = a.boardFor("code").Get(child.ID)
	if child.Note != "" || child.State != board.Queued {
		t.Fatalf("child not released: %+v", child)
	}
	if _, ok := db.Get(cardJob(child)); !ok {
		t.Fatal("released child not scheduled")
	}

	dep2, _ := a.Board.Put(board.Card{ID: "dep2", Title: "前置2", Assignee: "code", Home: a.Identity.ID, Origin: "me", State: board.Queued})
	child2, err := a.CreateCard(ctx, CardInput{Title: "后置2", Assignee: "code", Needs: []string{dep2.ID}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.cardsUpdate(ctx, sidecar.CardUpdate{ID: dep2.ID, State: board.Failed, Note: "坏了"}); err != nil {
		t.Fatal(err)
	}
	child2, _ = a.boardFor("code").Get(child2.ID)
	if child2.State != board.Waiting || child2.Review || !strings.Contains(child2.Question, dep2.ID) || !strings.Contains(child2.Question, "怎么办") {
		t.Fatalf("failed dependency should ask owner: %+v", child2)
	}

	dep3, _ := a.Board.Put(board.Card{ID: "dep3", Title: "前置3", Assignee: "code", Home: a.Identity.ID, Origin: "me", State: board.Queued})
	child3, err := a.CreateCard(ctx, CardInput{Title: "后置3", Assignee: "code", Needs: []string{dep3.ID}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.applyCardAction(ctx, mesh.CardUpdateRequest{ID: dep3.ID, Action: "cancel"}); err != nil {
		t.Fatal(err)
	}
	child3, _ = a.boardFor("code").Get(child3.ID)
	if child3.State != board.Waiting || !strings.Contains(child3.Question, dep3.ID) {
		t.Fatalf("cancelled dependency should ask owner: %+v", child3)
	}
	// A card made when a dependency is already cancelled asks right away.
	child4, err := a.CreateCard(ctx, CardInput{Title: "后置4", Assignee: "code", Needs: []string{dep3.ID}})
	if err != nil {
		t.Fatal(err)
	}
	if child4.State != board.Waiting || child4.Question == "" {
		t.Fatalf("new child on cancelled dependency: %+v", child4)
	}
}

func TestCardNeedsValidationAndCycles(t *testing.T) {
	a, _ := scheduledApp(t, t.TempDir())
	defer a.Close()
	ctx := t.Context()
	if _, err := a.CreateCard(ctx, CardInput{Title: "缺依赖", Assignee: "code", Needs: []string{"missing"}}); err == nil || !strings.Contains(err.Error(), "missing") || !strings.Contains(err.Error(), "不在本机") {
		t.Fatal(err)
	}
	// Existing cycle reachable from the new card is refused with its cards.
	if _, err := a.Board.Put(board.Card{ID: "x", Title: "x", Assignee: "code", Home: a.Identity.ID, State: board.Queued, Needs: []string{"y"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Board.Put(board.Card{ID: "y", Title: "y", Assignee: "code", Home: a.Identity.ID, State: board.Queued, Needs: []string{"x"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := a.CreateCard(ctx, CardInput{Title: "环", Assignee: "code", Needs: []string{"x"}}); err == nil || !strings.Contains(err.Error(), "环") || !strings.Contains(err.Error(), "x") || !strings.Contains(err.Error(), "y") {
		t.Fatal(err)
	}
	if _, err := a.remoteCardCreate(ctx, "peer", mesh.CardCreateRequest{ID: "remote", Title: "远程", Assignee: "code", Needs: []string{"x"}}); err == nil || !strings.Contains(err.Error(), "跨设备") {
		t.Fatal(err)
	}
}

func TestCheckCardPassReturnAsk(t *testing.T) {
	a, db := scheduledApp(t, t.TempDir())
	defer a.Close()
	ctx := t.Context()
	// pass: finishes through the completion flow and notifies once.
	c, err := a.Board.Put(board.Card{ID: "pass", Title: "通过", Assignee: "code", Home: a.Identity.ID, Origin: "me", State: board.Queued, Checker: "index"})
	if err != nil {
		t.Fatal(err)
	}
	a.deliverCard(ctx, c)
	pending := checkPendingCard(t, a, db, c.ID)
	if pending.State != board.Waiting || !pending.Review || pending.Deliverable == nil || pending.Note != "做好了" {
		t.Fatalf("checker done report: %+v", pending)
	}
	if _, err := a.CheckCard(ctx, c.ID, "bot:code", "pass", ""); err == nil {
		t.Fatal("wrong checker accepted")
	}
	if _, err := a.CheckCard(ctx, c.ID, "", "pass", ""); err == nil {
		t.Fatal("empty checker accepted")
	}
	if _, err := a.Sidecars.Services.Bots.CheckCard(ctx, "@precinct/daily", c.ID, "", "pass", ""); err == nil {
		t.Fatal("sidecar service accepted empty by")
	}
	before := len(a.RecentAlerts())
	out, err := a.CheckCard(ctx, c.ID, "index", "pass", "可以")
	if err != nil {
		t.Fatal(err)
	}
	if out.State != board.Done || out.Review || out.Question != "" || len(out.Checks) != 1 || out.Checks[0].Verdict != board.CheckPass || out.Checks[0].By != "index" {
		t.Fatalf("pass result: %+v", out)
	}
	if job, _ := db.Get(cardJob(out)); job.State != sched.Succeeded {
		t.Fatalf("pass did not settle job: %+v", job)
	}
	if len(a.RecentAlerts()) != before+1 || a.RecentAlerts()[0].Kind != mesh.AlertDone {
		t.Fatalf("pass alerts: before %d after %+v", before, a.RecentAlerts())
	}
	if _, err := a.CheckCard(ctx, c.ID, "index", "pass", ""); err == nil {
		t.Fatal("finished card checked again")
	}

	// return: comment, reopen for the same bot, schedule a new generation,
	// and the third return becomes ask.
	r, err := a.Board.Put(board.Card{ID: "ret", Title: "退回", Assignee: "code", Home: a.Identity.ID, Origin: "me", State: board.Queued, Checker: "index"})
	if err != nil {
		t.Fatal(err)
	}
	a.deliverCard(ctx, r)
	checkPendingCard(t, a, db, r.ID)
	out, err = a.CheckCard(ctx, r.ID, "index", "return", "")
	if err == nil {
		t.Fatal("empty return note accepted")
	}
	first, err := a.CheckCard(ctx, r.ID, "index", "return", "第一次改")
	if err != nil {
		t.Fatal(err)
	}
	if first.State != board.Queued || first.Review || first.Delivered || first.ScheduleGeneration != 1 || len(first.Comments) != 1 || first.Comments[0].Text != "第一次改" || first.Checks[0].Verdict != board.CheckReturn {
		t.Fatalf("first return: %+v", first)
	}
	if _, ok := db.Get(cardJob(first)); !ok {
		t.Fatal("returned card was not scheduled again")
	}
	for i, note := range []string{"第二次改", "第三次改"} {
		checkPendingCard(t, a, db, r.ID)
		out, err = a.CheckCard(ctx, r.ID, "index", "return", note)
		if err != nil {
			t.Fatal(i, err)
		}
		if i == 0 {
			if out.State != board.Queued || len(out.Checks) != 2 || out.Checks[1].Verdict != board.CheckReturn {
				t.Fatalf("second return: %+v", out)
			}
			continue
		}
		if out.State != board.Waiting || out.Review || out.Question != note || len(out.Checks) != 3 || out.Checks[2].Verdict != board.CheckAsk {
			t.Fatalf("third return should be ask: %+v", out)
		}
		if len(out.Comments) != 2 {
			t.Fatalf("third return added a return comment: %+v", out.Comments)
		}
	}
	a.cancelCardJob(cardJob(out))

	// ask: waits on owner, clears review, and notifies.
	k, err := a.Board.Put(board.Card{ID: "ask", Title: "问", Assignee: "code", Home: a.Identity.ID, Origin: "me", State: board.Queued, Checker: "index"})
	if err != nil {
		t.Fatal(err)
	}
	a.deliverCard(ctx, k)
	checkPendingCard(t, a, db, k.ID)
	before = len(a.RecentAlerts())
	out, err = a.CheckCard(ctx, k.ID, "index", "ask", "请我看一下")
	if err != nil {
		t.Fatal(err)
	}
	if out.State != board.Waiting || out.Review || out.Question != "请我看一下" || out.Checks[0].Verdict != board.CheckAsk {
		t.Fatalf("ask result: %+v", out)
	}
	if len(a.RecentAlerts()) != before+1 || a.RecentAlerts()[0].Kind != mesh.AlertQuestion {
		t.Fatalf("ask did not notify owner: %+v", a.RecentAlerts())
	}
}

func TestCheckCardOwnerWins(t *testing.T) {
	a, db := scheduledApp(t, t.TempDir())
	defer a.Close()
	ctx := t.Context()
	for _, action := range []string{"cancel", "done", "answer"} {
		c, err := a.Board.Put(board.Card{ID: action, Title: action, Assignee: "code", Home: a.Identity.ID, Origin: "me", State: board.Queued, Checker: "index"})
		if err != nil {
			t.Fatal(err)
		}
		a.deliverCard(ctx, c)
		checkPendingCard(t, a, db, c.ID)
		req := mesh.CardUpdateRequest{ID: c.ID, Action: action}
		if action == "answer" {
			req.Text = "还是我来"
		}
		out, err := a.applyCardAction(ctx, req)
		if err != nil {
			t.Fatal(action, err)
		}
		switch action {
		case "cancel":
			if out.State != board.Cancelled || out.Review {
				t.Fatalf("owner cancel: %+v", out)
			}
		case "done":
			if out.State != board.Done || out.Review {
				t.Fatalf("owner done: %+v", out)
			}
		case "answer":
			if out.State != board.Queued || out.Review || len(out.Answers) != 1 || out.Delivered {
				t.Fatalf("owner answer: %+v", out)
			}
		}
		if _, err := a.CheckCard(ctx, c.ID, "index", "pass", ""); err == nil {
			t.Fatalf("checker accepted after owner %s", action)
		}
	}
}

func TestCheckTimeoutSurvivesRestart(t *testing.T) {
	root := t.TempDir()
	now := time.Now().UTC()
	clock := func() time.Time { return now }
	a, err := New(Config{DataDir: root, Secrets: credentials.FileSecrets{Dir: root}, MeshListenAddr: "-", Clock: clock})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.Board.Put(board.Card{ID: "slow", Title: "待验收", Assignee: "code", Home: a.Identity.ID, Origin: "me",
		State: board.Running, Delivered: true, Checker: "index", Runs: []board.Run{{Device: a.Identity.Device, Started: now}}}); err != nil {
		t.Fatal(err)
	}
	if _, err := a.cardsUpdate(t.Context(), sidecar.CardUpdate{ID: "slow", State: board.Done, Note: "好了"}); err != nil {
		t.Fatal(err)
	}
	c, _ := a.boardFor("code").Get("slow")
	if !c.AwaitingCheck() {
		t.Fatalf("not pending before restart: %+v", c)
	}
	a.Close()
	a, err = New(Config{DataDir: root, Secrets: credentials.FileSecrets{Dir: root}, MeshListenAddr: "-", Clock: clock})
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	db, err := a.Scheduler()
	if err != nil {
		t.Fatal(err)
	}
	c, _ = a.boardFor("code").Get("slow")
	if !c.AwaitingCheck() {
		t.Fatalf("pending state lost on restart: %+v", c)
	}
	a.maintainSchedule(db)
	if c, _ = a.boardFor("code").Get("slow"); !c.AwaitingCheck() {
		t.Fatal("timed out too early")
	}
	now = now.Add(31 * time.Minute)
	a.maintainSchedule(db)
	c, _ = a.boardFor("code").Get("slow")
	if c.State != board.Waiting || c.Review || c.Question != checkTimeoutQuestion || len(c.Checks) == 0 || c.Checks[len(c.Checks)-1].Verdict != board.CheckAsk {
		t.Fatalf("timeout not ask: %+v", c)
	}
	if _, err := a.CheckCard(t.Context(), "slow", "index", "pass", ""); err == nil {
		t.Fatal("timed out card still checkable")
	}
	done, err := a.applyCardAction(t.Context(), mesh.CardUpdateRequest{ID: "slow", Action: "done"})
	if err != nil || done.State != board.Done || done.Review || done.CheckAt != nil {
		t.Fatalf("owner could not finish timed out card: %+v %v", done, err)
	}
}

func TestPendingCheckDoesNotWaitOnOwnerAndReviewUnchanged(t *testing.T) {
	a, _ := scheduledApp(t, t.TempDir())
	defer a.Close()
	ctx := t.Context()
	// Checker card done report waits under way, tells no one, says nothing
	// about organisation review, and sends no waiting panel row to phones.
	c, err := a.Board.Put(board.Card{ID: "check", Title: "验收中", Assignee: "code", Home: a.Identity.ID, Origin: "me", State: board.Running, Checker: "index", Delivered: true})
	if err != nil {
		t.Fatal(err)
	}
	before := len(a.RecentAlerts())
	if _, err := a.cardsUpdate(ctx, sidecar.CardUpdate{ID: c.ID, State: board.Done, Note: "成果", Deliverable: json.RawMessage(`{"kind":"text","text":"成果"}`)}); err != nil {
		t.Fatal(err)
	}
	got, _ := a.boardFor("code").Get(c.ID)
	if got.State != board.Waiting || !got.Review || got.Column() != board.ColDoing || got.Note != "成果" || got.Deliverable == nil {
		t.Fatalf("pending check card: %+v", got)
	}
	if len(a.RecentAlerts()) != before {
		t.Fatalf("pending check alerted owner: %+v", a.RecentAlerts())
	}
	conv, _ := a.BotConversation("", "code")
	if len(conv.Messages) != 0 {
		t.Fatalf("checker card spoke organisation review: %+v", conv.Messages)
	}
	snap, err := a.BuildSnapshot(mesh.RoleFull)
	if err != nil {
		t.Fatal(err)
	}
	if len(snap.TaskAlerts) != 0 {
		t.Fatalf("snapshot carries pending alert: %+v", snap.TaskAlerts)
	}
	for _, p := range snap.PanelTasks {
		if p.ID == c.ID {
			t.Fatalf("pending check reached phone panel: %+v", p)
		}
	}
	found := false
	for _, sc := range snap.Cards {
		if sc.ID == c.ID && sc.State == board.Waiting && sc.Review {
			found = true
		}
	}
	if !found {
		t.Fatal("snapshot lost pending check state")
	}
	for _, p := range a.boardPanelTasks() {
		if p.ID == c.ID && p.State == board.Waiting {
			t.Fatalf("internal panel row waits on owner: %+v", p)
		}
	}

	// A card without a checker still reports Done as before.
	plain, err := a.Board.Put(board.Card{ID: "plain", Title: "普通", Assignee: "code", Home: a.Identity.ID, Origin: "me", State: board.Running, Delivered: true})
	if err != nil {
		t.Fatal(err)
	}
	plainOut, err := a.cardsUpdate(ctx, sidecar.CardUpdate{ID: plain.ID, State: board.Done, Deliverable: json.RawMessage(`{"kind":"text","text":"好了"}`)})
	if err != nil {
		t.Fatal(err)
	}
	if pc := plainOut.(board.Card); pc.State != board.Done || pc.Review {
		t.Fatalf("plain card changed: %+v", pc)
	}

	// An organisation Issue keeps its review path and wording.
	issue, err := a.Board.Put(board.Card{ID: "issue", Title: "Issue", Assignee: "code", Home: a.Identity.ID, Origin: "me", State: board.Running, Delivered: true,
		Project: &board.Project{ProjectID: "p", IssueID: "i", Repo: "o/r"}})
	if err != nil {
		t.Fatal(err)
	}
	yes := true
	out, err := a.cardsUpdate(ctx, sidecar.CardUpdate{ID: issue.ID, State: board.Waiting, Review: &yes})
	if err != nil {
		t.Fatal(err)
	}
	if ic := out.(board.Card); ic.State != board.Waiting || !ic.Review {
		t.Fatalf("organisation review changed: %+v", ic)
	}
	conv, _ = a.BotConversation("", "code")
	if len(conv.Messages) == 0 || !strings.Contains(conv.Messages[len(conv.Messages)-1].Text, "等组织评审") {
		t.Fatalf("organisation review wording lost: %+v", conv.Messages)
	}
}

func TestDependencyFailedOwnerContinues(t *testing.T) {
	a, db := scheduledApp(t, t.TempDir())
	defer a.Close()
	ctx := t.Context()
	put := func(id string) board.Card {
		c, err := a.Board.Put(board.Card{ID: id, Title: id, Assignee: "code", Home: a.Identity.ID, Origin: "me", State: board.Queued})
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	waitDue := func(c board.Card) {
		t.Helper()
		eventually(t, "continued card scheduled", func() bool {
			now, err := a.homeCardGet(c.ID)
			if err != nil {
				return false
			}
			_, ok := db.Get(cardJob(now))
			return ok
		})
	}

	// Answer on a card stopped by a failed dependency removes the bad
	// dependency, queues it and schedules it; the answer stays for the bot.
	dep := put("dep")
	child, err := a.CreateCard(ctx, CardInput{Title: "后置", Assignee: "code", Needs: []string{dep.ID}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.cardsUpdate(ctx, sidecar.CardUpdate{ID: dep.ID, State: board.Failed}); err != nil {
		t.Fatal(err)
	}
	if got, _ := a.homeCardGet(child.ID); got.State != board.Waiting || got.Question == "" {
		t.Fatalf("not stopped on failed dependency: %+v", got)
	}
	out, err := a.applyCardAction(ctx, mesh.CardUpdateRequest{ID: child.ID, Action: "answer", Text: "继续做"})
	if err != nil {
		t.Fatal(err)
	}
	if out.State != board.Queued || len(out.Needs) != 0 || out.Question != "" || len(out.Answers) != 1 || out.Answers[0].Text != "继续做" {
		t.Fatalf("answer did not continue: %+v", out)
	}
	if body := out.Assignment().Body; !strings.Contains(body, "回答\n继续做") {
		t.Fatalf("answer missing from assignment: %s", body)
	}
	waitDue(out)

	// One bad and one unfinished dependency: the bad one goes, the card
	// still waits for the unfinished one.
	bad, pending := put("bad2"), put("pending")
	child2, err := a.CreateCard(ctx, CardInput{Title: "后置2", Assignee: "code", Needs: []string{bad.ID, pending.ID}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.cardsUpdate(ctx, sidecar.CardUpdate{ID: bad.ID, State: board.Cancelled}); err != nil {
		t.Fatal(err)
	}
	out, err = a.applyCardAction(ctx, mesh.CardUpdateRequest{ID: child2.ID, Action: "answer", Text: "先等它"})
	if err != nil {
		t.Fatal(err)
	}
	if out.State != board.Queued || len(out.Needs) != 1 || out.Needs[0] != pending.ID {
		t.Fatalf("answer dropped unfinished dependency: %+v", out)
	}
	eventually(t, "still waiting note", func() bool {
		c, _ := a.homeCardGet(child2.ID)
		return c.State == board.Queued && strings.Contains(c.Note, pending.ID)
	})
	if now, _ := a.homeCardGet(child2.ID); func() bool { _, ok := db.Get(cardJob(now)); return ok }() {
		t.Fatal("scheduled before unfinished dependency")
	}
	if _, err := a.cardsUpdate(ctx, sidecar.CardUpdate{ID: pending.ID, State: board.Done}); err != nil {
		t.Fatal(err)
	}
	waitDue(child2)

	// Retry continues the same way.
	depR := put("depR")
	childR, err := a.CreateCard(ctx, CardInput{Title: "重试", Assignee: "code", Needs: []string{depR.ID}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.cardsUpdate(ctx, sidecar.CardUpdate{ID: depR.ID, State: board.Failed}); err != nil {
		t.Fatal(err)
	}
	out, err = a.applyCardAction(ctx, mesh.CardUpdateRequest{ID: childR.ID, Action: "retry"})
	if err != nil || out.State != board.Queued || len(out.Needs) != 0 {
		t.Fatalf("retry did not continue: %+v %v", out, err)
	}
	waitDue(out)

	// Cancelled and deleted dependencies also clear on answer.
	for _, action := range []string{"cancel", "delete"} {
		depC := put("dep-" + action)
		childC, err := a.CreateCard(ctx, CardInput{Title: "后置-" + action, Assignee: "code", Needs: []string{depC.ID}})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := a.applyCardAction(ctx, mesh.CardUpdateRequest{ID: depC.ID, Action: action}); err != nil {
			t.Fatal(err)
		}
		if got, _ := a.homeCardGet(childC.ID); got.State != board.Waiting || got.Question == "" {
			t.Fatalf("%s dependency did not stop child: %+v", action, got)
		}
		out, err = a.applyCardAction(ctx, mesh.CardUpdateRequest{ID: childC.ID, Action: "answer", Text: "继续"})
		if err != nil || out.State != board.Queued || len(out.Needs) != 0 {
			t.Fatalf("answer after %s dependency: %+v %v", action, out, err)
		}
		waitDue(out)
	}
}

func TestDependencyContinueAfterRestartAndRecovery(t *testing.T) {
	root := t.TempDir()
	a, err := New(Config{DataDir: root, Secrets: credentials.FileSecrets{Dir: root}, MeshListenAddr: "-"})
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	if _, err := a.Board.Put(board.Card{ID: "dep", Title: "前置", Assignee: "code", Home: a.Identity.ID, Origin: "me", State: board.Queued}); err != nil {
		t.Fatal(err)
	}
	child, err := a.CreateCard(ctx, CardInput{Title: "后置", Assignee: "code", Needs: []string{"dep"}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.cardsUpdate(ctx, sidecar.CardUpdate{ID: "dep", State: board.Failed}); err != nil {
		t.Fatal(err)
	}
	a.Close()

	// Restart still knows the card waits on the bad dependency, and the
	// owner's answer continues it.
	a, err = New(Config{DataDir: root, Secrets: credentials.FileSecrets{Dir: root}, MeshListenAddr: "-"})
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	db, err := a.Scheduler()
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := a.homeCardGet(child.ID); got.State != board.Waiting || got.Question == "" {
		t.Fatalf("state lost on restart: %+v", got)
	}
	out, err := a.applyCardAction(ctx, mesh.CardUpdateRequest{ID: child.ID, Action: "answer", Text: "重启后继续"})
	if err != nil || out.State != board.Queued || len(out.Needs) != 0 {
		t.Fatalf("restart answer: %+v %v", out, err)
	}
	eventually(t, "restarted answer schedules card", func() bool {
		_, ok := db.Get(cardJob(out))
		return ok
	})

	// A failed dependency that later reports done lets a waiting card move
	// on automatically (and waits on any other unfinished dependency).
	depA, _ := a.Board.Put(board.Card{ID: "depA", Title: "A", Assignee: "code", Home: a.Identity.ID, Origin: "me", State: board.Queued})
	depB, _ := a.Board.Put(board.Card{ID: "depB", Title: "B", Assignee: "code", Home: a.Identity.ID, Origin: "me", State: board.Queued})
	child2, err := a.CreateCard(ctx, CardInput{Title: "后置2", Assignee: "code", Needs: []string{depA.ID, depB.ID}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.cardsUpdate(ctx, sidecar.CardUpdate{ID: depA.ID, State: board.Failed}); err != nil {
		t.Fatal(err)
	}
	if got, _ := a.homeCardGet(child2.ID); got.State != board.Waiting {
		t.Fatalf("not waiting: %+v", got)
	}
	if _, err := a.cardsUpdate(ctx, sidecar.CardUpdate{ID: depA.ID, State: board.Done}); err != nil {
		t.Fatal(err)
	}
	got, _ := a.homeCardGet(child2.ID)
	if got.State != board.Queued || got.Question != "" || !strings.Contains(got.Note, depB.ID) {
		t.Fatalf("recovered dependency should wait on remaining one: %+v", got)
	}
	if _, ok := db.Get(cardJob(child2)); ok {
		t.Fatal("scheduled while other dependency unfinished")
	}
	if _, err := a.cardsUpdate(ctx, sidecar.CardUpdate{ID: depB.ID, State: board.Done}); err != nil {
		t.Fatal(err)
	}
	eventually(t, "recovered card scheduled", func() bool {
		_, ok := db.Get(cardJob(child2))
		return ok
	})

	// A single failed dependency reporting done also resumes the card.
	depC, _ := a.Board.Put(board.Card{ID: "depC", Title: "C", Assignee: "code", Home: a.Identity.ID, Origin: "me", State: board.Queued})
	child3, err := a.CreateCard(ctx, CardInput{Title: "后置3", Assignee: "code", Needs: []string{depC.ID}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.cardsUpdate(ctx, sidecar.CardUpdate{ID: depC.ID, State: board.Failed}); err != nil {
		t.Fatal(err)
	}
	if _, err := a.cardsUpdate(ctx, sidecar.CardUpdate{ID: depC.ID, State: board.Done}); err != nil {
		t.Fatal(err)
	}
	eventually(t, "recovered single dependency scheduled", func() bool {
		_, ok := db.Get(cardJob(child3))
		return ok
	})
}

func TestOwnerDoneRestricted(t *testing.T) {
	a, _ := scheduledApp(t, t.TempDir())
	defer a.Close()
	ctx := t.Context()
	cases := map[string]board.Card{
		"running":   {ID: "running", Title: "跑着", Assignee: "code", Home: a.Identity.ID, Origin: "me", State: board.Running, Checker: "index"},
		"proposed":  {ID: "proposed", Title: "提议", Assignee: "code", Home: a.Identity.ID, Origin: "me", State: board.Proposed, Checker: "index"},
		"noChecker": {ID: "noChecker", Title: "没验收", Assignee: "code", Home: a.Identity.ID, Origin: "me", State: board.Waiting},
		"issue": {ID: "issue", Title: "Issue", Assignee: "code", Home: a.Identity.ID, Origin: "me", State: board.Waiting, Checker: "index",
			Project: &board.Project{ProjectID: "p", IssueID: "i", Repo: "o/r"}},
	}
	for name, c := range cases {
		if _, err := a.Board.Put(c); err != nil {
			t.Fatal(err)
		}
		before, _ := a.Board.Get(c.ID)
		if _, err := a.applyCardAction(ctx, mesh.CardUpdateRequest{ID: c.ID, Action: "done"}); err == nil {
			t.Fatalf("%s card accepted owner done", name)
		}
		after, _ := a.Board.Get(c.ID)
		if after.State != before.State || after.Review != before.Review || after.Question != before.Question || !after.UpdatedAt.Equal(before.UpdatedAt) {
			t.Fatalf("%s card changed on refused done: %+v -> %+v", name, before, after)
		}
		if _, err := a.applyCardAction(ctx, mesh.CardUpdateRequest{ID: c.ID, Action: "complete"}); err == nil {
			t.Fatalf("%s card accepted complete alias", name)
		}
	}
}

func TestDependencyAnswerReachesBrain(t *testing.T) {
	logPath := filepath.Join(t.TempDir(), "brain.log")
	a, _ := scheduledApp(t, t.TempDir())
	defer a.Close()
	if err := a.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	a.Sidecars.Env = append(a.Sidecars.Env, "ALCOVE_FAKE_BRAIN="+logPath, "GORACE=atexit_sleep_ms=0")
	if err := a.Sidecars.Start(t.Context(), sidecar.Spec{Name: "@test/brain", Version: "1.0.0", Exe: os.Args[0], Dir: t.TempDir(), Caps: []string{"bots"}}); err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	// Already with its bot: the pump must not hand it to the fake brain,
	// whose lease the report below does not carry.
	if _, err := a.Board.Put(board.Card{ID: "dep", Title: "前置", Assignee: "code", Home: a.Identity.ID, Origin: "me", State: board.Running, Delivered: true}); err != nil {
		t.Fatal(err)
	}
	child, err := a.CreateCard(ctx, CardInput{Title: "后置", Assignee: "code", Needs: []string{"dep"}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.cardsUpdate(ctx, sidecar.CardUpdate{ID: "dep", State: board.Failed}); err != nil {
		t.Fatal(err)
	}
	if _, err := a.applyCardAction(ctx, mesh.CardUpdateRequest{ID: child.ID, Action: "answer", Text: "继续，用这个结论"}); err != nil {
		t.Fatal(err)
	}
	eventually(t, "brain receives the card with the answer", func() bool {
		b, _ := os.ReadFile(logPath)
		text := string(b)
		return strings.Contains(text, "body "+child.ID) && strings.Contains(text, "继续，用这个结论")
	})
	eventually(t, "answered card finishes", func() bool {
		c, _ := a.homeCardGet(child.ID)
		return c.State == board.Done
	})
}

func TestCheckTimeoutCommentDoesNotReset(t *testing.T) {
	root := t.TempDir()
	now := time.Now().UTC().Add(-time.Hour)
	clock := func() time.Time { return now }
	a, err := New(Config{DataDir: root, Secrets: credentials.FileSecrets{Dir: root}, MeshListenAddr: "-", Clock: clock})
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	if _, err := a.Board.Put(board.Card{ID: "slow", Title: "待验收", Assignee: "code", Home: a.Identity.ID, Origin: "me",
		State: board.Running, Delivered: true, Checker: "index", Runs: []board.Run{{Device: a.Identity.Device, Started: now}}}); err != nil {
		t.Fatal(err)
	}
	if _, err := a.cardsUpdate(t.Context(), sidecar.CardUpdate{ID: "slow", State: board.Done, Note: "好了"}); err != nil {
		t.Fatal(err)
	}
	c, _ := a.boardFor("code").Get("slow")
	if !c.AwaitingCheck() || (c.CheckAt == nil || c.CheckAt.IsZero()) {
		t.Fatalf("pending check time missing: %+v", c)
	}
	now = now.Add(20 * time.Minute)
	if _, err := a.applyCardAction(t.Context(), mesh.CardUpdateRequest{ID: "slow", Action: "comment", AnswerID: "c-1", Text: "中途评论"}); err != nil {
		t.Fatal(err)
	}
	now = now.Add(11 * time.Minute)
	db, err := a.Scheduler()
	if err != nil {
		t.Fatal(err)
	}
	a.maintainSchedule(db)
	c, _ = a.boardFor("code").Get("slow")
	if c.State != board.Waiting || c.Review || c.Question != checkTimeoutQuestion || !(c.CheckAt == nil || c.CheckAt.IsZero()) {
		t.Fatalf("comment reset or skipped timeout: %+v", c)
	}
}

func TestAnswerGivenDuringDispatchStaysUndelivered(t *testing.T) {
	sent := board.Card{Answers: []board.Answer{{ID: "a1"}}}
	now := board.Card{Answers: []board.Answer{{ID: "a1"}, {ID: "a2"}}}
	markAnswersCarried(&now, sent)
	if !now.Answers[0].Delivered || now.Answers[1].Delivered {
		t.Fatalf("answers after dispatch: %+v", now.Answers)
	}
}
