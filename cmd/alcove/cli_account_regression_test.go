package main

import (
	"os"
	"strings"
	"testing"
)

// Codex resumes a thread with the provider it was created on, so a saved
// account must use the same one as the machine login.
func TestCodexAccountKeepsBuiltInProvider(t *testing.T) {
	bin, _ := os.Executable()
	cmd, err := codexAccountCommand(bin, []string{"app-server", "--listen", "stdio://"})
	if err != nil {
		t.Fatal(err)
	}
	args := strings.Join(cmd.Args, " ")
	if !strings.Contains(args, `model_provider="openai"`) || strings.Contains(args, "model_providers.") ||
		!strings.Contains(args, `openai_base_url="https://chatgpt.com/backend-api/codex"`) ||
		strings.Contains(args, "shell_environment_policy") {
		t.Fatal("provider overrides", args)
	}
}
