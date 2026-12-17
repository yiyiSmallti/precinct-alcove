package main

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
)

// The native adapter starts PRECINCT_RUNTIME_BIN app-server. Keep its
// protocol and standard streams intact, adding only process-local -c
// overrides. Never put the token in argv, config.toml or auth.json.
func codexAccountCommand(bin string, args []string) (*exec.Cmd, error) {
	if !filepath.IsAbs(bin) || len(args) == 0 || args[0] != "app-server" {
		return nil, errors.New("无效的 Codex 启动参数")
	}
	args = append(args,
		"-c", `model_provider="alcove_subscription"`,
		"-c", `model_providers.alcove_subscription={name="Alcove",base_url="https://chatgpt.com/backend-api/codex",env_key="ALCOVE_CODEX_TOKEN",wire_api="responses",env_http_headers={"ChatGPT-Account-Id"="ALCOVE_CODEX_ACCOUNT"}}`,
		"-c", `shell_environment_policy.exclude=["*API_KEY*","*SECRET*","*TOKEN*","ALCOVE_CODEX_TOKEN","ALCOVE_CODEX_ACCOUNT"]`)
	// Npm's Windows command shim points to a JS entry point. Invoke Node
	// directly so no command processor interprets CLI arguments.
	if ext := strings.ToLower(filepath.Ext(bin)); ext == ".cmd" || ext == ".bat" {
		b, err := os.ReadFile(bin)
		if err != nil {
			return nil, err
		}
		m := regexp.MustCompile(`(?i)"%~?dp0%?[\\/]([^"]+\.[cm]?js)"\s+%\*`).FindSubmatch(b)
		if m == nil {
			return nil, errors.New("找不到 Codex 脚本")
		}
		args = append([]string{filepath.Join(filepath.Dir(bin), string(m[1]))}, args...)
		bin = os.Getenv("ALCOVE_NODE")
		if !filepath.IsAbs(bin) {
			return nil, errors.New("找不到 Node")
		}
	}
	cmd := exec.Command(bin, args...)
	hideConsoleWindow(cmd)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	for _, kv := range os.Environ() {
		k, _, _ := strings.Cut(kv, "=")
		switch strings.ToUpper(k) {
		case "ALCOVE_CODEX_PROGRAM", "PRECINCT_RUNTIME_BIN", "CODEX_ACCESS_TOKEN", "CODEX_API_KEY", "OPENAI_API_KEY", "OPENAI_BASE_URL":
		default:
			cmd.Env = append(cmd.Env, kv)
		}
	}
	return cmd, nil
}

func runCodexAccount() bool {
	bin := os.Getenv("ALCOVE_CODEX_PROGRAM")
	if bin == "" || len(os.Args) < 2 || os.Args[1] != "app-server" {
		return false
	}
	cmd, err := codexAccountCommand(bin, os.Args[1:])
	if err == nil {
		err = cmd.Run()
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "无法运行所选账号的 Codex 服务")
		os.Exit(1)
	}
	return true
}
