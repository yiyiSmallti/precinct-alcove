package worktree

import (
	"os"
	"path/filepath"
	"testing"
)

func TestPrivateCopiesStayOutOfMerge(t *testing.T) {
	root := optionRepo(t)
	old, err := ResolveBase(root, "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	writeOptionFile(t, root, ".gitignore", ".env\n.env.*\nsecrets/\n")
	if _, err := git(root, "commit", "-qam", "ignore local files"); err != nil {
		t.Fatal(err)
	}
	files := []string{".env", ".env.local", "secrets/key", "secrets/token"}
	for _, name := range files {
		writeOptionFile(t, root, name, "private")
	}
	p := &Project{ignored: []string{"secrets/token"}}
	p.Worktree.Include = []string{".env*", "secrets/key"}
	for _, base := range []string{old, "HEAD"} {
		info, err := CreateTask(root, t.TempDir(), "private", ".", Options{Base: base})
		if err != nil {
			t.Fatal(err)
		}
		if err := p.Populate(root, info); err != nil {
			t.Fatal(err)
		}
		for _, name := range files {
			_, err := os.Stat(filepath.Join(info.Path, name))
			if base == old && !os.IsNotExist(err) || base == "HEAD" && err != nil {
				t.Fatalf("%s: %s %v", base, name, err)
			}
		}
		writeOptionFile(t, info.Path, "feature", "ok")
		if base == "HEAD" {
			writeOptionFile(t, info.Path, ".gitignore", "")
			if err := Merge(info, root, "blocked"); err == nil {
				t.Fatal("committed after ignore rules changed")
			}
			if _, err := git(info.Path, "restore", ".gitignore"); err != nil {
				t.Fatal(err)
			}
			if _, err := git(info.Path, "add", "-f", ".env"); err != nil {
				t.Fatal(err)
			}
			if err := Merge(info, root, "blocked"); err == nil {
				t.Fatal("committed staged secret")
			}
			continue
		}
		if err := Merge(info, root, "ok"); err != nil {
			t.Fatal(err)
		}
		if names, err := git(root, "ls-files", "--", ".env*", "secrets"); err != nil || names != "" {
			t.Fatal(names, err)
		}
		if err := Remove(info, root, false); err != nil {
			t.Fatal(err)
		}
	}
}

func TestDependencyJunctionAndReplacement(t *testing.T) {
	src, dst := t.TempDir(), t.TempDir()
	writeOptionFile(t, src, "keep", "ok")
	path := filepath.Join(dst, "node_modules")
	if err := linkDir(src, path); err != nil {
		t.Fatal(err)
	}
	if safePath(dst, "node_modules/keep") {
		t.Fatal("traversed dependency link")
	}
	if err := unlinkDependency(dst, "node_modules"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(path); !os.IsNotExist(err) {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(src, "keep")); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(path, 0700); err != nil {
		t.Fatal(err)
	}
	if err := unlinkDependency(dst, "node_modules"); err == nil {
		t.Fatal("removed real directory")
	}
}

func TestLegacyPrivateCopyNotStaged(t *testing.T) {
	root := optionRepo(t)
	info, err := CreateTask(root, t.TempDir(), "legacy", ".", Options{})
	if err != nil {
		t.Fatal(err)
	}
	writeOptionFile(t, root, ".env", "private")
	writeOptionFile(t, root, ".gitignore", ".env\n")
	if _, err := git(root, "commit", "-qam", "ignore"); err != nil {
		t.Fatal(err)
	}
	writeOptionFile(t, info.Path, ".env", "private")
	if err := Merge(info, root, "legacy"); err == nil {
		t.Fatal("committed legacy secret")
	}
	if got, err := git(info.Path, "ls-files", "--", ".env"); err != nil || got != "" {
		t.Fatal(got, err)
	}
}

// A checkout left by a crash is kept, and the task can still get its own.
func TestCreateTaskBesideLeftover(t *testing.T) {
	root, parent := optionRepo(t), t.TempDir()
	first, err := CreateTask(root, parent, "task", ".", Options{})
	if err != nil {
		t.Fatal(err)
	}
	writeOptionFile(t, first.Path, "work", "keep")
	second, err := CreateTask(root, parent, "task", ".", Options{})
	if err != nil {
		t.Fatal(err)
	}
	if second.Path == first.Path || second.Branch == first.Branch || second.Name != filepath.Base(second.Path) {
		t.Fatal(first, second)
	}
	if _, err := os.Stat(filepath.Join(first.Path, "work")); err != nil {
		t.Fatal(err)
	}
}
