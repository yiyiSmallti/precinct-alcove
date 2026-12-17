package main

import (
	"os"
	"strings"
	"testing"
)

func TestCodexAccountShellEnvironmentPolicy(t *testing.T) {
	t.Setenv("ALCOVE_CODEX_TOKEN", "fixture-token")
	bin, _ := os.Executable()
	cmd, err := codexAccountCommand(bin, []string{"app-server", "--listen", "stdio://"})
	if err != nil {
		t.Fatal(err)
	}
	args := strings.Join(cmd.Args, " ")
	if !strings.Contains(args, `shell_environment_policy.exclude=[`) ||
		!strings.Contains(args, `"ALCOVE_CODEX_TOKEN"`) ||
		!strings.Contains(args, `"ALCOVE_CODEX_ACCOUNT"`) ||
		!strings.Contains(args, `model_provider="alcove_subscription"`) {
		t.Fatal("token environment policy missing", args)
	}
}
