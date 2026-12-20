//go:build !windows

package runtime

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// A runtime that never answers and leaves a child holding stdout must still
// fail within the ready budget, child included.
func TestReadyTimeoutKillsTree(t *testing.T) {
	dir := t.TempDir()
	script := filepath.Join(dir, "unresponsive-runtime.sh")
	pidfile := filepath.Join(dir, "child.pid")
	if err := os.WriteFile(script, []byte("sleep 30 &\necho $! > \"$1\"\nsleep 30\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	_, err := Launch(context.Background(), LaunchSpec{Command: "/bin/sh", Args: []string{script, pidfile}, Profile: "p", Cwd: dir, ReadyTimeout: 300 * time.Millisecond, IdleTimeout: -1})
	if !errors.Is(err, ErrNotReady) {
		t.Fatalf("err = %v", err)
	}
	if d := time.Since(start); d > 4*time.Second {
		t.Fatalf("Launch took %v with a 300ms budget", d)
	}
	pid, err := os.ReadFile(pidfile)
	if err != nil || len(strings.TrimSpace(string(pid))) == 0 {
		t.Fatalf("child pid was not recorded: %v", err)
	}
	if !gone(strings.TrimSpace(string(pid))) {
		t.Fatalf("child %s still running", pid)
	}
}

// gone reports whether pid has exited (absent, or a zombie awaiting reaping).
func gone(pid string) bool {
	for i := 0; i < 20; i++ {
		stat, err := exec.Command("ps", "-p", pid, "-o", "stat=").Output()
		if err != nil {
			return true
		}
		if strings.HasPrefix(strings.TrimSpace(string(stat)), "Z") {
			return true
		}
		time.Sleep(50 * time.Millisecond)
	}
	return false
}

// CatchUp returns once every notification sent before a call's answer has
// been handled, however far behind the handler is.
func TestCatchUp(t *testing.T) {
	dir := t.TempDir()
	script := filepath.Join(dir, "fake-runtime.sh")
	os.WriteFile(script, []byte(`while IFS= read -r line; do
  id=$(printf '%s' "$line" | sed -n 's/.*"id":\([0-9]*\).*/\1/p')
  case "$line" in
  *'"initialize"'*) printf '{"jsonrpc":"2.0","id":%s,"result":{}}\n' "$id" ;;
  *'"session/wait"'*)
    i=0; while [ $i -lt 50 ]; do printf '{"jsonrpc":"2.0","method":"session.event","params":{"n":%s}}\n' $i; i=$((i+1)); done
    printf '{"jsonrpc":"2.0","id":%s,"result":{}}\n' "$id" ;;
  *'"shutdown"'*) printf '{"jsonrpc":"2.0","id":%s,"result":{}}\n' "$id"; exit 0 ;;
  esac
done
`), 0o755)
	p, err := Launch(context.Background(), LaunchSpec{Profile: "p", Cwd: dir, Command: "/bin/sh", Args: []string{script}, IdleTimeout: -1})
	if err != nil {
		t.Fatal(err)
	}
	defer p.Stop(time.Second)
	var handled atomic.Int64
	go func() {
		for range p.Events() {
			time.Sleep(2 * time.Millisecond) // a slow handler
			handled.Add(1)
			p.markDelivered()
		}
	}()
	if err := p.Wait(context.Background(), "s"); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	p.CatchUp(ctx)
	if n := handled.Load(); n != 50 || ctx.Err() != nil {
		t.Fatalf("handled %d of 50 notifications (%v)", n, ctx.Err())
	}
}

// A stalled event consumer may backpressure the reader, but must not
// prevent forced shutdown from reaping the runtime.
func TestLongTurnStopWithFullQueue(t *testing.T) {
	dir := t.TempDir()
	script := filepath.Join(dir, "burst.sh")
	if err := os.WriteFile(script, []byte(`read -r init
printf '%s\n' '{"jsonrpc":"2.0","id":1,"result":{}}'
while :; do
  printf '%s\n' '{"jsonrpc":"2.0","method":"session.event","params":{"event":{"type":"tool/result"}}}'
done
`), 0600); err != nil {
		t.Fatal(err)
	}
	p, err := Launch(t.Context(), LaunchSpec{Cwd: dir, Command: "/bin/sh", Args: []string{script}, IdleTimeout: -1})
	if err != nil {
		t.Fatal(err)
	}
	defer p.kill()
	deadline := time.Now().Add(5 * time.Second)
	for len(p.events) < cap(p.events) {
		if time.Now().After(deadline) {
			t.Fatal("events did not fill the queue")
		}
		time.Sleep(time.Millisecond)
	}
	go p.Stop(50 * time.Millisecond)
	select {
	case <-p.Exited():
	case <-time.After(5 * time.Second):
		t.Fatal("blocked delivery prevented shutdown")
	}
}
