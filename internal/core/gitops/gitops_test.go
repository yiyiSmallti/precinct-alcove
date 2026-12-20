package gitops

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

type repo struct {
	*testing.T
	dir string
}

func setup(t *testing.T) repo {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip(err)
	}
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_AUTHOR_NAME", "Test")
	t.Setenv("GIT_AUTHOR_EMAIL", "test@example.invalid")
	t.Setenv("GIT_COMMITTER_NAME", "Test")
	t.Setenv("GIT_COMMITTER_EMAIL", "test@example.invalid")
	t.Setenv("GIT_ALLOW_PROTOCOL", "file")
	r := repo{t, t.TempDir()}
	r.git("init", "-b", "main")
	return r
}
func (r repo) git(args ...string) string {
	r.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = r.dir
	b, err := cmd.CombinedOutput()
	if err != nil {
		r.Fatalf("%v: %v %s", args, err, b)
	}
	return strings.TrimSpace(string(b))
}
func (r repo) write(path, text string) {
	r.Helper()
	p := filepath.Join(r.dir, path)
	if err := os.MkdirAll(filepath.Dir(p), 0700); err != nil {
		r.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(text), 0600); err != nil {
		r.Fatal(err)
	}
}
func (r repo) read(path string) string {
	r.Helper()
	b, err := os.ReadFile(filepath.Join(r.dir, path))
	if err != nil {
		r.Fatal(err)
	}
	return string(b)
}
func (r repo) load() *Snapshot {
	r.Helper()
	s, err := Load(r.Context(), r.dir)
	if err != nil {
		r.Fatal(err)
	}
	return s
}
func (r repo) apply(q Request) {
	r.Helper()
	s := r.load()
	if err := s.Execute(r.Context(), q); err != nil {
		r.Fatalf("%+v: %v", q, err)
	}
}
func (r repo) seed() {
	r.write("a", "base\n")
	r.git("add", "a")
	r.git("commit", "-m", "base")
}
func TestIndexAndDiscard(t *testing.T) {
	r := setup(t)
	files := []string{"dir/[12]", "dir/空 格", "-q"}
	if runtime.GOOS != "windows" {
		files = append(files, "dir/a\nb", ":(glob)*")
	}
	for _, p := range append(files, "dir/1") {
		r.write(p, "first")
	}
	r.apply(Request{Action: Stage, Paths: files})
	if got := r.git("ls-files", "--", "dir/1"); got != "" {
		t.Fatal("glob expanded", got)
	}
	r.apply(Request{Action: Unstage, Paths: files})
	if r.git("ls-files") != "" {
		t.Fatal("unborn HEAD reset")
	}
	r.apply(Request{Action: Stage, Paths: files})
	r.apply(Request{Action: DiscardStaged, Paths: files, Confirmed: true})
	if len(r.load().Changes) != 1 {
		t.Fatal("unrelated paths changed")
	}
	r.apply(Request{Action: Stage, Paths: []string{"dir/1"}})
	r.apply(Request{Action: Commit, Message: "first\n\nbody"})
	r.write("dir/1", "staged")
	r.git("add", "dir/1")
	r.write("dir/1", "later")
	q := Request{Action: Discard, Paths: []string{"dir/1"}}
	if r.load().Execute(t.Context(), q) == nil {
		t.Fatal("unconfirmed discard")
	}
	q.Confirmed = true
	stale := r.load()
	r.write("dir/1", "concurrent edit")
	if stale.Execute(t.Context(), q) == nil {
		t.Fatal("overwrote new edit")
	}
	r.apply(q)
	if r.read("dir/1") != "staged" {
		t.Fatal("lost index")
	}
	r.write("dir/1", "later")
	q.Action = DiscardStaged
	r.apply(q)
	if r.read("dir/1") != "later" || r.git("diff", "--cached") != "" {
		t.Fatal("lost later edit")
	}
	r.git("add", "dir/1")
	r.apply(Request{Action: Amend, Confirmed: true})
	if r.git("rev-list", "--count", "HEAD") != "1" || r.git("log", "-1", "--format=%s") != "first" {
		t.Fatal("amend")
	}
	r.git("mv", "dir/1", "renamed")
	r.apply(Request{Action: Unstage, Paths: []string{"renamed"}})
	if r.git("diff", "--cached") != "" {
		t.Fatal("rename source still staged")
	}
	r.git("add", "-A")
	r.apply(Request{Action: DiscardStaged, Paths: []string{"renamed"}, Confirmed: true})
	if len(r.load().Changes) != 0 {
		t.Fatal("rename not restored")
	}
}
func TestBranchesAndStash(t *testing.T) {
	r := setup(t)
	r.seed()
	r.git("config", "custom.unknown", "leave-me")
	r.apply(Request{Action: Create, NewName: "topic/a"})
	r.apply(Request{Action: Rename, Confirmed: true, Name: "topic/a", NewName: "topic/b"})
	r.apply(Request{Action: Switch, Name: "main"})
	r.apply(Request{Action: Delete, Name: "topic/b", Confirmed: true})
	if !strings.Contains(r.read(".git/config.alcove-backup"), "leave-me") || r.git("config", "custom.unknown") != "leave-me" {
		t.Fatal("missing configuration")
	}
	r.write("new", "hello")
	r.apply(Request{Action: SaveStash, Message: "example"})
	s := r.load()
	if len(s.Changes) != 0 {
		t.Fatalf("after save %+v", s.Changes)
	}
	if len(s.Stashes) != 1 || !strings.Contains(s.Stashes[0].Subject, "example") {
		t.Fatalf("%+v", s.Stashes)
	}
	if patch, err := s.StashDiff(t.Context(), s.Stashes[0]); err != nil || !strings.Contains(patch, "+hello") {
		t.Fatal(patch, err)
	}
	r.write("a", "second")
	r.apply(Request{Action: SaveStash})
	q := Request{Action: DropStash, Name: "stash@{0}", Confirmed: true}
	if s.Execute(t.Context(), q) == nil {
		t.Fatal("dropped wrong entry")
	}
	r.apply(q)
	if got := r.git("status", "--porcelain"); got != "" {
		t.Fatalf("after drop %q", got)
	}
	r.apply(Request{Action: PopStash, Name: "stash@{0}", Confirmed: true})
	if r.read("new") != "hello" || len(r.load().Stashes) != 0 {
		t.Fatal("pop")
	}
}
func published(t *testing.T) (repo, repo) {
	r := setup(t)
	r.seed()
	origin := repo{t, t.TempDir()}
	origin.git("init", "--bare", "-b", "main")
	r.git("remote", "add", "origin", origin.dir)
	r.apply(Request{Action: Publish, Confirmed: true, Name: "origin"})
	b := repo{t, t.TempDir()}
	b.git("clone", origin.dir, ".")
	return r, b
}
func TestRemoteAndLease(t *testing.T) {
	r, b := published(t)
	b.write("b", "remote")
	b.git("add", "b")
	b.git("commit", "-m", "remote")
	b.apply(Request{Action: Push})
	r.apply(Request{Action: Fetch})
	if r.load().Behind != 1 {
		t.Fatal("behind")
	}
	r.apply(Request{Action: Pull})
	r.write("local", "local")
	r.git("add", "local")
	r.git("commit", "-m", "local")
	r.apply(Request{Action: Sync})
	b.apply(Request{Action: Pull})
	if b.read("local") != "local" {
		t.Fatal("sync")
	}
	r.apply(Request{Action: Amend, Message: "rewritten", Confirmed: true})
	before := r.load()
	b.write("b", "another")
	b.git("commit", "-am", "concurrent")
	b.apply(Request{Action: Push})
	r.apply(Request{Action: Fetch})
	force := Request{Action: ForcePush, Confirmed: true}
	if before.Execute(t.Context(), force) == nil {
		t.Fatal("stale lease succeeded")
	}
	r.apply(force)
	b.apply(Request{Action: Fetch})
	if b.git("rev-parse", "origin/main") != r.load().Head {
		t.Fatal("push failed")
	}
}
func TestRebaseAutostashAndTrack(t *testing.T) {
	r, b := published(t)
	r.apply(Request{Action: Create, NewName: "topic"})
	r.write("topic", "x")
	r.git("add", "topic")
	r.git("commit", "-m", "topic")
	b.write("b", "remote")
	b.git("add", "b")
	b.git("commit", "-m", "remote")
	b.apply(Request{Action: Push})
	r.write("a", "unsaved")
	r.apply(Request{Action: Rebase, Name: "origin/main", Confirmed: true})
	if r.read("a") != "unsaved" || r.read("b") != "remote" || len(r.load().Stashes) > 0 {
		t.Fatal("autostash")
	}
	r.apply(Request{Action: Publish, Confirmed: true, Name: "origin"})
	b.apply(Request{Action: Fetch})
	b.apply(Request{Action: Track, Confirmed: true, Name: "origin/topic"})
	if b.load().Upstream != "origin/topic" {
		t.Fatal(b.load().Upstream)
	}
}
func TestSubmodule(t *testing.T) {
	r := setup(t)
	r.seed()
	sub := repo{t, t.TempDir()}
	sub.git("init", "-b", "main")
	sub.seed()
	r.git("submodule", "add", sub.dir, "mod")
	r.git("commit", "-am", "mod")
	r.write("mod/a", "inner")
	s := r.load()
	c := s.Changes[0]
	if !c.Submodule || c.Stageable() || !c.Dirty {
		t.Fatal(c)
	}
	child, err := s.Submodule(t.Context(), c)
	if err != nil || len(child.Changes) != 1 {
		t.Fatal(child, err)
	}
	if err = child.Execute(context.Background(), Request{Action: Stage, Paths: []string{"a"}}); err != nil {
		t.Fatal(err)
	}
	r.git("-C", "mod", "commit", "-m", "inner")
	s = r.load()
	if !s.Changes[0].Stageable() {
		t.Fatal(s.Changes)
	}
	if patch, err := s.Diff(t.Context(), s.Changes[0], false); err != nil || !strings.Contains(patch, "+inner") {
		t.Fatal(patch, err)
	}
	r.apply(Request{Action: Stage, Paths: []string{"mod"}})
	if !slices.Contains(r.load().Branches, "main") {
		t.Fatal("wrong repo")
	}
}

