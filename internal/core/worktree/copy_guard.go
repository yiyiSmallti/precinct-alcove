package worktree

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

func envFile(rel string) bool {
	name := strings.ToLower(filepath.Base(rel))
	return name == ".env" || strings.HasPrefix(name, ".env.")
}

// Use the index too: a tracked file outside the sparse cone may be absent
// on disk but must never be overlaid with a private file from the source.
func ignoredPaths(dir string, paths []string) (map[string]bool, error) {
	cmd := exec.Command("git", gitArgs(checkIgnore)...)
	cmd.Dir = dir
	return runCheckIgnore(cmd, paths)
}

var checkIgnore = []string{"check-ignore", "-z", "--stdin"}

func runCheckIgnore(cmd *exec.Cmd, paths []string) (map[string]bool, error) {
	ignored := make(map[string]bool)
	if len(paths) == 0 {
		return ignored, nil
	}
	cmd.Stdin = strings.NewReader(strings.Join(paths, "\x00") + "\x00")
	out, err := cmd.Output()
	var exit *exec.ExitError
	if err != nil && (!errors.As(err, &exit) || exit.ExitCode() != 1) {
		return nil, fmt.Errorf("无法核实副本忽略规则：%w", err)
	}
	for _, path := range bytes.Split(out, []byte{0}) {
		if len(path) != 0 {
			ignored[string(path)] = true
		}
	}
	return ignored, nil
}

// Recheck before staging and before committing: setup, the agent or a
// manual edit can change ignore rules or stage an ignored path explicitly.
func (info *Info) checkPrivateCopies(root string) error {
	if len(info.PrivateCopies) == 0 {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	cmd, err := checkedGitCommand(ctx, info, root, checkIgnore)
	if err != nil {
		return err
	}
	ignored, err := runCheckIgnore(cmd, info.PrivateCopies)
	if err != nil {
		return err
	}
	for _, path := range info.PrivateCopies {
		if !ignored[path] {
			return fmt.Errorf("副本不再忽略本地文件 %s，已停止合并，请检查忽略规则和暂存区", path)
		}
	}
	return nil
}

// Older task records have no copy manifest. Before add -A, check newly
// introduced paths against the original workspace too. A source file that
// Git hides locally should not become a new tracked file via a task merge.
func (info *Info) checkLocalFiles(root string) error {
	var candidates []string
	for _, args := range [][]string{
		{"ls-files", "--others", "--exclude-standard", "-z"},
		{"diff", "--cached", "--name-only", "--no-renames", "--diff-filter=A", "-z"},
	} {
		out, err := worktreeGit(info, root, args...)
		if err != nil {
			return err
		}
		for _, rel := range strings.Split(out, "\x00") {
			if rel == "" || !safePath(root, rel) {
				continue
			}
			if st, err := os.Lstat(filepath.Join(root, rel)); err == nil && st.Mode().IsRegular() {
				candidates = append(candidates, rel)
			}
		}
	}
	ignored, err := ignoredPaths(root, candidates)
	if err != nil {
		return err
	}
	for _, rel := range candidates {
		if ignored[rel] {
			return fmt.Errorf("副本将提交工作区已忽略的本地文件 %s，已停止合并", rel)
		}
	}
	return nil
}
