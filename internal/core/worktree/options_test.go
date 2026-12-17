package worktree

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func optionRepo(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	for _, args := range [][]string{{"init", "-q"}, {"config", "user.name", "test"}, {"config", "user.email", "test@example.invalid"}} {
		if _, err := git(root, args...); err != nil {
			t.Fatal(err)
		}
	}
	for _, file := range []string{"one/file", "two/file", "top", ".gitignore"} {
		content := file
		if file == ".gitignore" {
			content = "cache/\nlocal/\n"
		}
		writeOptionFile(t, root, file, content)
	}
	if _, err := git(root, "add", "."); err != nil {
		t.Fatal(err)
	}
	if _, err := git(root, "commit", "-qm", "base"); err != nil {
		t.Fatal(err)
	}
	return root
}
func writeOptionFile(t *testing.T, root, path, data string) {
	t.Helper()
	name := filepath.Join(root, path)
	if err := os.MkdirAll(filepath.Dir(name), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(name, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
}

func TestTaskOptionsSparseAndCatalog(t *testing.T) {
	root := optionRepo(t)
	parent := t.TempDir()
	base, _ := git(root, "rev-parse", "HEAD")
	if _, err := git(root, "commit", "--allow-empty", "-qm", "next"); err != nil {
		t.Fatal(err)
	}
	if _, err := git(root, "branch", "custom"); err != nil {
		t.Fatal(err)
	}
	info, err := CreateTask(root, parent, "task", ".", Options{Base: base[:10], Prefix: "team/", Branch: "custom", Sparse: []string{"one"}})
	if err != nil {
		t.Fatal(err)
	}
	if info.Branch != "custom-2" || info.Base != base {
		t.Fatal(info)
	}
	if _, err := os.Stat(filepath.Join(info.Path, "one", "file")); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(info.Path, "two", "file")); !os.IsNotExist(err) {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, "two", "file")); err != nil {
		t.Fatal(err)
	}
	if dirty, n, err := Status(info, root); err != nil || dirty || n != 0 {
		t.Fatal(dirty, n, err)
	}
	common, _ := CommonDir(root)
	if _, err := GitWritable(info.Path, common); err != nil {
		t.Fatal(err)
	}
	_, list, err := Catalog(root)
	if err != nil || len(list) != 1 || list[0].Branch != info.Branch {
		t.Fatal(list, err)
	}
	if err := Remove(info, root, false); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []Options{{Base: "--help"}, {Branch: "--detach"}, {Sparse: []string{"../out"}}} {
		if _, err := CreateTask(root, parent, "bad", ".", bad); err == nil {
			t.Fatal(bad)
		}
	}
}

func TestProjectPathsAndHooks(t *testing.T) {
	root := optionRepo(t)
	writeOptionFile(t, root, "orca.yaml", "scripts: {setup: exit 1}")
	setup := "printf '%s' \"$MODE:$ORCA_WORKSPACE_NAME\" > result"
	archive := "echo done > archived"
	if runtime.GOOS == "windows" {
		setup = "echo %MODE%:%ORCA_WORKSPACE_NAME%>result"
		archive = "echo done >archived"
	}
	writeOptionFile(t, root, "alcove.yaml", "scripts:\n  setup: |\n    "+setup+"\n  archive: |\n    "+archive+"\nenv: {MODE: dev}\nworktree:\n  sharedDirectories: [cache, one, ../out]\n  include: ['local/*.txt', 'loose', '../out', 'alias', '.git/config']\n")
	writeOptionFile(t, root, "local/a.txt", "yes")
	writeOptionFile(t, root, "local/b", "other")
	writeOptionFile(t, root, ".worktreeinclude", "local/b\n")
	writeOptionFile(t, root, "cache/data", "keep")
	writeOptionFile(t, root, "loose", "untracked")
	if runtime.GOOS != "windows" {
		if err := os.Symlink(filepath.Join(root, "loose"), filepath.Join(root, "alias")); err != nil {
			t.Fatal(err)
		}
	}
	p, err := ReadProject(root)
	if err != nil || p == nil || p.File != "alcove.yaml" {
		t.Fatal(p, err)
	}
	info, err := CreateTask(root, t.TempDir(), "task", ".", Options{Prefix: "dev/"})
	if err != nil || info.Branch != "dev/task" {
		t.Fatal(info, err)
	}
	if err := p.Populate(root, info); err != nil {
		t.Fatal(err)
	}
	if err := p.Run(root, info, false); err != nil {
		t.Fatal(err)
	}
	if err := p.Run(root, info, true); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"cache/data", "local/a.txt", "local/b", "loose", "result", "archived"} {
		b, err := os.ReadFile(filepath.Join(info.Path, name))
		if err != nil || name == "result" && string(b[:8]) != "dev:task" {
			t.Fatal(name, string(b), err)
		}
	}
	if _, err := os.Lstat(filepath.Join(info.Path, "alias")); !os.IsNotExist(err) {
		t.Fatal("copied symlink")
	}
	if len(info.Links) != 1 || info.Links[0] != "cache" {
		t.Fatal(info.Links)
	}
	if err := Remove(info, root, true); err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(filepath.Join(root, "cache/data")); err != nil || string(b) != "keep" {
		t.Fatal(err)
	}
}

func TestRejectUnsafeSparseConfig(t *testing.T) {
	root := t.TempDir()
	writeOptionFile(t, root, "config.worktree", "[core]\nsparseCheckout = true\nfsmonitor = command\n")
	if safeSparseConfig(filepath.Join(root, "config.worktree")) {
		t.Fatal("accepted fsmonitor")
	}
}

func TestProjectFromSelectedCommit(t *testing.T) {
	root := optionRepo(t)
	writeOptionFile(t, root, "alcove.yaml", "scripts: {setup: echo selected}")
	if _, err := git(root, "add", "alcove.yaml"); err != nil {
		t.Fatal(err)
	}
	if _, err := git(root, "commit", "-qm", "new hook"); err != nil {
		t.Fatal(err)
	}
	sha, err := ResolveBase(root, "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	writeOptionFile(t, root, "alcove.yaml", "scripts: {setup: echo main}")
	selected, err := ReadProjectAt(root, sha)
	if err != nil || selected == nil || selected.Scripts.Setup != "echo selected" {
		t.Fatal(selected, err)
	}
	local, err := ReadProject(root)
	if err != nil || local.Digest == selected.Digest {
		t.Fatal(local, err)
	}
}

func TestTaskBranchPrefixes(t *testing.T) {
	root := optionRepo(t)
	for _, tc := range []struct {
		o    Options
		want string
	}{
		{Options{Prefix: " /team//feature/ "}, "team/feature/task"},
		{Options{Prefix: "dev"}, "dev/task"},
		{Options{Prefix: "dev", GitUser: true}, "test/task"},
		{Options{Branch: "manual", GitUser: true}, "manual"},
		{Options{}, "task"},
	} {
		if got := tc.o.branchName(root, "task"); got != tc.want {
			t.Errorf("branch %q, want %q", got, tc.want)
		}
	}
}
