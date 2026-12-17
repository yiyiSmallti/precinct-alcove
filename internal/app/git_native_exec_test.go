//go:build !windows

package app

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/permission"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/tasks"
	alrt "github.com/yiyiSmallti/precinct-alcove/internal/runtime"
)

// Stand in for the adapter's child and exec a local CLI recording argv.
func TestGitNativeCLIChild(t *testing.T) {
	if os.Getenv("TEST_GIT_NATIVE_CHILD") != "1" {
		return
	}
	os.Args = append(os.Args[:1], os.Getenv("TEST_GIT_FIRST"), "preserved")
	handled, err := RunGitNativeCLI()
	t.Fatalf("exec returned: %t %v", handled, err)
}

func TestGitNativeRuntimeLaunch(t *testing.T) {
	a, err := New(Config{DataDir: t.TempDir(), Secrets: &memSecrets{m: map[string][]byte{}}, MeshListenAddr: "-"})
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	if err := a.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	ws, err := a.Workspaces.Create("native", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cli := filepath.Join(t.TempDir(), "fake cli")
	if err := os.WriteFile(cli, []byte("#!/bin/sh\ntest -z \"$ALCOVE_GIT_NATIVE_BIN\" || exit 17\nprintf '%s\\n' \"$@\"\n"), 0700); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ kind, first, want string }{
		{"codex-native", "app-server", "-c\nmodel=\"action-id\""},
		{"claude-code-native", "-p", "--model\naction-id"},
	} {
		if err := a.Runtimes.RegisterProvider(alrt.ProviderSpec{
			Kind: tc.kind, Command: exe, Mode: "native", ReadOnly: true,
			Args: []string{"-test.run=^$"}, Env: []string{"ALCOVE_PROP_FAKE_RUNTIME=1", "PRECINCT_RUNTIME_BIN=" + cli},
		}); err != nil {
			t.Fatal(err)
		}
		task := &tasks.Task{ID: "chat-git-test", Runtime: tc.kind, GitAction: "commitMessage", GitModel: "action-id", Permission: permission.ReadOnly}
		p, err := a.OpenTaskRuntime(t.Context(), ws.ID, task)
		if err != nil {
			t.Fatal(err)
		}
		cmd := exec.Command(envValue(p.Spec.HostEnv, "PRECINCT_RUNTIME_BIN"), "-test.run=^TestGitNativeCLIChild$")
		cmd.Env = append(os.Environ(), p.Spec.HostEnv...)
		cmd.Env = append(cmd.Env, "TEST_GIT_NATIVE_CHILD=1", "TEST_GIT_FIRST="+tc.first)
		out, err := cmd.CombinedOutput()
		if err != nil || strings.TrimSpace(string(out)) != tc.first+"\npreserved\n"+tc.want {
			t.Fatalf("CLI args: %q %v", out, err)
		}
		task.GitAction, task.GitModel = "", ""
		normal, err := a.OpenTaskRuntime(t.Context(), ws.ID, task)
		if err != nil || normal == p || envValue(normal.Spec.HostEnv, gitNativeModel) != "" {
			t.Fatalf("model leaked to next task: %v", err)
		}
	}
}
