package app

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/board"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/bots"
	"github.com/yiyiSmallti/precinct-alcove/internal/mesh"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/sidecar"
)

func (r *orchRig) card(id string) board.Card {
	r.t.Helper()
	c, err := r.a.Board.Get(id)
	if err != nil {
		r.t.Fatalf("card %s: %v", id, err)
	}
	return c
}

func (r *orchRig) orchCards() (ids []string) {
	r.t.Helper()
	list, err := r.a.Board.List()
	if err != nil {
		r.t.Fatal(err)
	}
	for _, c := range list {
		if isOrchestrationCard(c) {
			ids = append(ids, c.ID)
		}
	}
	slices.Sort(ids)
	return ids
}

// A run becomes a parent card, its tasks child cards with Needs from their
// dependencies, a gate a question on the task, and a dispatch a run.
func TestOrchestrationCardsMirrorState(t *testing.T) {
	r := newOrchRig(t)
	lead := r.coordinator()
	created := r.ok(lead, "orchestration run-create", "objective", "发版")["run"].(map[string]any)
	if _, ok := created["cards"]; ok {
		t.Fatal("the command output grew a cards field:", created)
	}
	run := at(created, "id").(string)
	a := at(r.ok(lead, "orchestration task-create", "spec", "写代码"), "task", "id").(string)
	b := at(r.ok(lead, "orchestration task-create", "spec", "写测试", "deps", a), "task", "id").(string)

	runCard := r.card(run)
	if !isOrchestrationCard(runCard) || runCard.State != board.Running || runCard.ParentID != "" || runCard.Checker != "" || runCard.Delivered {
		t.Fatalf("run card = %+v", runCard)
	}
	if runCard.Assignee != "" || runCard.Home != r.a.Identity.ID || runCard.WorkspaceID == "" || !strings.Contains(runCard.Body, "发版") {
		t.Fatalf("run card = %+v", runCard)
	}
	cardA, cardB := r.card(a), r.card(b)
	if cardA.ParentID != run || len(cardA.Needs) != 0 || cardA.State != board.Queued || !strings.Contains(cardA.Body, "写代码") {
		t.Fatalf("task a card = %+v", cardA)
	}
	if cardB.ParentID != run || !slices.Equal(cardB.Needs, []string{a}) || cardB.State != board.Queued {
		t.Fatalf("task b card = %+v", cardB)
	}
	want := []string{run, a, b}
	slices.Sort(want)
	if got := r.orchCards(); !slices.Equal(got, want) {
		t.Fatalf("cards = %v, want %v", got, want)
	}

	r.ok(lead, "orchestration gate-create", "task", a, "question", "用哪个库？", "options", "甲,乙")
	cardA = r.card(a)
	if cardA.State != board.Waiting || cardA.Question != "用哪个库？" || len(cardA.Answers) != 0 {
		t.Fatalf("gated task card = %+v", cardA)
	}
	if got := r.orchCards(); len(got) != 3 {
		t.Fatalf("a gate made a card of its own: %v", got)
	}
	if _, err := r.a.CardAction(context.Background(), mesh.CardUpdateRequest{ID: a, Action: "answer", Text: "乙"}); err != nil {
		t.Fatal(err)
	}
	if got := r.statusOf(lead, a); got != statusReady {
		t.Fatalf("status after card answer = %s", got)
	}
	if cardA = r.card(a); cardA.State != board.Queued || cardA.Question != "" || len(cardA.Answers) != 1 || cardA.Answers[0].Text != "乙" {
		t.Fatalf("answered task card = %+v", cardA)
	}
	if n := len(r.ok(lead, "orchestration gate-list")["gates"].([]any)); n != 0 {
		t.Fatalf("%d gates still open", n)
	}

	d := r.start(lead, "task", a)
	sid := d["session"].(string)
	r.eventually("the worker starts", func() bool { r.step(); return len(r.term.get(sid).sent) == 1 })
	if cardA = r.card(a); cardA.State != board.Running || len(cardA.Runs) != 1 || !cardA.Runs[0].Ended.IsZero() {
		t.Fatalf("running task card = %+v", cardA)
	}
	r.ok(sid, "orchestration send", "type", "worker_done", "outcome", "succeeded", "subject", "代码好了", "body", "改完了")
	r.step()
	if cardA = r.card(a); cardA.State != board.Done || len(cardA.Runs) != 1 || cardA.Runs[0].Ended.IsZero() || !strings.Contains(cardA.Runs[0].Result, "改完了") {
		t.Fatalf("done task card = %+v", cardA)
	}
	if cardB = r.card(b); cardB.State != board.Queued || !slices.Equal(cardB.Needs, []string{a}) {
		t.Fatalf("next task card = %+v", cardB)
	}
}

