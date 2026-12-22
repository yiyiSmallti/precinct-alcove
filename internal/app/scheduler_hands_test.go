package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"hash/crc32"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/board"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/bots"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/credentials"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/sched"
	"github.com/yiyiSmallti/precinct-alcove/internal/mesh"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/sidecar"
	alrt "github.com/yiyiSmallti/precinct-alcove/internal/runtime"
)

// handsApp is a started Alcove whose coding bot runs real processes: the
// fake runtime, whose turns last until they are stopped. Cards are claimed
// by the test, there is no brain.
type handsApp struct {
	*App
	db  *sched.Scheduler
	ws  string
	log string
}

// env is added to the fake runtime's: FAKE_RUNTIME_BRIDGE=1 lets a stop
// cancel one session over the bridge rather than end the shared process.
func startHands(t *testing.T, env ...string) *handsApp {
	t.Helper()
	work := t.TempDir()
	bin := filepath.Join(work, "fakeruntime")
	if runtime.GOOS == "windows" {
		bin += ".exe"
	}
	build := exec.Command("go", "build", "-o", bin, "./e2e/fakeruntime")
	build.Dir = filepath.Join("..", "..")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}
	a, err := New(Config{DataDir: filepath.Join(work, "data"), Secrets: &memSecrets{m: map[string][]byte{}}, MeshListenAddr: "-", HandStopWait: time.Second, BotRetry: 100 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(a.Close)
	if err = a.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	h := &handsApp{App: a, log: filepath.Join(work, "runtime.log")}
	if h.db, err = a.Scheduler(); err != nil {
		t.Fatal(err)
	}
	a.Creds.Add("假模型", "deepseek-official", "http://127.0.0.1:9", "sk-e2e", "")
	if err = a.Runtimes.RegisterProvider(alrt.ProviderSpec{Kind: "fake", Title: "假", Plugin: "@precinct/e2e", Command: bin,
		Env: append([]string{"FAKE_RUNTIME_LOG=" + h.log, "FAKE_RUNTIME_BUSY_MS=600000", "FAKE_RUNTIME_STATUS=1"}, env...)}); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(work, "ws")
	os.MkdirAll(dir, 0o755)
	w, err := a.Workspaces.Create("项目", dir)
	if err != nil {
		t.Fatal(err)
	}
	h.ws = w.ID
	b, err := a.Bots.Get("code")
	if err != nil {
		t.Fatal(err)
	}
	b.Hands.Sandbox, b.Hands.Executors, b.Hands.Concurrency = false, []string{"fake"}, 0
	if _, err = a.Bots.Put(b.Def, ""); err != nil {
		t.Fatal(err)
	}
	return h
}

// card is a running card with its hand open here.
func (h *handsApp) card(t *testing.T, title string) board.Card {
	t.Helper()
	c, err := h.createCard(t.Context(), CardInput{Title: title, Assignee: "code", WorkspaceID: h.ws}, "me")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = h.db.Claim("claim/"+c.ID, cardJob(c), "test"); err != nil {
		t.Fatal(err)
	}
	if c, err = h.SandboxOpen(t.Context(), "code", c.ID, h.Identity.ID, "", HandNeeds{Executors: []string{"fake"}}); err != nil {
		t.Fatal(err)
	}
	return c
}

func (h *handsApp) limits(t *testing.T, l sched.Limits) {
	t.Helper()
	if err := h.SetSchedulerLimits(l); err != nil {
		t.Fatal(err)
	}
}

func (h *handsApp) prompts() int {
	b, _ := os.ReadFile(h.log)
	return strings.Count(string(b), "prompt ")
}

func (h *handsApp) turnRuns(sid string) bool {
	return slices.ContainsFunc(h.RunningRuntimes(), func(i alrt.Info) bool { return slices.Contains(i.Running, sid) })
}

func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(60 * time.Second); !ok(); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("never: " + what)
		}
	}
}

