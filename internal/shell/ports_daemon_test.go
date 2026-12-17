//go:build darwin || linux

package shell

import (
	"testing"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/ports"
	"github.com/yiyiSmallti/precinct-alcove/internal/termdaemon"
	"github.com/yiyiSmallti/precinct-alcove/internal/termsess"
)

// TestPortsOfADaemonTerminal: the terminal daemon runs the program, and the
// window still knows a server it starts outside the workspace as the task's,
// with the address it printed, also in a window that takes the terminal back.
func TestPortsOfADaemonTerminal(t *testing.T) {
	t.Setenv("SHELL", "/bin/sh")
	t.Setenv("ENV", "")
	data := t.TempDir()
	a, err := app.New(app.Config{DataDir: data, Secrets: &memSecrets{m: map[string][]byte{}}})
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	w, err := a.Workspaces.Create("项目", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	m := &termdaemon.Manager{Data: data}
	done := make(chan error, 1)
	go func() { done <- termdaemon.Serve(data, "1") }()
	waitRecovery(t, "start", func() bool { st, _ := m.Status(); return st.PID != 0 })
	defer func() {
		if err := m.Stop(); err != nil {
			t.Error(err)
			return
		}
		<-done
	}()
	window := func() *Shell {
		s := New(a)
		s.ports.probeFn = noProbe
		s.EnableTerminalDaemon(data)
		s.reload()
		s.restoreTerminals()
		return s
	}
	check := func(s *Shell, id string) {
		t.Helper()
		if p := waitTaskPort(t, s, id); p.Owner.Confidence != ports.ConfidenceProcess {
			t.Fatalf("owner %+v", p.Owner)
		}
	}
	s := window()
	var tk *taskView
	s.now(func() { tk = s.newTerminal(s.view(w.ID), termsess.Shell, false, "") })
	waitRecovery(t, "open terminal", func() bool {
		ok := false
		s.now(func() { ok = tk.term.term != nil })
		return ok
	})
	time.Sleep(800 * time.Millisecond)
	s.now(func() { tk.term.term.Send([]byte(helperLine(t) + "\r")) })
	id := tk.meta.ID
	check(s, id)
	s.DetachTerminals()
	s.mu.Lock()
	left := len(s.ports.terminalPTY) + len(s.ports.terminalPID)
	s.mu.Unlock()
	if left != 0 {
		t.Error("a detached terminal is still tracked")
	}
	next := window()
	defer next.HangUpTerminals()
	check(next, id)
}
