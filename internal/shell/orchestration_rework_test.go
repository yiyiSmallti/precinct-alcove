package shell

import (
	"runtime"
	"strings"
	"testing"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/credentials"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/tasks"
)

// A session the alcove command asked for whose program is not there leaves
// no card behind: its worktree is taken back too. One that started is on
// record by the time StartTerminal returns.
func TestWindowForgetsFailedStart(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("/bin/sh")
	}
	t.Setenv("SHELL", "/bin/sh")
	s, _ := newShell(t)
	w, err := s.App.CreateWorkspace(t.Context(), "项目", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := s.StartTerminal(t.Context(), app.TerminalStart{Workspace: w.ID, Session: "term-none", Program: "no-such-agent"}); err == nil {
		t.Fatal("it started")
	}
	s.mu.Lock()
	left := s.views[w.ID].tasks["term-none"]
	s.mu.Unlock()
	if _, saved := s.App.Tasks.Get(w.ID, "term-none"); left != nil || saved {
		t.Fatal("its card is still there")
	}
	t.Cleanup(func() { s.HangUpTerminals() })
	if err := s.StartTerminal(t.Context(), app.TerminalStart{Workspace: w.ID, Session: "term-sh", Program: "shell"}); err != nil {
		t.Fatal(err)
	}
	if _, ok := s.App.Tasks.Get(w.ID, "term-sh"); !ok {
		t.Fatal("started, but not on record")
	}
}

// A task started on a model of its own says so where the chip would offer
// the settings' choice, which does not reach it.
func TestTaskShowsItsOwnModel(t *testing.T) {
	s, tt := newShell(t)
	v := taskPage(t, s, t.TempDir())
	s.mu.Lock()
	s.creds = []credentials.Credential{{ID: "c1", Label: "甲", Provider: "deepseek-official"}, {ID: "c2", Label: "乙", Provider: "custom", Model: "my-model", Models: []string{"my-model"}}}
	s.settings.DefaultCredential = "c1"
	v.tasks["chat-w"] = s.addTask(v, tasks.Task{ID: "chat-w", Title: "执行者", Runtime: "index", Model: &tasks.ModelPick{Credential: "c2", Model: "my-model"}})
	s.mu.Unlock()
	openPage(s, v, "chat-w")
	shows := func() bool {
		tt.Frame()
		for _, text := range tt.Texts() {
			if strings.HasPrefix(text, "my-model") {
				return true
			}
		}
		return false
	}
	if !shows() {
		t.Fatal(tt.Texts())
	}
	s.mu.Lock()
	if got := s.askedModel(v); got != "my-model" {
		t.Errorf("asked for %s", got)
	}
	s.creds = s.creds[:1] // the account is gone: the settings' choice runs it
	s.mu.Unlock()
	if shows() {
		t.Fatal("still names a model that is gone")
	}
}
