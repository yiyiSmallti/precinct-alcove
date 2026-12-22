//go:build !windows

package runtime

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/hostipc"
	"github.com/yiyiSmallti/precinct-alcove/internal/jsonrpc"
)

// ownedHelper is a runtime whose turn does what its prompt says. Files in
// its working directory let the test decide when.
type ownedHelper struct {
	rpc    *jsonrpc.Conn
	bridge *jsonrpc.Conn
}

func (h *ownedHelper) Notify(string, json.RawMessage) {}
func (h *ownedHelper) Request(_ context.Context, method string, b json.RawMessage) (any, error) {
	switch method {
	case "session/prompt":
		var p struct {
			SessionID string `json:"sessionId"`
			Blocks    []struct {
				Text string `json:"text"`
			} `json:"contentBlocks"`
		}
		json.Unmarshal(b, &p)
		go h.turn(p.SessionID, p.Blocks[0].Text)
	case "shutdown":
		go func() { time.Sleep(10 * time.Millisecond); os.Exit(0) }()
	}
	return map[string]any{}, nil
}

func (h *ownedHelper) turn(id, text string) {
	ctx := context.Background()
	status := func(s string) {
		h.rpc.Notify(ctx, "session.status", map[string]string{"sessionId": id, "status": s})
	}
	say := func(v any) {
		h.rpc.Notify(ctx, "session.event", map[string]any{"sessionId": id, "say": fmt.Sprint(v)})
	}
	until := func(file string) {
		for {
			if _, err := os.Stat(file); err == nil {
				return
			}
			time.Sleep(5 * time.Millisecond)
		}
	}
	ask := func(method string, params any) {
		var res json.RawMessage
		if err := h.bridge.Call(ctx, method, params, &res); err != nil {
			say("error: " + err.Error())
			return
		}
		say(string(res))
	}
	status("running")
	say("first")
	switch text {
	case "wait":
		until("go")
	case "crash":
		until("go")
		os.Exit(3)
	case "approve":
		ask("approval.ask", ApprovalRequest{RequestID: "r1", SessionID: id, ToolName: "shell"})
	case "withdraw":
		go func() {
			until("go")
			h.bridge.Notify(ctx, "request.cancel", map[string]string{"requestId": "r1"})
		}()
		ask("approval.ask", ApprovalRequest{RequestID: "r1", SessionID: id, ToolName: "shell"})
	case "token":
		ask("model.chatgptAccess", map[string]any{})
		until("go")
		ask("model.chatgptAccess", map[string]any{})
	case "open":
		until("go")
		ask("file.open", map[string]string{"path": "a.txt"})
	}
	say("last")
	status("idle")
	os.WriteFile("done", nil, 0o600)
}

func TestOwnedTaskHelper(t *testing.T) {
	if os.Getenv("ALCOVE_TEST_OWNED_TASK") != "1" {
		return
	}
	nc, err := net.Dial("unix", os.Getenv("ALCOVE_BRIDGE_HOST"))
	if err != nil {
		os.Exit(4)
	}
	h := &ownedHelper{bridge: jsonrpc.New(nc, nc, nil)}
	go h.bridge.Serve(context.Background())
	if h.bridge.Call(context.Background(), "host.hello", hostipc.Hello{Token: os.Getenv("ALCOVE_BRIDGE_HOST_TOKEN"), Protocol: BridgeProtocol + "/1"}, nil) != nil {
		os.Exit(5)
	}
	h.rpc = jsonrpc.New(os.Stdin, os.Stdout, h)
	h.rpc.Serve(context.Background())
	os.Exit(0)
}

// ownedHost is the task owner behind a real local endpoint.
type ownedHost struct {
	t     *testing.T
	owner *TaskOwner
	srv   *hostipc.Server
	token string
	dir   string
	mu    sync.Mutex
	conns []net.Conn
	away  bool
}

func newOwnedHost(t *testing.T) *ownedHost {
	h := &ownedHost{t: t, owner: &TaskOwner{}, dir: t.TempDir()}
	h.srv = &hostipc.Server{Protocol: "test", Majors: []string{"1"}, Reusable: true, Handler: h.owner}
	if err := h.srv.Listen("alcove-owned-" + rand.Text()[:10]); err != nil {
		t.Fatal(err)
	}
	h.token = h.srv.Issue("window")
	go h.srv.Serve(context.Background())
	t.Cleanup(func() { h.owner.StopAll(); h.srv.Close() })
	return h
}

