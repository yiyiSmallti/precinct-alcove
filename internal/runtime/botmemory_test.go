package runtime

import (
	"os"
	"os/exec"
	"path/filepath"
	goruntime "runtime"
	"slices"
	"testing"
)

func TestBotMemoryEnvIsHostOwned(t *testing.T) {
	root := t.TempDir()
	t.Setenv(memoryDenyEnv, "inherited")
	t.Setenv(memoryReadEnv, "inherited")
	spec := LaunchSpec{
		Kind:      KindIndex,
		Env:       []string{memoryOwnEnv + "=plugin"},
		HostEnv:   []string{memoryOSEnv + "=plugin"},
		BotMemory: BotMemoryPolicy{Roots: []string{root}, Shared: true},
	}
	env := launchEnv(spec)
	if !slices.Contains(env, memoryReadEnv+"="+root) || !slices.Contains(env, memoryOwnEnv+"=") ||
		slices.Contains(env, memoryDenyEnv+"=inherited") || slices.Contains(env, memoryOwnEnv+"=plugin") || slices.Contains(env, memoryOSEnv+"=plugin") {
		t.Fatal("launch environment did not preserve host memory policy")
	}
}

func TestBotMemoryConfinesExecutor(t *testing.T) {
	if goruntime.GOOS == "linux" {
		if _, err := exec.LookPath("bwrap"); err != nil {
			t.Skip("bubblewrap unavailable")
		}
	}
	root := t.TempDir()
	memory := filepath.Join(root, "bot")
	workspace := filepath.Join(root, "work")
	for _, dir := range []string{memory, workspace} {
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	note := filepath.Join(memory, "note.txt")
	if err := os.WriteFile(note, []byte("a bot note"), 0o600); err != nil {
		t.Fatal(err)
	}
	engine := filepath.Join(memory, ".engine")
	if err := os.Mkdir(engine, 0o700); err != nil {
		t.Fatal(err)
	}
	descriptor := filepath.Join(engine, "mcp.json")
	if err := os.WriteFile(descriptor, []byte("private tool credentials"), 0o600); err != nil {
		t.Fatal(err)
	}
	spec := LaunchSpec{Kind: "claude-code", Command: "/bin/cat", Args: []string{note}, Cwd: workspace,
		BotMemory: BotMemoryPolicy{Roots: []string{memory}}}
	command, err := runtimeCommand(spec)
	if goruntime.GOOS != "darwin" && goruntime.GOOS != "linux" {
		if err == nil {
			t.Fatal("started a bot executor without a memory sandbox")
		}
		return
	}
	if err != nil {
		t.Fatal(err)
	}
	if out, err := command.CombinedOutput(); err == nil {
		t.Fatalf("isolated executor read the note: %q", out)
	}
	spec.BotMemory.Shared = true
	command, err = runtimeCommand(spec)
	if err != nil {
		t.Fatal(err)
	}
	if out, err := command.CombinedOutput(); err != nil || string(out) != "a bot note" {
		t.Fatalf("shared read: %q, %v", out, err)
	}
	spec.Args = []string{descriptor}
	command, err = runtimeCommand(spec)
	if err != nil {
		t.Fatal(err)
	}
	if out, err := command.CombinedOutput(); err == nil {
		t.Fatalf("shared executor read private tool credentials: %q", out)
	}
	spec.Command, spec.Args = "/usr/bin/touch", []string{filepath.Join(memory, "new.txt")}
	command, err = runtimeCommand(spec)
	if err != nil {
		t.Fatal(err)
	}
	if out, err := command.CombinedOutput(); err == nil {
		t.Fatalf("shared executor wrote into bot memory: %q", out)
	}
	spec.Args = []string{filepath.Join(workspace, "new.txt")}
	command, err = runtimeCommand(spec)
	if err != nil {
		t.Fatal(err)
	}
	if out, err := command.CombinedOutput(); err != nil {
		t.Fatalf("workspace write: %q, %v", out, err)
	}
}