func TestRebaseConflictAndRecovery(t *testing.T) {
	r, b := published(t)
	r.write("a", "local\n")
	r.git("commit", "-am", "local")
	b.write("a", "remote\n")
	b.git("commit", "-am", "remote")
	b.apply(Request{Action: Push})
	rebase := Request{Action: Rebase, Name: "origin/main", Confirmed: true}
	for _, action := range []Action{Abort, Continue} {
		if err := r.load().Execute(t.Context(), rebase); err == nil {
			t.Fatal("expected conflict")
		}
		paused := r.load()
		if paused.Operation != "rebase" || len(paused.Changes) != 1 || !paused.Changes[0].Conflict {
			t.Fatalf("paused: %+v", paused)
		}
		if err := paused.Execute(t.Context(), Request{Action: Push}); err == nil {
			t.Fatal("published partial history")
		}
		if action == Abort {
			if err := paused.Execute(t.Context(), Request{Action: Abort}); err == nil {
				t.Fatal("abort without confirmation")
			}
			r.apply(Request{Action: Abort, Confirmed: true})
			if r.read("a") != "local\n" {
				t.Fatal("abort failed")
			}
			continue
		}
		r.write("a", "combined\n")
		r.apply(Request{Action: Stage, Paths: []string{"a"}})
		r.apply(Request{Action: Continue})
		if s := r.load(); s.Operation != "" || s.Branch != "main" || r.read("a") != "combined\n" {
			t.Fatal(s)
		}
	}
}

