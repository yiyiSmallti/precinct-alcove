package shell

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/tasks"
	alrt "github.com/yiyiSmallti/precinct-alcove/internal/runtime"
)

// This test binary doubles as a managed runtime, with no model connection.
func TestRecoveryChild(t *testing.T) {
	mode := os.Getenv("ALCOVE_FAKE_RECOVERY")
	if mode == "" {
		return
	}
	scanner := bufio.NewScanner(os.Stdin)
	for scanner.Scan() {
		var req struct {
			ID     int
			Method string
			Params struct{ SessionID string }
		}
		if json.Unmarshal(scanner.Bytes(), &req) != nil {
			os.Exit(4)
		}
		if mode == "nostart" {
			f, _ := os.OpenFile("starts", os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0600)
			fmt.Fprintln(f, "x")
			f.Close()
			os.Exit(5)
		}
		if mode == "slowack" && req.Method == "session/prompt" {
			// The prompt is in, its answer is not.
			os.WriteFile("got-prompt", nil, 0600)
			for i := 0; i < 2000; i++ {
				if _, err := os.Stat("ack"); err == nil {
					break
				}
				time.Sleep(10 * time.Millisecond)
			}
		}
		fmt.Printf(`{"jsonrpc":"2.0","id":%d,"result":{}}`+"\n", req.ID)
		switch req.Method {
		case "shutdown":
			os.Exit(0)
		case "session/resume":
			os.WriteFile("resumed", []byte(req.Params.SessionID), 0600)
		case "session/prompt":
			f, _ := os.OpenFile("prompts", os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0600)
			fmt.Fprintln(f, req.Params.SessionID)
			f.Close()
			fmt.Printf(`{"jsonrpc":"2.0","method":"session.status","params":{"sessionId":%q,"status":"running"}}`+"\n", req.Params.SessionID)
			if mode == "crash" {
				os.Exit(3)
			}
			if mode == "limit" {
				mode = "hang"
				fmt.Printf(`{"jsonrpc":"2.0","method":"session.event","params":{"sessionId":%q,"event":{"type":"turn/end","seq":2,"data":{"reason":{"kind":"error","message":"429 Retry-After: 60"}}}}}`+"\n", req.Params.SessionID)
				fmt.Printf(`{"jsonrpc":"2.0","method":"session.status","params":{"sessionId":%q,"status":"idle"}}`+"\n", req.Params.SessionID)
			}
		}
	}
	os.Exit(0)
}

