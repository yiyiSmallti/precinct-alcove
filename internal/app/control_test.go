package app

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/cli"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/board"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/credentials"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/workspace"
	"github.com/yiyiSmallti/precinct-alcove/internal/mesh"
	"github.com/yiyiSmallti/precinct-alcove/internal/runtime/events"
)

// fakeAgents is a TerminalDriver whose programs are only their state.
type fakeAgents struct {
	a  *App
	mu sync.Mutex
	on map[string]*fakeAgent
	// broken is what StartTerminal fails with.
	broken error
}

type fakeAgent struct {
	start  TerminalStart
	status string
	sent   []string
	typed  string
}

func (f *fakeAgents) RemoteTerminalInfos() (out []mesh.TerminalSessionInfo) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for id, g := range f.on {
		out = append(out, mesh.TerminalSessionInfo{WorkspaceID: g.start.Workspace, SessionID: id, Program: g.start.Program, Status: g.status,
			Alive: g.status != "exited", Ready: g.status != "exited"})
	}
	return out
}
func (f *fakeAgents) RemoteTerminalSnapshot(string, string) (events.Snapshot, bool) {
	return events.Snapshot{}, false
}
func (f *fakeAgents) RemoteTerminalSend(_ context.Context, _, id, text string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	g := f.on[id]
	if g == nil || g.status == "exited" {
		return errors.New("已退出")
	}
	g.sent, g.status = append(g.sent, text), "running"
	return nil
}
func (f *fakeAgents) RemoteTerminalStop(context.Context, string, string) (bool, error) {
	return true, nil
}
func (f *fakeAgents) RemoteTerminalWatch(context.Context, string, string, string, bool) (mesh.TerminalWatchResponse, error) {
	return mesh.TerminalWatchResponse{}, nil
}
func (f *fakeAgents) RemoteTerminalInput(_, id string, data []byte) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.on[id].typed += string(data)
	return nil
}
func (f *fakeAgents) RemoteTerminalResume(_ context.Context, _, id string) error {
	f.set(id, "idle")
	return nil
}
func (f *fakeAgents) StartTerminal(_ context.Context, start TerminalStart) error {
	f.mu.Lock()
	if f.broken != nil {
		defer f.mu.Unlock()
		return f.broken
	}
	f.on[start.Session] = &fakeAgent{start: start, status: "idle"}
	f.mu.Unlock()
	return f.a.Tasks.Put(start.Workspace, NewTerminalTask(start))
}
func (f *fakeAgents) TerminalText(_, id string) (string, bool) { return "line 1\nline 2\n", true }
func (f *fakeAgents) CloseTerminal(_ context.Context, _, id string) error {
	f.set(id, "exited")
	return nil
}
func (f *fakeAgents) set(id, status string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if g := f.on[id]; g != nil {
		g.status = status
	}
}
func (f *fakeAgents) get(id string) fakeAgent {
	f.mu.Lock()
	defer f.mu.Unlock()
	if g := f.on[id]; g != nil {
		return *g
	}
	return fakeAgent{}
}

// orchRig is an App with fake agents, a git workspace and a clock of its
// own; the orchestration steps run when the test says so.
type orchRig struct {
	t     *testing.T
	a     *App
	term  *fakeAgents
	w     *workspace.Workspace
	root  string
	mu    sync.Mutex
	ahead time.Duration
}