func TestAutostashReapplyConflict(t *testing.T) {
	r, b := published(t)
	r.write("a", "unsaved\n")
	b.write("a", "remote\n")
	b.git("commit", "-am", "remote")
	b.apply(Request{Action: Push})
	err := r.load().Execute(t.Context(), Request{Action: Rebase, Name: "origin/main", Confirmed: true})
	s := r.load()
	if err == nil || len(s.Stashes) == 0 || len(s.Changes) == 0 || !s.Changes[0].Conflict {
		t.Fatalf("reapply conflict lost: %v %+v", err, s)
	}
}

func TestDangerousSelection(t *testing.T) {
	r := setup(t)
	r.seed()
	r.write("dir/file", "untracked")
	r.write("outside", "keep")
	s := r.load()
	for _, name := range []string{"", ".", "dir", "*", "../outside", ":(glob)*", "dir/../outside"} {
		if err := s.Execute(t.Context(), Request{Action: Discard, Paths: []string{name}, Confirmed: true}); err == nil {
			t.Fatalf("accepted %q", name)
		}
	}
	if r.read("outside") != "keep" || r.read("dir/file") != "untracked" {
		t.Fatal("unselected files lost")
	}
	if runtime.GOOS != "windows" {
		if err := os.Symlink("outside", filepath.Join(r.dir, "link")); err != nil {
			t.Fatal(err)
		}
		r.apply(Request{Action: Discard, Paths: []string{"link"}, Confirmed: true})
		if r.read("outside") != "keep" {
			t.Fatal("followed link")
		}
	}
	r.git("rm", "a")
	r.write(".gitignore", "a\n")
	r.write("a", "private")
	r.apply(Request{Action: DiscardStaged, Paths: []string{"a"}, Confirmed: true})
	if r.read("a") != "private" {
		t.Fatal("ignored replacement overwritten")
	}
	for _, action := range []Action{Delete, ForceDelete, ForcePush, Amend, DropStash, Discard, DiscardStaged, Publish, Rename, Track} {
		if !action.NeedsConfirmation() {
			t.Fatal(action)
		}
	}
}
