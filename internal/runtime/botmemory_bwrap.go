package runtime

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
)

func linuxBotCommand(spec LaunchSpec) (*exec.Cmd, error) {
	bwrap, err := exec.LookPath("bwrap")
	if err != nil {
		return nil, errors.New("这台设备需要 bubblewrap 才能为该运行时隔离 bot 记忆，也可以使用内置 Index")
	}
	command, err := exec.LookPath(spec.Command)
	if err != nil {
		return nil, err
	}
	rootMode := "--bind"
	if codexWorkspaceSandbox(spec) {
		rootMode = "--ro-bind"
	}
	args := []string{"--unshare-user", "--unshare-pid", "--unshare-ipc", "--disable-userns", "--die-with-parent", "--cap-drop", "ALL", rootMode, "/", "/", "--dev", "/dev", "--proc", "/proc"}
	for _, dir := range []string{os.TempDir(), "/tmp"} {
		if real, err := filepath.EvalSymlinks(dir); err == nil {
			args = append(args, "--bind", real, real)
		}
	}
	if spec.DataDir != "" {
		dataDir, err := filepath.EvalSymlinks(spec.DataDir)
		if err != nil {
			return nil, err
		}
		args = append(args, "--ro-bind", dataDir, dataDir)
	}

	for _, dir := range runtimeWritableDirs(spec) {
		if !filepath.IsAbs(dir) || filepath.Dir(dir) == dir {
			continue
		}
		if real, err := filepath.EvalSymlinks(dir); err == nil {
			if real == os.TempDir() || real == "/tmp" {
				continue
			}
			args = append(args, "--bind", real, real)
		}
	}

	memory := spec.BotMemory
	var roots []string
	for _, dir := range memory.Roots {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return nil, err
		}
		root, err := filepath.EvalSymlinks(dir)
		if err != nil {
			return nil, err
		}
		roots = append(roots, root)
	}
	var own string
	if memory.Own != "" {
		own, err = filepath.EvalSymlinks(memory.Own)
		if err != nil {
			return nil, err
		}
	}
	for _, root := range roots {
		if root == own {
			args = append(args, "--bind", own, own)
			continue
		}
		covered := false
		for _, parent := range roots {
			if memoryChild(parent, root) && !(parent == own || memoryChild(parent, own) && memoryChild(own, root)) {
				covered = true
				break
			}
		}
		if covered {
			continue
		}
		if memory.Shared {
			mounts, err := sharedMemoryMounts(root, own, roots)
			if err != nil {
				return nil, err
			}
			args = append(args, mounts...)
		} else {
			args = append(args, "--tmpfs", root)
			if memoryChild(root, own) {
				args = append(args, "--bind", own, own)
			}
			args = append(args, "--remount-ro", root)
		}
	}
	args = append(args, "--", command)
	return exec.Command(bwrap, append(args, spec.Args...)...), nil
}

func sharedMemoryMounts(dir, own string, roots []string) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	args := []string{"--tmpfs", dir}
	group := filepath.Base(dir) == "bots" || filepath.Base(dir) == ".drafts"
	for _, entry := range entries {
		if entry.Name() == ".engine" || entry.Type()&os.ModeSymlink != 0 {
			continue
		}
		path := filepath.Join(dir, entry.Name())
		switch {
		case path == own:
			args = append(args, "--bind", path, path)
		case entry.IsDir() && (group || slices.Contains(roots, path) || memoryChild(path, own)):
			mounts, err := sharedMemoryMounts(path, own, roots)
			if err != nil {
				return nil, err
			}
			args = append(args, mounts...)
		case entry.IsDir() || entry.Type().IsRegular():
			args = append(args, "--ro-bind-try", path, path)
		}
	}
	return append(args, "--remount-ro", dir), nil
}