func newOrchRig(t *testing.T) *orchRig {
	t.Helper()
	bin := t.TempDir()
	for _, name := range []string{"codex", "claude"} {
		for file, text := range map[string]string{name: "#!/bin/sh\n", name + ".cmd": "@echo off\r\n"} {
			if err := os.WriteFile(filepath.Join(bin, file), []byte(text), 0o755); err != nil {
				t.Fatal(err)
			}
		}
	}
	t.Setenv("SHELL", "/bin/sh")
	t.Setenv("HOME", t.TempDir())
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	r := &orchRig{t: t, root: t.TempDir()}
	dir := t.TempDir()
	for _, args := range [][]string{{"init", "-q"}, {"-c", "user.name=t", "-c", "user.email=t@t", "commit", "-q", "--allow-empty", "-m", "first"}} {
		if out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	r.open()
	w, err := r.a.CreateWorkspace(context.Background(), "项目", dir)
	if err != nil {
		t.Fatal(err)
	}
	r.w = w
	t.Cleanup(func() { r.a.Close() })
	return r
}

func (r *orchRig) open() {
	r.t.Helper()
	a, err := New(Config{DataDir: r.root, Secrets: credentials.FileSecrets{Dir: r.root}, MeshListenAddr: "-", Clock: func() time.Time {
		r.mu.Lock()
		defer r.mu.Unlock()
		return time.Now().Add(r.ahead)
	}})
	if err != nil {
		r.t.Fatal(err)
	}
	r.a, r.term = a, &fakeAgents{a: a, on: map[string]*fakeAgent{}}
	a.Terminals = r.term
}

func (r *orchRig) later(d time.Duration) {
	r.mu.Lock()
	r.ahead += d
	r.mu.Unlock()
	r.step()
}

func (r *orchRig) step() {
	r.t.Helper()
	if err := r.a.stepOrchestration(context.Background()); err != nil {
		r.t.Fatal("step:", err)
	}
}

// run is one command line, read as the command itself reads it.
func (r *orchRig) run(caller, line string, flags ...string) (map[string]any, error) {
	r.t.Helper()
	words := strings.Fields(line)
	call := cli.Call{Flags: map[string]string{}, Caller: cli.Caller{Cwd: r.w.Dir, Session: caller}}
	for n := len(words); n > 0; n-- {
		if _, ok := cli.Find(strings.Join(words[:n], " ")); ok {
			call.Command, call.Args = strings.Join(words[:n], " "), words[n:]
			break
		}
	}
	for i := 0; i+1 < len(flags); i += 2 {
		call.Flags[flags[i]] = flags[i+1]
	}
	if id, ok := call.Flags["retry-request"]; ok {
		call.Request = id
	}
	out, err := r.a.Control(context.Background(), call)
	if err != nil {
		return nil, err
	}
	raw, err := json.Marshal(out)
	if err != nil {
		r.t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		r.t.Fatal(err)
	}
	return m, nil
}

func (r *orchRig) ok(caller, line string, flags ...string) map[string]any {
	r.t.Helper()
	m, err := r.run(caller, line, flags...)
	if err != nil {
		r.t.Fatalf("%s: %v", line, err)
	}
	return m
}

func (r *orchRig) refused(code, caller, line string, flags ...string) {
	r.t.Helper()
	_, err := r.run(caller, line, flags...)
	var why *cmdError
	if !errors.As(err, &why) || why.Code != code {
		r.t.Fatalf("%s: got %v, want %s", line, err, code)
	}
}

// start runs worker-start while the dispatcher steps, as it does in a
// running Alcove, and returns the dispatch.
func (r *orchRig) start(caller string, flags ...string) map[string]any {
	r.t.Helper()
	stop, done := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		for {
			select {
			case <-stop:
				return
			case <-time.After(20 * time.Millisecond):
				_ = r.a.stepOrchestration(context.Background())
			}
		}
	}()
	m, err := r.run(caller, "orchestration worker-start", append(flags, "agent", "codex")...)
	close(stop)
	<-done
	if err != nil {
		r.t.Fatal("worker-start:", err)
	}
	return m["dispatch"].(map[string]any)
}

func (r *orchRig) eventually(what string, ok func() bool) {
	r.t.Helper()
	for end := time.Now().Add(10 * time.Second); !ok(); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(end) {
			r.t.Fatal("never: " + what)
		}
	}
}

func (r *orchRig) coordinator() string {
	m := r.ok("", "terminal open", "program", "claude", "title", "主控")
	return m["task"].(map[string]any)["id"].(string)
}

