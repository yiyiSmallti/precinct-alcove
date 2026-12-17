package gitops

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/worktree"
)

func TestExactStageFileReplacedByDirectory(t *testing.T) {
	for _, bulk := range []bool{false, true} {
		r := setup(t)
		r.seed()
		if err := os.Remove(filepath.Join(r.dir, "a")); err != nil {
			t.Fatal(err)
		}
		r.write("a/selected", "new")
		r.write("a/other", "keep")
		names := []string{"a"}
		if bulk {
			names = []string{"a/selected", "a"}
		}
		r.apply(Request{Action: Stage, Paths: names})
		want := ""
		if bulk {
			want = "a/selected"
		}
		if got := r.git("ls-files"); got != want {
			t.Fatalf("bulk=%v index=%q", bulk, got)
		}
	}
}

func TestDiscardResavedDuringRestore(t *testing.T) {
	r := setup(t)
	r.seed()
	r.write(".gitattributes", "a filter=resave\n")
	r.git("config", "filter.resave.smudge", "printf 'saved again' > untracked; cat")
	r.write("a", "modified\n")
	r.write("untracked", "old")
	s := r.load()
	err := s.Execute(t.Context(), Request{Action: Discard, Paths: []string{"a", "untracked"}, Confirmed: true})
	if !errors.Is(err, errChanged) || r.read("a") != "base\n" || r.read("untracked") != "saved again" {
		t.Fatalf("late save lost: %v", err)
	}
}

func TestSubdirectoryScope(t *testing.T) {
	r := setup(t)
	for _, dir := range []string{"frontend", "backend", "frontend-copy"} {
		r.write(dir+"/a", "base")
	}
	r.git("add", "-A")
	r.git("commit", "-m", "base")
	for _, dir := range []string{"frontend", "backend", "frontend-copy"} {
		r.write(dir+"/a", "edited")
		r.write(dir+"/new", "new")
	}
	sub := repo{t, filepath.Join(r.dir, "frontend")}
	names := []string{"frontend/a", "frontend/new"}
	if s := sub.load(); len(s.Changes) != 2 || s.Scope != "frontend" {
		t.Fatalf("scope: %+v", s)
	}
	for _, action := range []Action{Stage, Discard} {
		if err := sub.load().Execute(t.Context(), Request{Action: action, Paths: []string{"backend/new"}, Confirmed: true}); err == nil {
			t.Fatal("accepted out of scope")
		}
	}
	sub.apply(Request{Action: Stage, Paths: names})
	if got := r.git("diff", "--cached", "--name-only"); got != strings.Join(names, "\n") {
		t.Fatal(got)
	}
	r.git("add", "backend/a")
	if err := sub.load().Execute(t.Context(), Request{Action: Commit, Message: "inside"}); err == nil {
		t.Fatal("committed outside index")
	}
	sub.apply(Request{Action: Unstage, Paths: names})
	sub.apply(Request{Action: Discard, Paths: names, Confirmed: true})
	if r.git("diff", "--cached", "--name-only") != "backend/a" || r.read("frontend/a") != "base" || r.read("backend/new") != "new" || r.read("frontend-copy/new") != "new" {
		t.Fatal("discard exceeded scope")
	}
	r.git("mv", "backend/a", "frontend/moved")
	s := sub.load()
	if len(s.Changes) != 1 || s.Changes[0].OldPath != "" {
		t.Fatalf("cross-scope rename: %+v", s.Changes)
	}
	sub.apply(Request{Action: Unstage, Paths: []string{"frontend/moved"}})
	if !strings.Contains(r.git("diff", "--cached", "--name-only"), "backend/a") {
		t.Fatal("reset outside rename source")
	}
}

