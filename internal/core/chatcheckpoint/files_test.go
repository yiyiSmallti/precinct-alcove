package chatcheckpoint

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestCheckpoint(t *testing.T) {
	for _, git := range []bool{false, true} {
		t.Run(map[bool]string{false: "folder", true: "git"}[git], func(t *testing.T) {
			parent := t.TempDir()
			s := Store{t.TempDir(), filepath.Join(parent, "src")}
			must := func(err error) {
				t.Helper()
				if err != nil {
					t.Fatal(err)
				}
			}
			must(os.Mkdir(s.Dir, 0755))
			run := func(args ...string) string {
				t.Helper()
				c := exec.Command("git", args...)
				c.Dir = s.Dir
				b, err := c.CombinedOutput()
				if err != nil {
					t.Fatal(err, string(b))
				}
				return string(b)
			}
			write := func(name, text string) { must(os.WriteFile(filepath.Join(s.Dir, name), []byte(text), 0644)) }
			read := func(name string) string {
				b, err := os.ReadFile(filepath.Join(s.Dir, name))
				must(err)
				return string(b)
			}
			const name = "中文 空格"
			write(name, "staged")
			write("../outside", "stay")
			if git {
				run("init", "-q", parent)
				write(".gitignore", "ignored\n")
				write("ignored", "start")
				run("add", "--", name)
			}
			write(name, "before\x00\r\n")
			write("deleted", "old")
			must(s.Capture(t.Context(), "one"))
			if !s.Available("one") {
				t.Fatal("missing checkpoint")
			}
			write(name, "after")
			must(os.Remove(filepath.Join(s.Dir, "deleted")))
			write("new", "new")
			if git {
				write("ignored", "stay")
				if run("show", refPrefix+key("one")+":"+name) != "before\x00\r\n" {
					t.Fatal("wrong tree")
				}
			}
			r, err := s.Prepare(t.Context(), "one")
			must(err)
			if r.Changed() != 3 || r.Deleted != 1 {
				t.Fatalf("%v", r.changes)
			}
			fail := errors.New("failed task update")
			if !errors.Is(r.Apply(func() error { return fail }), fail) || read(name) != "after" || read("new") != "new" {
				t.Fatal("rollback")
			}
			must(r.Apply(func() error { return nil }))
			if read(name) != "before\x00\r\n" || read("deleted") != "old" || read("../outside") != "stay" {
				t.Fatal("bad restore")
			}
			if _, err := os.Stat(filepath.Join(s.Dir, "new")); !os.IsNotExist(err) {
				t.Fatal("extra file")
			}
			if git && (run("show", ":src/"+name) != "staged" || read("ignored") != "stay") {
				t.Fatal("touched index or ignored files")
			}
		})
	}
}

func TestCheckpointRefusesMovedTarget(t *testing.T) {
	s := Store{t.TempDir(), t.TempDir()}
	p := filepath.Join(s.Dir, "file")
	if err := os.WriteFile(p, []byte("before"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := s.Capture(t.Context(), "id"); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(p); err != nil {
		t.Fatal(err)
	}
	r, err := s.Prepare(t.Context(), "id")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte("someone else"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := r.Apply(func() error { return nil }); err == nil {
		t.Fatal("overwrote later edit")
	}
	if err := os.Remove(p); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(s.Home, "outside"), p); err != nil {
		t.Skip(err)
	}
	if _, err := s.Prepare(t.Context(), "id"); err == nil {
		t.Fatal("accepted symlink")
	}
}

func TestCheckpointChangedIgnoreAndLock(t *testing.T) {
	s := Store{t.TempDir(), t.TempDir()}
	if err := exec.Command("git", "init", "-q", s.Dir).Run(); err != nil {
		t.Fatal(err)
	}
	write := func(name, body string) {
		if err := os.WriteFile(filepath.Join(s.Dir, name), []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write(".gitignore", "local-only\n")
	write("local-only", "private")
	if err := s.Capture(t.Context(), "before"); err != nil {
		t.Fatal(err)
	}
	write(".gitignore", "")
	r, err := s.Prepare(t.Context(), "before")
	if err != nil {
		t.Fatal(err)
	}
	if r.Deleted != 0 || r.Changed() != 1 {
		t.Fatal("would delete previously ignored file", r.changes)
	}
	write(".git/index.lock", "")
	if err := r.Apply(func() error { return nil }); err == nil {
		t.Fatal("missed Git lock")
	}
}