// A worker's ask is a card question too, and answering the card sends the
// worker the same reply the command does.
func TestOrchestrationCardAnswersWorkerAsk(t *testing.T) {
	r := newOrchRig(t)
	lead := r.coordinator()
	r.ok(lead, "orchestration run-create", "objective", "问")
	task := at(r.ok(lead, "orchestration task-create", "spec", "改"), "task", "id").(string)
	d := r.start(lead, "task", task)
	sid := d["session"].(string)
	r.ok(sid, "orchestration ask", "question", "要兼容旧版吗？")
	r.step()
	if c := r.card(task); c.Question != "要兼容旧版吗？" {
		t.Fatalf("asked task card = %+v", c)
	}
	if _, err := r.a.CardAction(context.Background(), mesh.CardUpdateRequest{ID: task, Action: "answer", Text: "要"}); err != nil {
		t.Fatal(err)
	}
	if text := r.ok(sid, "orchestration check")["text"].(string); !strings.Contains(text, "要") {
		t.Fatal("worker did not get the card's answer:", text)
	}
	if c := r.card(task); c.Question != "" || len(c.Answers) == 0 || c.Answers[len(c.Answers)-1].Text != "要" {
		t.Fatalf("answered task card = %+v", c)
	}
}

// Cancelling the parent card closes the whole orchestration and stops its
// worker; cancelling a task card stops just that task's dispatch.
func TestOrchestrationCardCancel(t *testing.T) {
	r := newOrchRig(t)
	lead := r.coordinator()
	run := at(r.ok(lead, "orchestration run-create", "objective", "停"), "run", "id").(string)
	one := at(r.ok(lead, "orchestration task-create", "spec", "一"), "task", "id").(string)
	two := at(r.ok(lead, "orchestration task-create", "spec", "二"), "task", "id").(string)
	d := r.start(lead, "task", one)
	sid := d["session"].(string)
	r.eventually("the worker starts", func() bool { r.step(); return len(r.term.get(sid).sent) == 1 })

	if _, err := r.a.CardAction(context.Background(), mesh.CardUpdateRequest{ID: one, Action: "cancel"}); err != nil {
		t.Fatal(err)
	}
	r.eventually("the task's worker stops", func() bool { return r.term.get(sid).status == "exited" })
	if got := r.statusOf(lead, one); got != statusReady {
		t.Fatalf("task after card cancel = %s", got)
	}
	if got := at(r.ok(lead, "orchestration run-list")["runs"].([]any)[0].(map[string]any), "state"); got != "open" {
		t.Fatalf("run closed by a task cancel: %v", got)
	}

	d = r.start(lead, "task", one)
	sid = d["session"].(string)
	r.eventually("a worker starts again", func() bool { r.step(); return len(r.term.get(sid).sent) == 1 })
	if _, err := r.a.CardAction(context.Background(), mesh.CardUpdateRequest{ID: run, Action: "cancel"}); err != nil {
		t.Fatal(err)
	}
	r.eventually("the worker stops with the run", func() bool { return r.term.get(sid).status == "exited" })
	if got := at(r.ok(lead, "orchestration run-list", "all", "true")["runs"].([]any)[0].(map[string]any), "state"); got != "closed" {
		t.Fatalf("run after parent cancel = %v", got)
	}
	if c := r.card(run); c.State != board.Cancelled {
		t.Fatalf("parent card = %+v", c)
	}
	for _, id := range []string{one, two} {
		if c := r.card(id); c.State != board.Cancelled {
			t.Fatalf("task card %s = %+v", id, c)
		}
	}
}