func at(m map[string]any, path ...string) any {
	var v any = m
	for _, p := range path {
		v = v.(map[string]any)[p]
	}
	return v
}

func (r *orchRig) statusOf(lead, task string) string {
	r.t.Helper()
	for _, t := range r.ok(lead, "orchestration task-list")["tasks"].([]any) {
		if t := t.(map[string]any); t["id"] == task {
			return t["status"].(string)
		}
	}
	return ""
}

func TestControlServesEveryCommand(t *testing.T) {
	local := map[string]bool{"cli": true, "skills": true, "agent-context": true}
	for _, c := range cli.Commands {
		path := strings.Join(c.Path, " ")
		if controlHandlers[path] == nil && !local[c.Path[0]] {
			t.Errorf("%s is listed but nothing does it", path)
		}
	}
	for path := range controlHandlers {
		if _, ok := cli.Find(path); !ok {
			t.Errorf("%s is done but not listed", path)
		}
	}
}

// The real socket, its token, and refusals on their way back.
func TestControlOverItsSocket(t *testing.T) {
	r := newOrchRig(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	r.a.startControl(ctx)
	call := cli.Call{Command: "workspace current", Request: "r1", Caller: cli.Caller{Cwd: r.w.Dir}}
	raw, err := cli.Do(ctx, r.root, call)
	if err != nil || !strings.Contains(string(raw), r.w.ID) {
		t.Fatalf("%s %v", raw, err)
	}
	var refused *cli.Error
	call.Command = "workspace remove"
	if _, err = cli.Do(ctx, r.root, call); !errors.As(err, &refused) || refused.Code != "confirmation_required" || refused.Next == "" {
		t.Fatalf("unconfirmed removal: %v", err)
	}
	// A token that is not the one kept for this user.
	var ep cli.Endpoint
	b, err := os.ReadFile(cli.EndpointFile(r.root))
	if err != nil || json.Unmarshal(b, &ep) != nil {
		t.Fatal(err)
	}
	ep.Token = "wrong"
	b, _ = json.Marshal(ep)
	other := t.TempDir()
	if err := os.MkdirAll(filepath.Dir(cli.EndpointFile(other)), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cli.EndpointFile(other), b, 0o600); err != nil {
		t.Fatal(err)
	}
	call.Command = "workspace list"
	if _, err := cli.Do(ctx, other, call); err == nil {
		t.Fatal("a wrong token was let in")
	}
	r.a.closeControl()
	if _, err := cli.Do(ctx, r.root, call); !errors.As(err, &refused) || refused.Code != cli.CodeUnavailable {
		t.Fatalf("after closing: %v", err)
	}
}

func TestControlWorktreesAndTerminals(t *testing.T) {
	r := newOrchRig(t)
	made := r.ok("", "worktree create", "name", "fix login", "agent", "codex", "prompt", "修好它")
	sid := at(made, "task", "id").(string)
	path := at(made, "task", "worktree").(string)
	if at(made, "task", "branch") != "alcove/fix-login" || len(r.term.get(sid).sent) != 1 || r.term.get(sid).start.Worktree.Path != path {
		t.Fatalf("%v %+v", made, r.term.get(sid))
	}
	if got := r.ok("", "terminal read", "terminal", sid, "lines", "1")["text"]; got != "line 2" {
		t.Fatal(got)
	}
	r.ok("", "terminal send", "terminal", sid, "text", "y", "interrupt", "true", "enter", "true")
	if got := r.term.get(sid).typed; got != "\x03y\r" {
		t.Fatalf("typed %q", got)
	}
	if err := os.WriteFile(filepath.Join(path, "new.txt"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	r.refused("confirmation_required", "", "worktree remove", "worktree", "fix-login")
	r.refused("invalid_argument", "", "worktree remove", "worktree", "current", "yes", "true")
	r.refused("worktree_busy", "", "worktree remove", "worktree", "fix-login", "yes", "true")
	r.term.set(sid, "idle")
	r.refused("worktree_not_merged", "", "worktree remove", "worktree", "fix-login", "yes", "true")
	if r.term.get(sid).status == "exited" {
		t.Fatal("a refused removal closed the terminal")
	}
	r.ok("", "worktree remove", "worktree", "fix-login", "yes", "true", "force", "true")
	if _, err := os.Stat(path); !os.IsNotExist(err) || len(r.ok("", "worktree list")["worktrees"].([]any)) != 0 {
		t.Fatal("the worktree is still there")
	}
}

// A graph of tasks, a gate, a worker's report, who is woken, and the
// terminal that closes by itself.
func TestOrchestrationRun(t *testing.T) {
	r := newOrchRig(t)
	lead := r.coordinator()
	r.ok(lead, "orchestration run-create", "objective", "发版")
	a := at(r.ok(lead, "orchestration task-create", "spec", "写代码"), "task", "id").(string)
	b := at(r.ok(lead, "orchestration task-create", "spec", "写测试", "deps", a), "task", "id").(string)
	if r.statusOf(lead, a) != statusReady || r.statusOf(lead, b) != statusPending {
		t.Fatal(r.statusOf(lead, a), r.statusOf(lead, b))
	}
	if ready := r.ok(lead, "orchestration task-list", "ready", "true")["tasks"].([]any); len(ready) != 1 {
		t.Fatal(ready)
	}
	r.refused("task_blocked", lead, "orchestration task-update", "task", b, "status", "completed")

	gate := at(r.ok(lead, "orchestration gate-create", "task", a, "question", "用哪个库？", "options", "甲,乙"), "gate", "id").(string)
	if r.statusOf(lead, a) != statusBlocked {
		t.Fatal("a gate holds its task")
	}
	r.refused("invalid_argument", lead, "orchestration gate-resolve", "id", gate, "resolution", "丙")
	// The user answers on the board.
	found := false
	for _, row := range r.a.PanelTasks() {
		if row.ID == gate {
			found = row.State == board.Waiting && len(row.Actions) == 2
		}
	}
	if !found {
		t.Fatal("the gate is not on the board")
	}
	if err := r.a.EditPanelTask(context.Background(), OrchestrationPlugin, gate, map[string]any{"action": "answer:1"}); err != nil {
		t.Fatal(err)
	}
	if r.statusOf(lead, a) != statusReady {
		t.Fatal(r.statusOf(lead, a))
	}

	d := r.start(lead, "task", a)
	disp, sid := d["id"].(string), d["session"].(string)
	w := r.term.get(sid)
	if len(w.sent) != 1 || !strings.Contains(w.sent[0], "写代码") || !strings.Contains(w.sent[0], "决定：乙") || !strings.Contains(w.sent[0], disp) {
		t.Fatalf("the worker was told %q", w.sent)
	}
	if r.statusOf(lead, a) != statusDispatched {
		t.Fatal(r.statusOf(lead, a))
	}
	r.refused("task_dispatched", lead, "orchestration task-update", "task", a, "status", "completed")
	r.refused("worker_must_report", sid, "orchestration task-update", "task", a, "status", "completed")

	// It asks; the coordinator, at rest, is woken and answers.
	q := r.ok(sid, "orchestration ask", "question", "要兼容旧版吗？")["question"].(string)
	before := len(r.term.get(lead).sent)
	r.term.set(lead, "idle")
	r.step()
	r.eventually("the coordinator is woken", func() bool { return len(r.term.get(lead).sent) > before })
	if text := r.ok(lead, "orchestration check")["text"].(string); !strings.Contains(text, "要兼容旧版吗") {
		t.Fatal(text)
	}
	r.ok(lead, "orchestration reply", "id", q, "body", "要")
	if text := r.ok(sid, "orchestration check")["text"].(string); !strings.Contains(text, "要") {
		t.Fatal(text)
	}

	done := []string{"type", "worker_done", "outcome", "succeeded", "subject", "写好了", "retry-request", "same"}
	r.ok(sid, "orchestration send", done...)
	r.ok(sid, "orchestration send", done...) // sent twice, settled once
	if r.statusOf(lead, a) != statusCompleted || r.statusOf(lead, b) != statusReady {
		t.Fatal(r.statusOf(lead, a), r.statusOf(lead, b))
	}
	r.term.set(sid, "idle")
	r.step()
	if got := at(r.ok(lead, "orchestration worker-show", "dispatch", disp), "dispatch", "terminal"); got != "reclaimable" {
		t.Fatal(got)
	}
	r.later(workerGrace + time.Second)
	r.eventually("the terminal closes", func() bool { return r.term.get(sid).status == "exited" })

	// All of it is in the scheduler: another start finds it.
	r.a.Close()
	r.open()
	if r.statusOf(lead, a) != statusCompleted || r.statusOf(lead, b) != statusReady {
		t.Fatal("lost over a restart")
	}
}

// Workers that die go back to ready, until three in a row did.
func TestOrchestrationLostWorkers(t *testing.T) {
	r := newOrchRig(t)
	lead := r.coordinator()
	r.ok(lead, "orchestration run-create", "objective", "试试")
	task := at(r.ok(lead, "orchestration task-create", "spec", "会崩的活"), "task", "id").(string)
	for i := range maxTries {
		d := r.start(lead, "task", task)
		r.term.set(d["session"].(string), "exited")
		r.step()
		r.later(workerSettles + time.Second)
		want := statusReady
		if i == maxTries-1 {
			want = statusFailed
		}
		if got := r.statusOf(lead, task); got != want {
			t.Fatalf("after loss %d: %s", i+1, got)
		}
		r.refused("dispatch_settled", "", "orchestration send", "from", "dispatch:"+d["id"].(string), "type", "worker_done", "outcome", "succeeded", "subject", "晚了")
	}
	r.refused("circuit_broken", lead, "orchestration worker-start", "task", task, "agent", "codex")
	r.ok(lead, "orchestration task-update", "task", task, "status", "ready")
	if d := r.start(lead, "task", task); d["state"] == "lost" {
		t.Fatal(d)
	}
}

func TestOrchestrationLimits(t *testing.T) {
	r := newOrchRig(t)
	if err := r.a.SetOrchestration(Orchestration{Depth: 2, Workers: 1}); err != nil {
		t.Fatal(err)
	}
	lead := r.coordinator()
	one := r.start(lead, "spec", "第一件", "keep-open", "true")
	two := r.start(lead, "spec", "第二件")
	if two["state"] != "queued" || two["reason"] == "" {
		t.Fatalf("over the limit: %v", two)
	}
	// Its own helper takes the place of a worker that waits for it.
	kid := r.start(one["session"].(string), "spec", "下一层")
	if kid["depth"] != 2.0 || kid["state"] == "queued" {
		t.Fatalf("helper: %v", kid)
	}
	r.refused("nested_worker_depth_exceeded", kid["session"].(string), "orchestration worker-start", "spec", "再下一层", "agent", "codex")
	// Stopping a worker stops its helpers, and lets the next one start.
	r.ok(lead, "orchestration worker-stop", "dispatch", one["id"].(string))
	for _, id := range []string{one["session"].(string), kid["session"].(string)} {
		r.eventually("stopped", func() bool { return r.term.get(id).status == "exited" })
	}
	r.step()
	r.eventually("the next starts", func() bool { return len(r.term.get(two["session"].(string)).sent) == 1 })
}

func TestScreenText(t *testing.T) {
	if got := screenText([]byte("\x1b]0;title\x07\x1b[1;32mok\x1b[0m done\r\nnext\x1b(B")); got != "ok done\nnext" {
		t.Fatalf("%q", got)
	}
}
