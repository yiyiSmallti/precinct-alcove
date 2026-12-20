package worktree

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestMergeBranch(t *testing.T) {
	root, origin := t.TempDir(), t.TempDir()
	run := func(dir string, args ...string) string {
		t.Helper()
		b, err := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=t", "-c", "user.email=t@example.invalid"}, args...)...).CombinedOutput()
		if err != nil {
			t.Fatalf("%v: %v %s", args, err, b)
		}
		return strings.TrimSpace(string(b))
	}
	write := func(path, text string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	run(origin, "init", "-q", "--bare")
	run(root, "init", "-q", "-b", "main")
	write(filepath.Join(root, "a.txt"), "a\n")
	run(root, "add", "a.txt")
	run(root, "commit", "-qm", "start")
	run(root, "remote", "add", "origin", origin)
	run(root, "push", "-q", "origin", "main")
	info, err := Create(root, filepath.Join(t.TempDir(), "copies"), "upper", "alcove/upper")
	if err != nil {
		t.Fatal(err)
	}
	write(filepath.Join(info.Path, "b.txt"), "b\n")
	run(info.Path, "add", "b.txt")
	run(info.Path, "commit", "-qm", "upper")

	// Nothing new on main: nothing to merge.
	if moved, err := MergeBranch(info, "main"); err != nil || moved {
		t.Fatal(moved, err)
	}

	// main moved: it is merged in with a merge commit, the task's commit kept.
	own := run(info.Path, "rev-parse", "HEAD")
	write(filepath.Join(root, "c.txt"), "c\n")
	run(root, "add", "c.txt")
	run(root, "commit", "-qm", "lower merged")
	run(root, "push", "-q", "origin", "main")
	if moved, err := MergeBranch(info, "main"); err != nil || !moved {
		t.Fatal(moved, err)
	}
	if parents := strings.Fields(run(info.Path, "rev-list", "--parents", "-n1", "HEAD")); len(parents) != 3 || parents[1] != own {
		t.Fatal("not a merge on top of the task's commit:", parents)
	}

	// A conflict is undone.
	write(filepath.Join(root, "a.txt"), "main\n")
	run(root, "commit", "-qam", "main edits a")
	run(root, "push", "-q", "origin", "main")
	write(filepath.Join(info.Path, "a.txt"), "task\n")
	run(info.Path, "commit", "-qam", "task edits a")
	head := run(info.Path, "rev-parse", "HEAD")
	if _, err := MergeBranch(info, "main"); !errors.Is(err, ErrMergeConflict) {
		t.Fatal(err)
	}
	if now := run(info.Path, "rev-parse", "HEAD"); now != head || run(info.Path, "status", "--porcelain") != "" {
		t.Fatal("conflict left behind")
	}

	// Uncommitted work is not merged over.
	write(filepath.Join(info.Path, "a.txt"), "dirty\n")
	if _, err := MergeBranch(info, "main"); err == nil {
		t.Fatal("merged over uncommitted changes")
	}
	if _, err := MergeBranch(info, "-x"); err == nil {
		t.Fatal("took an option for a branch")
	}
}