// Orchestration cards are never given to a bot's brain, never checked,
// and repeated refresh or a restart makes no extra cards.
func TestOrchestrationCardsAreNotDispatchedOrDuplicated(t *testing.T) {
	r := newOrchRig(t)
	lead := r.coordinator()
	r.ok(lead, "orchestration run-create", "objective", "幂等")
	task := at(r.ok(lead, "orchestration task-create", "spec", "干活"), "task", "id").(string)
	before := r.orchCards()
	if len(before) != 2 {
		t.Fatalf("cards = %v", before)
	}
	// Repeated refreshes and the startup reconciliation leave no card job
	// and add no cards.
	for range 5 {
		r.a.refreshOrchestration()
	}
	db, err := r.a.Scheduler()
	if err != nil {
		t.Fatal(err)
	}
	r.a.restoreSchedule(db)
	c := r.card(task)
	r.a.deliverCard(context.Background(), c)
	r.step()
	if got := r.orchCards(); !slices.Equal(got, before) {
		t.Fatalf("cards after refresh = %v, want %v", got, before)
	}
	if jobs := db.List(cardKind); len(jobs) != 0 {
		t.Fatalf("orchestration cards became bot jobs: %+v", jobs)
	}
	if _, ok := db.Get(cardJob(c)); ok {
		t.Fatal("a card job exists")
	}
	if r.a.cardStalled(c) {
		t.Fatal("an orchestration card looked stalled")
	}
	if c.Checker != "" {
		t.Fatal("an orchestration card has a checker:", c.Checker)
	}
	if _, err := r.a.CheckCard(context.Background(), task, "index", board.CheckPass, ""); err == nil {
		t.Fatal("an orchestration card was accepted")
	}
	if _, err := r.a.cardsUpdate(context.Background(), sidecarCardUpdate(task, board.Running)); err == nil {
		t.Fatal("a sidecar moved an orchestration card")
	}

	r.a.Close()
	r.open()
	r.step()
	if got := r.orchCards(); !slices.Equal(got, before) {
		t.Fatalf("cards after restart = %v, want %v", got, before)
	}
}

// Finished cards stay for orchShown and are then taken off the board; once
// gone they do not come back on the next refresh.
func TestOrchestrationCardsExpire(t *testing.T) {
	r := newOrchRig(t)
	lead := r.coordinator()
	run := at(r.ok(lead, "orchestration run-create", "objective", "收起"), "run", "id").(string)
	task := at(r.ok(lead, "orchestration task-create", "spec", "做完"), "task", "id").(string)
	r.ok(lead, "orchestration task-update", "task", task, "status", "completed")
	r.step()
	if got := r.orchCards(); len(got) != 2 {
		t.Fatalf("cards before expiry = %v", got)
	}
	if c := r.card(run); c.State != board.Done {
		t.Fatalf("finished run card = %+v", c)
	}
	r.later(orchShown + time.Second)
	for _, id := range []string{run, task} {
		if _, err := r.a.Board.Get(id); !errors.Is(err, board.ErrNotFound) {
			t.Fatalf("card %s is still there after orchShown: %v", id, err)
		}
	}
	r.step()
	if got := r.orchCards(); len(got) != 0 {
		t.Fatalf("expired cards came back: %v", got)
	}
}

