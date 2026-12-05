package worktree

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// Available answers the repository root from a subdirectory, and tells a
// folder outside git from a repository without a commit.
func TestAvailable(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	dir := t.TempDir()
	if real, err := filepath.EvalSymlinks(dir); err == nil {
		dir = real
	}
	plain := filepath.Join(dir, "plain")
	repo := filepath.Join(dir, "repo")
	sub := filepath.Join(repo, "a", "b")
	os.MkdirAll(plain, 0o755)
	os.MkdirAll(sub, 0o755)
	t.Setenv("GIT_CEILING_DIRECTORIES", dir)
	if _, err := Available(plain); err == nil || err.Error() != "不是 git 仓库" {
		t.Fatalf("plain folder: %v", err)
	}
	git := func(args ...string) {
		cmd := exec.Command("git", args...)
		cmd.Dir = repo
		cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@x", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@x")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	git("init", "-q")
	if _, err := Available(sub); err == nil || err.Error() != "仓库还没有提交" {
		t.Fatalf("no commit: %v", err)
	}
	git("commit", "-q", "--allow-empty", "-m", "x")
	if root, err := Available(sub); err != nil || filepath.Clean(root) != repo {
		t.Fatalf("got %q, %v; want %q", root, err, repo)
	}
}
