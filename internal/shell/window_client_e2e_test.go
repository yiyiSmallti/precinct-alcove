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
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
)

func TestWindowAttachesToResidentHost(t *testing.T) {
	data := t.TempDir()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	host, err := app.New(app.Config{DataDir: data, Secrets: &memSecrets{m: map[string][]byte{}}})
	if err != nil {
		t.Fatal(err)
	}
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
	// 切回本机 shows the host, not the window's empty Alcove.
	s.SwitchToDevice("")
	time.Sleep(300 * time.Millisecond)
	s.mu.Lock()
	still := s.isRemote() && s.views[ws.ID] != nil
	s.mu.Unlock()
	if !still {
		t.Fatal("switching to 本机 left the host")
	}
}
