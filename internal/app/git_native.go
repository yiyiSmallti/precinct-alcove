package app

import (
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

const (
	gitNativeBin   = "ALCOVE_GIT_NATIVE_BIN"
	gitNativeKind  = "ALCOVE_GIT_NATIVE_KIND"
	gitNativeModel = "ALCOVE_GIT_NATIVE_MODEL"
)

var nativeModelID = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_./:@+\[\]-]{0,199}$`)

// The two native adapters ignore initialize.model. They launch the CLI at
// PRECINCT_RUNTIME_BIN, so use a one-process argument shim, preserving their
// permission, session, sandbox and stdio arguments. No config files change.
func gitNativeLaunch(rc runtimeCmd, env []string) ([]string, error) {
	if rc.botModel == nil {
		return nil, nil
	}
	if rc.kind != "codex-native" && rc.kind != "claude-code-native" {
		return nil, errors.New("该本机执行者不支持指定模型")
	}
	bin := envValue(env, "PRECINCT_RUNTIME_BIN")
	if !filepath.IsAbs(bin) {
		return nil, errors.New("本机执行者没有提供 CLI 路径")
	}
	self, err := os.Executable()
	if err != nil {
		return nil, err
	}
	if canonicalSelf, err := filepath.EvalSymlinks(bin); err == nil && canonicalSelf == self {
		return nil, errors.New("本机 CLI 路径无效")
	}
	return []string{"PRECINCT_RUNTIME_BIN=" + self, gitNativeBin + "=" + bin, gitNativeKind + "=" + rc.kind, gitNativeModel + "=" + rc.botModel.Model}, nil
}

func gitCLIArgs(kind, model string, args []string) ([]string, error) {
	if len(args) == 0 || !nativeModelID.MatchString(model) {
		return nil, errors.New("请填写有效的本机模型 ID")
	}
	switch {
	case kind == "codex-native" && args[0] == "app-server":
		return append(args, "-c", `model="`+model+`"`), nil
	case kind == "claude-code-native" && args[0] == "-p":
		return append(args, "--model", model), nil
	}
	return nil, errors.New("无法识别本机执行者的启动参数")
}

// RunGitNativeCLI is only entered by an adapter launching the CLI. Strip
// the dispatch variables before the CLI can launch any child processes.
func RunGitNativeCLI() (bool, error) {
	bin := os.Getenv(gitNativeBin)
	if bin == "" {
		return false, nil
	}
	args, err := gitCLIArgs(os.Getenv(gitNativeKind), os.Getenv(gitNativeModel), os.Args[1:])
	if err != nil {
		return true, err
	}
	if !filepath.IsAbs(bin) {
		return true, errors.New("本机 CLI 路径无效")
	}
	env := withoutEnv(os.Environ(), gitNativeBin, gitNativeKind, gitNativeModel, "PRECINCT_RUNTIME_BIN")
	return true, execGitCLI(bin, args, append(env, "PRECINCT_RUNTIME_BIN="+bin))
}

// npm launchers on Windows are batch files. As in the adapter, invoke
// their JS entry point via Node so no shell reparses the CLI's arguments.
func gitNodeEntry(bin string, data []byte) (string, error) {
	match := regexp.MustCompile(`(?i)"([^"]+\.[cm]?js)"\s+%\*`).FindSubmatch(data)
	if len(match) < 2 {
		return "", errors.New("无法解析本机 CLI 的 npm 启动脚本")
	}
	path := strings.ReplaceAll(string(match[1]), "\\", "/")
	path = regexp.MustCompile(`(?i)^%~?dp0%?/?`).ReplaceAllString(path, "")
	if filepath.IsAbs(path) {
		return filepath.Clean(path), nil
	}
	return filepath.Join(filepath.Dir(bin), filepath.FromSlash(path)), nil
}