func (h *ownedHost) dial(_ bool, handler jsonrpc.Handler) (io.Closer, *jsonrpc.Conn, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.away {
		return nil, nil, errors.New("connection refused for now")
	}
	nc, err := net.Dial("unix", h.srv.Endpoint())
	if err != nil {
		return nil, nil, err
	}
	rpc := jsonrpc.New(nc, nc, handler)
	ctx, cancel := context.WithCancel(context.Background())
	go func() { rpc.Serve(ctx); cancel() }()
	h.conns = append(h.conns, nc)
	return nc, rpc, rpc.Call(ctx, "host.hello", hostipc.Hello{Token: h.token, Protocol: "test/1"}, nil)
}

// cut breaks every connection, and keeps new ones out while away.
func (h *ownedHost) cut(away bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.away = away
	for _, c := range h.conns {
		c.Close()
	}
	h.conns = nil
}

func (h *ownedHost) touch(name string) {
	h.t.Helper()
	if err := os.WriteFile(filepath.Join(h.dir, name), nil, 0o600); err != nil {
		h.t.Fatal(err)
	}
}

func (h *ownedHost) spec() LaunchSpec {
	return LaunchSpec{Workspace: "ws", Profile: "p", Cwd: h.dir, Command: os.Args[0], Args: []string{"-test.run=^TestOwnedTaskHelper$"},
		Env: []string{"ALCOVE_TEST_OWNED_TASK=1"}, ReadyTimeout: 20 * time.Second}
}

// ownedWindow is a window: it records what reached it.
type ownedWindow struct {
	*Manager
	host  *ownedHost
	mu    sync.Mutex
	log   []string
	exits int
	asks  chan context.Context // an approval card opened
	reply chan string
	open  func(id string) error
}

func (w *ownedWindow) Approve(ctx context.Context, _ string, _ ApprovalRequest) (string, error) {
	w.asks <- ctx
	select {
	case out := <-w.reply:
		return out, nil
	case <-ctx.Done():
		return Cancelled, nil
	}
}
func (w *ownedWindow) AnswerQuestions(context.Context, string, QuestionRequest) ([]Answer, error) {
	return nil, errors.New("not asked here")
}

func (h *ownedHost) window() *ownedWindow {
	w := &ownedWindow{host: h, asks: make(chan context.Context, 8), reply: make(chan string, 1)}
	b := &Bridge{Answerer: w, AuditLog: filepath.Join(h.t.TempDir(), "audit.jsonl")}
	if err := b.Start(h.t.Context(), "alcove-owned-b"+rand.Text()[:10]); err != nil {
		h.t.Fatal(err)
	}
	w.Manager = &Manager{Background: h.dial, Bridge: b,
		OnEvent: func(_ string, e Event) {
			var p struct{ Status, Say string }
			json.Unmarshal(e.Params, &p)
			w.mu.Lock()
			w.log = append(w.log, p.Status+p.Say)
			w.mu.Unlock()
		},
		OnExit: func(Key, string, error) { w.mu.Lock(); w.exits++; w.mu.Unlock() }}
	h.t.Cleanup(w.DetachTasks)
	return w
}

// leave is the window quitting, until the host has seen it go: the next one is
// turned away before that, and Alcove tries again a second later.
func (w *ownedWindow) leave() {
	w.host.t.Helper()
	w.DetachTasks()
	w.host.awaitLetGo()
}

// awaitLetGo waits until the host has seen every window's connection to a
// process close: a window closes its side, and the host clears the viewer
// only once it notices.
func (h *ownedHost) awaitLetGo() {
	h.t.Helper()
	o := h.owner
	h.await("let go", func() bool {
		o.mu.Lock()
		defer o.mu.Unlock()
		for _, t := range o.jobs {
			t.mu.Lock()
			held := t.viewer != nil
			t.mu.Unlock()
			if held {
				return false
			}
		}
		return true
	})
}

func (w *ownedWindow) events() []string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return slices.Clone(w.log)
}

func (w *ownedWindow) start(text string) *Process {
	w.host.t.Helper()
	p, err := w.Ensure(w.host.t.Context(), w.host.spec())
	if err != nil {
		w.host.t.Fatal(err)
	}
	if _, err := p.PromptText(w.host.t.Context(), "chat", text); err != nil {
		w.host.t.Fatal(err)
	}
	return p
}

func (h *ownedHost) await(what string, ok func() bool) {
	h.t.Helper()
	for deadline := time.Now().Add(30 * time.Second); !ok(); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			h.t.Fatal("timed out: " + what)
		}
	}
}

func (h *ownedHost) awaitEvents(w *ownedWindow, want ...string) {
	h.t.Helper()
	h.await("events "+strings.Join(want, ","), func() bool { return len(w.events()) >= len(want) })
	time.Sleep(50 * time.Millisecond) // a duplicate would come right after
	if got := w.events(); !slices.Equal(got, want) {
		h.t.Fatalf("events %q, want %q", got, want)
	}
}

