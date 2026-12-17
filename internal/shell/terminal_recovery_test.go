//go:build darwin || linux

package shell

import (
	"crypto/rand"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/tasks"
	"github.com/yiyiSmallti/precinct-alcove/internal/progstatus"
	"github.com/yiyiSmallti/precinct-alcove/internal/termdaemon"
	"github.com/yiyiSmallti/precinct-alcove/internal/termsess"
)

func waitRecovery(t *testing.T, what string, check func() bool) {
	t.Helper()
	for deadline := time.Now().Add(12 * time.Second); !check(); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal(what)
		}
	}
}

func TestTerminalDaemonRecoveryGuards(t *testing.T) {
	data, dir := t.TempDir(), t.TempDir()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	a, err := app.New(app.Config{DataDir: data, Secrets: &memSecrets{m: map[string][]byte{}}})
	must(err)
	defer a.Close()
	w, err := a.Workspaces.Create("恢复", dir)
	must(err)
	must(os.MkdirAll(a.Plugins.Dir, 0700))
	must(os.WriteFile(filepath.Join(a.Plugins.Dir, "installed.json"), []byte(`{"test":{"name":"test","capabilities":["session_export"]}}`), 0600))
	must(a.Workspaces.SetOwner(w.ID, "test"))
	if !a.ExportsSessions(w.ID) {
		t.Fatal("test owner lacks export capability")
	}
	sh := filepath.Join(dir, "fake")
	must(os.WriteFile(sh, []byte("#!/bin/sh\nexec /bin/sh -i\n"), 0700))
	t.Setenv("ENV", "")
	transcript := filepath.Join(dir, "log.jsonl")
	old := `{"type":"user","message":{"content":"earlier task"}}` + "\n"
	reply := `{"type":"assistant","message":{"content":[{"type":"text","text":"background reply"}]}}`
	must(os.WriteFile(transcript, []byte(old+reply+"\n"), 0600))
	const id = "term-test"
	const task = "chat-test"
	repo := uuid4()
	must(a.Tasks.Put(w.ID, tasks.Task{ID: task, HeldBy: id}))
	must(a.Tasks.Put(w.ID, tasks.Task{ID: id, Runtime: tasks.RuntimeTerminal, Terminal: &tasks.Terminal{Task: task, Program: termsess.Claude, AgentSession: "agent", Transcript: transcript, RepoSession: repo}}))
	m := &termdaemon.Manager{Data: data}
	done := make(chan error, 1)
	go func() { done <- termdaemon.Serve(data, "1") }()
	waitRecovery(t, "start", func() bool { st, _ := m.Status(); return st.PID != 0 })
	defer func() {
		if err := m.Stop(); err != nil {
			t.Error(err)
			return
		}
		must(<-done)
	}()
	link, err := m.OpenWithOrigin(w.ID, termsess.Launch{ID: id, Dir: dir, LoginShell: sh, Program: termsess.Claude}, false, &termdaemon.Origin{Transcript: transcript, Until: int64(len(old))})
	must(err)
	link.Detach()
	select {
	case <-link.Exited():
		t.Fatal("detach reported process exit")
	default:
	}
	// Simulate a paused owner. The UI must return before the unanswered
	// handshake times out and leave the handover intact until recovery.
	ep := filepath.Join(data, "terminal-daemon", "endpoint.json")
	b, err := os.ReadFile(ep)
	must(err)
	ln, err := net.Listen("unix", filepath.Join(os.TempDir(), "pause-"+rand.Text()[:12]))
	must(err)
	defer ln.Close()
	pending, err := json.Marshal(map[string]string{"Socket": ln.Addr().String(), "Token": "test"})
	must(err)
	must(os.WriteFile(ep, pending, 0600))
	defer os.WriteFile(ep, b, 0600)
	s := New(a)
	returned := make(chan struct{})
	go func() {
		s.EnableTerminalDaemon(data)
		s.reload()
		s.restoreTerminals()
		close(returned)
	}()
	must(ln.(*net.UnixListener).SetDeadline(time.Now().Add(10 * time.Second)))
	stalled, err := ln.Accept()
	must(err)
	defer stalled.Close()
	select {
	case <-returned:
	case <-time.After(time.Second):
		t.Fatal("startup blocked on daemon handshake")
	}
	defer s.DetachTerminals()
	waitRecovery(t, "missing retry", func() bool { s.mu.Lock(); defer s.mu.Unlock(); return s.daemon.err != "" })
	s.saves.pending.Wait()
	if held := a.HeldBy(w.ID, task); held != id {
		t.Fatalf("released hold %q", held)
	}
	if meta, _ := a.Tasks.Get(w.ID, id); meta.Terminal.Exited {
		t.Fatal("unknown owner marked dead")
	}
	must(os.WriteFile(ep, b, 0600))
	waitRecovery(t, "automatic reattach", func() bool { s.mu.Lock(); defer s.mu.Unlock(); return s.views[w.ID].tasks[id].term.term != nil })
	if a.HeldBy(w.ID, task) != id {
		t.Fatal("lost hold on reconnect")
	}
	s.now(func() {
		v := s.views[w.ID]
		tk := v.tasks[id]
		ts := tk.term
		s.setTermView(v, tk, viewTerminal)
		s.setTermView(v, tk, viewConversation)
		if ts.sessionStarted || !ts.needsTerminal {
			t.Error("rejoin allowed input without hook")
		}
		s.terminalStatus(v, tk, ts.gen, progstatus.Report{State: progstatus.Blocked, Kind: "auth", Message: "login"})
		s.terminalSend(v, tk, "never send")
		if ts.why != "login" || !ts.nextSend.IsZero() {
			t.Error("ignored blocked status")
		}
		s.terminalHook(v, tk, ts.gen, &termsess.Hook{Event: "SessionStart"})
		if !ts.sessionStarted || ts.needsTerminal {
			t.Error("real readiness ignored")
		}
		s.terminalStatus(v, tk, ts.gen, progstatus.Report{State: progstatus.Blocked, Kind: "permission"})
		if !ts.needsTerminal {
			t.Error("ignored later permission dialog")
		}
	})
	waitRecovery(t, "background reply not exported", func() bool {
		r, ok := a.Export.Lookup(w.ID, "", repo)
		return ok && len(r.Hashes) == 2 && r.Hashes[0] == "" && r.Hashes[1] != ""
	})
	s.DetachTerminals()
	select {
	case <-s.views[w.ID].tasks[id].term.followDone:
	default:
		t.Fatal("detaching did not stop transcript follower")
	}
	before, _ := a.Export.Lookup(w.ID, "", repo)
	// A successful inventory followed by a failed open must lead to the
	// normal exited view, with a final transcript drain before the end.
	st, err := m.Status()
	must(err)
	must(os.WriteFile(transcript, []byte(old+reply+"\n"+`{"type":"user","message":{"content":"last"}}`), 0600))
	live, err := m.Open(w.ID, termsess.Launch{ID: id, Program: termsess.Claude}, true)
	must(err)
	live.End()
	next := New(a)
	next.EnableTerminalDaemon(data)
	next.daemon.initial = st.Sessions
	next.reload()
	next.now(func() { next.view(w.ID) })
	defer next.DetachTerminals()
	waitRecovery(t, "exit between status and open", func() bool {
		next.mu.Lock()
		defer next.mu.Unlock()
		tk := next.views[w.ID].tasks[id]
		return tk.meta.Terminal.Exited && !tk.term.launching && !tk.term.rejoining && tk.term.term == nil
	})
	next.DetachTerminals()
	if a.HeldBy(w.ID, task) != "" {
		t.Error("confirmed exit retained hold")
	}
	after, _ := a.Export.Lookup(w.ID, "", repo)
	if after.Seq != before.Seq+1 || len(after.Hashes) != 3 {
		t.Fatalf("last reply missing or replayed: %d -> %d (%d)", before.Seq, after.Seq, len(after.Hashes))
	}
}

// Force the window to drop the stop field before the newly started
// follower can enter its first s.now. It must retain its own signal.
func TestTerminalDaemonImmediateDetach(t *testing.T) {
	s := New(nil)
	tk := &taskView{meta: tasks.Task{Terminal: &tasks.Terminal{Program: termsess.Claude}}, term: &termState{run: 1, stop: make(chan struct{})}}
	s.mu.Lock()
	s.startFollower(&wsView{}, tk, 1, tk.term.stop)
	done := tk.term.followDone
	close(tk.term.stop)
	tk.term.stop = nil
	tk.term.run = 0
	s.mu.Unlock()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("lost follower stop signal")
	}
}
