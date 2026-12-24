package runtime

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	goruntime "runtime"
	"slices"
	"strings"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/permission"
	"github.com/yiyiSmallti/precinct-alcove/internal/sandbox"
)

type BotMemoryPolicy struct {
	// TaskHome is private to one isolated project. Nonempty requires the
	// entire Index process, including its children, to run in an OS sandbox.
	TaskHome string
	Roots    []string
	Own      string
	Shared   bool
	// Sealed are folders a brain never reads whatever Shared says (Alcove's
	// data folder), Reads the folders inside them it still reads but never
	// writes (its plugins' packages and skills). Index enforces both; they
	// are set only for an Index brain.
	Sealed []string
	Reads  []string
}

func (memory BotMemoryPolicy) Enabled() bool {
	return len(memory.Roots) != 0
}

func (memory BotMemoryPolicy) equal(other BotMemoryPolicy) bool {
	return memory.TaskHome == other.TaskHome && memory.Own == other.Own && memory.Shared == other.Shared && slices.Equal(memory.Roots, other.Roots) &&
		slices.Equal(memory.Sealed, other.Sealed) && slices.Equal(memory.Reads, other.Reads)
}

const (
	memoryDenyEnv = "ALCOVE_DENY_DIRS"
	memoryReadEnv = "ALCOVE_READONLY_DIRS"
	memoryOwnEnv  = "ALCOVE_BOT_MEMORY_HOME"
	memoryOSEnv   = "ALCOVE_BOT_MEMORY_SANDBOX"
	sealedEnv     = "ALCOVE_SEALED_DIRS"
	readDirsEnv   = "ALCOVE_READ_DIRS"
)

func botMemoryEnv(key string) bool {
	return strings.EqualFold(key, memoryDenyEnv) || strings.EqualFold(key, memoryReadEnv) ||
		strings.EqualFold(key, memoryOwnEnv) || strings.EqualFold(key, memoryOSEnv) ||
		strings.EqualFold(key, sealedEnv) || strings.EqualFold(key, readDirsEnv)
}

func (memory BotMemoryPolicy) env() []string {
	key := memoryDenyEnv
	if memory.Shared {
		key = memoryReadEnv
	}
	list := func(dirs []string) string { return strings.Join(dirs, string(os.PathListSeparator)) }
	env := []string{key + "=" + list(memory.Roots), memoryOwnEnv + "=" + memory.Own}
	if len(memory.Sealed) > 0 {
		env = append(env, sealedEnv+"="+list(memory.Sealed), readDirsEnv+"="+list(memory.Reads))
	}
	return env
}

func runtimeCommand(spec LaunchSpec) (*exec.Cmd, error) {
	memory := spec.BotMemory
	if memory.TaskHome != "" {
		if spec.Kind != KindIndex || len(spec.Args) == 0 || spec.Cwd != memory.Own || spec.Dir != "" || spec.Worktree != "" {
			return nil, errors.New("隔离任务启动参数无效")
		}
		command, err := exec.LookPath(spec.Command)
		if err != nil {
			return nil, err
		}
		command, err = filepath.EvalSymlinks(command)
		if err != nil {
			return nil, err
		}
		t := sandbox.Task{Executable: command, Args: spec.Args, Dir: memory.Own, Home: memory.TaskHome}
		if spec.Bridge != nil {
			t.Bridge = spec.Bridge.Endpoint()
		}
		t.Reads = append(slices.Clone(memory.Reads), filepath.Dir(spec.Args[0]))
		if spec.RuntimeModules != "" {
			t.Reads = append(t.Reads, spec.RuntimeModules)
		}
		return t.Command()
	}
	if !memory.Enabled() || spec.Kind == KindIndex {
		return exec.Command(spec.Command, spec.Args...), nil
	}
	switch goruntime.GOOS {
	case "linux":
		return linuxBotCommand(spec)
	case "darwin":
		return darwinBotCommand(spec)
	default:
		return nil, errors.New("这台设备无法为该运行时强制隔离 bot 记忆，请使用内置 Index")
	}
}

func codexWorkspaceSandbox(spec LaunchSpec) bool {
	return (spec.Kind == "codex" || spec.Kind == "codex-native") && !spec.ReadOnly && permission.Norm(spec.Permission) == permission.Workspace
}

