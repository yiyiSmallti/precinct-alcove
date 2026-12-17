package main

import (
	"os"
	"strings"
	"testing"
)

func TestCLIAccountCommand(t *testing.T) {
	t.Setenv("ALCOVE_CODEX_TOKEN", "fixture-token")
	t.Setenv("ALCOVE_CODEX_PROGRAM", "unused")
	bin, _ := os.Executable()
	cmd, err := codexAccountCommand(bin, []string{"app-server", "--listen", "stdio://"})
	if err != nil {
		t.Fatal(err)
	}
	args, env := strings.Join(cmd.Args, " "), strings.Join(cmd.Env, "\n")
	if strings.Contains(args, "fixture-token") || !strings.Contains(args, "env_key=\"ALCOVE_CODEX_TOKEN\"") || !strings.Contains(env, "ALCOVE_CODEX_TOKEN=fixture-token") || strings.Contains(env, "ALCOVE_CODEX_PROGRAM=") {
		t.Fatal("account injection")
	}
	if _, err = codexAccountCommand("codex", []string{"app-server"}); err == nil {
		t.Fatal("accepted relative executable")
	}
}
