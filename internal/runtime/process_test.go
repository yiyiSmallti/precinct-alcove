//go:build !windows

package runtime

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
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
