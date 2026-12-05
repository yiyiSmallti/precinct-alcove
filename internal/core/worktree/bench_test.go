package worktree

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// benchRepo makes a repository with files files and one commit.
func benchRepo(b *testing.B, files int) string {
	b.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		b.Skip("no git")
	}
	dir := b.TempDir()
	run := func(args ...string) {
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=b", "GIT_AUTHOR_EMAIL=b@x", "GIT_COMMITTER_NAME=b", "GIT_COMMITTER_EMAIL=b@x")
		if out, err := cmd.CombinedOutput(); err != nil {
			b.Fatalf("git %v: %v: %s", args, err, out)
		}
	}
	run("init", "-q", "-b", "main")
	for i := 0; i < files; i++ {
		p := filepath.Join(dir, fmt.Sprintf("src/pkg%02d/file%03d.go", i%20, i))
		os.MkdirAll(filepath.Dir(p), 0o755)
		os.WriteFile(p, []byte(strings.Repeat(fmt.Sprintf("line %d\n", i), 50)), 0o644)
	}
	os.WriteFile(filepath.Join(dir, ".gitignore"), []byte("node_modules/\n.env\n"), 0o644)
	os.MkdirAll(filepath.Join(dir, "node_modules", "dep"), 0o755)
	os.WriteFile(filepath.Join(dir, ".env"), []byte("A=1\n"), 0o644)
	run("add", "-A")
	run("commit", "-q", "-m", "init")
	return dir
}

// BenchmarkAvailable is the check the composer makes when a workspace opens.
func BenchmarkAvailable(b *testing.B) {
	dir := benchRepo(b, 10)
	for b.Loop() {
		if _, err := Available(dir); err != nil {
			b.Fatal(err)
		}
	}
}

// BenchmarkCreateRemove is a task worktree's life: create (with dependency
// links), status, remove.
func BenchmarkCreateRemove(b *testing.B) {
	repo := benchRepo(b, 200)
	root := b.TempDir()
	i := 0
	for b.Loop() {
		i++
		name := fmt.Sprintf("t%d", i)
		info, err := Create(repo, root, name, "alcove/"+name)
		if err != nil {
			b.Fatal(err)
		}
		if dirty, _, err := Status(info, repo); err != nil || dirty {
			b.Fatalf("status %v %v", dirty, err)
		}
		if err := Remove(info, repo, true); err != nil {
			b.Fatal(err)
		}
	}
}

// BenchmarkDiffWorktree is opening a task's diff view.
func BenchmarkDiffWorktree(b *testing.B) {
	repo := benchRepo(b, 200)
	info, err := Create(repo, b.TempDir(), "d", "alcove/d")
	if err != nil {
		b.Fatal(err)
	}
	for i := 0; i < 40; i++ {
		p := filepath.Join(info.Path, fmt.Sprintf("src/pkg%02d/file%03d.go", i%20, i))
		os.WriteFile(p, []byte(strings.Repeat(fmt.Sprintf("changed %d\n", i), 60)), 0o644)
	}
	for i := 0; i < 10; i++ {
		os.WriteFile(filepath.Join(info.Path, fmt.Sprintf("new%d.txt", i)), []byte(strings.Repeat("new\n", 100)), 0o644)
	}
	b.ReportAllocs()
	for b.Loop() {
		d, err := DiffWorktree(info)
		if err != nil {
			b.Fatal(err)
		}
		if len(d.Files) != 50 || !d.Uncommitted {
			b.Fatalf("files %d", len(d.Files))
		}
	}
}

// BenchmarkParseGitDiff is the parsing half of the diff view, on a large diff.
func BenchmarkParseGitDiff(b *testing.B) {
	var sb strings.Builder
	for f := 0; f < 200; f++ {
		fmt.Fprintf(&sb, "diff --git a/f%d.go b/f%d.go\nindex 1111111..2222222 100644\n--- a/f%d.go\n+++ b/f%d.go\n@@ -1,40 +1,40 @@\n", f, f, f, f)
		for l := 0; l < 40; l++ {
			fmt.Fprintf(&sb, "-old line %d of file %d\n+new line %d of file %d\n context\n", l, f, l, f)
		}
	}
	raw := sb.String()
	b.SetBytes(int64(len(raw)))
	b.ReportAllocs()
	for b.Loop() {
		if n := len(parseGitDiff(raw)); n != 200 {
			b.Fatal(n)
		}
	}
}