// A run recorded before cards existed keeps the old read-only rows until
// it ends and never makes a card.
func TestLegacyOrchestrationStaysRows(t *testing.T) {
	r := newOrchRig(t)
	lead := r.coordinator()
	db, err := r.a.Scheduler()
	if err != nil {
		t.Fatal(err)
	}
	run := requestID("run_", "old")
	if _, err := record(db, orchRunKind, run, run, orchRun{ID: run, Objective: "旧运行", Workspace: r.w.ID}); err != nil {
		t.Fatal(err)
	}
	task := at(r.ok(lead, "orchestration task-create", "run", run, "spec", "旧任务"), "task", "id").(string)
	r.step()
	if got := r.orchCards(); len(got) != 0 {
		t.Fatalf("a legacy run made cards: %v", got)
	}
	found := false
	for _, row := range r.a.PanelTasks() {
		if row.ID == task && row.Plugin == OrchestrationPlugin {
			found = true
		}
	}
	if !found {
		t.Fatal("the legacy task row is not on the panel")
	}
	if _, err := record(db, orchRunKind, run, run, orchRun{ID: run, Objective: "旧运行", Workspace: r.w.ID}); err == nil {
		// The same record again is harmless; closing ends the old rows.
	}
	r.ok(lead, "orchestration run-close", "run", run, "yes", "true")
	r.step()
	for _, row := range r.a.PanelTasks() {
		if row.ID == run || row.ID == task {
			t.Fatalf("legacy run row outlived its close: %+v", row)
		}
	}
	if got := r.orchCards(); len(got) != 0 {
		t.Fatalf("a legacy run made cards after close: %v", got)
	}
}

// Test-only helper for a sidecar cards.update payload.
func sidecarCardUpdate(id, state string) (u sidecar.CardUpdate) {
	u.ID, u.State = id, state
	return u
}

// Orchestration cards belong to nobody's bot: contacts, busy counts, card
// lists and mail contacts leave them out, and the board names them 编排.
func TestOrchestrationCardsAreNotAnyBotsWork(t *testing.T) {
	r := newOrchRig(t)
	lead := r.coordinator()
	run := at(r.ok(lead, "orchestration run-create", "objective", "不是 Index 的活"), "run", "id").(string)
	task := at(r.ok(lead, "orchestration task-create", "spec", "写代码"), "task", "id").(string)
	for _, id := range []string{run, task} {
		c := r.card(id)
		if c.Assignee != "" {
			t.Fatalf("card %s has assignee %q", id, c.Assignee)
		}
	}
	found := false
	for _, it := range r.a.BoardView() {
		if it.ID == run || it.ID == task {
			if it.AssigneeName != "编排" || !it.ReadOnly {
				t.Fatalf("board item = %+v", it)
			}
			found = true
		}
	}
	if !found {
		t.Fatal("orchestration cards are not on the board view")
	}
	for _, ct := range r.a.Contacts() {
		if ct.ID == bots.IndexID && ct.Busy != 0 {
			t.Fatalf("Index is busy with orchestration: %+v", ct)
		}
	}
	for _, s := range r.a.localSummaries() {
		if s.ID == bots.IndexID && s.Busy != 0 {
			t.Fatalf("Index's summary is busy with orchestration: %+v", s)
		}
	}
	svc := botsService{a: r.a}
	for _, assignee := range []string{"", bots.IndexID} {
		out, err := svc.ListCards(context.Background(), assignee)
		if err != nil {
			t.Fatal(err)
		}
		for _, c := range out.([]board.Card) {
			if isOrchestrationCard(c) {
				t.Fatalf("cards.list(%q) returned orchestration card %s", assignee, c.ID)
			}
		}
	}
	for _, mc := range r.a.MailContacts("") {
		if mc.Address == "card:"+run || mc.Address == "card:"+task {
			t.Fatalf("orchestration card is a mail contact: %+v", mc)
		}
	}
}

