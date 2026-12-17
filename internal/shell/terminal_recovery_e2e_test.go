//go:build e2e && !windows

package shell

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/tasks"
	"github.com/yiyiSmallti/precinct-alcove/internal/runtime/events"
	"github.com/yiyiSmallti/precinct-alcove/internal/termsess"
)

// An unclean exit leaves the task running and conversation.json behind the
// transcript. The reopened window must show the tail and mark the task exited.
func TestWindowReopensTranscriptTailAfterCrash(t *testing.T) {
	a, err := app.New(app.Config{DataDir: t.TempDir(), Secrets: &memSecrets{m: map[string][]byte{}}})
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	w, err := a.Workspaces.Create("崩溃恢复", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	const id = "term-crash"
	path := filepath.Join(w.Dir, "transcript.jsonl")
	const transcript = `{"type":"user","message":{"content":"saved before crash"}}
{"type":"assistant","message":{"content":"tail after last snapshot"}}
`
	if err := os.WriteFile(path, []byte(transcript), 0o600); err != nil {
		t.Fatal(err)
	}
	meta := tasks.Task{ID: id, Title: "崩溃恢复", Runtime: tasks.RuntimeTerminal,
		Terminal:  &tasks.Terminal{Program: termsess.Claude, Transcript: path, RepoSession: "previous-run"},
		CreatedAt: time.Now(), UpdatedAt: time.Now()}
	if err := a.Tasks.Put(w.ID, meta); err != nil {
		t.Fatal(err)
	}
	rec := termsess.Records{Dir: a.TerminalDir(id)}
	if err := rec.SaveConversation(events.Snapshot{Seq: 1, Entries: []events.Entry{{Kind: events.User, Text: "saved before crash"}}}); err != nil {
		t.Fatal(err)
	}
	s := New(a)
	s.Load()
	defer s.saves.pending.Wait()
	tt := ui.NewTester(s.View, 1280, 860)
	s.mu.Lock()
	v := s.view(w.ID)
	s.focus(w.ID)
	s.openTask(v, id)
	s.mu.Unlock()
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		tt.Frame()
		s.mu.Lock()
		task := v.tasks[id]
		visible := task != nil && task.meta.Terminal.Exited && len(task.session.Entries) == 2 &&
			task.session.Entries[1].Text == "tail after last snapshot"
		s.mu.Unlock()
		if visible {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("reopened window did not recover both exit status and the transcript tail")
		}
	}
	if got, ok := a.Export.Lookup(w.ID, id, ""); ok {
		t.Fatalf("this baseline unexpectedly exported the window terminal into sessexport: %+v", got)
	}
}
