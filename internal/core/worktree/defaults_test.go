package worktree

import (
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestUpstreamBase(t *testing.T) {
	root, origin := t.TempDir(), t.TempDir()
	run := func(dir string, args ...string) string {
		t.Helper()
		b, err := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=t", "-c", "user.email=t@example.invalid"}, args...)...).CombinedOutput()
		if err != nil {
			t.Fatalf("%v: %v %s", args, err, b)
		}
		return strings.TrimSpace(string(b))
	}
	run(origin, "init", "-q", "--bare")
	run(root, "init", "-q", "-b", "main")
	run(root, "commit", "--allow-empty", "-qm", "start")
	run(root, "remote", "add", "origin", origin)
	info, err := Create(root, filepath.Join(t.TempDir(), "copies"), "task", "alcove/task")
	if err != nil {
		t.Fatal(err)
	}
	run(info.Path, "commit", "--allow-empty", "-qm", "pushed")
	if _, _, err := UpstreamBase(info, root); err == nil {
		t.Fatal("nothing was pushed")
	}
	pushed := run(info.Path, "rev-parse", "HEAD")
	run(info.Path, "push", "-q", "origin", "alcove/task")
	run(info.Path, "commit", "--allow-empty", "-qm", "local")
	if base, name, err := UpstreamBase(info, root); err != nil || base != pushed || name != "origin/alcove/task" {
		t.Fatal(base, name, err)
	}
}
