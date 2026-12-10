//go:build e2e && !windows

package app

// ADR 0017 第 2 期 决定 4: a terminal session opened on the resident host
// through its window endpoint runs in the host: the window sends it a line,
// the line reaches the program, closing the window leaves it running, and a
// new window sees it and stops it.
//
// Failure modes: the session needs a window to start; the line does not
// reach the program; the session ends with the window; stop leaves it running.

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/mesh"
)

func TestHostTerminalSession(t *testing.T) {
	work := t.TempDir()
	t.Setenv("SHELL", "/bin/sh")
	data := filepath.Join(work, "data")
	a, err := New(Config{DataDir: data, Secrets: &memSecrets{m: map[string][]byte{}}})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := a.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	terms := NewHostTerminals(a)
	a.Terminals = terms
	defer terms.HangUp()
	if err := a.ServeWindows(ctx); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(work, "ws")
	os.MkdirAll(dir, 0o755)
	w, _ := a.Workspaces.Create("项目", dir)

	got := make(pushes, 4096)
	rc, err := DialHost(ctx, data, got)
	if err != nil {
		t.Fatal(err)
	}
	var started struct{ SessionID string }
	if err := rc.Call(ctx, mesh.MethodTerminalStart, mesh.TerminalStartRequest{WorkspaceID: w.ID, Program: "shell"}, &started); err != nil || started.SessionID == "" {
		t.Fatalf("start %v %+v", err, started)
	}
	time.Sleep(800 * time.Millisecond)
	// The window watches the screen: the frame now, then changes.
	var watch mesh.TerminalWatchResponse
	if err := rc.Call(ctx, mesh.MethodTerminalWatch, mesh.TerminalWatchRequest{WorkspaceID: w.ID, SessionID: started.SessionID, Watch: true}, &watch); err != nil || !watch.Alive || len(watch.Data) == 0 {
		t.Fatalf("watch %v %+v", err, watch)
	}
	out := filepath.Join(dir, "hi.txt")
	if err := rc.Call(ctx, mesh.MethodTaskSend, mesh.TaskSendRequest{WorkspaceID: w.ID, SessionID: started.SessionID, Text: "echo hi > hi.txt"}, nil); err != nil {
		t.Fatal("send:", err)
	}
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(50 * time.Millisecond) {
		if b, _ := os.ReadFile(out); strings.TrimSpace(string(b)) == "hi" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the line never reached the program")
		}
	}
	for deadline := time.Now().Add(10 * time.Second); ; {
		select {
		case m := <-got:
			if m != mesh.NotifyTerminalFrame {
				continue
			}
		case <-time.After(time.Until(deadline)):
			t.Fatal("no screen frame after the command")
		}
		break
	}
	rc.Close()
	time.Sleep(300 * time.Millisecond)
	rc2, err := DialHost(ctx, data, make(pushes, 256))
	if err != nil {
		t.Fatal(err)
	}
	defer rc2.Close()
	var snap mesh.Snapshot
	if err := rc2.Call(ctx, mesh.MethodSnapshot, nil, &snap); err != nil {
		t.Fatal(err)
	}
	alive := false
	for _, s := range snap.TerminalSessions {
		alive = alive || s.SessionID == started.SessionID && s.Alive
	}
	if !alive {
		t.Fatalf("the session ended with the window: %+v", snap.TerminalSessions)
	}
	if err := rc2.Call(ctx, mesh.MethodTaskCancel, mesh.TaskCancelRequest{WorkspaceID: w.ID, SessionID: started.SessionID}, nil); err != nil {
		t.Fatal("stop:", err)
	}
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(50 * time.Millisecond) {
		infos := terms.RemoteTerminalInfos()
		if len(infos) == 1 && !infos[0].Alive {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("stop left it running: %+v", infos)
		}
	}
	// The screen as it ended is kept for a later raw view.
	var hist mesh.TerminalWatchResponse
	if err := rc2.Call(ctx, mesh.MethodTerminalWatch, mesh.TerminalWatchRequest{WorkspaceID: w.ID, SessionID: started.SessionID, Watch: true}, &hist); err != nil || hist.Alive || len(hist.Data) == 0 {
		t.Fatalf("history after exit: %v alive=%v %d bytes", err, hist.Alive, len(hist.Data))
	}
}
