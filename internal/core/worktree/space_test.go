package worktree

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestSpaceEvidence(t *testing.T) {
	parent := t.TempDir()
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	root, err := CreateProject(context.Background(), parent, "repo", "")
	if err != nil {
		t.Fatal(err)
	}
	run := func(dir string, args ...string) {
		cmd := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=test", "-c", "user.email=t@example.invalid"}, args...)...)
		if b, e := cmd.CombinedOutput(); e != nil {
			t.Fatalf("%v: %v %s", args, e, b)
		}
	}
	if err = os.WriteFile(filepath.Join(root, ".gitignore"), []byte(".env\nnode_modules/\n"), 0600); err != nil {
		t.Fatal(err)
	}
	run(root, "add", ".gitignore")
	run(root, "commit", "-m", "setup")
	if err = os.Mkdir(filepath.Join(root, "node_modules"), 0700); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(root, "node_modules", "module"), make([]byte, 1<<20), 0600); err != nil {
		t.Fatal(err)
	}
	info, err := Create(root, parent, "tree", "alcove/tree")
	if err != nil {
		t.Fatal(err)
	}
	inspect := func() Space {
		x, e := InspectSpace(info, root)
		if e != nil {
			t.Fatal(e)
		}
		return x
	}
	x := inspect()
	if x.Dirty || x.Ignored || !x.Merged || !x.Unchanged || x.Bytes <= 0 || x.Bytes >= 1<<20 || x.Unpushed != 0 {
		t.Fatalf("%+v", x)
	}
	if err = os.WriteFile(filepath.Join(info.Path, "file"), []byte("new"), 0600); err != nil {
		t.Fatal(err)
	}
	if !inspect().Dirty {
		t.Fatal("untracked omitted")
	}
	if _, err = Reclaim(info, root, x); err == nil {
		t.Fatal("stale approval")
	}
	run(info.Path, "add", "file")
	run(info.Path, "commit", "-m", "work")
	x = inspect()
	if x.Dirty || x.Merged || x.Unchanged || x.Unpushed != 1 {
		t.Fatalf("%+v", x)
	}
	run(root, "update-ref", "refs/remotes/origin/topic", x.Head)
	if inspect().Unpushed != 0 {
		t.Fatal("remote commit counted as local")
	}
	if err = os.WriteFile(filepath.Join(info.Path, ".env"), []byte("test"), 0600); err != nil {
		t.Fatal(err)
	}
	x = inspect()
	if !x.Ignored {
		t.Fatal("ignored omitted")
	}
	if _, err = Reclaim(info, root, x); err != nil {
		t.Fatal(err)
	}
	run(root, "show-ref", "--verify", "refs/heads/"+info.Branch)
	if _, err = os.Stat(filepath.Join(root, "node_modules", "module")); err != nil {
		t.Fatal(err)
	}
}

func TestSpaceProject(t *testing.T) {
	p := t.TempDir()
	ctx := context.Background()
	src, err := CreateProject(ctx, p, "original", "")
	if err != nil {
		t.Fatal(err)
	}
	clone, err := CreateProject(ctx, p, "clone", src)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = Available(clone); err != nil {
		t.Fatal(err)
	}
	for _, test := range [][2]string{{"original", ""}, {"../bad", ""}, {"bad", "https://user:pass@example.invalid/repo"}, {"bad", "ext::command"}} {
		if _, err = CreateProject(ctx, p, test[0], test[1]); err == nil {
			t.Fatal(test)
		}
	}
}
