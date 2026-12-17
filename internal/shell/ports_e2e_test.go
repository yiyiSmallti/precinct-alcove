//go:build e2e && !windows

package shell

// The port panel through the real terminals: a server started in a terminal
// session, outside the workspace's folder, shows as that session's with the
// address it printed, whether the session runs in the window or in the
// resident host.

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/ports"
	"github.com/yiyiSmallti/precinct-alcove/internal/termsess"
)

func TestPortsOfAWindowTerminal(t *testing.T) {
	t.Setenv("SHELL", "/bin/sh")
	s, _ := newShell(t)
	defer s.ClosePreviewServer()
	defer s.HangUpTerminals()
	s.ports.probeFn = noProbe
	ws, err := s.App.Workspaces.Create("项目", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	s.reload()
	s.mu.Lock()
	tk := s.newTerminal(s.view(ws.ID), termsess.Shell, false, "")
	s.mu.Unlock()
	for deadline := time.Now().Add(20 * time.Second); ; time.Sleep(50 * time.Millisecond) {
		s.mu.Lock()
		term, msg := tk.term.term, tk.term.err
		s.mu.Unlock()
		if term != nil {
			time.Sleep(800 * time.Millisecond)
			term.Send([]byte(helperLine(t) + "\r"))
			break
		}
		if msg != "" || time.Now().After(deadline) {
			t.Fatalf("the terminal did not start: %s", msg)
		}
	}
	p := waitTaskPort(t, s, tk.meta.ID)
	if p.Owner.Confidence != ports.ConfidenceProcess {
		t.Fatalf("owner %+v", p.Owner)
	}
	endPort(t, s, p)
}

func TestPortsOfAHostTerminal(t *testing.T) {
	t.Setenv("SHELL", "/bin/sh")
	data := t.TempDir()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	host, err := app.New(app.Config{DataDir: data, Secrets: &memSecrets{m: map[string][]byte{}}})
	if err != nil {
		t.Fatal(err)
	}
	terms := app.NewHostTerminals(host)
	host.Terminals = terms
	defer terms.HangUp()
	if err := host.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer host.Close()
	if err := host.ServeWindows(ctx); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(t.TempDir(), "宿主项目")
	os.MkdirAll(dir, 0o755)
	ws, err := host.Workspaces.Create("宿主项目", dir)
	if err != nil {
		t.Fatal(err)
	}
	win, err := app.New(app.Config{DataDir: filepath.Join(data, "host", "window"), Secrets: &memSecrets{m: map[string][]byte{}}})
	if err != nil {
		t.Fatal(err)
	}
	if err := win.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer win.Close()
	s := New(win)
	s.ports.probeFn = noProbe
	s.Load()
	t.Cleanup(s.inboxSaves.Wait)
	t.Cleanup(s.saves.pending.Wait)
	if err := s.UseHost(func(ctx context.Context) (string, error) { return win.AttachHost(ctx, data) }); err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(15 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		s.mu.Lock()
		ok := s.showsHost() && s.views[ws.ID] != nil
		s.mu.Unlock()
		if ok {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the window does not show the host")
		}
	}
	s.mu.Lock()
	s.newTerminal(s.views[ws.ID], termsess.Shell, false, helperLine(t))
	s.mu.Unlock()
	id := ""
	for deadline := time.Now().Add(15 * time.Second); id == ""; time.Sleep(50 * time.Millisecond) {
		if infos := terms.RemoteTerminalInfos(); len(infos) == 1 {
			id = infos[0].SessionID
		} else if time.Now().After(deadline) {
			t.Fatalf("host sessions %+v", infos)
		}
	}
	p := waitTaskPort(t, s, id)
	if p.Owner.WorkspaceID != ws.ID || p.Owner.Confidence != ports.ConfidenceProcess {
		t.Fatalf("owner %+v", p.Owner)
	}
	endPort(t, s, p)
}

// endPort ends the server as the panel's 确认结束 does.
func endPort(t *testing.T, s *Shell, p ports.Port) {
	t.Helper()
	s.portKill(p)
	s.mu.Lock()
	notice := s.notice
	s.mu.Unlock()
	for deadline := time.Now().Add(20 * time.Second); ; time.Sleep(200 * time.Millisecond) {
		s.portScanNow()
		s.mu.Lock()
		left := false
		for _, q := range s.ports.scan.Ports {
			left = left || q.ID == p.ID
		}
		s.mu.Unlock()
		if !left {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("the server still listens (notice %q)", notice)
		}
	}
}
