package app

import (
	"context"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/worktree"
)

func TestRestackWithoutRequest(t *testing.T) {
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
	run(root, "push", "-q", "origin", "main")
	info, err := worktree.Create(root, filepath.Join(t.TempDir(), "copies"), "upper", "alcove/upper")
	if err != nil {
		t.Fatal(err)
	}
	info.Stack = &worktree.Stack{Task: "lower", Branch: "alcove/lower"}
	run(root, "commit", "--allow-empty", "-qm", "lower merged")
	run(root, "push", "-q", "origin", "main")
	if _, err := (&App{}).RestackPR(context.Background(), "ws", info.Path, nil, nil, "main"); err == nil {
		t.Fatal("restacked a task with no copy")
	}
	used, err := (&App{}).RestackPR(context.Background(), "ws", info.Path, info, nil, "main")
	if err != nil || used != "main" {
		t.Fatal(used, err)
	}
	if run(info.Path, "rev-parse", "HEAD") != run(root, "rev-parse", "HEAD") {
		t.Fatal("main was not merged in")
	}
}
