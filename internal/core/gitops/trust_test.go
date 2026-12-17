package gitops

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/worktree"
)

// The task can edit .gitmodules, whose ignore setting normally outranks
// diff.ignoreSubmodules. No panel action may start Git inside a submodule.
func TestTaskNeverRunsGitInSubmodule(t *testing.T) {
	r, _ := published(t)
	sub := repo{t, t.TempDir()}
	sub.git("init", "-b", "main")
	sub.seed()
	r.git("submodule", "add", "--name", "odd name", sub.dir, "mod")
	r.git("config", "-f", ".gitmodules", "submodule.odd name.ignore", "none")
	r.git("add", "-A")
	r.git("commit", "-m", "module")
	r.git("push")
	r.git("branch", "other")
	wt := repo{t, filepath.Join(t.TempDir(), "linked")}
	r.git("worktree", "add", "-b", "topic", wt.dir)
	wt.git("submodule", "update", "--init")
	wt.write("mod/a", "inner edit")
	wt.write("a", "edited")

	trace := filepath.Join(t.TempDir(), "trace")
	act := func(q Request) {
		t.Helper()
		q.Confirmed = true
		t.Setenv("GIT_TRACE", trace)
		s, err := LoadWorktree(t.Context(), r.dir, worktree.Info{Path: wt.dir})
		if err == nil && q.Action != "" {
			err = s.Execute(t.Context(), q)
		}
		t.Setenv("GIT_TRACE", "0")
		if err != nil {
			t.Errorf("%s: %v", q.Action, err)
		}
		b, _ := os.ReadFile(trace)
		os.Remove(trace)
		if !strings.Contains(string(b), "status") {
			t.Fatal("trace not recorded")
		}
		for line := range strings.SplitSeq(string(b), "\n") {
			if strings.Contains(line, "cd mod") || strings.Contains(line, "status --porcelain=2") {
				t.Errorf("%s entered the submodule: %s", q.Action, line)
			}
		}
	}
	act(Request{})
	act(Request{Action: Switch, Name: "other"})
	act(Request{Action: Switch, Name: "topic"})
	act(Request{Action: Stage, Paths: []string{"a"}})
	act(Request{Action: Unstage, Paths: []string{"a"}})
	act(Request{Action: Discard, Paths: []string{"a"}})
	wt.write("a", "edited")
	act(Request{Action: SaveStash})
	act(Request{Action: PopStash, Name: "stash@{0}"})
	act(Request{Action: Stage, Paths: []string{"a"}})
	act(Request{Action: Commit, Message: "x"})
	act(Request{Action: Amend, Message: "y"})
	wt.write("a", "again")
	act(Request{Action: Rebase, Name: "origin/main"})
	act(Request{Action: Fetch})
	act(Request{Action: Publish, Name: "origin"})
	act(Request{Action: Sync})
	act(Request{Action: ForcePush})
	act(Request{Action: Create, NewName: "topic2"})
	// Git falls back to the index when the file is gone.
	if err := os.Remove(filepath.Join(wt.dir, ".gitmodules")); err != nil {
		t.Fatal(err)
	}
	act(Request{Action: SaveStash})
	act(Request{Action: PopStash, Name: "stash@{0}"})
}

// Unstaging one deleted file must not unstage what now lives below it.
func TestExactUnstageFileReplacedByDirectory(t *testing.T) {
	for _, action := range []Action{Unstage, DiscardStaged} {
		r := setup(t)
		r.seed()
		if err := os.Remove(filepath.Join(r.dir, "a")); err != nil {
			t.Fatal(err)
		}
		r.write("a/x", "x")
		r.write("a/y", "y")
		r.git("add", "-A")
		if err := r.load().Execute(t.Context(), Request{Action: action, Paths: []string{"a"}, Confirmed: true}); err == nil || !strings.Contains(err.Error(), "一并选择") {
			t.Fatal("impossible index accepted", err)
		}
		if got := r.git("ls-files"); got != "a/x\na/y" {
			t.Fatalf("%s touched unselected files: %q", action, got)
		}
		r.apply(Request{Action: action, Paths: []string{"a/x"}, Confirmed: true})
		if got := r.git("ls-files"); got != "a/y" {
			t.Fatalf("%s: %q", action, got)
		}
		r.apply(Request{Action: action, Paths: []string{"a", "a/y"}, Confirmed: true})
		if got := r.git("diff", "--cached", "--name-only"); got != "" {
			t.Fatalf("%s: %q", action, got)
		}
	}
}

// A repository hook directory inside the checkout is editable by the task.
// Use the copy in the user's own workspace instead.
func TestTaskUsesHostHooks(t *testing.T) {
	r := setup(t)
	r.write("hooks/commit-msg", "#!/bin/sh\necho host >> \"$1\"\n")
	if err := os.Chmod(filepath.Join(r.dir, "hooks/commit-msg"), 0700); err != nil {
		t.Fatal(err)
	}
	r.git("add", "-A")
	r.git("commit", "-m", "base")
	r.git("config", "core.hooksPath", "hooks")
	wt := repo{t, filepath.Join(t.TempDir(), "linked")}
	r.git("worktree", "add", "-b", "topic", wt.dir)
	wt.write("hooks/commit-msg", "#!/bin/sh\necho task >> \"$1\"\n")
	wt.write("b", "b")
	wt.git("add", "b")
	s, err := LoadWorktree(t.Context(), r.dir, worktree.Info{Path: wt.dir})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Execute(t.Context(), Request{Action: Commit, Message: "subject"}); err != nil {
		t.Fatal(err)
	}
	if got := wt.git("log", "-1", "--format=%B"); !strings.Contains(got, "host") || strings.Contains(got, "task") {
		t.Fatalf("wrong hook: %q", got)
	}
}

// A merge stages incoming files across the repository. A subdirectory
// workspace must still be able to finish it, but never with hidden conflicts.
func TestSubdirectoryContinuesMerge(t *testing.T) {
	r := setup(t)
	r.write("frontend/a", "base")
	r.write("backend/a", "base")
	r.git("add", "-A")
	r.git("commit", "-m", "base")
	r.git("switch", "-c", "side")
	r.write("frontend/a", "side")
	r.write("backend/a", "side")
	r.write("backend/new", "side")
	r.git("add", "-A")
	r.git("commit", "-m", "side")
	r.git("switch", "main")
	r.write("frontend/a", "main")
	r.write("backend/a", "main")
	r.git("commit", "-am", "main")
	sub := repo{t, filepath.Join(r.dir, "frontend")}
	if err := sub.load().do(t.Context(), "merge", "side"); err == nil {
		t.Fatal("expected conflict")
	}
	sub.write("a", "resolved")
	sub.apply(Request{Action: Stage, Paths: []string{"frontend/a"}})
	err := sub.load().Execute(t.Context(), Request{Action: Continue})
	if err == nil || !strings.Contains(err.Error(), "backend/a") {
		t.Fatalf("hidden conflict not reported: %v", err)
	}
	r.write("backend/a", "resolved")
	r.git("add", "backend/a")
	sub.apply(Request{Action: Continue})
	if r.load().Operation != "" || r.git("rev-list", "--merges", "--count", "HEAD") != "1" || r.read("backend/new") != "side" {
		t.Fatal("merge not completed")
	}
}
