package worktree

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestViewerLazyFiles(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip(err)
	}
	dir := t.TempDir()
	gitRun := func(args ...string) {
		cmd := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=test", "-c", "user.email=test@example.invalid", "-c", "core.autocrlf=false"}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%v: %s", err, out)
		}
	}
	write := func(name, data string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	gitRun("init", "-q")
	write("旧 名.go", "package a\n")
	write("large", "before\n")
	write("img.png", "a\x00b")
	gitRun("add", "-A")
	gitRun("commit", "-qm", "base")
	gitRun("mv", "旧 名.go", "new name.go")
	write("large", strings.Repeat("x\n", 12001))
	write("img.png", "b\x00c")
	write("new file", strings.Repeat("abc\n", 6001))
	v, err := OpenViewer(Info{Path: dir, Base: "HEAD"})
	if err != nil {
		t.Fatal(err)
	}
	if len(v.Files) != 4 || !v.Uncommitted {
		t.Fatalf("%+v", v)
	}
	for i, f := range v.Files {
		if f.Text != "" || f.TooBig {
			t.Fatal(f)
		}
		old, cur, err := v.Read(i)
		if err != nil {
			t.Fatal(err)
		}
		switch f.Path {
		case "new name.go":
			if f.OldPath != "旧 名.go" || string(old) != string(cur) || len(old) == 0 {
				t.Fatal(f)
			}
		case "img.png":
			if !f.Binary || string(old) != "a\x00b" || string(cur) != "b\x00c" {
				t.Fatal(f)
			}
		case "large":
			if f.Added != 12001 || string(old) != "before\n" || len(cur) != 24002 {
				t.Fatal(f)
			}
		case "new file":
			if f.Added != 6001 || len(old) != 0 || len(cur) != 24004 {
				t.Fatal(f)
			}
		default:
			t.Fatal(f)
		}
	}
}

func TestViewerLayerAndBoundaries(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip(err)
	}
	a, b := t.TempDir(), t.TempDir()
	if err := os.WriteFile(filepath.Join(b, "added"), []byte("1\n2\n"), 0600); err != nil {
		t.Fatal(err)
	}
	v, err := LayerViewer(a, b, []string{"added"})
	if err != nil {
		t.Fatal(err)
	}
	if len(v.Files) != 1 || v.Files[0].Added != 2 {
		t.Fatal(v.Files)
	}
	x, y, err := v.Read(0)
	if err != nil || x != nil || string(y) != "1\n2\n" {
		t.Fatal(x, y, err)
	}
	if _, err := viewerRead(b, "../escape"); err == nil {
		t.Fatal("escaped root")
	}
	if os.Symlink(filepath.Join(b, "added"), filepath.Join(a, "link")) == nil {
		if _, err := viewerRead(a, "link"); err == nil {
			t.Fatal("followed link")
		}
	}
}
