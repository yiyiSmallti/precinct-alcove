//go:build e2e && !windows

package shell

// ADR 0017 第 2 期: a window whose data directory a resident host holds
// attaches to the host's local endpoint and shows the host: its workspaces,
// as a switched-to device's. The window's own Alcove (in <data>/host/window)
// only drives it.
//
// Failure modes: the window shows its own empty Alcove; the switch fails on a
// local connection; the host's workspaces are missing.

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/mesh"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/sidecar"
)

func TestWindowAttachesToResidentHost(t *testing.T) {
	data := t.TempDir()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	relay := app.NewUIRelay()
	host, err := app.New(app.Config{DataDir: data, Secrets: &memSecrets{m: map[string][]byte{}}, SidecarUI: relay})
	if err != nil {
		t.Fatal(err)
	}
	relay.App = host
	terms := app.NewHostTerminals(host)
	host.Terminals = terms
	defer terms.HangUp()
	t.Setenv("SHELL", "/bin/sh")
	// A host plugin's page, registered before the window attaches.
	relay.Register("@precinct/daily", sidecar.Contribution{ID: "page", Type: "settings_page", Raw: json.RawMessage(`{"id":"page","type":"settings_page","title":"日常"}`)})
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
	s.Load()
	// The window's saves finish before its data directory is removed.
	t.Cleanup(s.inboxSaves.Wait)
	t.Cleanup(s.saves.pending.Wait)
	if err := s.UseHost(func(ctx context.Context) (string, error) { return win.AttachHost(ctx, data) }); err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(15 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		s.mu.Lock()
		ok := s.isRemote() && s.views[ws.ID] != nil
		notice := s.notice
		s.mu.Unlock()
		if ok {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the window does not show the host (notice %q)", notice)
		}
	}
	// The host is in the device list.
	if st, _ := win.Mesh.PeerStatuses(); len(st) == 0 || st[0].Peer.DeviceID != host.Identity.ID || st[0].Transport != "local" {
		t.Fatalf("device list %+v", st)
	}
	// The host's plugin UI shows in the window: what was there, and what
	// comes and goes after.
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		s.mu.Lock()
		_, page := s.contribs["@precinct/daily#page"]
		s.mu.Unlock()
		if page {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the page the host had before the window attached is missing")
		}
	}
	relay.Register("@precinct/daily", sidecar.Contribution{ID: "card", Type: "card", Raw: json.RawMessage(`{"id":"card","type":"card"}`)})
	relay.Unregister("@precinct/daily", "page")
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		s.mu.Lock()
		_, card := s.contribs["@precinct/daily#card"]
		_, page := s.contribs["@precinct/daily#page"]
		s.mu.Unlock()
		if card && !page {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("host plugin UI in the window: card=%v page=%v", card, page)
		}
	}
	// Reattaching drops what the host no longer has (missed while away).
	s.mu.Lock()
	s.applyHostUI(mesh.UIPush{Op: "register", Plugin: "@precinct/gone", Contribution: &mesh.UIContribution{ID: "old", Type: "card", Raw: json.RawMessage(`{"id":"old","type":"card"}`)}})
	s.mu.Unlock()
	s.loadHostUI(host.Identity.ID)
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		s.mu.Lock()
		_, old := s.contribs["@precinct/gone#old"]
		_, card := s.contribs["@precinct/daily#card"]
		s.mu.Unlock()
		if !old && card {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("reconcile: old=%v card=%v", old, card)
		}
	}
	// 切回本机 shows the host, not the window's empty Alcove.
	s.SwitchToDevice("")
	time.Sleep(300 * time.Millisecond)
	s.mu.Lock()
	still := s.isRemote() && s.views[ws.ID] != nil
	s.mu.Unlock()
	if !still {
		t.Fatal("switching to 本机 left the host")
	}
	// A terminal session the window opens runs in the host.
	s.mu.Lock()
	v := s.views[ws.ID]
	s.newTerminal(v, "shell", false, "echo from-window > made.txt")
	s.mu.Unlock()
	for deadline := time.Now().Add(15 * time.Second); ; time.Sleep(50 * time.Millisecond) {
		if b, _ := os.ReadFile(filepath.Join(dir, "made.txt")); strings.TrimSpace(string(b)) == "from-window" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the window's terminal session did not run in the host: %+v", terms.RemoteTerminalInfos())
		}
	}
	if len(terms.RemoteTerminalInfos()) != 1 {
		t.Fatalf("host sessions %+v", terms.RemoteTerminalInfos())
	}
	// The window shows the session it opened.
	id := terms.RemoteTerminalInfos()[0].SessionID
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(50 * time.Millisecond) {
		s.mu.Lock()
		cur := s.views[ws.ID].current
		s.mu.Unlock()
		if cur == id {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the window shows %q, not the session it opened %q", cur, id)
		}
	}
	// The window shows the shell's screen and types into it.
	s.mu.Lock()
	hs := s.hostScreenFor(s.views[ws.ID], s.views[ws.ID].tasks[id])
	s.mu.Unlock()
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(50 * time.Millisecond) {
		s.mu.Lock()
		w, e := hs.watch, hs.err
		s.mu.Unlock()
		if e != "" {
			t.Fatal("host screen:", e)
		}
		if w != 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("no watch of the host screen")
		}
	}
	hs.conn.Write([]byte("echo typed > typed.txt\r"))
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(50 * time.Millisecond) {
		if b, _ := os.ReadFile(filepath.Join(dir, "typed.txt")); strings.TrimSpace(string(b)) == "typed" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("keys typed in the window did not reach the host's shell")
		}
	}
}
