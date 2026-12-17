package app

import (
	"errors"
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
	if db.Limits().Global != 1 || len(db.Ready()) != 0 || len(db.Queue()) != 1 {
		t.Fatal(db.Queue())
	}
	if _, err = db.Finish("recovered", one.id, one.lease, sched.Success, ""); err != nil {
		t.Fatal(err)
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
	if err != nil || v.Timeout != 2*time.Minute || v.Concurrency != 1 {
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
