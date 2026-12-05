//go:build !windows

package runtime

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/dsh"
)

// A runtime that never answers and leaves a child holding stdout must still
// fail within the ready budget, child included.
func TestReadyTimeoutKillsTree(t *testing.T) {
	dir := t.TempDir()
	script := filepath.Join(dir, "fake-dsh.sh")
	pidfile := filepath.Join(dir, "child.pid")
	os.WriteFile(script, []byte("sleep 30 &\necho $! > "+pidfile+"\nsleep 30\n"), 0o755)
	cli := &dsh.CLI{Node: "/bin/sh", Bin: script, Home: dir}
	start := time.Now()
	_, err := Launch(context.Background(), cli, LaunchSpec{Profile: "p", Cwd: dir, ReadyTimeout: 300 * time.Millisecond, IdleTimeout: -1})
	if !errors.Is(err, ErrNotReady) {
		t.Fatalf("err = %v", err)
	}
	if d := time.Since(start); d > 4*time.Second {
		t.Fatalf("Launch took %v with a 300ms budget", d)
	}
	pid, _ := os.ReadFile(pidfile)
	if len(pid) > 0 && !gone(strings.TrimSpace(string(pid))) {
		t.Fatalf("child %s still running", pid)
	}
}

// gone reports whether pid has exited (absent, or a zombie awaiting reaping).
func gone(pid string) bool {
	for i := 0; i < 20; i++ {
		stat, err := os.ReadFile("/proc/" + pid + "/stat")
		if err != nil {
			return true
		}
		// state is the field after the parenthesised command name
		if f := strings.Fields(string(stat[strings.LastIndexByte(string(stat), ')')+1:])); len(f) > 0 && f[0] == "Z" {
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
	script := filepath.Join(dir, "fake-dsh.sh")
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
	cli := &dsh.CLI{Node: "/bin/sh", Bin: script, Home: dir}
	p, err := Launch(context.Background(), cli, LaunchSpec{Profile: "p", Cwd: dir, IdleTimeout: -1})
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