func (h *ownedHost) finished() bool {
	_, err := os.Stat(filepath.Join(h.dir, "done"))
	return err == nil
}

// A runtime not registered yet, or an organization's hook that did not
// answer, is no reason to end the task or lose what it said meanwhile.
func TestRestoreKeepsTaskUntilAdopted(t *testing.T) {
	h := newOwnedHost(t)
	first := h.window()
	p := first.start("wait")
	h.await("running", func() bool { return len(first.events()) == 2 })
	first.leave()
	h.touch("go")
	h.await("finished without a window", h.finished)

	next := h.window()
	notYet := errors.New("not registered yet")
	var verdict error = notYet
	var waiting []string
	next.Adopt = func(_ context.Context, q *Process) error { waiting = q.Undelivered(); return verdict }
	for range 3 {
		if err := next.RestoreTasks(t.Context()); !errors.Is(err, notYet) {
			t.Fatalf("restore: %v", err)
		}
		if next.Get(h.spec().Key()) != nil {
			t.Fatal("kept a process that was not adopted")
		}
		// Letting go closes the connection; the host is turned away
		// until it has seen that (Alcove tries again a second later).
		h.awaitLetGo()
	}
	if !slices.Equal(waiting, []string{"chat"}) {
		t.Fatalf("waiting sessions %q", waiting)
	}
	if got := next.events(); len(got) != 0 {
		t.Fatalf("delivered before it was adopted: %q", got)
	}
	verdict = nil
	if err := next.RestoreTasks(t.Context()); err != nil {
		t.Fatal(err)
	}
	if q := next.Get(h.spec().Key()); q == nil || q.ID != p.ID || q.Pid() != p.Pid() {
		t.Fatal("not the same process")
	}
	h.awaitEvents(next, "running", "first", "last", "idle")
}

func TestRestoreEndsObsoleteTask(t *testing.T) {
	h := newOwnedHost(t)
	first := h.window()
	first.start("wait")
	first.leave()
	next := h.window()
	next.Adopt = func(context.Context, *Process) error { return fmt.Errorf("%w: gone", ErrTaskObsolete) }
	if err := next.RestoreTasks(t.Context()); err != nil {
		t.Fatal(err)
	}
	h.owner.mu.Lock()
	left := len(h.owner.jobs)
	h.owner.mu.Unlock()
	if left != 0 || len(next.events()) != 0 {
		t.Fatalf("left %d processes, delivered %q", left, next.events())
	}
}

// A message to a task that is still waiting takes it back first.
func TestEnsureTakesRunningTaskBack(t *testing.T) {
	h := newOwnedHost(t)
	first := h.window()
	p := first.start("wait")
	first.leave()
	next := h.window()
	blocked := errors.New("hook not answered")
	next.Adopt = func(context.Context, *Process) error { return blocked }
	if _, err := next.Ensure(t.Context(), h.spec()); !errors.Is(err, blocked) {
		t.Fatalf("ensure while blocked: %v", err)
	}
	h.awaitLetGo() // else the host may still turn the next connection away
	next.Adopt = nil
	q, err := next.Ensure(t.Context(), h.spec())
	if err != nil || q.ID != p.ID {
		t.Fatalf("ensure: %v, same process: %t", err, q != nil && q.ID == p.ID)
	}
	h.touch("go")
	h.awaitEvents(next, "running", "first", "last", "idle")
}

// The connection breaks in the middle of a turn: same process object, no
// exit, nothing lost and nothing twice.
func TestTaskConnectionRelinks(t *testing.T) {
	h := newOwnedHost(t)
	w := h.window()
	p := w.start("wait")
	h.await("running", func() bool { return len(w.events()) == 2 })
	h.cut(true)
	h.touch("go")
	h.await("finished while cut off", h.finished)
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	again := make(chan error, 1)
	go func() {
		q, err := w.Ensure(ctx, h.spec()) // waits for the connection
		if err == nil && q != p {
			err = errors.New("another process")
		}
		again <- err
	}()
	time.Sleep(50 * time.Millisecond)
	h.cut(false)
	if err := <-again; err != nil {
		t.Fatal(err)
	}
	h.awaitEvents(w, "running", "first", "last", "idle")
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.exits != 0 || w.Get(h.spec().Key()) != p {
		t.Fatalf("told of %d exits", w.exits)
	}
}

// Stop reaches the process although the window lost its connection.
func TestStopWhileCutOff(t *testing.T) {
	h := newOwnedHost(t)
	w := h.window()
	p := w.start("wait")
	p.remote.mu.Lock()
	p.remote.socket.Close() // only this connection; new ones work
	p.remote.mu.Unlock()
	p.kill()
	h.await("exit", func() bool { h.owner.mu.Lock(); defer h.owner.mu.Unlock(); return len(h.owner.jobs) == 0 })
	<-p.Exited()
}

