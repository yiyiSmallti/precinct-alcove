package app

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/board"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/bots"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/credentials"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/sched"
	"github.com/yiyiSmallti/precinct-alcove/internal/mesh"
	alrt "github.com/yiyiSmallti/precinct-alcove/internal/runtime"
)

// The direct automation tests run the test binary as the executor, as
// TestAutomationChild does. ALCOVE_DIRECT_CHILD names a control file: its
// first line is the command the next session/prompt takes, and is removed
// as that prompt comes in.
//
//	hold <path>   answer, then keep the turn going until <path> exists
//	die           exit at once without answering: the connection drops
//	              before anything ran
//	answer <text> answer with <text>
//	fail <text>   answer, then end the turn as failed
//
// Every prompt is counted in ALCOVE_DIRECT_COUNT, one session id a line.
func TestDirectAutomationChild(t *testing.T) {
	if os.Getenv("ALCOVE_DIRECT_CHILD") == "" {
		return
	}
	count, _ := os.OpenFile(os.Getenv("ALCOVE_DIRECT_COUNT"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0600)
	if count != nil {
		defer count.Close()
	}
	commands := map[string]string{} // session -> what its prompt said
	taken := map[string]bool{}
	in := bufio.NewScanner(os.Stdin)
	out := json.NewEncoder(os.Stdout)
	var write sync.Mutex
	say := func(v any) {
		write.Lock()
		defer write.Unlock()
		_ = out.Encode(v)
	}
	reply := func(id json.RawMessage, result any) {
		say(map[string]any{"jsonrpc": "2.0", "id": id, "result": result})
	}
	event := func(sid, kind string, data any) {
		say(map[string]any{"jsonrpc": "2.0", "method": "session.event", "params": map[string]any{"sessionId": sid, "event": map[string]any{"type": kind, "data": data}}})
	}
	next := func() string {
		b, err := os.ReadFile(os.Getenv("ALCOVE_DIRECT_CHILD"))
		if err != nil {
			return ""
		}
		line, rest, _ := strings.Cut(strings.TrimPrefix(string(b), "\n"), "\n")
		_ = os.WriteFile(os.Getenv("ALCOVE_DIRECT_CHILD"), []byte(rest), 0600)
		return strings.TrimSpace(line)
	}
	var mu sync.Mutex
	for in.Scan() {
		var msg struct {
			ID     json.RawMessage
			Method string
			Params struct{ SessionID string }
		}
		if json.Unmarshal(in.Bytes(), &msg) != nil || len(msg.ID) == 0 {
			continue
		}
		var result any
		switch msg.Method {
		case "initialize":
			if b, _ := os.ReadFile(os.Getenv("ALCOVE_DIRECT_CHILD")); strings.HasPrefix(string(b), "nostart") {
				next()
				os.Exit(3) // it never came up
			}
			result = map[string]any{"serverInfo": map[string]string{"name": "direct", "version": "1"}}
		case "session/prompt":
			mu.Lock()
			if !taken[msg.Params.SessionID] {
				taken[msg.Params.SessionID] = true
				if count != nil {
					fmt.Fprintln(count, msg.Params.SessionID)
				}
				commands[msg.Params.SessionID] = next()
			}
			line := commands[msg.Params.SessionID]
			mu.Unlock()
			cmd, text, _ := strings.Cut(line, " ")
			if cmd == "die" {
				os.Exit(3) // the connection drops; nothing answered
			}
			if cmd == "" || cmd == "hold" || cmd == "waitdie" {
				text = "done"
			}
			reply(msg.ID, map[string]any{"messageId": "m1", "running": true})
			if cmd == "fail" {
				event(msg.Params.SessionID, "turn/end", map[string]any{"reason": map[string]string{"kind": "error", "message": text}})
				continue
			}
			event(msg.Params.SessionID, "assistant/message", map[string]any{"turn": 1, "step": 1, "usage": map[string]int{"inputTokens": 7, "outputTokens": 9}, "message": map[string]any{"content": []any{map[string]string{"type": "text", "text": text}}}})
			if cmd == "waitdie" {
				// Taken, then the connection goes before the turn ends.
				os.Exit(3)
			}
			if cmd != "hold" {
				commands[msg.Params.SessionID] = "answered " + text
				event(msg.Params.SessionID, "turn/end", map[string]any{"reason": map[string]string{"kind": "completed"}})
			}
		case "session/wait":
			// A held turn ends only once its file is there; the answer
			// itself was already sent with the prompt.
			mu.Lock()
			line := commands[msg.Params.SessionID]
			mu.Unlock()
			if cmd, path, _ := strings.Cut(line, " "); cmd == "hold" {
				go func(id json.RawMessage) {
					for ; func() bool { _, err := os.Stat(path); return err != nil }(); time.Sleep(5 * time.Millisecond) {
					}
					mu.Lock()
					event(msg.Params.SessionID, "turn/end", map[string]any{"reason": map[string]string{"kind": "completed"}})
					mu.Unlock()
					reply(id, nil)
				}(msg.ID)
				continue
			}
		}
		reply(msg.ID, result)
		if msg.Method == "shutdown" {
			os.Exit(0)
		}
	}
	os.Exit(0)
}

// directRule is the saved rule of an automation the test drives by hand.
func directRule(t *testing.T, a *App, at Automation) localRule {
	t.Helper()
	tr, ok := a.findRuleTrigger(at.Bot, at.ID)
	if !ok {
		t.Fatal("missing trigger")
	}
	r, err := a.loadRule(at.Bot, tr)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// directApp is autoTestApp with the test binary as executor "directtest",
// and a workspace its runs work in. Every prompt the executor takes is
// appended to the count file.
type directApp struct {
	*App
	t        *testing.T
	ws       string
	control  string // the executor's next command, one line each
	count    string
	clock    *directClock
	promptsN func() int
}

// directClock is the app's clock for these tests. The run's goroutines and
// the scheduler's queue read it while the test moves it, so it is locked;
// autoTestApp's is a bare variable.
type directClock struct {
	mu sync.Mutex
	at time.Time
}

func (c *directClock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.at
}

func (c *directClock) advance(by time.Duration) time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.at = c.at.Add(by)
	return c.at
}

// newDirectApp is Alcove on root with the test binary as executor
// "directtest" when withExecutor, on a locked clock starting at start.
func newDirectApp(t *testing.T, root string, start time.Time, withExecutor bool) *directApp {
	t.Helper()
	c := &directClock{at: start}
	a, err := New(Config{DataDir: root, Secrets: credentials.FileSecrets{Dir: root}, MeshListenAddr: "-", Clock: c.now})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(a.Close)
	dir := t.TempDir()
	d := &directApp{App: a, t: t, clock: c, control: filepath.Join(dir, "control"), count: filepath.Join(dir, "count")}
	d.promptsN = func() int {
		b, _ := os.ReadFile(d.count)
		return len(strings.Fields(string(b)))
	}
	if !withExecutor {
		return d
	}
	directCreds(t, a)
	if err = a.Bridge.Start(t.Context(), "direct-"+a.Identity.ID[:8]); err != nil {
		t.Fatal(err)
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if err = a.Runtimes.RegisterProvider(alrt.ProviderSpec{Kind: "directtest", Title: "测试执行者", Plugin: "@precinct/test", Command: exe,
		Args: []string{"-test.run=^TestDirectAutomationChild$"}, Env: []string{"ALCOVE_DIRECT_CHILD=" + d.control, "ALCOVE_DIRECT_COUNT=" + d.count}}); err != nil {
		t.Fatal(err)
	}
	return d
}

// directCreds is the model credential an executor is launched with.
func directCreds(t *testing.T, a *App) {
	t.Helper()
	if _, err := a.Creds.Add("测试服务", "deepseek-official", "http://127.0.0.1:9", "sk-test", "deepseek-v4-flash"); err != nil {
		t.Fatal(err)
	}
}

func directTestApp(t *testing.T) *directApp {
	t.Helper()
	d := newDirectApp(t, t.TempDir(), time.Date(2026, 5, 20, 0, 0, 0, 0, time.UTC), true)
	w, err := d.Workspaces.Create("项目", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	d.ws = w.ID
	return d
}

// tell queues the executor's next command(s).
func (d *directApp) tell(lines ...string) {
	d.t.Helper()
	if b, err := os.ReadFile(d.control); err == nil {
		if left := strings.TrimSpace(string(b)); left != "" {
			lines = append(strings.Split(left, "\n"), lines...)
		}
	}
	if err := os.WriteFile(d.control, []byte(strings.Join(lines, "\n")+"\n"), 0600); err != nil {
		d.t.Fatal(err)
	}
}

func (d *directApp) try(o AutomationOptions) board.Card {
	d.t.Helper()
	o.Runtime = "directtest"
	c, err := d.TryAutomation(context.Background(), AutomationInput{Bot: bots.IndexID, Prompt: "做事", Workspace: d.ws, Options: o})
	if err != nil {
		d.t.Fatal(err)
	}
	return c
}

func (d *directApp) card(id string) board.Card {
	d.t.Helper()
	c, err := d.Board.Get(id)
	if err != nil {
		d.t.Fatal(err)
	}
	return c
}

func (d *directApp) mustScheduler() *sched.Scheduler {
	d.t.Helper()
	db, err := d.Scheduler()
	if err != nil {
		d.t.Fatal(err)
	}
	return db
}

func (d *directApp) job(id string) (sched.Task, bool) {
	d.t.Helper()
	db, err := d.Scheduler()
	if err != nil {
		d.t.Fatal(err)
	}
	return db.Get(cardJob(d.card(id)))
}

// waitJob is wait until the run's job is in one of the states.
func (d *directApp) waitJob(id string, states ...sched.State) sched.Task {
	d.t.Helper()
	for end := time.Now().Add(12 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		if v, ok := d.job(id); ok && slicesContains(states, v.State) {
			return v
		}
		if time.Now().After(end) {
			v, _ := d.job(id)
			d.t.Fatalf("job of %s never in %v: %s (%s); card %s %q", id, states, v.State, lastDirectResult(v), d.card(id).State, d.card(id).Note)
		}
	}
}

func (d *directApp) waitCard(id string, states ...string) board.Card {
	d.t.Helper()
	for end := time.Now().Add(12 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		if c := d.card(id); slicesContains(states, c.State) {
			return c
		}
		if time.Now().After(end) {
			c := d.card(id)
			v, _ := d.job(id)
			d.t.Fatalf("card %s never in %v: %s %q; job %s", id, states, c.State, c.Note, v.State)
		}
	}
}

func slicesContains[T comparable](list []T, v T) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}

// Two direct runs take one executor place between them: the second shows
// that it waits and why, and starts by itself once the first is done.
func TestDirectAutomationsQueueForOnePlace(t *testing.T) {
	d := directTestApp(t)
	if err := d.SetSchedulerLimits(sched.Limits{Executor: 1}); err != nil {
		t.Fatal(err)
	}
	hold := filepath.Join(t.TempDir(), "go")
	d.tell("hold "+hold, "answer second")
	first := d.try(AutomationOptions{})
	awaitAuto(t, func() bool { return d.promptsN() == 1 })
	second := d.try(AutomationOptions{})
	d.waitJob(second.ID, sched.Queued)
	label := d.cardQueueLabels()[cardJob(second)]
	if !strings.Contains(label, "排队第 1 位") || !strings.Contains(label, "执行者并发上限") {
		t.Fatalf("second run does not say why it waits: %q", label)
	}
	if v, _ := d.job(second.ID); v.State != sched.Queued || len(v.Runs) != 0 {
		t.Fatal(v)
	}
	if d.promptsN() != 1 {
		t.Fatal("both runs were sent:", d.promptsN())
	}
	// The board shows the queue label of the waiting run.
	for _, it := range d.BoardView() {
		if it.ID == first.ID && it.QueueLabel != "" || it.ID == second.ID && it.QueueLabel != label {
			t.Fatalf("board labels %+v", it.QueueLabel)
		}
	}
	os.WriteFile(hold, nil, 0600)
	if c := d.waitCard(first.ID, board.Done); c.Note != "done" {
		t.Fatal(c)
	}
	if c := d.waitCard(second.ID, board.Done); c.Note != "second" {
		t.Fatal(c)
	}
	if d.promptsN() != 2 {
		t.Fatal("prompts:", d.promptsN())
	}
	for _, id := range []string{first.ID, second.ID} {
		if v := d.waitJob(id, sched.Succeeded); len(v.Runs) != 1 || !v.Runs[0].Sent || v.Executor != "directtest" || v.Workspace != d.ws {
			t.Fatal(v)
		}
	}
}

// A run whose executor never came up (nothing was sent) is queued again by
// the scheduler's rules, with the reason on the card; one that ran and
// failed is not tried again.
func TestDirectAutomationRetriesOnlyWhatNeverRan(t *testing.T) {
	d := directTestApp(t)
	repo := t.TempDir()
	for _, args := range [][]string{{"init", "-q"}, {"-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "-q", "--allow-empty", "-m", "one"}} {
		if out, err := exec.Command("git", append([]string{"-C", repo}, args...)...).CombinedOutput(); err != nil {
			t.Fatal(err, string(out))
		}
	}
	project := d.ws
	w, err := d.Workspaces.Create("仓库", repo)
	if err != nil {
		t.Fatal(err)
	}
	d.ws = w.ID
	d.tell("nostart", "answer after retry")
	c := d.try(AutomationOptions{Worktree: true})
	// First attempt: the executor does not come up, so nothing was sent.
	awaitAuto(t, func() bool { v, ok := d.job(c.ID); return ok && v.State == sched.Queued && len(v.Runs) == 1 })
	v, _ := d.job(c.ID)
	if v.Runs[0].Sent || v.Runs[0].Failure != sched.Transient || d.promptsN() != 0 {
		t.Fatalf("first attempt %+v", v.Runs)
	}
	awaitAuto(t, func() bool { return d.card(c.ID).State == board.Queued })
	if got := d.card(c.ID); got.Note == "" {
		t.Fatal("no reason shown while waiting again")
	}
	if label := d.cardQueueLabels()[cardJob(c)]; !strings.Contains(label, "失败退避") {
		t.Fatalf("no retry shown: %q", label)
	}
	// Past the backoff the scheduler tries again, in the same copy of the
	// project, and that one is answered.
	d.clock.advance(5 * time.Second)
	d.kickDirect(d.mustScheduler())
	if got := d.waitCard(c.ID, board.Done); got.Note != "after retry" {
		t.Fatal(got)
	}
	if v = d.waitJob(c.ID, sched.Succeeded); len(v.Runs) != 2 || !v.Runs[1].Sent || d.promptsN() != 1 {
		t.Fatal(v.Runs, d.promptsN())
	}
	d.ws = project

	// The connection drops with the prompt unanswered: nobody knows whether
	// the executor started on it, so it is not sent again.
	d.tell("die")
	lost := d.try(AutomationOptions{})
	d.waitCard(lost.ID, board.Failed)
	if v := d.waitJob(lost.ID, sched.Failed); len(v.Runs) != 1 || !v.Runs[0].Sent {
		t.Fatal("a run that may have started was queued again", v)
	}

	// A run that was sent and failed ends as failed, once.
	d.tell("fail broke")
	again := d.try(AutomationOptions{})
	got := d.waitCard(again.ID, board.Failed)
	if !strings.Contains(got.Note, "broke") || got.Runs[0].Result != board.Failed {
		t.Fatal(got)
	}
	if v := d.waitJob(again.ID, sched.Failed); len(v.Runs) != 1 || !v.Runs[0].Sent {
		t.Fatal(v)
	}
	// The executor took the prompt and then the connection dropped: the
	// work may be under way, so it is not sent again.
	d.tell("waitdie")
	cut := d.try(AutomationOptions{})
	awaitAuto(t, func() bool { return d.promptsN() == 4 })
	if got := d.waitCard(cut.ID, board.Failed); !strings.Contains(got.Note, "connection closed") {
		t.Fatal(got)
	}
	if v := d.waitJob(cut.ID, sched.Failed); len(v.Runs) != 1 || !v.Runs[0].Sent {
		t.Fatal("a run that had started was queued again", v)
	}
	d.clock.advance(time.Minute)
	d.kickDirect(d.mustScheduler())
	time.Sleep(300 * time.Millisecond)
	if n := d.promptsN(); n != 4 {
		t.Fatal("the same work was sent twice:", n)
	}
}

// Cancelling a queued run takes it out of the queue; cancelling a running
// one stops it and gives its place back.
func TestDirectAutomationCancel(t *testing.T) {
	d := directTestApp(t)
	if err := d.SetSchedulerLimits(sched.Limits{Executor: 1}); err != nil {
		t.Fatal(err)
	}
	hold := filepath.Join(t.TempDir(), "go")
	d.tell("hold "+hold, "answer next")
	running := d.try(AutomationOptions{})
	awaitAuto(t, func() bool { return d.promptsN() == 1 })
	queued := d.try(AutomationOptions{})
	d.waitJob(queued.ID, sched.Queued)
	if _, err := d.applyCardAction(context.Background(), mesh.CardUpdateRequest{ID: queued.ID, Action: "cancel"}); err != nil {
		t.Fatal(err)
	}
	if v := d.waitJob(queued.ID, sched.Cancelled); len(v.Runs) != 0 {
		t.Fatal("a cancelled run was claimed", v)
	}
	if c := d.waitCard(queued.ID, board.Cancelled); c.Note != "" {
		t.Fatal(c)
	}
	os.WriteFile(hold, nil, 0600)
	d.waitCard(running.ID, board.Done)

	// Running: the stop reaches the executor and the run ends cancelled.
	hold2 := filepath.Join(t.TempDir(), "go2")
	// The cancelled run never took its answer: drop what was left for it.
	os.Remove(d.control)
	d.tell("hold " + hold2)
	third := d.try(AutomationOptions{})
	awaitAuto(t, func() bool { return d.promptsN() == 2 })
	if _, err := d.applyCardAction(context.Background(), mesh.CardUpdateRequest{ID: third.ID, Action: "cancel"}); err != nil {
		t.Fatal(err)
	}
	if c := d.waitCard(third.ID, board.Cancelled); !c.Runs[0].Ended.IsZero() && c.Runs[0].Result != "cancelled" {
		t.Fatal(c)
	}
	if v := d.waitJob(third.ID, sched.Cancelled); v.Runs[0].Failure != sched.Stopped {
		t.Fatal(v)
	}
	os.WriteFile(hold2, nil, 0600)
	// The place is free again: a new run goes at once.
	d.tell("answer fourth")
	fourth := d.try(AutomationOptions{})
	if c := d.waitCard(fourth.ID, board.Done); c.Note != "fourth" {
		t.Fatal(c)
	}
}

// Pausing the automation ends its runs still waiting; the one under way
// finishes as any automation's run does.
func TestDirectAutomationPauseEndsQueued(t *testing.T) {
	d := directTestApp(t)
	if err := d.SetSchedulerLimits(sched.Limits{Executor: 1}); err != nil {
		t.Fatal(err)
	}
	hold := filepath.Join(t.TempDir(), "go")
	d.tell("hold " + hold)
	trial := d.try(AutomationOptions{})
	awaitAuto(t, func() bool { return d.promptsN() == 1 })
	in := AutomationInput{Bot: bots.IndexID, Name: "定时", Prompt: "做事", Workspace: d.ws, Options: AutomationOptions{Runtime: "directtest", Once: d.clock.now().Add(time.Hour)}}
	saved, err := d.SaveAutomation(in)
	if err != nil {
		t.Fatal(err)
	}
	rule := directRule(t, d.App, saved)
	in.ID = rule.Trigger.ID
	runs := make([]board.Card, 2)
	for i := range runs {
		runs[i], err = d.TryAutomation(context.Background(), in)
		if err != nil {
			t.Fatal(err)
		}
	}
	d.waitJob(runs[0].ID, sched.Queued)
	d.waitJob(runs[1].ID, sched.Queued)
	if err = d.SetAutomationPaused(bots.IndexID, rule.Trigger.ID, true); err != nil {
		t.Fatal(err)
	}
	for _, c := range runs {
		if got := d.waitCard(c.ID, board.Cancelled); got.Note != "自动化已暂停" {
			t.Fatal(got)
		}
		if v, _ := d.job(c.ID); v.State != sched.Cancelled {
			t.Fatal(v)
		}
	}
	if label := d.cardQueueLabels()[cardJob(runs[0])]; label != "" {
		t.Fatal("a cancelled run still queues:", label)
	}
	os.WriteFile(hold, nil, 0600)
	d.waitCard(trial.ID, board.Done)
}

// Deleting the bot ends its direct runs, queued or running.
func TestDirectAutomationBotRemoved(t *testing.T) {
	d := directTestApp(t)
	b, err := d.NewContact(bots.DirectoryBot{Name: "助手", Soul: "帮忙"})
	if err != nil {
		t.Fatal(err)
	}
	if err = d.SetSchedulerLimits(sched.Limits{Executor: 1}); err != nil {
		t.Fatal(err)
	}
	hold := filepath.Join(t.TempDir(), "go")
	d.tell("hold "+hold, "answer next")
	start := func(name string) board.Card {
		c, err := d.TryAutomation(context.Background(), AutomationInput{Bot: b.ID, Name: name, Prompt: "做事", Workspace: d.ws, Options: AutomationOptions{Runtime: "directtest"}})
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	running := start("一")
	awaitAuto(t, func() bool { return d.promptsN() == 1 })
	queued := start("二")
	d.waitJob(queued.ID, sched.Queued)
	if err = d.RemoveBot(b.ID, false); err != nil {
		t.Fatal(err)
	}
	for _, c := range []board.Card{running, queued} {
		got := d.waitCard(c.ID, board.Cancelled)
		if got.Note != whyBotRemoved {
			t.Fatal(got)
		}
		if v := d.waitJob(c.ID, sched.Cancelled); v.State != sched.Cancelled {
			t.Fatal(v)
		}
	}
	os.WriteFile(hold, nil, 0600)
}

// The precheck runs before the run queues, so a failed one never takes a
// place, and a queued run keeps its turn after the precheck passed.
func TestDirectAutomationPrecheckBeforeQueue(t *testing.T) {
	d := directTestApp(t)
	if err := d.SetSchedulerLimits(sched.Limits{Executor: 1}); err != nil {
		t.Fatal(err)
	}
	hold := filepath.Join(t.TempDir(), "go")
	d.tell("hold "+hold, "answer next")
	busy := d.try(AutomationOptions{})
	awaitAuto(t, func() bool { return d.promptsN() == 1 })
	in := AutomationInput{Bot: bots.IndexID, Name: "检查", Prompt: "做事", Workspace: d.ws, Cron: "0 * * * *", Options: AutomationOptions{Runtime: "directtest", Precheck: "exit 7"}}
	saved, err := d.SaveAutomation(in)
	if err != nil {
		t.Fatal(err)
	}
	rule := directRule(t, d.App, saved)
	d.clock.advance(time.Hour)
	d.tickAuto(context.Background(), rule)
	// The precheck failed while the place was taken: nothing was queued.
	awaitAuto(t, func() bool {
		rows, _ := d.AutomationHistory(bots.IndexID, rule.Trigger.ID, "", 5)
		return len(rows) == 1 && rows[0].State != board.Planning
	})
	rows, _ := d.AutomationHistory(bots.IndexID, rule.Trigger.ID, "", 5)
	if rows[0].State != "skipped_precheck" || !strings.Contains(rows[0].Remark, "7") {
		t.Fatal(rows)
	}
	c := d.card(rows[0].CardID)
	if v, ok := d.job(c.ID); ok {
		t.Fatal("a skipped run queued:", v)
	}
	// A precheck that passes queues behind the busy place and runs after it.
	in.Options.Precheck = "true"
	in.ID = rule.Trigger.ID
	if saved, err = d.SaveAutomation(in); err != nil {
		t.Fatal(err)
	}
	rule = directRule(t, d.App, saved)
	d.clock.advance(time.Hour)
	d.tickAuto(context.Background(), rule)
	awaitAuto(t, func() bool {
		rows, _ := d.AutomationHistory(bots.IndexID, rule.Trigger.ID, "", 5)
		return len(rows) == 2
	})
	rows, _ = d.AutomationHistory(bots.IndexID, rule.Trigger.ID, "", 5)
	behind := d.card(rows[0].CardID)
	d.waitJob(behind.ID, sched.Queued)
	if got := d.card(behind.ID); got.State != board.Queued || got.Note != "" {
		t.Fatal(got)
	}
	if label := d.cardQueueLabels()[cardJob(behind)]; !strings.Contains(label, "执行者并发上限") {
		t.Fatal(label)
	}
	os.WriteFile(hold, nil, 0600)
	d.waitCard(busy.ID, board.Done)
	if got := d.waitCard(behind.ID, board.Done); got.Note != "next" {
		t.Fatal(got)
	}
}

// Across a restart: what was still queued goes on by itself, and what had
// been sent is not sent again but ends as the interrupted run it is.
func TestDirectAutomationRestart(t *testing.T) {
	root := t.TempDir()
	start := time.Date(2026, 5, 20, 0, 0, 0, 0, time.UTC)
	open := func() *directApp { return newDirectApp(t, root, start, true) }
	a := open()
	w, err := a.Workspaces.Create("项目", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	a.ws = w.ID
	if err = a.SetSchedulerLimits(sched.Limits{Executor: 1}); err != nil {
		t.Fatal(err)
	}
	hold := filepath.Join(t.TempDir(), "go")
	a.tell("hold " + hold)
	one := a.try(AutomationOptions{})
	awaitAuto(t, func() bool { return a.promptsN() == 1 })
	two := a.try(AutomationOptions{})
	a.waitJob(two.ID, sched.Queued)
	if label := a.cardQueueLabels()[cardJob(two)]; !strings.Contains(label, "执行者并发上限") {
		t.Fatal(label)
	}
	// Alcove goes while one is under way and two still waits.
	a.Close()

	b := open()
	defer b.Close()
	b.ws = a.ws
	b.tell("answer resumed")
	db, err := b.Scheduler()
	if err != nil {
		t.Fatal(err)
	}
	b.restoreSchedule(db)
	if c := b.waitCard(one.ID, board.Failed); !strings.Contains(c.Note, "客户端退出") {
		t.Fatal(c)
	}
	if v, _ := db.Get(cardJob(one)); v.State != sched.Failed || len(v.Runs) != 1 || !v.Runs[0].Sent {
		t.Fatal(v)
	}
	// The one that never left goes on by itself, and only it.
	awaitAuto(t, func() bool { return b.promptsN() == 1 })
	if c := b.waitCard(two.ID, board.Done); c.Note != "resumed" {
		t.Fatal(c)
	}
	if v := b.waitJob(two.ID, sched.Succeeded); len(v.Runs) != 1 {
		t.Fatal(v)
	}
	// Both runs' results were delivered, once each.
	b.pumpAutoResults(context.Background())
	awaitAuto(t, func() bool {
		b.bots.auto.mu.Lock()
		defer b.bots.auto.mu.Unlock()
		return len(b.bots.auto.pending) == 0
	})
	os.Remove(hold)
}

// Quitting ends a run under way with how it stopped, and the next start
// shows it so.
func TestDirectAutomationQuitInterrupts(t *testing.T) {
	d := directTestApp(t)
	hold := filepath.Join(t.TempDir(), "go")
	d.tell("hold " + hold)
	c := d.try(AutomationOptions{})
	d.waitCard(c.ID, board.Running)
	done := make(chan struct{})
	go func() { d.App.Close(); close(done) }()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("Close did not end")
	}
	if got := d.card(c.ID); got.State != board.Failed || !strings.Contains(got.Note, "客户端退出") {
		t.Fatal(got)
	}
}

// A direct run's history row, delivered result and token count are as any
// automation's; its own failures are not retried by the scheduler.
func TestDirectAutomationResultsAndHistory(t *testing.T) {
	d := directTestApp(t)
	deliveries := make(chan string, 4)
	result := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		data, err := io.ReadAll(r.Body)
		deliveries <- fmt.Sprintln(r.Method, r.URL, r.Header, err, string(data))
	}))
	defer result.Close()
	in := AutomationInput{Bot: bots.IndexID, Name: "交付", Prompt: "做事", Workspace: d.ws, Options: AutomationOptions{Runtime: "directtest", Results: "webhook", Once: d.clock.now().Add(time.Hour)}, ResultURL: result.URL + "/hook"}
	rule, err := d.SaveAutomation(in)
	if err != nil {
		t.Fatal(err)
	}
	in.ID = rule.ID
	d.tell("answer 交付好了")
	c, err := d.TryAutomation(context.Background(), in)
	if err != nil {
		t.Fatal(err)
	}
	d.waitCard(c.ID, board.Done)
	d.waitJob(c.ID, sched.Succeeded)
	d.pumpAutoResults(context.Background())
	awaitAuto(t, func() bool {
		d.bots.auto.mu.Lock()
		defer d.bots.auto.mu.Unlock()
		_, waiting := d.bots.auto.pending[c.ID]
		return !waiting
	})
	rows, _ := d.AutomationHistory(bots.IndexID, rule.ID, "", 5)
	if len(rows) != 1 || !rows[0].OK || rows[0].Remark != "交付好了" || rows[0].Tokens != 16 || rows[0].Session != "task-auto-"+c.ID {
		t.Fatalf("history %+v", rows)
	}
	select {
	case data := <-deliveries:
		if !strings.Contains(data, "交付好了") || !strings.Contains(data, `"tokens":16`) {
			t.Fatal(data)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("result not delivered")
	}
}

// A file rule's cursor is held while its direct run is going, so the files
// it writes itself start nothing; folded back once it ended.
func TestDirectAutomationFileCursor(t *testing.T) {
	d := directTestApp(t)
	dir := t.TempDir()
	w, err := d.Workspaces.Create("文件", dir)
	if err != nil {
		t.Fatal(err)
	}
	r := saveTestRule(t, d.App, AutomationInput{Workspace: w.ID, Folder: w.Dir, Options: AutomationOptions{Event: "file", Place: "*.go", Runtime: "directtest"}})
	poll := func() {
		cur, err := d.cursor(r)
		if err != nil {
			t.Fatal(err)
		}
		events, err := d.pollAuto(context.Background(), r, nil)
		if err != nil {
			t.Fatal(err)
		}
		if err = d.acceptEvents(context.Background(), r, cur, events); err != nil {
			t.Fatal(err)
		}
	}
	hold := filepath.Join(t.TempDir(), "go")
	d.tell("hold " + hold)
	write := func(name string) {
		if err = os.WriteFile(filepath.Join(dir, name), []byte("x"), 0600); err != nil {
			t.Fatal(err)
		}
		// Dated after the rule, on the clock the app reads.
		if err = os.Chtimes(filepath.Join(dir, name), d.clock.now(), d.clock.now().Add(time.Second)); err != nil {
			t.Fatal(err)
		}
	}
	poll() // the first scan is the baseline: it starts nothing
	write("a.go")
	d.clock.advance(time.Minute)
	poll()
	rows, _ := d.AutomationHistory(r.Bot, r.Trigger.ID, "", 5)
	if len(rows) != 1 {
		t.Fatal(rows)
	}
	c := d.card(rows[0].CardID)
	awaitAuto(t, func() bool { return d.promptsN() == 1 })
	cur, err := d.cursor(r)
	if err != nil || !cur.Hold {
		t.Fatalf("cursor not held: %+v %v", cur, err)
	}
	// The run's own write, while it goes: no second run, the baseline waits.
	write("b.go")
	poll()
	if rows, _ = d.AutomationHistory(r.Bot, r.Trigger.ID, "", 5); len(rows) != 1 {
		t.Fatal("ran twice:", rows)
	}
	os.WriteFile(hold, nil, 0600)
	d.waitCard(c.ID, board.Done)
	// Ended: the next scan makes the files as they are the new baseline.
	d.clock.advance(time.Minute)
	poll()
	cur, _ = d.cursor(r)
	if cur.Hold || len(cur.Queue) != 0 {
		t.Fatalf("still held after the run ended: %+v", cur)
	}
	if rows, _ = d.AutomationHistory(r.Bot, r.Trigger.ID, "", 5); len(rows) != 1 {
		t.Fatal("the run's own write started another run:", rows)
	}
}

// Automations that are not direct are handed to the bot as before: a card
// job, nothing run locally.
func TestAutomationNotDirectIsUnchanged(t *testing.T) {
	d := directTestApp(t)
	c, err := d.TryAutomation(context.Background(), AutomationInput{Bot: "code", Name: "交给 bot", Prompt: "做事"})
	if err != nil {
		t.Fatal(err)
	}
	awaitAuto(t, func() bool {
		db, _ := d.Scheduler()
		v, ok := db.Get(cardJob(c))
		return ok && v.Kind == cardKind
	})
	db, _ := d.Scheduler()
	v, _ := db.Get(cardJob(c))
	if v.Kind != cardKind || v.State != sched.Queued || v.Executor == "" {
		t.Fatal(v)
	}
	if got := d.card(c.ID); got.State != board.Queued || got.Delivered {
		t.Fatal(got)
	}
	if n := len(db.List(directKind)); n != 0 {
		t.Fatal("a non-direct run got a local job:", n)
	}
	if d.promptsN() != 0 {
		t.Fatal("a non-direct run ran locally")
	}
}

// A direct run missed past its grace is skipped by the queue's rule, before
// the precheck or a place: nothing is queued for it.
func TestDirectAutomationMissedGraceIsSkipped(t *testing.T) {
	d := directTestApp(t)
	in := AutomationInput{Bot: bots.IndexID, Name: "定时", Prompt: "做事", Workspace: d.ws, Cron: "0 * * * *", Options: AutomationOptions{Runtime: "directtest", GraceMinutes: 10}}
	saved, err := d.SaveAutomation(in)
	if err != nil {
		t.Fatal(err)
	}
	r := directRule(t, d.App, saved)
	// Alcove was closed over a slot: within the grace it is caught up, as a
	// direct run that queues like any other.
	d.clock.advance(3 * time.Hour)
	d.tickAuto(context.Background(), r)
	awaitAuto(t, func() bool {
		rows, _ := d.AutomationHistory(bots.IndexID, r.Trigger.ID, "", 5)
		return len(rows) == 1 && rows[0].State != board.Planning
	})
	rows, _ := d.AutomationHistory(bots.IndexID, r.Trigger.ID, "", 5)
	if rows[0].State != board.Queued {
		t.Fatal(rows)
	}
	awaitAuto(t, func() bool { v, ok := d.job(rows[0].CardID); return ok && v.Kind == directKind })
	// Closed again past the grace: that slot is skipped, before the precheck
	// or a place, by the queue's own rule.
	d.tell("answer never")
	d.clock.advance(90 * time.Minute)
	d.tickAuto(context.Background(), r)
	awaitAuto(t, func() bool {
		rows, _ := d.AutomationHistory(bots.IndexID, r.Trigger.ID, "", 5)
		return len(rows) == 2 && rows[0].State != board.Planning
	})
	rows, _ = d.AutomationHistory(bots.IndexID, r.Trigger.ID, "", 5)
	if rows[0].State != "skipped_grace" || rows[0].CardID == rows[1].CardID {
		t.Fatal(rows)
	}
	if v, ok := d.job(rows[0].CardID); ok {
		t.Fatal("a skipped run took a place or queued:", v)
	}
}

// Across a restart, a run the owner had cancelled while it waited stays
// cancelled, and one whose precheck never finished is ended by the pump.
func TestDirectAutomationRestartSettlesQueued(t *testing.T) {
	root := t.TempDir()
	now := time.Date(2026, 5, 20, 0, 0, 0, 0, time.UTC)
	open := func() *App {
		a, err := New(Config{DataDir: root, Secrets: credentials.FileSecrets{Dir: root}, MeshListenAddr: "-", Clock: func() time.Time { return now }})
		if err != nil {
			t.Fatal(err)
		}
		return a
	}
	a := open()
	w, err := a.Workspaces.Create("项目", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err = a.SetSchedulerLimits(sched.Limits{Executor: 1}); err != nil {
		t.Fatal(err)
	}
	// No executor here: the runs wait for one.
	start := func() board.Card {
		c, err := a.TryAutomation(context.Background(), AutomationInput{Bot: bots.IndexID, Prompt: "做事", Workspace: w.ID, Options: AutomationOptions{Runtime: "nosuch"}})
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	one := start()
	awaitAuto(t, func() bool {
		db, _ := a.Scheduler()
		v, ok := db.Get(cardJob(one))
		return ok && v.State == sched.Queued
	})
	two := start()
	awaitAuto(t, func() bool { db, _ := a.Scheduler(); _, ok := db.Get(cardJob(two)); return ok })
	// The owner cancels the waiting one; the exit cuts the other's record.
	if _, err = a.applyCardAction(context.Background(), mesh.CardUpdateRequest{ID: two.ID, Action: "cancel"}); err != nil {
		t.Fatal(err)
	}
	db, _ := a.Scheduler()
	awaitAuto(t, func() bool { v, _ := db.Get(cardJob(two)); return v.State == sched.Cancelled })
	a.Close()

	b := open()
	defer b.Close()
	db, err = b.Scheduler()
	if err != nil {
		t.Fatal(err)
	}
	b.restoreSchedule(db)
	if v, _ := db.Get(cardJob(two)); v.State != sched.Cancelled {
		t.Fatal(v)
	}
	// The waiting one is still queued and shows why, and nothing is sent.
	if v, _ := db.Get(cardJob(one)); v.State != sched.Queued {
		t.Fatal(v)
	}
	if c, _ := b.Board.Get(two.ID); c.State != board.Cancelled {
		t.Fatal(c)
	}
	// The results of both are delivered once, as for any ended run.
	b.pumpAutoResults(context.Background())
	awaitAuto(t, func() bool {
		b.bots.auto.mu.Lock()
		defer b.bots.auto.mu.Unlock()
		_, waiting := b.bots.auto.pending[two.ID]
		return !waiting
	})
}

// The exit fell between admission and the card showing running: nothing had
// left, so after the restart the run is queued again and goes on.
func TestDirectAutomationRestartAfterClaim(t *testing.T) {
	root := t.TempDir()
	start := time.Date(2026, 5, 20, 0, 0, 0, 0, time.UTC)
	// No executor in the first Alcove: the run waits for one.
	open := func() *directApp { return newDirectApp(t, root, start, false) }
	a := open()
	w, err := a.Workspaces.Create("项目", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	a.ws = w.ID
	// No executor here, so the run waits for one.
	c := a.try(AutomationOptions{})
	awaitAuto(t, func() bool { v, ok := a.job(c.ID); return ok && v.State == sched.Queued && len(v.Runs) == 1 })
	a.Close()

	b := open()
	defer b.Close()
	b.ws = a.ws
	directCreds(t, b.App)
	if err = b.Bridge.Start(t.Context(), "direct-"+b.Identity.ID[:8]); err != nil {
		t.Fatal(err)
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if err = b.Runtimes.RegisterProvider(alrt.ProviderSpec{Kind: "directtest", Title: "测试执行者", Plugin: "@precinct/test", Command: exe,
		Args: []string{"-test.run=^TestDirectAutomationChild$"}, Env: []string{"ALCOVE_DIRECT_CHILD=" + b.control, "ALCOVE_DIRECT_COUNT=" + b.count}}); err != nil {
		t.Fatal(err)
	}
	b.tell("answer went on")
	db, err := b.Scheduler()
	if err != nil {
		t.Fatal(err)
	}
	// As an exit between admission and the card showing running left it:
	// admitted, the card still queued, nothing sent.
	b.clock.advance(5 * time.Second)
	if _, err = db.Claim("before-exit", cardJob(c), "probe"); err != nil {
		t.Fatal(err)
	}
	if v, _ := db.Get(cardJob(c)); v.State != sched.Running || len(v.Runs) != 2 || v.Runs[1].Sent {
		t.Fatal(v)
	}
	if got, _ := b.Board.Get(c.ID); got.State != board.Queued {
		t.Fatal(got)
	}
	b.restoreSchedule(db)
	if v, _ := db.Get(cardJob(c)); v.State != sched.Queued || v.Runs[1].Failure != sched.Interrupted {
		t.Fatal("not queued again", v)
	}
	// Past the backoff it starts by itself.
	b.clock.advance(5 * time.Second)
	b.kickDirect(db)
	awaitAuto(t, func() bool { return b.promptsN() == 1 })
	if got := b.waitCard(c.ID, board.Done); got.Note != "went on" {
		t.Fatal(got)
	}
	if v := b.waitJob(c.ID, sched.Succeeded); v.Kind != directKind {
		t.Fatal(v)
	}
}
