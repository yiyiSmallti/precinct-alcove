//go:build e2e && !windows

package app

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"github.com/yiyiSmallti/precinct-alcove/internal/mesh"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/sidecar"
	alrt "github.com/yiyiSmallti/precinct-alcove/internal/runtime"
	"github.com/yiyiSmallti/precinct-alcove/internal/termsess"
)

// The controller has accepted an approval but its decision write is slow.
// Host shutdown must stop terminal admission and keep the sidecar running
// until the decision has been written, even when that takes over five seconds.
func TestHostShutdownDrainsAcceptedTerminalApproval(t *testing.T) {
	t.Setenv("SHELL", "/bin/sh")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	data := t.TempDir()
	a, err := New(Config{DataDir: data, Secrets: &memSecrets{m: map[string][]byte{}}})
	if err != nil {
		t.Fatal(err)
	}
	h := NewHostTerminals(a)
	a.Terminals = h
	controller, host := net.Pipe()
	defer controller.Close()
	go a.Mesh.ServeLocal(ctx, host, mesh.TrustedPeer{DeviceID: "window", DeviceName: "本机窗口", ControllerOnly: true, Role: mesh.RoleFull})
	rc := mesh.NewLocalClient(controller, a.Identity.ID, a.Identity.Device, make(pushes, 256))
	defer rc.Close()

	script := filepath.Join(t.TempDir(), "sidecar.sh")
	if err := os.WriteFile(script, []byte(`read -r hello
id=$(printf '%s\n' "$hello" | sed -n 's/.*"id":\([0-9]*\).*/\1/p')
printf '{"jsonrpc":"2.0","id":%s,"result":{"name":"test-ledger"}}\n' "$id"
while read -r line; do
  case "$line" in *'"method":"shutdown"'*) exit 0;; esac
done
`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := a.Sidecars.Start(ctx, sidecar.Spec{Name: "test-ledger", Exe: "/bin/sh", Args: []string{script}}); err != nil {
		t.Fatal(err)
	}
	defer a.Sidecars.StopAll(context.Background())
	w, err := a.Workspaces.Create("项目", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	const id = "term-approval"
	dir := a.TerminalDir(id)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	term := &hostTerm{ws: w.ID, id: id, dir: w.Dir, rec: &termsess.Records{Dir: dir}, stop: make(chan struct{})}
	h.sessions[id] = term
	defer func() {
		h.mu.Lock()
		if !term.exited {
			term.exited = true
			close(term.stop)
		}
		h.mu.Unlock()
		h.HangUp()
	}()

	fifo := filepath.Join(dir, termsess.DecisionsName)
	if err := unix.Mkfifo(fifo, 0o600); err != nil {
		t.Fatal(err)
	}
	decision := make(chan []byte, 1)
	release := make(chan struct{})
	defer close(release)
	go func() {
		<-release
		f, err := os.OpenFile(fifo, os.O_RDONLY|unix.O_NONBLOCK, 0)
		if err != nil {
			decision <- nil
			return
		}
		defer f.Close()
		for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
			b, _ := io.ReadAll(f)
			if len(b) != 0 {
				decision <- b
				return
			}
		}
		decision <- nil
	}()
	wait := func(cond func() bool) {
		t.Helper()
		for deadline := time.Now().Add(5 * time.Second); !cond(); time.Sleep(10 * time.Millisecond) {
			if time.Now().After(deadline) {
				t.Fatal("condition did not arrive")
			}
		}
	}
	wait(func() bool { return a.Mesh.Controllers() == 1 })
	go h.hook(term, &termsess.Hook{Event: "PermissionRequest", Payload: json.RawMessage(`{"tool_name":"Bash","tool_input":{"command":"echo hello"}}`)})

	wait(func() bool {
		pending, _ := a.remote.pending()
		return len(pending) == 1 && a.remote.AnswerApproval(pending[0].Request.RequestID, alrt.AllowedOnce) == nil
	})
	wait(func() bool { pending, _ := a.remote.pending(); return len(pending) == 0 })

	// The program exits while the accepted approval is still being written.
	h.mu.Lock()
	term.exited = true
	close(term.stop)
	h.mu.Unlock()

	done := make(chan struct{})
	go func() { a.Close(); close(done) }()
	timer := time.NewTimer(5300 * time.Millisecond)
	defer timer.Stop()
	select {
	case <-done:
		t.Error("host closed before the accepted approval was written")
	case <-timer.C:
	}
	if st, _ := a.Sidecars.Status("test-ledger"); st.State != sidecar.Running {
		t.Errorf("sidecar state while the decision is blocked: %s", st.State)
	}
	if _, err := h.Start(ctx, w.ID, termsess.Shell); err == nil || !strings.Contains(err.Error(), "正在关闭") {
		t.Errorf("terminal admission was not closed: %v", err)
	}
	release <- struct{}{}
	select {
	case b := <-decision:
		var row termsess.Decision
		if err := json.Unmarshal(b, &row); err != nil || row.Outcome != "allow" {
			t.Errorf("accepted decision was not persisted: %s (%v)", b, err)
		}
	case <-time.After(6 * time.Second):
		t.Error("approval write did not finish")
	}
	select {
	case <-done:
	case <-time.After(6 * time.Second):
		t.Fatal("host did not finish shutdown after the decision was written")
	}
	if st, _ := a.Sidecars.Status("test-ledger"); st.State != sidecar.Stopped {
		t.Errorf("sidecar after shutdown: %s", st.State)
	}
}