// After a crash in the middle of a turn the task starts again.
func TestCrashedTaskStartsAgain(t *testing.T) {
	h := newOwnedHost(t)
	w := h.window()
	p := w.start("crash")
	h.touch("go")
	<-p.Exited()
	q, err := w.Ensure(t.Context(), h.spec())
	if err != nil || q.ID == p.ID {
		t.Fatalf("no new process: %v", err)
	}
	h.await("exit told", func() bool { w.mu.Lock(); defer w.mu.Unlock(); return w.exits == 1 })
}

// An approval card is open when the window goes: the request is asked again
// by the next window and only its answer counts.
func TestOpenApprovalOutlivesWindow(t *testing.T) {
	for _, lost := range []string{"quit", "connection"} {
		t.Run(lost, func(t *testing.T) {
			h := newOwnedHost(t)
			first := h.window()
			first.start("approve")
			card := <-first.asks
			next := first
			if lost == "quit" {
				first.leave()
				next = h.window()
			} else {
				h.cut(false)
			}
			<-card.Done() // the old card closes
			if next != first {
				if err := next.RestoreTasks(t.Context()); err != nil {
					t.Fatal(err)
				}
			}
			select {
			case <-next.asks:
			case <-time.After(20 * time.Second):
				t.Fatal("not asked again")
			}
			if h.finished() {
				t.Fatal("went on without an answer")
			}
			next.reply <- AllowedOnce
			h.awaitEvents(next, "running", "first", `{"outcome":"allowed-once"}`, "last", "idle")
			b, _ := os.ReadFile(first.Bridge.AuditLog)
			if strings.Contains(string(b), Cancelled) {
				t.Fatalf("recorded a decision nobody made: %s", b)
			}
		})
	}
}

// Withdrawn while no window is there: no card for a later one.
func TestWithdrawnApprovalIsNotAskedAgain(t *testing.T) {
	h := newOwnedHost(t)
	first := h.window()
	first.start("withdraw")
	<-first.asks
	first.leave()
	h.touch("go")
	h.await("finished", h.finished)
	next := h.window()
	if err := next.RestoreTasks(t.Context()); err != nil {
		t.Fatal(err)
	}
	h.awaitEvents(next, "running", "first", `{"outcome":"cancelled"}`, "last", "idle")
	if len(next.asks) != 0 {
		t.Fatal("asked for a withdrawn request")
	}
}

func testJWT(expires time.Time) string {
	claims := base64.RawURLEncoding.EncodeToString(fmt.Appendf(nil, `{"exp":%d}`, expires.Unix()))
	return "e30." + claims + ".sig"
}

// Index asks for the ChatGPT token on every model request; with no window
// it gets the one it had while that is valid.
func TestChatGPTTaskGoesOnWithoutWindow(t *testing.T) {
	h := newOwnedHost(t)
	first := h.window()
	token := testJWT(time.Now().Add(48 * time.Hour))
	first.Bridge.ChatGPTAccess = func(string) (string, error) { return token, nil }
	spec := h.spec()
	spec.ChatGPTCredential = "account"
	p, err := first.Ensure(t.Context(), spec)
	if err != nil {
		t.Fatal(err)
	}
	if !p.NeedsWindow() {
		t.Fatal("no token yet, but the window may go")
	}
	if _, err := p.PromptText(t.Context(), "chat", "token"); err != nil {
		t.Fatal(err)
	}
	answer := `{"access":"` + token + `"}`
	h.await("token", func() bool { return slices.Contains(first.events(), answer) })
	if p.NeedsWindow() {
		t.Fatal("holds the window although the token is good for days")
	}
	first.leave()
	h.touch("go")
	h.await("finished without a window", h.finished)
	next := h.window()
	if err := next.RestoreTasks(t.Context()); err != nil {
		t.Fatal(err)
	}
	h.awaitEvents(next, "running", "first", answer, answer, "last", "idle")
	if next.Get(spec.Key()).NeedsWindow() {
		t.Fatal("forgot the token after the restart")
	}
}

func TestTokenExpiry(t *testing.T) {
	at := time.Unix(2000000000, 0)
	for token, want := range map[string]int64{testJWT(at): at.Unix(), "": 0, "opaque": 0, "a.b.c": 0, "a.e30.c": 0} {
		if got := tokenExpiry(token); got != want {
			t.Errorf("%q: %d, want %d", token, got, want)
		}
	}
}

// Opening a file needs a window: refuse it rather than stand still.
func TestOpenFileWithoutWindow(t *testing.T) {
	h := newOwnedHost(t)
	first := h.window()
	first.start("open")
	first.leave()
	h.touch("go")
	h.await("finished", h.finished)
}
