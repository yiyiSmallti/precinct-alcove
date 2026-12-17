package shell

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/gitops"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/tasks"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/workspace"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/worktree"
)

func TestSourceTaskOwnershipAcrossWorkspaces(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip(err)
	}
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	root := t.TempDir()
	run := func(dir string, args ...string) string {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		b, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("%v: %v %s", args, err, b)
		}
		return strings.TrimSpace(string(b))
	}
	for _, name := range []string{"frontend", "backend"} {
		if err := os.Mkdir(filepath.Join(root, name), 0700); err != nil {
			t.Fatal(err)
		}
	}
	run(root, "init", "-b", "main")
	run(root, "-c", "user.name=Test", "-c", "user.email=test@example.invalid", "commit", "--allow-empty", "-m", "init")
	linked := filepath.Join(t.TempDir(), "task")
	const branch = "alcove/task"
	run(root, "worktree", "add", "-b", branch, linked)
	run(linked, "switch", "-c", "other")
	first := workspace.Workspace{ID: "one", Dir: filepath.Join(root, "frontend")}
	second := workspace.Workspace{ID: "two", Dir: filepath.Join(root, "backend")}
	task := tasks.Task{Worktree: &worktree.Info{Path: linked, Rel: "frontend", Branch: branch}}
	s := &Shell{workspaces: []workspace.Workspace{first, second}, index: map[string][]tasks.Task{first.ID: {task}}}
	snap, err := gitops.Load(t.Context(), second.Dir)
	if err != nil {
		t.Fatal(err)
	}
	owners := s.sourceOwners()
	if !owners.protected(t.Context(), snap, "")[branch] {
		t.Fatal("missing unopened workspace task")
	}
	for _, action := range []gitops.Action{gitops.Rename, gitops.Delete, gitops.ForceDelete} {
		err := owners.execute(t.Context(), snap, gitops.Request{Action: action, Name: branch, NewName: "renamed", Confirmed: true})
		if err == nil || !strings.Contains(err.Error(), "任务合并") {
			t.Fatalf("%s: %v", action, err)
		}
	}
	run(root, "rev-parse", "--verify", "refs/heads/"+branch)
	unrelated := t.TempDir()
	run(unrelated, "init", "-b", "main")
	other, err := gitops.Load(t.Context(), unrelated)
	if err != nil || owners.protected(t.Context(), other, "")[branch] {
		t.Fatal("unrelated repository", err)
	}
	// A redirected task must not become an ordinary checkout on panel refresh.
	if err := os.WriteFile(filepath.Join(linked, ".git"), []byte("gitdir: "+filepath.Join(unrelated, ".git")+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	at := sourceAt(&wsView{ws: first}, &taskView{meta: task})
	if _, err := at.load(t.Context(), task.Worktree.Dir()); err == nil || !strings.Contains(err.Error(), "元数据") {
		t.Fatalf("panel followed redirected task: %v", err)
	}
}