// Ordinary cards cannot depend on or hang under orchestration cards, and
// the orchestration origin cannot be forged by another device.
func TestOrchestrationCardsRefuseDependenciesAndForgedOrigin(t *testing.T) {
	r := newOrchRig(t)
	lead := r.coordinator()
	run := at(r.ok(lead, "orchestration run-create", "objective", "依赖"), "run", "id").(string)
	task := at(r.ok(lead, "orchestration task-create", "spec", "写代码"), "task", "id").(string)
	for _, c := range r.a.localDependencyCards() {
		if isOrchestrationCard(c) {
			t.Fatalf("orchestration card is a dependency card: %s", c.ID)
		}
	}
	if _, err := r.a.CreateCard(context.Background(), CardInput{Title: "普通", Assignee: bots.IndexID, Needs: []string{task}}); err == nil || !strings.Contains(err.Error(), "编排") {
		t.Fatalf("needs an orchestration card: %v", err)
	}
	if _, err := r.a.CreateCard(context.Background(), CardInput{Title: "普通", Assignee: bots.IndexID, ParentID: task}); err == nil || !strings.Contains(err.Error(), "编排") {
		t.Fatalf("parent is an orchestration card: %v", err)
	}
	if _, err := r.a.remoteCardCreate(context.Background(), "peer", mesh.CardCreateRequest{ID: "spoof", Title: "假编排", Assignee: bots.IndexID, Origin: orchCardOrigin}); err == nil || !strings.Contains(err.Error(), "编排") {
		t.Fatalf("forged origin accepted: %v", err)
	}
	if _, err := r.a.remoteCardCreate(context.Background(), "peer", mesh.CardCreateRequest{ID: "spoof-child", Title: "假子卡", Assignee: bots.IndexID, Origin: "me", ParentID: task}); err == nil || !strings.Contains(err.Error(), "编排") {
		t.Fatalf("remote child under an orchestration card: %v", err)
	}
	// The sync only removes this home's cards: another home's copy stays.
	foreign := board.Card{ID: "foreign-orch", Title: "别处", Origin: orchCardOrigin, Home: "elsewhere", State: board.Running}
	if _, err := r.a.Board.Put(foreign); err != nil {
		t.Fatal(err)
	}
	r.a.refreshOrchestration()
	if c, err := r.a.Board.Get(foreign.ID); err != nil || c.Home != foreign.Home {
		t.Fatalf("another home's card was deleted or changed: %+v %v", c, err)
	}
	if _, err := r.a.Board.Get(run); err != nil {
		t.Fatalf("this home's card went: %v", err)
	}
}

// Refreshing unchanged cards writes nothing: not to disk, not to UpdatedAt,
// and not through boardChanged. Times come back from JSON with another
// Location pointer and empty slices may come back nil; both still compare
// equal.
func TestOrchestrationCardsUnchangedDoNotWrite(t *testing.T) {
	r := newOrchRig(t)
	lead := r.coordinator()
	r.ok(lead, "orchestration run-create", "objective", "别写盘")
	task := at(r.ok(lead, "orchestration task-create", "spec", "干活"), "task", "id").(string)
	r.ok(lead, "orchestration gate-create", "task", task, "question", "做吗？", "options", "做,不做")
	if _, err := r.a.CardAction(context.Background(), mesh.CardUpdateRequest{ID: task, Action: "answer", Text: "做"}); err != nil {
		t.Fatal(err)
	}
	d := r.start(lead, "task", task)
	sid := d["session"].(string)
	r.eventually("the worker starts", func() bool { r.step(); return len(r.term.get(sid).sent) == 1 })
	r.ok(sid, "orchestration send", "type", "worker_done", "outcome", "succeeded", "subject", "好了")
	r.step()
	before := map[string]time.Time{}
	for _, id := range r.orchCards() {
		before[id] = r.card(id).UpdatedAt
	}
	if len(before) != 2 {
		t.Fatalf("cards = %v", before)
	}
	panels, botsChanged := 0, 0
	r.a.OnPanelTasks = func() { panels++ }
	r.a.OnBots = func() { botsChanged++ }
	for range 5 {
		r.a.refreshOrchestration()
	}
	if panels+botsChanged != 0 {
		t.Fatalf("unchanged refresh called boardChanged: panels=%d bots=%d", panels, botsChanged)
	}
	for id, at := range before {
		if got := r.card(id).UpdatedAt; !got.Equal(at) {
			t.Fatalf("%s UpdatedAt moved %v -> %v", id, at, got)
		}
	}
	// Reopen the board store from disk: JSON gives back its own time
	// Location and nil vs empty slices.
	path := r.a.Board.Path
	r.a.Board = &board.Store{Path: path}
	r.a.refreshOrchestration()
	if panels+botsChanged != 0 {
		t.Fatalf("refresh after reopen called boardChanged: panels=%d bots=%d", panels, botsChanged)
	}
	for id, at := range before {
		if got := r.card(id).UpdatedAt; !got.Equal(at) {
			t.Fatalf("%s UpdatedAt moved after reopen %v -> %v", id, at, got)
		}
	}
}