func supervisedShell(t *testing.T, mode string) (*Shell, *wsView, *taskView) {
	t.Helper()
	s, _ := newShell(t)
	a := s.App
	// StopAll waits for the process, but the final UI callback may still
	// be saving the transcript. Join it before the temporary home goes away.
	exits := make(chan string, 16)
	a.Runtimes.Ledger = nil
	a.OnEvent = s.OnEvent
	a.OnRuntimeExit = func(k alrt.Key, id string, err error) {
		s.OnExit(k, id, err)
		exits <- id
	}
	if err := a.Bridge.Start(t.Context(), "alcove-test-"+newID()[:8]); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Creds.Add("fake", "deepseek-official", "http://127.0.0.1:9", "sk-test", "deepseek-v4-flash"); err != nil {
		t.Fatal(err)
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if err = a.Runtimes.RegisterProvider(alrt.ProviderSpec{Kind: "recovery-fake", Command: exe, Args: []string{"-test.run=^TestRecoveryChild$"}, Env: []string{"ALCOVE_FAKE_RECOVERY=" + mode, "GORACE=atexit_sleep_ms=0"}}); err != nil {
		t.Fatal(err)
	}
	ws, err := a.Workspaces.Create("recovery", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	meta := tasks.Task{ID: "chat-recover", Runtime: "recovery-fake", Title: "test"}
	if err = a.Tasks.Put(ws.ID, meta); err != nil {
		t.Fatal(err)
	}
	s.workspaces = append(s.workspaces, *ws)
	s.index[ws.ID] = []tasks.Task{meta}
	v := s.view(ws.ID)
	tk := v.tasks[meta.ID]
	t.Cleanup(func() {
		s.quitting.Store(true)
		s.StopRecovery()
		pending := map[string]bool{}
		for _, p := range a.Runtimes.List() {
			pending[p.ID] = true
		}
		a.Runtimes.StopAll()
		for len(pending) > 0 {
			select {
			case id := <-exits:
				delete(pending, id)
			case <-time.After(10 * time.Second):
				t.Errorf("missing exit callbacks for %v", pending)
				return
			}
		}
	})
	return s, v, tk
}

func awaitWatch(t *testing.T, s *Shell, tk *taskView, check func(*turnWatch) bool) {
	t.Helper()
	for until := time.Now().Add(12 * time.Second); time.Now().Before(until); {
		s.mu.Lock()
		w := s.recovery.turns[tk]
		ok := w != nil && check(w)
		s.mu.Unlock()
		if ok {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	t.Fatalf("watch=%+v runtime=%q err=%q notice=%q", s.recovery.turns[tk], tk.runtimeID, tk.err, s.notice)
}

func TestRecoveryCrashLoop(t *testing.T) {
	s, v, tk := supervisedShell(t, "crash")
	s.StartRecovery()
	s.mu.Lock()
	s.sendLocalWithMode(v, tk, "test", "", false, nil)
	s.mu.Unlock()
	awaitWatch(t, s, tk, func(w *turnWatch) bool { return w.phase == awaitingConsent })
	s.mu.Lock()
	defer s.mu.Unlock()
	w := s.recovery.turns[tk]
	if !strings.Contains(w.note, "3 次") {
		t.Fatal(w.note)
	}
	b, err := os.ReadFile(filepath.Join(v.ws.Dir, "prompts"))
	if err != nil || strings.Count(string(b), "chat-recover") != 3 {
		t.Fatalf("sent %s: %v", b, err)
	}
}

func TestRecoveryColdStartStallAndLateOutput(t *testing.T) {
	s, v, tk := supervisedShell(t, "hang")
	store, err := s.App.LoadRecovery()
	if err != nil {
		t.Fatal(err)
	}
	if err = store.Record(turnRecord(v, tk), true); err != nil {
		t.Fatal(err)
	}
	s.StartRecovery()
	awaitWatch(t, s, tk, func(w *turnWatch) bool { return w.phase == observing && !tk.starting })
	s.mu.Lock()
	id := tk.runtimeID
	w := s.recovery.turns[tk]
	now := time.Now()
	tk.lastProgress = now.Add(-stallThreshold)
	s.watchTurns(now, true, map[string]string{id: "child1"})
	if w.stalled {
		t.Error("child activity marked stalled")
	}
	tk.lastProgress = now.Add(-stallThreshold)
	s.watchTurns(now, true, map[string]string{id: "child1"})
	if !w.stalled {
		t.Error("silent runtime not detected")
	}
	s.mu.Unlock()
	s.OnEvent(id, alrt.Event{Method: "session.event", Params: json.RawMessage(`{"sessionId":"chat-recover","event":{"type":"assistant/message","seq":1,"data":{"turn":1,"step":1,"message":{"role":"assistant","content":[{"type":"text","text":"late"}]}}}}`)})
	s.mu.Lock()
	if w.stalled {
		t.Error("late output did not clear stall")
	}
	tk.lastProgress = now.Add(-stallThreshold)
	s.watchTurns(now.Add(time.Hour), true, map[string]string{id: "child1"})
	if w.stalled {
		t.Error("counted sleep as stall")
	}
	s.recovery.settleUntil = time.Time{}
	tk.lastProgress = now.Add(-stallThreshold)
	s.watchTurns(now, true, map[string]string{id: "child1"})
	s.stopStall(v, tk, w, true)
	s.mu.Unlock()
	awaitWatch(t, s, tk, func(n *turnWatch) bool { return n.phase == observing && tk.runtimeID != "" && tk.runtimeID != id })
	s.OnExit(alrt.Key{Kind: "recovery-fake"}, id, &alrt.Crash{Delay: time.Second})
	s.mu.Lock()
	defer s.mu.Unlock()
	if !tk.session.Running() || tk.runtimeID == id {
		t.Fatal("duplicate exit stopped replacement")
	}
	b, err := os.ReadFile(filepath.Join(v.ws.Dir, "resumed"))
	if err != nil || string(b) != tk.meta.ID {
		t.Fatalf("wrong session %q: %v", b, err)
	}
}

func TestRecoveryConfirmationAndCancellation(t *testing.T) {
	s, v, tk := supervisedShell(t, "hang")
	s.StartRecovery()
	s.byRuntime["rt1"] = v.ws.ID
	e := ev{sid: tk.meta.ID}
	e.status(s, "running")
	e.user(s, "test")
	e.tool(s, "1", "bash", "{}", "", false)
	s.OnExit(alrt.Key{Kind: "recovery-fake"}, "rt1", &alrt.Crash{Delay: time.Second})
	s.mu.Lock()
	defer s.mu.Unlock()
	w := s.recovery.turns[tk]
	if w == nil || w.phase != awaitingConsent || !w.record.Confirm {
		t.Fatalf("unsafe continuation: %+v", w)
	}
	s.forgetTurn(tk)
	s.resumeDue(v, tk, w)
	if len(s.recovery.store.Turns) != 0 || len(s.App.Runtimes.List()) != 0 {
		t.Fatal("cancelled turn was resumed")
	}
}

func TestRecoveryLimit(t *testing.T) {
	s, v, tk := supervisedShell(t, "limit")
	s.StartRecovery()
	s.mu.Lock()
	s.sendLocalWithMode(v, tk, "test", "", false, nil)
	s.mu.Unlock()
	awaitWatch(t, s, tk, func(w *turnWatch) bool { return w.phase == pendingResume && !tk.session.Running() && !tk.starting })
	s.mu.Lock()
	w := s.recovery.turns[tk]
	if time.Until(w.record.Reset) < 45*time.Second {
		t.Error("lost reset deadline")
	}
	w.due = time.Now().Add(-time.Second)
	s.resumeDue(v, tk, w)
	s.resumeDue(v, tk, w)
	s.mu.Unlock()
	awaitWatch(t, s, tk, func(n *turnWatch) bool { return n != w && n.phase == observing })
	b, err := os.ReadFile(filepath.Join(v.ws.Dir, "prompts"))
	if err != nil || strings.Count(string(b), "chat-recover") != 2 {
		t.Fatalf("sent %s: %v", b, err)
	}
}

func TestRecoveryOfflineThenReconnect(t *testing.T) {
	s, v, tk := supervisedShell(t, "hang")
	s.StartRecovery()
	s.byRuntime["rt1"] = v.ws.ID
	e := ev{sid: tk.meta.ID}
	e.status(s, "running")
	e.user(s, "test")
	e.emit(s, "turn/end", map[string]any{"reason": map[string]any{"kind": "error", "message": "fetch failed"}})
	e.status(s, "idle")
	s.mu.Lock()
	w := s.recovery.turns[tk]
	now := time.Now()
	s.watchTurns(now, false, nil)
	w.due = now.Add(-time.Second)
	s.resumeDue(v, tk, w)
	if w.phase != pendingResume {
		t.Error("sent while offline")
	}
	s.watchTurns(now, true, nil)
	s.mu.Unlock()
	awaitWatch(t, s, tk, func(n *turnWatch) bool {
		return n != w && n.phase == observing && !tk.starting && n.record.NetworkFailures == 1
	})
}

func TestRecoveryManualRestart(t *testing.T) {
	s, v, tk := supervisedShell(t, "hang")
	store, err := s.App.LoadRecovery()
	if err != nil {
		t.Fatal(err)
	}
	if err = store.Configure(true, false); err != nil {
		t.Fatal(err)
	}
	if err = store.Record(turnRecord(v, tk), true); err != nil {
		t.Fatal(err)
	}
	s.StartRecovery()
	s.mu.Lock()
	defer s.mu.Unlock()
	w := s.recovery.turns[tk]
	if w == nil || w.phase != awaitingConsent || len(s.App.Runtimes.List()) != 0 {
		t.Fatalf("manual restart sent: %+v", w)
	}
	w.record.Reset = time.Now()
	if !s.autoAllowed(w) {
		t.Error("independent quota setting ignored")
	}
}

func TestRecoverySettingsPage(t *testing.T) {
	s, tt := newShell(t)
	s.StartRecovery()
	t.Cleanup(func() { s.quitting.Store(true); s.StopRecovery() })
	until(t, tt, s, func() bool { return s.page == PageSettings })
	if err := tt.Click("执行者"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	for _, name := range []string{"回合恢复", "中断后自动继续", "用量重置后自动继续"} {
		if !tt.HasText(name) {
			t.Errorf("missing %q in 执行者", name)
		}
	}
}