func darwinBotCommand(spec LaunchSpec) (*exec.Cmd, error) {
	memory := spec.BotMemory
	command, err := exec.LookPath(spec.Command)
	if err != nil {
		return nil, err
	}
	profile := "(version 1) (allow default) (deny file-link)"
	if codexWorkspaceSandbox(spec) {
		profile += workspaceWriteRules(spec)
	}
	for _, root := range memory.Roots {
		profile += memoryFileRules(root, memory.Shared)
	}
	if memory.Own != "" {
		profile += " (allow file-read* file-write* " + memorySubpaths(memory.Own) + ")"
		for _, root := range memory.Roots {
			if memoryChild(memory.Own, root) {
				profile += memoryFileRules(root, memory.Shared)
			}
		}
	}
	protectedDirs := make(map[string]bool)
	for _, root := range memory.Roots {
		for _, dir := range memoryPaths(root) {
			for filepath.Dir(dir) != dir && !protectedDirs[dir] {
				protectedDirs[dir] = true
				profile += " (deny file-write-unlink (literal " + memoryQuote(dir) + "))"
				dir = filepath.Dir(dir)
			}
		}
	}
	args := append([]string{"-p", profile, "--", command}, spec.Args...)
	return exec.Command("/usr/bin/sandbox-exec", args...), nil
}

func memoryFileRules(root string, shared bool) string {
	filters := memorySubpaths(root)
	if !shared {
		return " (deny file-read* file-write* " + filters + ")"
	}
	return " (deny file-write* " + filters + ")" +
		` (deny file-read* (require-all (require-any ` + filters + `) (regex #"/[.][eE][nN][gG][iI][nN][eE](/|$)")))`
}

func memoryChild(parent, child string) bool {
	if parent == "" || child == "" {
		return false
	}
	rel, err := filepath.Rel(parent, child)
	return err == nil && rel != "." && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func runtimeWritableDirs(spec LaunchSpec) []string {
	dir := spec.Dir
	if dir == "" {
		dir = spec.Cwd
	}
	writable := []string{dir, os.TempDir(), "/private/tmp"}
	for _, kv := range spec.Env {
		key, value, _ := strings.Cut(kv, "=")
		switch key {
		case "PRECINCT_RUNTIME_STATE":
			if spec.Mode != "native" {
				writable = append(writable, value)
			}
		case "ALCOVE_WORKTREE_GIT_WRITABLE":
			writable = append(writable, filepath.SplitList(value)...)
		}
	}
	if spec.Mode == "native" {
		home := os.Getenv("CODEX_HOME")
		if home == "" {
			if userHome, err := os.UserHomeDir(); err == nil {
				home = filepath.Join(userHome, ".codex")
			}
		}
		writable = append(writable, home)
	}
	return writable
}

func workspaceWriteRules(spec LaunchSpec) string {
	filters := []string{`(literal "/dev/null")`, `(literal "/dev/tty")`, `(literal "/dev/ptmx")`, `(regex #"^/dev/ttys[0-9]+$")`}
	for _, dir := range runtimeWritableDirs(spec) {
		if filepath.IsAbs(dir) && filepath.Dir(dir) != dir {
			filters = append(filters, memorySubpaths(dir))
		}
	}
	return " (deny file-write*) (allow file-write* " + strings.Join(filters, " ") + ")"
}

func memorySubpaths(dir string) string {
	var filters []string
	for _, resolved := range memoryPaths(dir) {
		filters = append(filters, "(subpath "+memoryQuote(resolved)+")")
	}
	return strings.Join(filters, " ")
}

func memoryQuote(path string) string {
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(path) + `"`
}

func memoryPaths(dir string) []string {
	dir = filepath.Clean(dir)
	for parent := dir; ; parent = filepath.Dir(parent) {
		if real, err := filepath.EvalSymlinks(parent); err == nil {
			rel, _ := filepath.Rel(parent, dir)
			if canonical := filepath.Join(real, rel); canonical != dir {
				return []string{dir, canonical}
			}
			break
		}
		if filepath.Dir(parent) == parent {
			break
		}
	}
	return []string{dir}
}
