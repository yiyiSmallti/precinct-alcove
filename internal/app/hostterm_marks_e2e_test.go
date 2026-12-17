//go:build e2e && !windows

package app

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/mesh"
)

// A command that a shell in the resident host ran is marked for the window
// that watches it, without its text, and clearing from the window clears the
// host's terminal and the marks: watching again brings nothing back.
func TestHostTerminalMarksAndClear(t *testing.T) {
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
	rc, err := DialHost(ctx, data, make(pushes, 4096))
	if err != nil {
		t.Fatal(err)
	}
	defer rc.Close()
	var started struct{ SessionID string }
	if err := rc.Call(ctx, mesh.MethodTerminalStart, mesh.TerminalStartRequest{WorkspaceID: w.ID, Program: "shell"}, &started); err != nil {
		t.Fatal(err)
	}
	watch := func(want string, ok func(mesh.TerminalWatchResponse, string) bool) {
		t.Helper()
		for deadline := time.Now().Add(20 * time.Second); ; time.Sleep(100 * time.Millisecond) {
			var r mesh.TerminalWatchResponse
			if err := rc.Call(ctx, mesh.MethodTerminalWatch, mesh.TerminalWatchRequest{WorkspaceID: w.ID, SessionID: started.SessionID, Watch: true}, &r); err != nil {
				t.Fatal(err)
			}
			text := terms.running(started.SessionID).term.Text()
			if r.Commands != nil && ok(r, text) {
				return
			}
			if time.Now().After(deadline) {
				t.Fatalf("%s: %+v %q", want, r.Commands, text)
			}
		}
	}
	input := func(req mesh.TerminalInputRequest) {
		t.Helper()
		req.WorkspaceID, req.SessionID = w.ID, started.SessionID
		if err := rc.Call(ctx, mesh.MethodTerminalInput, req, nil); err != nil {
			t.Fatal(err)
		}
	}
	time.Sleep(800 * time.Millisecond)
	input(mesh.TerminalInputRequest{Data: []byte(`printf '\033]133;C\007secret-%s\n' out` + "\r")})
	watch("a marked command", func(r mesh.TerminalWatchResponse, text string) bool {
		rows := r.Commands.Find(text)
		return len(rows) == 1 && strings.Contains(text[rows[0].Start:rows[0].End], "printf") && strings.Contains(text, "secret-out")
	})
	input(mesh.TerminalInputRequest{Clear: true})
	watch("an empty terminal", func(r mesh.TerminalWatchResponse, text string) bool {
		return len(r.Commands.Marks) == 0 && !strings.Contains(text+string(r.Data), "secret")
	})
}
