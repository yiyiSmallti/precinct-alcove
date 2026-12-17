package app

import (
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/board"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/bots"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/credentials"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/sched"
	"github.com/yiyiSmallti/precinct-alcove/internal/mesh"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/sidecar"
)

func scheduledApp(t *testing.T, root string) (*App, *sched.Scheduler) {
	t.Helper()
	a, err := New(Config{DataDir: root, Secrets: credentials.FileSecrets{Dir: root}, MeshListenAddr: "-"})
	if err != nil {
		t.Fatal(err)
	}
	db, err := a.Scheduler()
	if err != nil {
		t.Fatal(err)
	}
	return a, db
}

func TestScheduledFolderRestart(t *testing.T) {
	root := t.TempDir()
	a, db := scheduledApp(t, root)
	first := queueEntry{queueSession{"plugin", "ws", "task-first"}, "one"}
	second := queueEntry{queueSession{"plugin", "ws", "task-next"}, "two"}
	one, err := a.queueAcquire(nongitKey("ws"), first, "x")
	if err != nil || one == nil {
		t.Fatal(one, err)
	}
	follow, err := a.queueAcquire(nongitKey("ws"), first, "x")
	if err != nil || follow != one {
		t.Fatal(follow, err)
	}
	a.queueRelease(follow, nil, "")
	other, err := a.queueAcquire("", second, "x")
	if err != nil || other == nil {
		t.Fatal(other, err)
	}
	if slot, err := a.queueFallback(other); err != nil || slot != nil {
		t.Fatal(slot, err)
	}
	if !strings.Contains(a.TaskQueueLabel("ws", second.session), "文件夹") {
		t.Fatal(db.Queue())
	}
	if err = a.SetSchedulerLimits(sched.Limits{Global: 1}); err != nil {
		t.Fatal(err)
	}
	a.Close()
	a, db = scheduledApp(t, root)
	defer a.Close()
	a.restoreSchedule(db)
	// The first had not reached its runtime: it goes back in front, and the
	// one waiting for its folder stays behind it.
	if q := db.Queue(); db.Limits().Global != 1 || len(q) != 2 {
		t.Fatal(db.Queue())
	}
	if v, _ := db.Get(one.id); v.State != sched.Queued || v.Runs[0].Failure != sched.Interrupted || !a.queueCancel(first.queueSession) {
		t.Fatal(v)
	}
	if len(db.Ready()) != 1 || promptOf(db.Ready()[0]) != second {
		t.Fatal(db.Ready())
	}
	if !a.queueCancel(second.queueSession) || a.TaskQueued("ws", second.session) {
		t.Fatal("cancel")
	}
}

