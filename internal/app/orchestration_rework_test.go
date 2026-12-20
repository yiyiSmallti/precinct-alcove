package app

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/board"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/credentials"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/sched"
)

func (r *orchRig) git(args ...string) string {
	r.t.Helper()
	out, err := exec.Command("git", append([]string{"-C", r.w.Dir}, args...)...).CombinedOutput()
	if err != nil {
		r.t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

// quiet steps a few times and lets what a step began finish.
func (r *orchRig) quiet() {
	r.t.Helper()
	for range 5 {
		r.step()
		time.Sleep(20 * time.Millisecond)
	}
}

func (r *orchRig) press(id, action string) {
	r.t.Helper()
	if err := r.a.EditPanelTask(context.Background(), OrchestrationPlugin, id, map[string]any{"action": action}); err != nil {
		r.t.Fatalf("%s: %v", action, err)
	}
}

func (r *orchRig) lastOf(task string) orchDispatch {
	r.t.Helper()
	v, err := r.a.orchestrated()
	if err != nil {
		r.t.Fatal(err)
	}
	d, ok := v.byTask[task].last()
	if !ok {
		r.t.Fatal("never dispatched")
	}
	return d
}

// Mail a worker did not read yet sets it to work again only when it ended
// with its own report: never after it was stopped, lost, let go of, or its
// run closed.
func TestMailDoesNotReviveStoppedWorkers(t *testing.T) {
	r := newOrchRig(t)
	lead := r.coordinator()
	for _, c := range []struct {
		name, refused string
		end           func(run, task, disp, sid string)
		ends          string // the terminal's state after it
	}{
		{"worker-stop", "dispatch_settled", func(_, _, disp, _ string) { r.ok(lead, "orchestration worker-stop", "dispatch", disp) }, "exited"},
		{"stopped on the board", "dispatch_settled", func(_, task, _, _ string) { r.press(task, "stop") }, "exited"},
		{"run closed", "run_closed", func(run, _, _, _ string) { r.ok(lead, "orchestration run-close", "run", run, "yes", "true") }, "exited"},
		{"lost", "dispatch_settled", func(_, _, _, sid string) {
			r.term.set(sid, "exited")
			r.quiet() // not opened again while it is being missed either
			r.later(workerSettles + time.Second)
		}, "exited"},
		{"abandoned", "dispatch_settled", func(_, _, disp, sid string) {
			r.ok(lead, "orchestration worker-abandon", "dispatch", disp)
			r.term.set(sid, "idle") // it runs on, and is ready for input
		}, "idle"},
	} {
		run := at(r.ok(lead, "orchestration run-create", "objective", c.name), "run", "id").(string)
		d := r.start(lead, "spec", "干活", "keep-open", "true")
		disp, task, sid := d["id"].(string), d["task"].(string), d["session"].(string)
		r.ok(lead, "orchestration send", "to", "dispatch:"+disp, "subject", "顺便改改那个")
		r.ok(lead, "orchestration send", "to", "session:"+sid, "subject", "还有这个")
		c.end(run, task, disp, sid)
		r.eventually(c.name+" takes", func() bool { return r.term.get(sid).status == c.ends })
		r.quiet()
		if g := r.term.get(sid); g.status != c.ends || len(g.sent) != 1 {
			t.Errorf("%s: the worker is at work again: %s %q", c.name, g.status, g.sent)
		}
		r.refused(c.refused, lead, "orchestration send", "to", "dispatch:"+disp, "subject", "接着做")
	}

	// One that reported is there for more.
	r.ok(lead, "orchestration run-create", "objective", "做完的")
	d := r.start(lead, "spec", "干活")
	disp, sid := d["id"].(string), d["session"].(string)
	r.ok(sid, "orchestration send", "type", "worker_done", "outcome", "succeeded", "subject", "好了")
	r.term.set(sid, "exited")
	r.ok(lead, "orchestration send", "to", "dispatch:"+disp, "subject", "再补一点")
	r.step()
	r.eventually("it is opened again", func() bool { return r.term.get(sid).status == "idle" })
	r.eventually("and told", func() bool { r.step(); return len(r.term.get(sid).sent) == 2 })
}

// A gate holds a dispatch that waited before the gate was made, also one a
// restart put back in the queue; it cannot hold one already at work.
func TestGateHoldsQueuedDispatch(t *testing.T) {
	r := newOrchRig(t)
	lead := r.coordinator()
	r.ok(lead, "orchestration run-create", "objective", "先后")
	a := at(r.ok(lead, "orchestration task-create", "spec", "先做"), "task", "id").(string)
	b := at(r.ok(lead, "orchestration task-create", "spec", "后做", "deps", a), "task", "id").(string)
	d := r.start(lead, "task", b)
	if d["state"] != "queued" {
		t.Fatal(d)
	}
	gate := at(r.ok(lead, "orchestration gate-create", "task", b, "question", "真的要做吗？", "retry-request", "g"), "gate", "id").(string)
	if again := at(r.ok(lead, "orchestration gate-create", "task", b, "question", "真的要做吗？", "retry-request", "g"), "gate", "id"); again != gate {
		t.Fatal("the same request made another gate")
	}
	r.ok(lead, "orchestration task-update", "task", a, "status", "completed")
	r.quiet()
	got := at(r.ok(lead, "orchestration worker-show", "dispatch", d["id"].(string)), "dispatch").(map[string]any)
	if got["state"] != "queued" || got["reason"] != waitsForGate {
		t.Fatalf("started over an open gate: %v", got)
	}
	r.press(gate, "approve")
	sid := d["session"].(string)
	r.eventually("it starts once answered", func() bool { r.step(); return len(r.term.get(sid).sent) == 1 })
	if text := r.term.get(sid).sent[0]; !strings.Contains(text, "决定：同意") {
		t.Fatal(text)
	}
	r.refused("task_dispatched", lead, "orchestration gate-create", "task", b, "question", "晚了？")
	if n := len(r.ok(lead, "orchestration gate-list")["gates"].([]any)); n != 0 {
		t.Fatal("a refused gate was made")
	}

	// Claimed, then put back by a restart before it began.
	c := at(r.ok(lead, "orchestration task-create", "spec", "再来", "deps", b), "task", "id").(string)
	d = r.start(lead, "task", c)
	r.ok(sid, "orchestration send", "type", "worker_done", "outcome", "succeeded", "subject", "好了")
	db, err := r.a.Scheduler()
	if err != nil {
		t.Fatal(err)
	}
	claimed, err := db.Claim("claim", d["id"].(string), "me")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Interrupt("cut", claimed.ID, claimed.Active().Lease, sched.Interrupted, ""); err != nil {
		t.Fatal(err)
	}
	gate = at(r.ok(lead, "orchestration gate-create", "task", c, "question", "还要吗？"), "gate", "id").(string)
	r.later(time.Hour)
	r.quiet()
	if got := r.lastOf(c); got.t.State != sched.Queued {
		t.Fatalf("started over an open gate: %s", got.t.State)
	}
	r.press(gate, "approve")
	r.eventually("it starts once answered", func() bool { r.step(); return len(r.term.get(d["session"].(string)).sent) == 1 })
}

// A worker that was to have a worktree of its own never ends up in the
// user's folder when it is sent again.
func TestRetryKeepsItsOwnWorktree(t *testing.T) {
	r := newOrchRig(t)
	lead := r.coordinator()
	r.ok(lead, "orchestration run-create", "objective", "重派")
	r.git("branch", "alcove/x")
	task := at(r.ok(lead, "orchestration task-create", "spec", "改文件"), "task", "id").(string)
	comesUp := func(branch string) orchDispatch {
		t.Helper()
		var d orchDispatch
		r.eventually("the next one starts", func() bool { r.step(); d = r.lastOf(task); return len(r.term.get(d.Job.Session).sent) == 1 })
		tree := r.term.get(d.Job.Session).start.Worktree
		if tree == nil || tree.Branch != branch {
			t.Fatalf("it works in %+v, not on %s", tree, branch)
		}
		return d
	}
	failed := func(flags ...string) {
		t.Helper()
		r.ok(lead, "orchestration task-list") // as a coordinator would look
		done := make(chan error, 1)
		go func() {
			_, err := r.run(lead, "orchestration worker-start", append(flags, "task", task, "agent", "codex")...)
			done <- err
		}()
		r.eventually("the start fails", func() bool {
			r.step()
			select {
			case err := <-done:
				var why *cmdError
				if !errors.As(err, &why) || why.Code != "worker_start_failed" || !strings.Contains(why.Message, "分支已存在") {
					t.Errorf("got %v", err)
				}
				return true
			default:
				return false
			}
		})
	}
	// The branch it asked for is taken: no worktree came of it.
	failed("worktree", "new", "name", "x")
	mail := r.ok(lead, "orchestration check")["text"].(string)
	if want := "--retry-of " + r.lastOf(task).ID + " --agent codex"; !strings.Contains(mail, want) {
		t.Fatalf("the coordinator is not told %q:\n%s", want, mail)
	}
	r.press(task, "retry")
	first := comesUp("alcove/x-2")

	// Stopped with its worktree made: the next goes on in the same one.
	r.press(task, "stop")
	r.start(lead, "task", task, "retry-of", first.ID)
	second := comesUp("alcove/x-2")
	if second.ID == first.ID || !second.Job.KeepOpen {
		t.Fatalf("%+v", second.Job)
	}
	r.press(task, "stop")

	// Stopped while it waited, before any worktree: by the board, and by
	// the command without --worktree.
	for i, retry := range []func(old string){
		func(string) { r.press(task, "retry") },
		func(old string) { r.start(lead, "task", task, "retry-of", old) },
	} {
		pre := at(r.ok(lead, "orchestration task-create", "spec", "前置"), "task", "id").(string)
		task = at(r.ok(lead, "orchestration task-create", "spec", "改文件", "deps", pre), "task", "id").(string)
		name := []string{"y", "z"}[i]
		old := r.start(lead, "task", task, "worktree", "new", "name", name)["id"].(string)
		r.press(task, "stop")
		r.ok(lead, "orchestration task-update", "task", pre, "status", "completed")
		retry(old)
		comesUp("alcove/" + name)
	}
}

// Three losses in a row need somebody to look, whatever a coordinator's
// command says; the user's button is somebody. What is noted on a task
// later does not undo its status.
func TestCircuitBreaks(t *testing.T) {
	r := newOrchRig(t)
	lead := r.coordinator()
	r.ok(lead, "orchestration run-create", "objective", "试试")
	task := at(r.ok(lead, "orchestration task-create", "spec", "会崩的活"), "task", "id").(string)
	lose := func() {
		d := r.lastOf(task)
		r.eventually("it starts", func() bool { r.step(); return r.term.get(d.Job.Session).status == "running" })
		r.step()
		r.term.set(d.Job.Session, "exited")
		r.step()
		r.later(workerSettles + time.Second)
		if got := r.lastOf(task); got.active() {
			t.Fatal("not lost")
		}
	}
	for range maxTries {
		r.start(lead, "task", task)
		lose()
	}
	last := r.lastOf(task).ID
	r.refused("circuit_broken", lead, "orchestration worker-start", "task", task, "agent", "codex", "retry-of", last)
	r.press(task, "retry")
	lose()
	r.ok(lead, "orchestration task-update", "task", task, "note", "换了个环境")
	if got := r.statusOf(lead, task); got != statusReady {
		t.Fatalf("one loss after the user's retry: %s", got)
	}
	r.ok(lead, "orchestration task-update", "task", task, "status", "blocked")
	r.ok(lead, "orchestration task-update", "task", task, "note", "等网络")
	if got := r.statusOf(lead, task); got != statusBlocked {
		t.Fatalf("a note took the block away: %s", got)
	}
}

// watchWorker's copy, taken while the worker came up, does not put
// launching back, and does not bring back the watch of one that ended.
func TestKeepWatchLosesNoStart(t *testing.T) {
	a := &App{}
	renewed := time.Now()
	a.setWatch("d", &workerWatch{launching: true})
	w := a.getWatch("d")
	w.renewed = renewed
	a.setWatch("d", &workerWatch{saw: true}) // launchWorker is done
	a.keepWatch("d", w, false)
	if got := a.getWatch("d"); got.launching || !got.saw || !got.renewed.Equal(renewed) {
		t.Fatalf("%+v", got)
	}
	w = a.getWatch("d")
	a.setWatch("d", nil) // it reported
	a.keepWatch("d", w, false)
	if got := a.getWatch("d"); got != nil {
		t.Fatalf("%+v", got)
	}
	a.keepWatch("d", w, true)
	if a.getWatch("d") == nil {
		t.Fatal("a watch made anew is not kept")
	}
}

// Conversations reach each other before anyone made a run.
func TestMailWithoutRuns(t *testing.T) {
	r := newOrchRig(t)
	one, two := r.coordinator(), r.coordinator()
	r.ok(one, "orchestration send", "to", "session:"+two, "subject", "你那边好了吗")
	r.step()
	r.eventually("it is woken", func() bool { return len(r.term.get(two).sent) == 1 })
	r.term.set(two, "idle")
	r.quiet()
	if n := len(r.term.get(two).sent); n != 1 {
		t.Fatalf("told %d times", n)
	}
}

// A session that never came to be leaves no worktree and no branch, so the
// same name works the next time.
func TestFailedStartLeavesNoWorktree(t *testing.T) {
	r := newOrchRig(t)
	clean := func(after string) {
		t.Helper()
		if trees := r.git("worktree", "list"); strings.Contains(trees, "\n") || r.git("branch", "--list", "alcove/*") != "" {
			t.Fatalf("after %s:\n%s\n%s", after, trees, r.git("branch"))
		}
	}
	r.term.broken = errors.New("登录 shell 里找不到 codex")
	for _, line := range []string{"worktree create", "task create"} {
		if _, err := r.run("", line, "worktree", "new", "name", "fix", "agent", "codex", "prompt", "修好它"); err == nil || !strings.Contains(err.Error(), "找不到 codex") {
			t.Fatalf("%s: %v", line, err)
		}
		clean(line)
	}
	lead := ""
	r.ok(lead, "orchestration run-create", "objective", "x")
	task := at(r.ok(lead, "orchestration task-create", "spec", "改"), "task", "id").(string)
	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _ = r.run(lead, "orchestration worker-start", "task", task, "agent", "codex", "worktree", "new", "name", "fix")
	}()
	r.eventually("the start fails", func() bool {
		r.step()
		select {
		case <-done:
			return true
		default:
			return false
		}
	})
	clean("worker-start")
	r.term.broken = nil
	made := r.ok("", "worktree create", "name", "fix", "agent", "codex", "prompt", "修好它")
	if path := at(made, "task", "worktree").(string); path == "" {
		t.Fatal(made)
	} else if _, err := os.Stat(path); err != nil {
		t.Fatal(err)
	}
	// One that came up and then went wrong keeps what it has.
	r.term.broken = nil
	if found := r.git("branch", "--list", "alcove/fix"); found == "" {
		t.Fatal("the branch of a session that runs is gone")
	}
}

func TestCLICommandIsTypable(t *testing.T) {
	for _, c := range []struct {
		path  string
		named bool
		want  string
	}{
		{"/data/control/alcove.cmd", true, "alcove"}, // Windows: any shell
		{"/data/control/alcove", false, "/data/control/alcove"},
		{"/Users/a b/control/alcove", false, `"/Users/a b/control/alcove"`},
	} {
		if got := cliCommand(c.path, c.named); got != c.want {
			t.Errorf("%s: %s", c.path, got)
		}
	}
}

// --model and --effort for Index name a model of the user's accounts.
func TestIndexModelChoice(t *testing.T) {
	r := newOrchRig(t)
	var ids []string
	for _, label := range []string{"甲", "乙"} {
		cr, err := r.a.Creds.Add(label, "deepseek-official", "", "sk-"+label, "")
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, cr.ID)
	}
	model := credentials.EnabledModels(credentials.Credential{Provider: "deepseek-official"})[0]
	efforts := r.a.ModelInfo(credentials.Credential{Provider: "deepseek-official"}, model).Efforts
	if len(efforts) == 0 {
		t.Fatal("the test needs a model that thinks")
	}
	// Whatever the default was made to be, two others are ambiguous.
	st, err := r.a.Settings()
	if err != nil {
		t.Fatal(err)
	}
	st.DefaultCredential = ""
	if err := r.a.SaveSettings(st); err != nil {
		t.Fatal(err)
	}
	r.refused("model_ambiguous", "", "orchestration worker-start", "spec", "看看", "agent", "index", "model", model)
	r.refused("model_not_found", "", "orchestration worker-start", "spec", "看看", "agent", "index", "model", "没有的")
	r.refused("invalid_argument", "", "orchestration worker-start", "spec", "看看", "agent", "index", "model", "乙/"+model, "effort", "没有的")
	r.refused("invalid_argument", "", "orchestration worker-start", "spec", "看看", "agent", "index", "effort", efforts[0])
	p, err := r.a.indexPick(r.w, "乙/"+model, efforts[0])
	if err != nil || p.Credential != ids[1] || p.Model != model || p.Effort != efforts[0] {
		t.Fatalf("%+v %v", p, err)
	}
	st.DefaultCredential = ids[0]
	if err := r.a.SaveSettings(st); err != nil {
		t.Fatal(err)
	}
	if p, err = r.a.indexPick(r.w, model, ""); err != nil || p.Credential != ids[0] {
		t.Fatalf("%+v %v", p, err)
	}
	if r.a.UsablePick(p) == nil {
		t.Fatal("not usable")
	}
	p.Credential = "gone"
	if r.a.UsablePick(p) != nil {
		t.Fatal("usable without its account")
	}
}

