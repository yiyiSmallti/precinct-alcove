//go:build e2e && windows

package app

// ADR 0017 第 2 期 on Windows: the resident host runs a terminal session in
// MyGo's pseudo-console (PowerShell): a window opens it over the endpoint,
// a line it sends runs, the screen can be watched, closing the window
// leaves it running, and stop ends it.
//
// Failure modes: no session without a window; the line does not reach
// PowerShell; no screen; the session ends with the window; stop leaves it.

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/mesh"
)

func TestHostTerminalWindows(t *testing.T) {
	work, err := os.MkdirTemp("", "hostterm-win-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(work) })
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
	time.Sleep(3 * time.Second) // PowerShell's start
	var watch mesh.TerminalWatchResponse
	if err := rc.Call(ctx, mesh.MethodTerminalWatch, mesh.TerminalWatchRequest{WorkspaceID: w.ID, SessionID: started.SessionID, Watch: true}, &watch); err != nil || !watch.Alive {
		t.Fatalf("watch %v %+v", err, watch)
	}
	if err := rc.Call(ctx, mesh.MethodTaskSend, mesh.TaskSendRequest{WorkspaceID: w.ID, SessionID: started.SessionID, Text: "Set-Content -Path hi.txt -Value from-host"}, nil); err != nil {
		t.Fatal("send:", err)
	}
	for deadline := time.Now().Add(30 * time.Second); ; time.Sleep(100 * time.Millisecond) {
		if b, _ := os.ReadFile(filepath.Join(dir, "hi.txt")); strings.Contains(string(b), "from-host") {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the line never ran in PowerShell")
		}
	}
	rc.Close()
	time.Sleep(500 * time.Millisecond)
	rc2, err := DialHost(ctx, data, make(pushes, 256))
	if err != nil {
		t.Fatal(err)
	}
	defer rc2.Close()
	infos := terms.RemoteTerminalInfos()
	if len(infos) != 1 || !infos[0].Alive {
		t.Fatalf("the session ended with the window: %+v", infos)
	}
	if err := rc2.Call(ctx, mesh.MethodTaskCancel, mesh.TaskCancelRequest{WorkspaceID: w.ID, SessionID: started.SessionID}, nil); err != nil {
		t.Fatal("stop:", err)
	}
	for deadline := time.Now().Add(20 * time.Second); ; time.Sleep(100 * time.Millisecond) {
		if infos := terms.RemoteTerminalInfos(); len(infos) == 1 && !infos[0].Alive {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("stop left it running: %+v", terms.RemoteTerminalInfos())
		}
	}
}

type pushes chan string

func (p pushes) Request(context.Context, string, json.RawMessage) (any, error) { return nil, nil }
func (p pushes) Notify(method string, _ json.RawMessage)                       { p <- method }
