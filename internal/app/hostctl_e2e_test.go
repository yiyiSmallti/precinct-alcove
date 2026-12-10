//go:build e2e && !windows

package app

// ADR 0017 第 2 期: a window of this computer controls the resident host
// over its local endpoint: the handshake takes the token from endpoint.json,
// the window reads the host's snapshot and gets its pushes (a panel change),
// a wrong token is refused, and closing the window leaves the host running.
//
// Failure modes: a window without the token gets in; the window cannot call
// the host's methods or misses its pushes; the host stops with the window.

import (
	"context"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/mesh"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/sidecar"
)

type pushes chan string

func (p pushes) Request(context.Context, string, json.RawMessage) (any, error) { return nil, nil }
func (p pushes) Notify(method string, _ json.RawMessage)                       { p <- method }

func TestWindowControlsResidentHost(t *testing.T) {
	data := t.TempDir()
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
	if err := a.ServeWindows(ctx); err != nil {
		t.Fatal(err)
	}
	if st, err := os.Stat(filepath.Join(data, "host", "endpoint.json")); err != nil || st.Mode().Perm() != 0o600 {
		t.Fatalf("endpoint.json %v %v", st, err)
	}
	// A wrong token is refused.
	var ep hostEndpoint
	b, _ := os.ReadFile(filepath.Join(data, "host", "endpoint.json"))
	json.Unmarshal(b, &ep)
	c, err := net.Dial("unix", ep.Socket)
	if err != nil {
		t.Fatal(err)
	}
	json.NewEncoder(c).Encode(hostHello{Protocol: HostProtocol, Token: "nope"})
	var w hostWelcome
	json.NewDecoder(c).Decode(&w)
	c.Close()
	if w.OK {
		t.Fatal("a wrong token got in")
	}
	got := make(pushes, 64)
	rc, err := DialHost(ctx, data, got)
	if err != nil {
		t.Fatal(err)
	}
	if rc.DeviceID != a.Identity.ID || rc.Transport != mesh.TransportLocal {
		t.Fatalf("client %+v", rc)
	}
	var snap mesh.Snapshot
	if err := rc.Call(ctx, mesh.MethodSnapshot, nil, &snap); err != nil || snap.Device.DeviceID != a.Identity.ID || snap.Role != mesh.RoleFull {
		t.Fatalf("snapshot %v %+v", err, snap.Device)
	}
	a.upsertTask("@precinct/daily", sidecar.PanelTask{ID: "tk", Title: "派单", State: "running", Origin: "daily"})
	select {
	case m := <-got:
		if m != mesh.NotifyStateChanged {
			t.Fatalf("push %q", m)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no push from the host")
	}
	// Turning remote control off leaves this computer's window connected.
	a.Mesh.Configure(ctx, false, "")
	if err := rc.Call(ctx, mesh.MethodSnapshot, nil, &snap); err != nil {
		t.Fatal("remote control off dropped the window:", err)
	}
	if st, _ := a.Mesh.PeerStatuses(); len(st) != 0 {
		t.Fatalf("the host lists itself: %+v", st)
	}
	rc.Close()
	time.Sleep(200 * time.Millisecond)
	// The host goes on: another window connects.
	rc2, err := DialHost(ctx, data, make(pushes, 8))
	if err != nil {
		t.Fatal("the host stopped with the window:", err)
	}
	rc2.Close()
}
