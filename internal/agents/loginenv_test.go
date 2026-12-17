package agents

import (
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"testing"
)

func TestLoginEnv(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("programs get the user's variables there")
	}
	// A shell whose profile prints a banner and exports a value of two lines.
	sh := filepath.Join(t.TempDir(), "mysh")
	if err := os.WriteFile(sh, []byte("#!/bin/sh\necho 欢迎\nexport CHAT_TWO='a\nb=c'\nfor last; do :; done\nexec /bin/sh -c \"$last\"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SHELL", sh)
	env, err := LoginEnv(t.Context())
	if err != nil || !slices.Contains(env, "CHAT_TWO=a\nb=c") {
		t.Fatalf("%v %q", err, env)
	}
	if _, err := parseLoginEnv([]byte("欢迎"), "X"); err == nil {
		t.Fatal("no answer read as an empty environment")
	}
}
