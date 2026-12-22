package worktree

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func pausedGit(t *testing.T, op string, linked bool) (*ConflictState, func() *ConflictState) {
	t.Helper()
	dir, run, write := conflictRepo(t)
	write(".gitattributes", "* conflict-marker-size=5\n")
	run("add", ".gitattributes")
	run("commit", "-m", "attributes")
	run("switch", "-c", "other")
	write("中文 a", "other\n")
	run("commit", "-am", "other")
	run("switch", "main")
	write("中文 a", "mine\n")
	run("commit", "-am", "mine")
	root := dir
	var wt *Info
	if linked {
		var err error
		wt, err = Create(dir, t.TempDir(), "guard", "alcove/guard")
		if err != nil {
			t.Fatal(err)
		}
		root = wt.Path
	}
	if _, err := git(root, op, "other"); err == nil {
		t.Fatal("expected conflict")
	}
	load := func() *ConflictState {
		s, err := InspectConflicts(dir, wt)
		if err != nil || s.Operation != op {
			t.Fatalf("state %+v %v", s, err)
		}
		return s
	}
	return load(), load
}

func TestReviewShortMarkersMarkdown(t *testing.T) {
	s, refresh := pausedGit(t, "merge", false)
	f, err := s.Load("中文 a")
	if err != nil {
		t.Fatal(err)
	}
	blocks, marked := f.Blocks(f.Text)
	if !marked || len(blocks) != 1 || blocks[0].Mine != "mine\n" || !strings.HasPrefix(f.Text, "<<<<< ") {
		t.Fatal(f.Text)
	}
	if s.Resolve(f, f.Text, "") == nil {
		t.Fatal("staged markers")
	}
	heading := "标题\n=======\n另一个标题\n================\n"
	if _, marked := ConflictBlocks(heading); marked {
		t.Fatal("Markdown heading")
	}
	if err := s.Resolve(f, heading, ""); err != nil {
		t.Fatal(err)
	}
	if err := refresh().Finish(false); err != nil {
		t.Fatal(err)
	}
}

func TestReviewAbortProtectsChanges(t *testing.T) {
	s, refresh := pausedGit(t, "rebase", false)
	path := filepath.Join(s.Root, "中文 [a]")
	if err := os.WriteFile(path, []byte("local edit"), 0644); err != nil {
		t.Fatal(err)
	}
	for _, state := range []*ConflictState{s, refresh()} {
		if err := state.Finish(true); err == nil || !strings.Contains(err.Error(), "未暂存") {
			t.Fatal(err)
		}
		if b, err := os.ReadFile(path); err != nil || string(b) != "local edit" {
			t.Fatal("lost change")
		}
	}
}

func TestReviewRejectsRebaseExec(t *testing.T) {
	s, refresh := pausedGit(t, "rebase", true)
	f, err := s.Load("中文 a")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Resolve(f, "resolved\n", ""); err != nil {
		t.Fatal(err)
	}
	s = refresh()
	path := filepath.Join(s.admin, "rebase-merge", "git-rebase-todo")
	for _, line := range []string{"exec echo unsafe > ran", "  x\techo unsafe > ran", "# harmless\nexec true"} {
		if err := os.WriteFile(path, []byte(line+"\n"), 0600); err != nil {
			t.Fatal(err)
		}
		if err := s.Finish(false); err == nil || !strings.Contains(err.Error(), "待办") {
			t.Fatal(err)
		}
		if _, err := os.Stat(filepath.Join(s.Root, "ran")); !os.IsNotExist(err) {
			t.Fatal("executed an untrusted command")
		}
	}
	if err := os.WriteFile(path, nil, 0600); err != nil {
		t.Fatal(err)
	}
	if err := refresh().Finish(false); err != nil {
		t.Fatal(err)
	}
}

func TestReviewCancelHook(t *testing.T) {
	s, refresh := pausedGit(t, "merge", false)
	f, err := s.Load("中文 a")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Resolve(f, "resolved\n", ""); err != nil {
		t.Fatal(err)
	}
	s = refresh()
	hook := filepath.Join(s.admin, "hooks", "pre-commit")
	if err := os.MkdirAll(filepath.Dir(hook), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(hook, []byte("#!/bin/sh\necho started > hook-running\nsleep 40\n"), 0755); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- s.FinishContext(ctx, false) }()
	for {
		if _, err := os.Stat(filepath.Join(s.Root, "hook-running")); err == nil {
			break
		}
		select {
		case err := <-done:
			t.Fatalf("hook never started: %v", err)
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case <-time.After(20 * time.Millisecond):
		}
	}
	if _, err := beginReviewWrite(s.repo); err == nil {
		t.Fatal("concurrent mutation")
	}
	unlock, err := beginReviewWrite(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	unlock()
	cancel()
	select {
	case err := <-done:
		if err == nil || !strings.Contains(err.Error(), "取消") {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("blocked on Git hook")
	}
	unlock, err = beginReviewWrite(s.repo)
	if err != nil {
		t.Fatal(err)
	}
	unlock()
}
