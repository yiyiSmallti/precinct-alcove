package app

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/yiyiSmallti/precinct-alcove/internal/mesh"
	"github.com/yiyiSmallti/precinct-alcove/internal/runtime/events"
)

// fakeTerminals is a TerminalHost; with control set it is a
// TerminalController too.
type fakeTerminals struct {
	inputs  []string
	resumed []string
	err     error
}

func (f *fakeTerminals) RemoteTerminalInfos() []mesh.TerminalSessionInfo { return nil }
func (f *fakeTerminals) RemoteTerminalSnapshot(string, string) (events.Snapshot, bool) {
	return events.Snapshot{}, false
}
func (f *fakeTerminals) RemoteTerminalSend(context.Context, string, string, string) error { return nil }
func (f *fakeTerminals) RemoteTerminalStop(context.Context, string, string) (bool, error) {
	return false, nil
}
func (f *fakeTerminals) RemoteTerminalWatch(context.Context, string, string, string, bool) (mesh.TerminalWatchResponse, error) {
	return mesh.TerminalWatchResponse{}, nil
}

type fakeController struct{ fakeTerminals }

func (f *fakeController) RemoteTerminalInput(wsID, sessionID string, data []byte) error {
	f.inputs = append(f.inputs, wsID+"/"+sessionID+":"+string(data))
	return f.err
}
func (f *fakeController) RemoteTerminalResume(_ context.Context, wsID, sessionID string) error {
	f.resumed = append(f.resumed, wsID+"/"+sessionID)
	return f.err
}

func callADE(t *testing.T, a *App, method string, req any) (any, bool, error) {
	t.Helper()
	raw, err := json.Marshal(req)
	if err != nil {
		t.Fatal(err)
	}
	return a.handleADERequest(context.Background(), mesh.TrustedPeer{DeviceName: "phone"}, method, raw)
}

// A phone types into a session the window runs, not only one the resident
// host runs: input and resume go to whichever TerminalHost controls them.
func TestRemoteTerminalInputGoesToController(t *testing.T) {
	c := &fakeController{}
	a := &App{Terminals: c}
	_, ok, err := callADE(t, a, mesh.MethodTerminalInput, mesh.TerminalInputRequest{WorkspaceID: "w", SessionID: "s", Data: []byte("ls\r")})
	if !ok || err != nil {
		t.Fatalf("input: handled=%v err=%v", ok, err)
	}
	_, ok, err = callADE(t, a, mesh.MethodTerminalResume, mesh.TerminalInputRequest{WorkspaceID: "w", SessionID: "s"})
	if !ok || err != nil {
		t.Fatalf("resume: handled=%v err=%v", ok, err)
	}
	if len(c.inputs) != 1 || c.inputs[0] != "w/s:ls\r" {
		t.Fatalf("inputs = %q", c.inputs)
	}
	if len(c.resumed) != 1 || c.resumed[0] != "w/s" {
		t.Fatalf("resumed = %q", c.resumed)
	}
}

func TestRemoteTerminalInputLimits(t *testing.T) {
	c := &fakeController{}
	a := &App{Terminals: c}
	// Nothing to send: answered without bothering the terminal.
	if _, _, err := callADE(t, a, mesh.MethodTerminalInput, mesh.TerminalInputRequest{WorkspaceID: "w", SessionID: "s"}); err != nil {
		t.Fatalf("empty input: %v", err)
	}
	big := strings.Repeat("x", maxTerminalInput+1)
	if _, _, err := callADE(t, a, mesh.MethodTerminalInput, mesh.TerminalInputRequest{WorkspaceID: "w", SessionID: "s", Data: []byte(big)}); err == nil {
		t.Fatal("oversized input was accepted")
	}
	if len(c.inputs) != 0 {
		t.Fatalf("terminal got %d inputs", len(c.inputs))
	}
}

func TestRemoteTerminalInputWithoutController(t *testing.T) {
	a := &App{Terminals: &fakeTerminals{}}
	for _, m := range []string{mesh.MethodTerminalInput, mesh.MethodTerminalResume} {
		_, ok, err := callADE(t, a, m, mesh.TerminalInputRequest{WorkspaceID: "w", SessionID: "s", Data: []byte("x")})
		if !ok || err == nil {
			t.Fatalf("%s: handled=%v err=%v, want an error", m, ok, err)
		}
	}
}

// Read-only devices may watch a terminal but not type into it or open it.
func TestTerminalInputIsNotReadOnly(t *testing.T) {
	if !mesh.IsReadOnlyMethod(mesh.MethodTerminalWatch) {
		t.Fatal("watch should be allowed to read-only peers")
	}
	for _, m := range []string{mesh.MethodTerminalInput, mesh.MethodTerminalResume, mesh.MethodTerminalStart} {
		if mesh.IsReadOnlyMethod(m) {
			t.Fatalf("%s is allowed to read-only peers", m)
		}
	}
}