// The board says what a held dispatch waits for.
func TestBoardShowsTheGate(t *testing.T) {
	r := newOrchRig(t)
	lead := r.coordinator()
	r.ok(lead, "orchestration run-create", "objective", "看板")
	a := at(r.ok(lead, "orchestration task-create", "spec", "先做"), "task", "id").(string)
	b := at(r.ok(lead, "orchestration task-create", "spec", "后做", "deps", a), "task", "id").(string)
	r.start(lead, "task", b)
	r.ok(lead, "orchestration gate-create", "task", b, "question", "做吗？")
	for _, row := range r.a.PanelTasks() {
		if row.ID == b && (row.State != board.Queued || !strings.Contains(row.Detail, waitsForGate)) {
			t.Fatalf("%+v", row)
		}
	}
}

// What the window reads for its lists must not create the scheduling
// journal: that waits for the disk, and it can still run as Alcove closes.
func TestBoardReadsLeaveNoJournal(t *testing.T) {
	root := t.TempDir()
	open := func() *App {
		a, err := New(Config{DataDir: root, Secrets: credentials.FileSecrets{Dir: root}, MeshListenAddr: "-"})
		if err != nil {
			t.Fatal(err)
		}
		return a
	}
	a := open()
	defer func() { a.Close() }()
	a.BoardView()
	a.PanelTasks()
	if a.cardStalled(board.Card{ID: "c", State: board.Queued}) || a.TaskQueued("ws", "task") || a.TaskQueueLabel("ws", "task") != "" {
		t.Fatal("queued without a journal")
	}
	if _, err := os.Stat(filepath.Dir(SchedulerLog(root))); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("reading the board created the journal", err)
	}

	// One that exists is read before anything else opened it.
	db, err := a.Scheduler()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Submit("k", sched.Spec{ID: "job", Kind: promptKind, Workspace: "ws", Session: "task"}); err != nil {
		t.Fatal(err)
	}
	a.Close()
	a = open()
	if !a.TaskQueued("ws", "task") || a.TaskQueueLabel("ws", "task") == "" {
		t.Fatal("a queue on disk is not shown before the start")
	}
}
