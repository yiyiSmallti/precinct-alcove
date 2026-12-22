package worktree

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/proctree"
)

// Both the source and destination of Merge are addressed by the workspace
// root. Don't queue stale clicks behind a hook, or block unrelated projects.
var reviewWriters sync.Map

func beginReviewWrite(repo string) (func(), error) {
	key := canonical(repo)
	if _, busy := reviewWriters.LoadOrStore(key, struct{}{}); busy {
		return nil, errors.New("该仓库正在执行 Git 操作，请稍后刷新")
	}
	return func() { reviewWriters.Delete(key) }, nil
}

// The hook and its children may keep the output pipes open after Git exits.
func reviewCommand(ctx context.Context, args []string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, "git", gitArgs(args)...)
	proctree.OwnProcessGroup(cmd)
	cmd.Cancel = func() error { return proctree.KillTree(cmd) }
	cmd.WaitDelay = 2 * time.Second
	return cmd
}

func reviewGit(dir string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	cmd := reviewCommand(ctx, args)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
	return reviewRun(ctx, cmd, args)
}

func reviewRun(ctx context.Context, cmd *exec.Cmd, args []string) (string, error) {
	out, err := runGit(cmd, args)
	if err != nil && ctx.Err() != nil {
		return "", errors.New("Git 操作已取消或超时，请刷新检查仓库状态")
	}
	return out, err
}

// A rebase abort uses a hard reset. Unmerged paths are covered by the
// explicit discard confirmation, other unstaged changes never are. Check
// again even if the user just refreshed the panel with those changes present.
func (s *ConflictState) checkAbort() error {
	paths, err := s.read("diff-files", "--no-ext-diff", "--no-textconv", "--name-only", "-z", "--")
	if err != nil {
		return err
	}
	unmerged := make(map[string]bool, len(s.Files))
	for _, f := range s.Files {
		unmerged[f.Path] = true
	}
	for path := range strings.SplitSeq(paths, "\x00") {
		if path != "" && !unmerged[path] {
			return fmt.Errorf("文件 %q 有未暂存的改动，中止变基会丢失这些改动，请先另行保存", path)
		}
	}
	return nil
}

// A linked checkout's admin directory is writable by its executor. Never
// run a todo command on the host. Parse instructions, not commit subjects,
// and fail closed on unexpected file types, missing files and new commands.
func (s *ConflictState) checkRebaseTodo() error {
	dir := filepath.Join(s.admin, "rebase-merge")
	st, err := os.Lstat(dir)
	if os.IsNotExist(err) {
		return nil // apply backend
	}
	unsafe := errors.New("变基待办含命令或无法安全核实，请在终端审查后继续")
	if err != nil || !st.IsDir() {
		return unsafe
	}
	name := filepath.Join(dir, "git-rebase-todo")
	st, err = os.Lstat(name)
	if err != nil || !st.Mode().IsRegular() {
		return unsafe
	}
	f, err := os.Open(name)
	if err != nil {
		return unsafe
	}
	defer f.Close()
	const limit = 4 << 20
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil || len(data) > limit || strings.IndexByte(string(data), 0) >= 0 {
		return unsafe
	}
	for line := range strings.SplitSeq(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		switch strings.Fields(line)[0] {
		case "pick", "p", "reword", "r", "edit", "e", "squash", "s", "fixup", "f", "break", "b", "drop", "d", "label", "l", "reset", "t", "merge", "m", "noop":
		default:
			return unsafe
		}
	}
	return nil
}