func TestScheduledAutomationCard(t *testing.T) {
	a, db := scheduledApp(t, t.TempDir())
	defer a.Close()
	b, err := a.Bots.Get("code")
	if err != nil {
		t.Fatal(err)
	}
	b.Hands.Concurrency = 1
	b.Permissions.Budget = bots.Budget{TokensPerCard: 12, CardsPerDay: 1, WallTime: "2m"}
	if _, err = a.Bots.Put(b.Def, ""); err != nil {
		t.Fatal(err)
	}
	in := AutomationInput{Bot: b.ID, Name: "排队测试", Prompt: "测试"}
	c, err := a.TryAutomation(t.Context(), in)
	if err != nil {
		t.Fatal(err)
	}
	a.deliverCard(t.Context(), c)
	if len(db.Queue()) != 1 {
		t.Fatal(db.Queue())
	}
	v, err := db.Claim("assign", cardJob(c), "test")
	if err != nil || v.WallTime != 2*time.Minute || v.Concurrency != 1 {
		t.Fatal(v, err)
	}
	d, err := a.TryAutomation(t.Context(), in)
	if err != nil {
		t.Fatal(err)
	}
	if label := a.cardQueueLabels()[cardJob(d)]; !strings.Contains(label, "第 1 位") || !strings.Contains(label, "额度") {
		t.Fatal(label)
	}
	if _, err = a.cardsUpdate(t.Context(), sidecar.CardUpdate{ID: c.ID, Lease: "old", State: board.Done}); !errors.Is(err, sched.ErrLease) {
		t.Fatal(err)
	}
	report := sidecar.CardUpdate{ID: c.ID, Lease: v.Active().Lease, State: board.Running, TokenDelta: 6, UsageID: "1"}
	for range 2 {
		if _, err = a.cardsUpdate(t.Context(), report); err != nil {
			t.Fatal(err)
		}
	}
	report.UsageID = "2"
	if _, err = a.cardsUpdate(t.Context(), report); !errors.Is(err, sched.ErrLease) {
		t.Fatal(err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for {
		c, err = a.homeCardGet(c.ID)
		if err != nil {
			t.Fatal(err)
		}
		if c.State == board.Waiting && strings.Contains(c.Note, "token") {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal(c)
		}
		time.Sleep(time.Millisecond)
	}
	if _, err = a.applyCardAction(t.Context(), mesh.CardUpdateRequest{ID: d.ID, Action: "cancel"}); err != nil {
		t.Fatal(err)
	}
	if job, _ := db.Get(cardJob(d)); job.State != sched.Cancelled {
		t.Fatal(job)
	}
}

func TestScheduledPressure(t *testing.T) {
	if n := descendants(map[int][]int{1: {2, 3}, 3: {4}, 4: {3}, 5: {6}}, 1); n != 3 {
		t.Fatal(n)
	}
	var m pressureMonitor
	at := time.Now()
	for i := range 11 {
		reason := m.sample(at.Add(time.Duration(i)*time.Second), i*40, false)
		if (reason != "") != (i == 10) {
			t.Fatal(i, reason)
		}
	}
	if m.sample(at.Add(11*time.Second), 400, false) != "" || m.sample(at.Add(12*time.Second), 400, true) == "" {
		t.Fatal("pressure failed to clear or trip")
	}
}

// clockApp is scheduledApp on a clock the test moves.
func clockApp(t *testing.T, root string, now *time.Time) (*App, *sched.Scheduler) {
	t.Helper()
	a, err := New(Config{DataDir: root, Secrets: credentials.FileSecrets{Dir: root}, MeshListenAddr: "-", Clock: func() time.Time { return *now }})
	if err != nil {
		t.Fatal(err)
	}
	db, err := a.Scheduler()
	if err != nil {
		t.Fatal(err)
	}
	return a, db
}

// A prompt the runtime already took must not be sent again by itself.
func TestRestartDoesNotResend(t *testing.T) {
	root := t.TempDir()
	a, _ := scheduledApp(t, root)
	slot, err := a.queueAcquire("", queueEntry{queueSession{"plugin", "ws", "task-a"}, "commit and push"}, "x")
	if err != nil || slot == nil {
		t.Fatal(slot, err)
	}
	for range 2 {
		if err = a.queueSend(slot); err != nil {
			t.Fatal(err)
		}
	}
	a.Close()
	a, db := scheduledApp(t, root)
	defer a.Close()
	a.restoreSchedule(db)
	if v, _ := db.Get(slot.id); v.State != sched.Failed || len(db.Queue()) != 0 {
		t.Fatal(v)
	}
}

// The computer slept past the lease with the work still in this process.
func TestSleepKeepsRunningPrompt(t *testing.T) {
	now := time.Now()
	a, db := clockApp(t, t.TempDir(), &now)
	defer a.Close()
	e := queueEntry{queueSession{"plugin", "ws", "task-a"}, "one"}
	slot, err := a.queueAcquire("", e, "x")
	if err != nil {
		t.Fatal(err)
	}
	now = now.Add(8 * time.Hour)
	a.maintainSchedule(db)
	if v, _ := db.Get(slot.id); v.State != sched.Running || len(v.Runs) != 1 || db.CheckLease(slot.id, slot.lease) != nil {
		t.Fatal(v)
	}
	now = now.Add(8 * time.Hour)
	if again, err := a.queueAcquire("", e, "x"); err != nil || again != slot {
		t.Fatal(again, err)
	}
	now = now.Add(8 * time.Hour)
	a.queueRelease(slot, nil, "")
	a.queueRelease(slot, nil, "")
	if v, _ := db.Get(slot.id); v.State != sched.Succeeded {
		t.Fatal(v)
	}
}

// Only a deferred prompt whose runtime did not come up is tried again.
func TestDeferredPromptRetries(t *testing.T) {
	now := time.Now()
	a, db := clockApp(t, t.TempDir(), &now)
	defer a.Close()
	for _, deferred := range []bool{false, true} {
		slot, err := a.queueAcquire("", queueEntry{queueSession{"plugin", "ws", "task-" + strings.Repeat("x", 1+len(db.List("")))}, "one"}, "x")
		if err != nil || slot == nil {
			t.Fatal(slot, err)
		}
		slot.deferred = deferred
		a.runtimeFailed(slot)
		a.queueRelease(slot, errors.New("exit 1"), "")
		want := sched.Failed
		if deferred {
			want = sched.Queued
		}
		if v, _ := db.Get(slot.id); v.State != want {
			t.Fatal(deferred, v)
		}
	}
}

func testCard(t *testing.T, a *App, budget bots.Budget) board.Card {
	t.Helper()
	b, err := a.Bots.Get("code")
	if err != nil {
		t.Fatal(err)
	}
	b.Permissions.Budget = budget
	if _, err = a.Bots.Put(b.Def, ""); err != nil {
		t.Fatal(err)
	}
	c, err := a.TryAutomation(t.Context(), AutomationInput{Bot: b.ID, Name: "卡片", Prompt: "测试"})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestFailingCardStopsForOwnerAndReopens(t *testing.T) {
	now := time.Now()
	a, db := clockApp(t, t.TempDir(), &now)
	defer a.Close()
	c := testCard(t, a, bots.Budget{CardsPerDay: 1})
	fail := func() {
		for i := range 3 {
			v, err := db.Claim(queuedMsgID(), cardJob(c), "w")
			if err != nil {
				t.Fatal(i, err)
			}
			a.failCardDispatch(db, v, sched.Transient, "Bot 未接收卡片")
			now = now.Add(5 * time.Second)
		}
	}
	for _, act := range []mesh.CardUpdateRequest{{Action: "retry"}, {Action: "answer", Text: "再试一次"}} {
		act.ID = c.ID
		if act.Action == "retry" {
			if _, err := a.applyCardAction(t.Context(), act); err == nil {
				t.Fatal("retried a card that was not stopped")
			}
		}
		fail()
		c, _ = a.homeCardGet(c.ID)
		if c.State != board.Waiting || !strings.Contains(c.Note, "3 次") {
			t.Fatal(c.State, c.Note)
		}
		offered := false
		for _, p := range a.boardPanelTasks() {
			offered = offered || p.ID == c.ID && p.Actions[0].ID == "retry" && p.Detail == c.Note
		}
		if !offered {
			t.Fatal("no 重试 on the board")
		}
		old := cardJob(c)
		out, err := a.applyCardAction(t.Context(), act)
		if err != nil || out.State != board.Queued || cardJob(out) == old {
			t.Fatal(out, err)
		}
		c = out
		for end := time.Now().Add(5 * time.Second); ; time.Sleep(time.Millisecond) {
			// The same card, so the daily quota of one does not stop it.
			if v, ok := db.Get(cardJob(c)); ok && len(db.Ready()) == 1 && v.State == sched.Queued {
				break
			}
			if time.Now().After(end) {
				t.Fatal(db.Queue())
			}
		}
	}
}

func TestWaitingCardGivesUpItsPlace(t *testing.T) {
	now := time.Now()
	a, db := clockApp(t, t.TempDir(), &now)
	defer a.Close()
	c := testCard(t, a, bots.Budget{WallTime: "10m"})
	v, err := db.Claim("claim", cardJob(c), "w")
	if err != nil {
		t.Fatal(err)
	}
	set := func(state string) {
		if _, err := a.homeCardUpdate(c.ID, func(x *board.Card) error { x.Delivered, x.State = true, state; return nil }); err != nil {
			t.Fatal(err)
		}
		a.maintainSchedule(db)
	}
	set(board.Waiting)
	now = now.Add(10 * time.Hour)
	a.maintainSchedule(db)
	if got, _ := db.Get(v.ID); got.State != sched.Running || got.Parked.IsZero() {
		t.Fatal(got)
	}
	// A brain without leases reports on its card after the long wait.
	if _, err = a.cardsUpdate(t.Context(), sidecar.CardUpdate{ID: c.ID, State: board.Running}); err != nil {
		t.Fatal(err)
	}
	a.maintainSchedule(db)
	if got, _ := db.Get(v.ID); !got.Parked.IsZero() || len(got.Runs) != 1 {
		t.Fatal(got)
	}
	if _, err = a.cardsUpdate(t.Context(), sidecar.CardUpdate{ID: c.ID, State: board.Done}); err != nil {
		t.Fatal(err)
	}
	if got, _ := db.Get(v.ID); got.State != sched.Succeeded {
		t.Fatal(got)
	}
}

// Brains carry their cards over a restart: the lease goes on and the time
// Alcove was closed is not the card's.
func TestRestartKeepsDeliveredCard(t *testing.T) {
	root, now := t.TempDir(), time.Now()
	a, db := clockApp(t, root, &now)
	c := testCard(t, a, bots.Budget{WallTime: "10m"})
	v, err := db.Claim("claim", cardJob(c), "w")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = a.homeCardUpdate(c.ID, func(x *board.Card) error { x.Delivered, x.State = true, board.Running; return nil }); err != nil {
		t.Fatal(err)
	}
	a.Close()
	now = now.Add(10 * time.Hour)
	a, db = clockApp(t, root, &now)
	defer a.Close()
	a.restoreSchedule(db)
	if err = db.CheckLease(v.ID, v.Active().Lease); err != nil {
		t.Fatal(err)
	}
	// No brain came back: the card is lost and queued again.
	now = now.Add(2 * time.Minute)
	a.maintainSchedule(db)
	got, _ := db.Get(v.ID)
	c, _ = a.homeCardGet(c.ID)
	if got.State != sched.Queued || got.Runs[0].Failure != sched.Lost || c.Delivered || c.State != board.Queued {
		t.Fatal(got, c.State)
	}
}

func TestDamagedJournalDoesNotStopAlcove(t *testing.T) {
	root := t.TempDir()
	a, _ := scheduledApp(t, root)
	if err := a.SetSchedulerLimits(sched.Limits{Global: 2}); err != nil {
		t.Fatal(err)
	}
	a.Close()
	f, err := os.OpenFile(SchedulerLog(root), os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	f.WriteString("00000000 {\"Version\":1}\n")
	f.Close()
	a, db := scheduledApp(t, root)
	defer a.Close()
	if _, err := os.Stat(a.SchedulerSalvaged()); err != nil || db.Limits().Global != 2 {
		t.Fatal(err, db.Limits())
	}
}
