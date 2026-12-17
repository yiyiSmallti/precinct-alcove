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

// The native adapter starts PRECINCT_RUNTIME_BIN app-server. The selected
// account is handed over by codexAccountSession, so neither the token nor a
// private provider appears in argv, config.toml, auth.json or the child's
// environment. Codex stores the provider in every thread and resumes with it:
// staying on the built-in one lets a thread move between the machine login
// and saved accounts.
func codexAccountCommand(bin string, args []string) (*exec.Cmd, error) {
	if !filepath.IsAbs(bin) || len(args) == 0 || args[0] != "app-server" {
		return nil, errors.New("无效的 Codex 启动参数")
	}
	args = append(args,
		"-c", `model_provider="openai"`,
		// A relay configured for API keys must not receive the account token.
		"-c", `openai_base_url="https://chatgpt.com/backend-api/codex"`)
	// A Git action can select a native model at the same time as a saved
	// account. Keep that model when this account wrapper runs instead of the
	// native-model wrapper.
	if os.Getenv("ALCOVE_GIT_NATIVE_KIND") == "codex-native" {
		if model := os.Getenv("ALCOVE_GIT_NATIVE_MODEL"); model != "" {
			if !regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_./:@+\[\]-]{0,199}$`).MatchString(model) {
				return nil, errors.New("本机模型 ID 无效")
			}
			args = append(args, "-c", `model="`+model+`"`)
		}
	}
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
	cmd.Stderr = os.Stderr
	for _, kv := range os.Environ() {
		k, _, _ := strings.Cut(kv, "=")
		switch strings.ToUpper(k) {
		case "ALCOVE_CODEX_PROGRAM", "ALCOVE_CODEX_ACCOUNT", "ALCOVE_CODEX_TOKEN", "PRECINCT_RUNTIME_BIN", "CODEX_ACCESS_TOKEN", "CODEX_API_KEY", "OPENAI_API_KEY", "OPENAI_BASE_URL",
			"ALCOVE_GIT_NATIVE_BIN", "ALCOVE_GIT_NATIVE_KIND", "ALCOVE_GIT_NATIVE_MODEL":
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
		err = runCodexAccountServer(cmd, os.Stdin, os.Stdout, os.Getenv("ALCOVE_CODEX_ACCOUNT"), os.Getenv("ALCOVE_CODEX_TOKEN"))
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "无法运行所选账号的 Codex 服务：", err)
		os.Exit(1)
	}
	return true
}
