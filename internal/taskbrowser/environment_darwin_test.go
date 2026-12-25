package taskbrowser

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestPrivateBrowserKeychains(t *testing.T) {
	parent := t.TempDir()
	t.Setenv("HOME", parent)
	t.Setenv("CFFIXED_USER_HOME", parent)
	for _, name := range []string{"task one", "task two"} {
		home := filepath.Join(t.TempDir(), name)
		must(t, os.Mkdir(home, 0700))
		env, err := workerEnvironment(t.Context(), home)
		must(t, err)
		path, err := filepath.EvalSymlinks(filepath.Join(home, "Library", "Keychains", "login.keychain-db"))
		must(t, err)
		for _, op := range []string{"default-keychain", "list-keychains"} {
			cmd := exec.CommandContext(t.Context(), "/usr/bin/security", op, "-d", "user")
			cmd.Env, cmd.Dir = env, home
			out, err := cmd.Output()
			must(t, err)
			if strings.TrimSpace(string(out)) != `"`+path+`"` {
				t.Fatalf("%s did not resolve exclusively to the worker keychain", op)
			}
		}
		if _, err := workerEnvironment(t.Context(), home); err == nil {
			t.Fatal("reused an existing keychain")
		}
	}
	if _, err := os.Stat(filepath.Join(parent, "Library")); !os.IsNotExist(err) {
		t.Fatal("worker modified parent home", err)
	}
}

func TestKeychainSetupFailure(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("TMPDIR", tmp)
	b, err := Open(t.TempDir(), "/usr/bin/false", t.TempDir())
	must(t, err)
	defer b.Close()
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if w, err := b.start(ctx); w != nil || err == nil {
		t.Fatal("started browser after failed keychain setup")
	}
	entries, err := os.ReadDir(tmp)
	must(t, err)
	if len(entries) != 0 {
		t.Fatal("left a temporary profile after failure")
	}
}
