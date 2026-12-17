package computeruse

import (
	"bufio"
	"context"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

func TestComputerHelperCleansUpOnCancel(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	cmd := exec.CommandContext(ctx, "/bin/sh", "-c", `trap 'echo up; exit 0' TERM; echo down; while :; do /bin/sleep 0.05; done`)
	stopGracefully(cmd)
	if cmd.WaitDelay <= 0 || cmd.WaitDelay > 5*time.Second {
		t.Fatal("helper could outlive cancellation")
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	lines := bufio.NewScanner(out)
	if !lines.Scan() || lines.Text() != "down" {
		t.Fatal(lines.Text(), lines.Err())
	}
	cancel()
	if !lines.Scan() || lines.Text() != "up" {
		t.Fatal("helper was killed before cleanup")
	}
	_ = cmd.Wait()
}

// Runs the helper's own checks. They never query the desktop or post events.
func TestComputerSwiftHelper(t *testing.T) {
	if testing.Short() {
		t.Skip("compiles Swift")
	}
	swiftc, err := exec.LookPath("swiftc")
	if err != nil {
		t.Skip("swiftc absent")
	}
	src := filepath.Join("..", "..", "..", "macos-helper", "alcove-computer-helper")
	bin := filepath.Join(t.TempDir(), "check")
	arch := map[string]string{"amd64": "x86_64", "arm64": "arm64"}[runtime.GOARCH]
	// The same deployment target as installer/stage-runtime.sh.
	args := []string{"-target", arch + "-apple-macos13.0", "-D", "COMPUTER_INPUT_TEST", "-o", bin}
	for _, name := range []string{"main.swift", "WindowInput.swift", "WindowInputTests.swift"} {
		args = append(args, filepath.Join(src, name))
	}
	if out, err := exec.CommandContext(t.Context(), swiftc, args...).CombinedOutput(); err != nil {
		t.Fatalf("compile: %v\n%s", err, out)
	}
	if out, err := exec.CommandContext(t.Context(), bin).CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
}
