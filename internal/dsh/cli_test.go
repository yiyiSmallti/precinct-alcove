//go:build !windows

package dsh

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// A descendant holding the output pipes must not stretch the timeout.
func TestRunTimeoutKillsTree(t *testing.T) {
	c := &CLI{Node: "/bin/sh", Bin: "-c", Timeout: 100 * time.Millisecond}
	start := time.Now()
	_, err := c.Run(context.Background(), "sleep 5 & sleep 5")
	if err == nil {
		t.Fatal("expected a timeout error")
	}
	if d := time.Since(start); d > 2*time.Second {
		t.Fatalf("Run took %v with a 100ms timeout", d)
	}
}

// The version is asked once per runtime and asked again when the runtime
// changes, also across restarts (a new CLI with an empty memory).
func TestVersionRemembered(t *testing.T) {
	dir := t.TempDir()
	pkg := filepath.Join(dir, "dsh")
	os.MkdirAll(filepath.Join(pkg, "lib"), 0o755)
	calls := filepath.Join(dir, "calls")
	bin := filepath.Join(pkg, "lib", "bin.js")
	os.WriteFile(bin, []byte(`echo x >> "$CALLS"; cat "$(dirname "$0")/../version"`+"\n"), 0o644)
	os.WriteFile(filepath.Join(pkg, "version"), []byte("1.0.0\n"), 0o644)
	os.WriteFile(filepath.Join(pkg, "package.json"), []byte(`{"version":"1.0.0"}`), 0o644)
	home := filepath.Join(dir, "home")
	newCLI := func() *CLI { return &CLI{Node: "/bin/sh", Bin: bin, Home: home, Env: []string{"CALLS=" + calls}} }
	asked := func() int { b, _ := os.ReadFile(calls); return strings.Count(string(b), "x") }
	ctx := context.Background()
	for i, want := range []struct {
		version string
		asked   int
	}{{"1.0.0", 1}, {"1.0.0", 1}} {
		if v, err := newCLI().Version(ctx); err != nil || v != want.version || asked() != want.asked {
			t.Fatalf("call %d: %q, %v, asked %d times", i, v, err, asked())
		}
	}
	versionMemo.Clear() // a restart: only the file in Home remains
	if v, err := newCLI().Version(ctx); err != nil || v != "1.0.0" || asked() != 1 {
		t.Fatalf("after restart: %q, %v, asked %d times", v, err, asked())
	}
	// An update of dsh changes its package.json.
	os.WriteFile(filepath.Join(pkg, "version"), []byte("1.1.0\n"), 0o644)
	os.WriteFile(filepath.Join(pkg, "package.json"), []byte(`{"version":"1.1.0"}`), 0o644)
	if v, err := newCLI().Version(ctx); err != nil || v != "1.1.0" || asked() != 2 {
		t.Fatalf("after update: %q, %v, asked %d times", v, err, asked())
	}
	// Without dsh's package.json nothing is remembered.
	os.Remove(filepath.Join(pkg, "package.json"))
	for i := 3; i <= 4; i++ {
		if v, err := newCLI().Version(ctx); err != nil || v != "1.1.0" || asked() != i {
			t.Fatalf("no package.json: %q, %v, asked %d times", v, err, asked())
		}
	}
}
