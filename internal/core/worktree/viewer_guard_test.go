package worktree

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestViewerLiteralOpenAndLayerIsolation(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip(err)
	}
	a, b := t.TempDir(), t.TempDir()
	name := "~/Documents/private.txt"
	inside := filepath.Join(b, filepath.FromSlash(name))
	if err := os.MkdirAll(filepath.Dir(inside), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(inside, []byte("repo\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(a, "dir"), 0700); err != nil {
		t.Fatal(err)
	}
	names := []string{"dir", name, "../outside"}
	if os.Symlink(inside, filepath.Join(b, "link")) == nil {
		names = append(names, "link")
	}
	v, err := LayerViewer(a, b, names)
	if err != nil {
		t.Fatal(err)
	}
	if len(v.Files) != len(names) {
		t.Fatal(v.Files)
	}
	for i, n := range names {
		if v.Files[i].Path != n {
			t.Fatal(v.Files)
		}
		p, e := v.OpenPath(i)
		_, cur, err := v.Read(i)
		if n == name {
			if e != nil || p != inside || err != nil || string(cur) != "repo\n" || v.Files[i].Added != 1 {
				t.Fatalf("open %q %v, read %q %v", p, e, cur, err)
			}
		} else if e == nil || err == nil || len(cur) != 0 {
			t.Fatalf("unsafe open/read %s: %v, %v", n, e, err)
		}
	}
	// The file may have changed since the index was built.
	if err := os.Rename(filepath.Join(b, "~"), filepath.Join(b, "moved")); err != nil {
		t.Fatal(err)
	}
	if os.Symlink(a, filepath.Join(b, "~")) == nil {
		if err := os.Mkdir(filepath.Join(a, "Documents"), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(a, "Documents", "private.txt"), []byte("outside"), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := v.OpenPath(1); err == nil {
			t.Fatal("followed a replaced parent outside the root")
		}
	}
}

func TestViewerDeferredDeletedBlob(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip(err)
	}
	root := t.TempDir()
	run := func(args ...string) {
		cmd := exec.Command("git", append([]string{"-C", root, "-c", "user.name=test", "-c", "user.email=test@example.invalid"}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%s %v", out, err)
		}
	}
	run("init", "-q")
	path := filepath.Join(root, "large.js")
	data := strings.Repeat("x", 2<<20+1)
	if err := os.WriteFile(path, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	run("add", "large.js")
	run("commit", "-qm", "base")
	if err := os.Rename(path, filepath.Join(root, "untracked")); err != nil {
		t.Fatal(err)
	}
	v, err := OpenViewer(Info{Path: root, Base: "HEAD"})
	if err != nil {
		t.Fatal(err)
	}
	if len(v.Files) != 2 {
		t.Fatal(v.Files)
	}
	for i := range v.Files {
		if x, y, e := v.ReadSmall(i); !errors.Is(e, ErrViewerLarge) || x != nil || y != nil {
			t.Fatalf("auto read %d: %v", i, e)
		}
		x, y, e := v.Read(i)
		if e != nil || string(x)+string(y) != data {
			t.Fatalf("manual read %d: %v", i, e)
		}
	}
}

// The viewer reads base files long after it opened, so a checkout whose
// metadata is rewritten in between must be refused then too.
func TestViewerLinkedRejectsForeignMetadata(t *testing.T) {
	parent := t.TempDir()
	repo, err := CreateProject(context.Background(), parent, "repo", "")
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(repo, "gone.txt"), []byte("base\n"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"add", "gone.txt"}, {"-c", "user.name=test", "-c", "user.email=test@example.invalid", "commit", "-qm", "base"}} {
		if _, err = git(repo, args...); err != nil {
			t.Fatal(err)
		}
	}
	info, err := Create(repo, parent, "task", "alcove/task")
	if err != nil {
		t.Fatal(err)
	}
	if err = os.Remove(filepath.Join(info.Path, "gone.txt")); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(info.Path, "new.txt"), []byte("hi\n"), 0600); err != nil {
		t.Fatal(err)
	}
	v, err := OpenLinkedViewer(*info, repo)
	if err != nil || len(v.Files) != 2 || !v.Uncommitted || v.Files[1].Added != 1 {
		t.Fatal(v, err)
	}
	if old, _, err := v.Read(0); err != nil || string(old) != "base\n" {
		t.Fatalf("%q %v", old, err)
	}
	if err = os.WriteFile(filepath.Join(info.Path, ".git"), []byte("gitdir: "+filepath.Join(repo, ".git")+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, _, err = v.Read(0); err == nil || !strings.Contains(err.Error(), "元数据") {
		t.Fatal(err)
	}
	if _, err = OpenLinkedViewer(*info, repo); err == nil || !strings.Contains(err.Error(), "元数据") {
		t.Fatal(err)
	}
}
