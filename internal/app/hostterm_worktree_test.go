package app

import (
	"path/filepath"
	"testing"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/tasks"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/worktree"
	"github.com/yiyiSmallti/precinct-alcove/internal/termsess"
)

func TestHostTerminalWorktree(t *testing.T) {
	a, err := New(Config{DataDir: t.TempDir(), Secrets: &memSecrets{m: map[string][]byte{}}, MeshListenAddr: "-"})
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	h := NewHostTerminals(a)
	root := t.TempDir()
	parent := tasks.Task{ID: "chat-1", Worktree: &worktree.Info{Path: t.TempDir(), Rel: "src/app"}}
	if err := a.Tasks.Put("ws", parent); err != nil {
		t.Fatal(err)
	}
	term := tasks.Task{Terminal: &tasks.Terminal{Program: termsess.Shell}}
	if _, err := h.terminalWorkDir("other", root, parent.ID, &term); err == nil {
		t.Fatal("accepted cross-workspace task")
	}
	if cwd, err := h.terminalWorkDir("ws", root, "", &term); err != nil || cwd != root {
		t.Fatalf("plain cwd %s: %v", cwd, err)
	}
	for _, id := range []string{parent.ID, ""} {
		if cwd, err := h.terminalWorkDir("ws", root, id, &term); err != nil || cwd != filepath.Join(parent.Worktree.Path, "src", "app") {
			t.Fatalf("task %q cwd %s: %v", id, cwd, err)
		}
	}
}
