package worktree

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSpaceLockedCheckoutKeepsDependencies(t *testing.T) {
	parent := t.TempDir()
	repo, err := CreateProject(context.Background(), parent, "repo", "")
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(repo, ".git", "info", "exclude"), []byte("node_modules/\n.venv/\n"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, dep := range []string{"node_modules", ".venv"} {
		path := filepath.Join(repo, dep)
		if err = os.Mkdir(path, 0700); err != nil {
			t.Fatal(err)
		}
		if err = os.WriteFile(filepath.Join(path, "keep"), []byte("ok"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	info, err := Create(repo, parent, "dep", "alcove/dep")
	if err != nil || len(info.Links) != 2 {
		t.Fatal(info, err)
	}
	seen, err := InspectSpace(info, repo)
	if err != nil || seen.Dirty || seen.Ignored {
		t.Fatal(seen, err)
	}
	check := func() {
		t.Helper()
		for _, link := range info.Links {
			b, err := os.ReadFile(filepath.Join(info.Path, link, "keep"))
			if err != nil || string(b) != "ok" {
				t.Fatal(link, err)
			}
		}
	}
	if _, err = git(repo, "worktree", "lock", info.Path); err != nil {
		t.Fatal(err)
	}
	if _, err = Reclaim(info, repo, seen); err == nil {
		t.Fatal("removed locked checkout")
	}
	check()
	if _, err = git(repo, "worktree", "unlock", info.Path); err != nil {
		t.Fatal(err)
	}
	// A later invalid entry exercises rollback after both links moved.
	bad := *info
	bad.Links = append(bad.Links, ".git")
	if err = removeCheckout(repo, &bad, false); err == nil {
		t.Fatal("accepted ordinary file")
	}
	check()
	seen, err = InspectSpace(info, repo)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = Reclaim(info, repo, seen); err != nil {
		t.Fatal(err)
	}
	for _, link := range info.Links {
		if _, err = os.Stat(filepath.Join(repo, link, "keep")); err != nil {
			t.Fatal(err)
		}
	}
}

func TestSpaceDiffRejectsForeignMetadata(t *testing.T) {
	parent := t.TempDir()
	repo, err := CreateProject(context.Background(), parent, "repo", "")
	if err != nil {
		t.Fatal(err)
	}
	info, err := Create(repo, parent, "task", "alcove/task")
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(info.Path, "a.txt"), []byte("hi"), 0600); err != nil {
		t.Fatal(err)
	}
	d, err := DiffLinked(info, repo)
	if err != nil || len(d.Files) != 1 || !d.Uncommitted {
		t.Fatal(d, err)
	}
	admin, err := GitWorktreeName(info.Path)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(repo, ".git", "worktrees", admin, "config.worktree"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err = DiffLinked(info, repo); err == nil || !strings.Contains(err.Error(), "config.worktree") {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(info.Path, ".git"), []byte("gitdir: "+filepath.Join(repo, ".git")+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err = DiffLinked(info, repo); err == nil || !strings.Contains(err.Error(), "元数据") {
		t.Fatal(err)
	}
}