func TestTaskGitTrustAndScope(t *testing.T) {
	r := setup(t)
	r.write("frontend/a", "a")
	r.git("add", "-A")
	r.git("commit", "-m", "init")
	wt := repo{t, filepath.Join(t.TempDir(), "linked")}
	r.git("worktree", "add", "-b", "topic", wt.dir)
	wt.write("frontend/a", "changed")
	wt.write("backend/b", "outside")
	info := worktree.Info{Path: wt.dir, Rel: "frontend"}
	load := func() (*Snapshot, error) { return LoadWorktree(t.Context(), filepath.Join(r.dir, "frontend"), info) }
	s, err := load()
	if err != nil || len(s.Changes) != 1 || s.Changes[0].Path != "frontend/a" {
		t.Fatal(s, err)
	}
	if err := s.Execute(t.Context(), Request{Action: Stage, Paths: []string{"frontend/a"}}); err != nil {
		t.Fatal(err)
	}
	if wt.git("diff", "--cached", "--name-only") != "frontend/a" || r.git("diff", "--cached", "--name-only") != "" {
		t.Fatal("wrong index")
	}
	s, err = load()
	if err != nil {
		t.Fatal(err)
	}
	assertDenied := func() {
		t.Helper()
		if _, err := load(); err == nil {
			t.Fatal("opened untrusted checkout")
		}
		if _, err := s.Diff(t.Context(), s.Changes[0], true); err == nil {
			t.Fatal("diff ran after metadata changed")
		}
		if err := s.Execute(t.Context(), Request{Action: Unstage, Paths: []string{"frontend/a"}}); err == nil {
			t.Fatal("wrote after metadata changed")
		}
	}
	config := filepath.Join(s.gitDir, "config.worktree")
	if err := os.WriteFile(config, []byte("[core]\n\tfilemode = false\n"), 0600); err != nil {
		t.Fatal(err)
	}
	assertDenied()
	if err := os.Remove(config); err != nil {
		t.Fatal(err)
	}
	other := setup(t)
	wt.write(".git", "gitdir: "+filepath.Join(other.dir, ".git")+"\n")
	assertDenied()
}

func TestTaskSubmoduleReportsPointerOnly(t *testing.T) {
	r := setup(t)
	r.seed()
	sub := repo{t, t.TempDir()}
	sub.git("init", "-b", "main")
	sub.seed()
	r.git("submodule", "add", sub.dir, "mod")
	r.git("commit", "-am", "module")
	wt := repo{t, filepath.Join(t.TempDir(), "linked")}
	r.git("worktree", "add", "-b", "topic", wt.dir)
	wt.git("submodule", "update", "--init")
	wt.write("mod/a", "inner")
	wt.git("-C", "mod", "commit", "-am", "inner")
	wt.write("mod/a", "later")
	s, err := LoadWorktree(t.Context(), r.dir, worktree.Info{Path: wt.dir})
	if err != nil || len(s.Changes) != 1 || !s.Changes[0].CommitChanged || s.Changes[0].Dirty || s.CanOpenSubmodules() {
		t.Fatal(s, err)
	}
	if _, err := s.Submodule(t.Context(), s.Changes[0]); err == nil {
		t.Fatal("entered untrusted module")
	}
	patch, err := s.Diff(t.Context(), s.Changes[0], false)
	if err != nil || !strings.Contains(patch, "Subproject commit") || strings.Contains(patch, "later") {
		t.Fatal(patch, err)
	}
}

func TestSubdirectorySaveStash(t *testing.T) {
	r := setup(t)
	r.write("frontend/a", "base")
	r.git("add", "-A")
	r.git("commit", "-m", "init")
	r.write("frontend/a", "inside")
	r.write("frontend/new", "inside")
	r.write("backend/new", "outside")
	sub := repo{t, filepath.Join(r.dir, "frontend")}
	sub.apply(Request{Action: SaveStash})
	if len(sub.load().Changes) != 0 || r.read("backend/new") != "outside" || strings.Contains(r.git("stash", "show", "--name-only", "--include-untracked"), "backend") {
		t.Fatal("stash exceeded scope")
	}
}
