//go:build windows

package ports

import (
	"os"
	"os/exec"
	"testing"
	"time"
)

// TestWindowsProcessContext reads another process: one started in a folder
// with a session in its environment.
func TestWindowsProcessContext(t *testing.T) {
	if os.Getenv("ALCOVE_PORTS_SLEEP") != "" {
		time.Sleep(time.Minute)
		return
	}
	dir := t.TempDir()
	cmd := exec.Command(os.Args[0], "-test.run=^TestWindowsProcessContext$")
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "ALCOVE_PORTS_SLEEP=1", sessionEnv+"=term-1234")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { cmd.Process.Kill(); cmd.Wait() }()
	var cwd, session string
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		if cwd, session = windowsProcessContext(cmd.Process.Pid); cwd != "" && session != "" {
			break
		}
	}
	if normalizeComparablePath(cwd) != normalizeComparablePath(dir) || session != "term-1234" {
		t.Fatalf("cwd %q (want %q), session %q", cwd, dir, session)
	}
}