// An executor that waited in the queue had no process when it was listed.
// Stopping its card must keep it from starting, or end what started since.
func TestStopCardWithQueuedExecutor(t *testing.T) {
	h := startHands(t)
	one, two, other := h.card(t, "一"), h.card(t, "二"), h.card(t, "三")
	h.limits(t, sched.Limits{Global: 1}) // the others work, so executors wait
	start := func(c board.Card) string {
		res, err := h.CardTaskStart(t.Context(), "code", c.ID, CardTaskRequest{Executor: "fake", Brief: "做事", TaskID: "t-" + c.ID})
		if err != nil {
			t.Fatal(err)
		}
		if !h.TaskQueued(h.ws, res.SessionID) {
			t.Fatal("started over the limit")
		}
		return res.SessionID
	}
	first, second := start(one), start(two)
	stopped, err := h.hostStop(t.Context(), "", one.ID)
	if err != nil || len(stopped.Executors) != 1 || !stopped.Executors[0].Stopped || h.TaskQueued(h.ws, first) {
		t.Fatal(stopped, err)
	}
	for _, c := range []board.Card{one, other} {
		if _, err := h.cardsUpdate(t.Context(), sidecar.CardUpdate{ID: c.ID, State: board.Done}); err != nil {
			t.Fatal(err)
		}
	}
	eventually(t, "the second executor runs", func() bool { return h.turnRuns(second) })
	if h.prompts() != 1 {
		t.Fatal("a stopped executor started")
	}
	// The stop finds the process by this when bot memory does not give it.
	hand, err := h.hostedFor(two.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	h.hands.mu.Lock()
	ex := hand.Executors[0]
	h.hands.mu.Unlock()
	if _, ok := h.runtimeOf(alrt.Key{Profile: ex.Profile, Cwd: ex.Cwd, Kind: alrt.NormalizeKind(ex.Executor), Worktree: ex.Worktree, Permission: ex.Permission, BotMemory: ex.BotMemory}); !ok {
		t.Fatalf("the late executor's process was not recorded: %+v", ex)
	}
	stopped, err = h.hostStop(t.Context(), "", two.ID)
	if err != nil || len(stopped.Executors) != 1 || !stopped.Executors[0].Stopped {
		t.Fatal(stopped, err)
	}
	if h.turnRuns(second) {
		t.Fatal("reported stopped, still runs: ", stopped)
	}
}

// A prompt between admission and its runtime is stopped before it leaves.
func TestStopPromptOnItsWay(t *testing.T) {
	a, db := scheduledApp(t, t.TempDir())
	defer a.Close()
	e := queueEntry{queueSession{"plugin", "ws", "task-a"}, "one"}
	slot, err := a.queueAcquire("", e, "x")
	if err != nil {
		t.Fatal(err)
	}
	ex := mesh.HostExec{WorkspaceID: "ws", SessionID: "task-a"}
	if _, starting := a.stopStarting("card", ex, 50*time.Millisecond); !starting {
		t.Fatal("taken for stopped while it starts")
	}
	if err = a.queueSend(slot); !errors.Is(err, sched.ErrLease) {
		t.Fatal("the prompt would still leave", err)
	}
	a.queueRelease(slot, err, "")
	if _, starting := a.stopStarting("card", ex, 0); starting {
		t.Fatal("still starting")
	}
	if v, _ := db.Get(slot.id); v.State != sched.Cancelled {
		t.Fatal(v)
	}
}

// A card whose next executor is at its limit queues for it, visibly, rather
// than failing the bot's call; giving up the call gives up the wait.
func TestCardQueuesForExecutor(t *testing.T) {
	h := startHands(t)
	one, two := h.card(t, "一"), h.card(t, "二")
	h.limits(t, sched.Limits{Executor: 1})
	if _, err := h.CardTaskStart(t.Context(), "code", one.ID, CardTaskRequest{Executor: "fake", Brief: "做事", TaskID: "t1"}); err != nil {
		t.Fatal(err)
	}
	begin := func(ctx context.Context) chan error {
		done := make(chan error, 1)
		go func() {
			_, err := h.CardTaskStart(ctx, "code", two.ID, CardTaskRequest{Executor: "fake", Brief: "做事", TaskID: "t2"})
			done <- err
		}()
		eventually(t, "the card shows why it waits", func() bool {
			label := h.cardQueueLabels()[cardJob(two)]
			return strings.Contains(label, "排队第 1 位") && strings.Contains(label, "执行者并发上限")
		})
		return done
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := begin(ctx)
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if v, _ := h.db.Get(cardJob(two)); v.Want != nil || !v.Parked.IsZero() || v.State != sched.Running {
		t.Fatal(v)
	}
	done = begin(t.Context())
	if _, err := h.cardsUpdate(t.Context(), sidecar.CardUpdate{ID: one.ID, State: board.Done}); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if v, _ := h.db.Get(cardJob(two)); v.Executor != "fake" || v.Want != nil {
		t.Fatal(v)
	}
	// Cancelling the card ends a wait too.
	three := h.card(t, "三")
	go func() {
		_, err := h.CardTaskStart(t.Context(), "code", three.ID, CardTaskRequest{Executor: "fake", Brief: "做事", TaskID: "t3"})
		done <- err
	}()
	eventually(t, "the third waits", func() bool { return h.cardQueueLabels()[cardJob(three)] != "" })
	if _, err := h.applyCardAction(t.Context(), mesh.CardUpdateRequest{ID: three.ID, Action: "cancel"}); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err == nil {
		t.Fatal("started for a cancelled card")
	}
}

// 单轮时长: the turn really ends, its bot hears why, and it is not sent again.
func TestTurnOutOfTimeIsStopped(t *testing.T) {
	h := startHands(t)
	h.limits(t, sched.Limits{Timeout: 2 * time.Second})
	c := h.card(t, "一")
	res, err := h.CardTaskStart(t.Context(), "code", c.ID, CardTaskRequest{Executor: "fake", Brief: "做事", TaskID: "t1"})
	if err != nil {
		t.Fatal(err)
	}
	eventually(t, "the turn's end is reported", func() bool {
		h.handIdle.mu.Lock()
		defer h.handIdle.mu.Unlock()
		p := h.handIdle.in.Pending
		return len(p) == 1 && strings.Contains(p[0].Error, "时长上限")
	})
	jobs := h.db.List(promptKind)
	if len(jobs) != 1 || jobs[0].State != sched.Failed || len(jobs[0].Runs) != 1 || h.turnRuns(res.SessionID) || h.prompts() != 1 {
		t.Fatal(jobs, h.prompts())
	}
}

func TestTurnClockStopsForTheOwner(t *testing.T) {
	now := time.Now()
	a, db := clockApp(t, t.TempDir(), &now)
	defer a.Close()
	if err := a.SetSchedulerLimits(sched.Limits{Timeout: time.Hour}); err != nil {
		t.Fatal(err)
	}
	slot, err := a.queueAcquire("", queueEntry{queueSession{"plugin", "ws", "task-a"}, "one"}, "x")
	if err != nil {
		t.Fatal(err)
	}
	if err = a.queueSend(slot); err != nil {
		t.Fatal(err)
	}
	pass := func(d time.Duration) sched.Task {
		for end := now.Add(d); now.Before(end); {
			now = now.Add(20 * time.Second)
			a.maintainSchedule(db)
		}
		v, _ := db.Get(slot.id)
		return v
	}
	if v := pass(50 * time.Minute); v.State != sched.Running {
		t.Fatal(v)
	}
	a.remote.mu.Lock()
	a.remote.approvals["r"] = &pendingApprovalEntry{info: mesh.PendingApproval{Request: alrt.ApprovalRequest{SessionID: "task-a"}}}
	a.remote.mu.Unlock()
	if v := pass(5 * time.Hour); v.State != sched.Running || v.Parked.IsZero() {
		t.Fatal(v)
	}
	a.remote.mu.Lock()
	delete(a.remote.approvals, "r")
	a.remote.mu.Unlock()
	if v := pass(5 * time.Minute); v.State != sched.Running || !v.Parked.IsZero() {
		t.Fatal(v)
	}
	if v := pass(10 * time.Minute); v.State != sched.Failed || len(db.Queue()) != 0 || a.timedOut([]*queueSlot{slot}) != "这一轮超过了 1 小时 的时长上限，已停下" {
		t.Fatal(v)
	}
}

// Time that ran out is not given back because the lease is renewed then.
func TestWallTimeHoldsAtRenewal(t *testing.T) {
	for _, report := range []bool{false, true} {
		now := time.Now()
		a, db := clockApp(t, t.TempDir(), &now)
		c := testCard(t, a, bots.Budget{WallTime: "10m"})
		v, err := db.Claim("claim", cardJob(c), "w")
		if err != nil {
			t.Fatal(err)
		}
		lease := v.Active().Lease
		for i := range 20 {
			if err = a.holdLease(db, v.ID, lease); err != nil {
				t.Fatal(i, err)
			}
			if _, err = db.Heartbeat(fmt.Sprint(i), v.ID, lease, 0); err != nil {
				t.Fatal(i, err)
			}
			now = now.Add(30 * time.Second)
		}
		if report {
			if _, err = a.cardsUpdate(t.Context(), sidecar.CardUpdate{ID: c.ID, State: board.Running}); !errors.Is(err, sched.ErrLease) {
				t.Fatal(err)
			}
			// One that ended in that very second gives its place back.
			c, _ = a.homeCardUpdate(c.ID, func(x *board.Card) error { x.State = board.Done; return nil })
			a.settleCard(c)
		} else if err = a.holdLease(db, v.ID, lease); !errors.Is(err, sched.ErrLease) {
			t.Fatal(err)
		}
		a.maintainSchedule(db)
		if v, _ = db.Get(v.ID); v.State != sched.Human || v.Runs[0].Idle != 0 {
			t.Fatal(report, v)
		}
		if c, _ = a.homeCardGet(c.ID); report != (c.State == board.Done) {
			t.Fatal(c.State)
		}
		a.Close()
	}
}

// The end of a run the disk did not take is recorded later; a sent prompt
// nobody watches is over, never lost and sent again.
func TestUnsettledRunIsNotSentAgain(t *testing.T) {
	for _, known := range []bool{true, false} {
		a, db := scheduledApp(t, t.TempDir())
		slot, err := a.queueAcquire("", queueEntry{queueSession{"plugin", "ws", "task-a"}, "one"}, "x")
		if err != nil {
			t.Fatal(err)
		}
		if err = a.queueSend(slot); err != nil {
			t.Fatal(err)
		}
		a.queues.mu.Lock()
		delete(a.queues.holders, slot.owner)
		want := sched.Failed
		if known {
			a.queues.unsettled = map[string]sched.Failure{slot.lease: sched.Success}
			want = sched.Succeeded
		}
		a.queues.mu.Unlock()
		a.maintainSchedule(db)
		if v, _ := db.Get(slot.id); v.State != want || len(a.queues.unsettled) != 0 {
			t.Fatal(v)
		}
		a.Close()
	}
}

// Alcove starts without its journal and schedules once it can be opened.
func TestStartWithoutJournal(t *testing.T) {
	root := t.TempDir()
	path := SchedulerLog(root)
	os.MkdirAll(filepath.Dir(path), 0o700)
	body := `{"Version":99,"Seq":1}`
	if err := os.WriteFile(path, fmt.Appendf(nil, "%08x %s\n", crc32.ChecksumIEEE([]byte(body)), body), 0o600); err != nil {
		t.Fatal(err)
	}
	a, err := New(Config{DataDir: root, Secrets: credentials.FileSecrets{Dir: root}, MeshListenAddr: "-", BotRetry: 50 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	if err = a.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	if _, err = a.Scheduler(); err == nil {
		t.Fatal("opened a journal of another version")
	}
	c := testCard(t, a, bots.Budget{})
	if b, _ := os.ReadFile(path); !strings.Contains(string(b), `"Version":99`) {
		t.Fatal("touched a journal it does not know")
	}
	if err = os.Remove(path); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the card is queued", func() bool {
		db, err := a.Scheduler()
		if err != nil {
			return false
		}
		_, ok := db.Get(cardJob(c))
		return ok
	})
}

// Usage on another device: counted there once per reply, charged here by
// the difference, however often and by whichever way it is reported.
func TestRemoteExecutorUsage(t *testing.T) {
	a, db := scheduledApp(t, t.TempDir())
	defer a.Close()
	a.hands.mu.Lock()
	a.handsLoad()
	hand := &mesh.HostedHand{HandRef: mesh.HandRef{CardID: "theirs", BotID: "code"}, Home: "peer", Executors: []mesh.HostExec{{WorkspaceID: "ws", SessionID: "task-a"}}}
	a.hands.hosted["theirs"] = hand
	a.hands.mu.Unlock()
	for _, seq := range []int{1, 1, 2} {
		p, _ := json.Marshal(map[string]any{"sessionId": "task-a", "event": map[string]any{"type": "assistant/message", "seq": seq, "data": map[string]any{"usage": map[string]int{"inputTokens": 3, "outputTokens": 2}}}})
		a.scheduleUsage("rt", alrt.Event{Method: "session.event", Params: p})
	}
	a.addHostedExec(hand, mesh.HostExec{WorkspaceID: "ws", SessionID: "task-a", Cwd: "/x"})
	if n := a.hostedTokens("theirs", "task-a"); n != 10 {
		t.Fatal(n)
	}

	c := testCard(t, a, bots.Budget{TokensPerCard: 10})
	v, err := db.Claim("claim", cardJob(c), "w")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = a.homeCardUpdate(c.ID, func(x *board.Card) error {
		x.State, x.Hand = board.Running, &board.Hand{Device: "peer", State: board.HandOpen, Executors: []board.HandExec{{WorkspaceID: "ws", SessionID: "task-b"}}}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err = a.handIdleHome("peer", mesh.HandIdleRequest{HandRef: mesh.HandRef{CardID: c.ID, BotID: "code"}, SessionID: "task-b", Tokens: 6}); err != nil {
			t.Fatal(err)
		}
	}
	a.chargeHand(c.ID, "peer", "task-b", 4)      // an older report
	a.chargeHand(c.ID, "stranger", "task-b", 99) // not the card's device
	if v, _ = db.Get(v.ID); v.Tokens != 6 {
		t.Fatal(v)
	}
	a.chargeHand(c.ID, "peer", "task-b", 11)
	if v, _ = db.Get(v.ID); v.Tokens != 11 || v.State != sched.Human {
		t.Fatal(v)
	}
	// The budget's end stops the hand, here on a device nobody can reach.
	eventually(t, "the card waits for its owner and its hand is stopping", func() bool {
		c, _ = a.homeCardGet(c.ID)
		return c.State == board.Waiting && c.Hand.State == board.HandStopping && strings.Contains(c.Note, "连不上")
	})
}

// What the scheduler is told about who waits for whom.
func TestNestedSpecs(t *testing.T) {
	a, db := scheduledApp(t, t.TempDir())
	defer a.Close()
	up := testCard(t, a, bots.Budget{})
	down, err := a.storeCard(t.Context(), board.Card{ID: "down", Title: "下级", Assignee: "code", State: board.Queued, ParentID: up.ID, Depth: 2})
	if err != nil {
		t.Fatal(err)
	}
	if v, _ := db.Get(cardJob(down)); v.Parent != cardJob(up) {
		t.Fatal(v)
	}
	guest := TaskGrant{Plugin: handPlugin("peer", "code"), Bot: "code", ReviewCard: "theirs", Workspace: "ws", Session: "task-g"}
	if err = a.addGrant(guest); err != nil {
		t.Fatal(err)
	}
	slot, err := a.queueAcquire("", queueEntry{queueSession{guest.Plugin, "ws", "task-g"}, "one"}, "x")
	if err != nil || slot == nil {
		t.Fatal(slot, err)
	}
	if v, _ := db.Get(slot.id); v.Parent != "card/peer/theirs" || v.ParentLease != "" {
		t.Fatal(v)
	}
}
