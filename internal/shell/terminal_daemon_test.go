//go:build darwin || linux

package shell

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
	"time"

	vterm "github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/ui"
	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/termdaemon"
	"github.com/yiyiSmallti/precinct-alcove/internal/termsess"
)

func TestTerminalDaemonWindowRecovery(t *testing.T) {
	data, dir := t.TempDir(), t.TempDir()
	// A non-login test shell with no personal startup files.
	sh := filepath.Join(dir, "test-shell")
	if err := os.WriteFile(sh, []byte("#!/bin/sh\nif [ \"$2\" = -c ]; then exec /bin/sh -c \"$3\"; fi\nexec /bin/sh -i\n"), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SHELL", sh)
	t.Setenv("ENV", "")
	a, err := app.New(app.Config{DataDir: data, Secrets: &memSecrets{m: map[string][]byte{}}})
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	w, err := a.Workspaces.Create("守护测试", dir)
	if err != nil {
		t.Fatal(err)
	}
	m := &termdaemon.Manager{Data: data}
	done := make(chan error, 1)
	go func() { done <- termdaemon.Serve(data, "1") }()
	await := func(what string, ok func() bool) {
		t.Helper()
		for deadline := time.Now().Add(8 * time.Second); !ok(); time.Sleep(20 * time.Millisecond) {
			if time.Now().After(deadline) {
				t.Fatal(what)
			}
		}
	}
	await("start", func() bool { st, _ := m.Status(); return st.PID != 0 })
	defer func() {
		if err := m.Stop(); err != nil {
			t.Error(err)
			return
		}
		if err := <-done; err != nil {
			t.Error(err)
		}
	}()
	window := func() *Shell {
		s := New(a)
		s.EnableTerminalDaemon(data)
		s.reload()
		s.restoreTerminals()
		return s
	}
	s := window()
	var task *taskView
	s.now(func() { task = s.newTerminal(s.view(w.ID), termsess.Shell, false, "") })
	var term *vterm.Terminal
	await("open terminal", func() bool { s.now(func() { term = task.term.term }); return term != nil })
	id := task.meta.ID
	term.Send([]byte("value=kept; echo before-$value; sleep 1; i=0; while [ $i -lt 65 ]; do echo line-$i; i=$((i+1)); done; echo after-$value\r"))
	await("initial output", func() bool { return bytes.Contains(term.History(), []byte("before-kept")) })
	s.DetachTerminals()
	if stored, ok := a.Tasks.Get(w.ID, id); !ok || stored.Terminal.Exited {
		t.Fatal("detach marked terminal exited")
	}
	time.Sleep(1300 * time.Millisecond)
	next := window()
	defer next.HangUpTerminals()
	await("asynchronous reattachment", func() bool {
		next.now(func() {
			if v := next.views[w.ID]; v != nil && v.tasks[id] != nil {
				term = v.tasks[id].term.term
			} else {
				term = nil
			}
		})
		return term != nil
	})
	if next.RunningTerminals() != 1 {
		t.Fatalf("live terminals %d", next.RunningTerminals())
	}
	next.now(func() { term = next.views[w.ID].tasks[id].term.term })
	await("background output and scrollback", func() bool {
		b := term.History()
		return bytes.Contains(b, []byte("before-kept")) && bytes.Contains(b, []byte("line-33")) && bytes.Contains(b, []byte("after-kept"))
	})
	term.Send([]byte("echo rejoined-$value\r"))
	await("same shell", func() bool { return bytes.Contains(term.History(), []byte("rejoined-kept")) })
	tt := ui.NewTester(func(c *ui.Context) {
		next.mu.Lock()
		defer next.mu.Unlock()
		next.daemonSettings(c, useTheme(c, next.settings.Appearance))
	}, 780, 360)
	await("daemon panel", func() bool {
		tt.Frame()
		next.mu.Lock()
		defer next.mu.Unlock()
		return !next.daemon.busy
	})
	for _, label := range []string{"终端守护进程", "重启", "取消", "结束", "取消"} {
		if err := tt.Click(label); err != nil {
			t.Fatalf("click %s: %v %v", label, err, tt.Texts())
		}
		tt.Frame()
	}
	if next.RunningTerminals() != 1 {
		t.Fatal("cancel terminated a session")
	}
	term.Send([]byte("exit 27\r"))
	await("real exit code", func() bool {
		stored, ok := a.Tasks.Get(w.ID, id)
		return ok && stored.Terminal.Exited && stored.Terminal.ExitCode == 27
	})
}
