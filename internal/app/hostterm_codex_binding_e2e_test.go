//go:build e2e

package app

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/tasks"
	"github.com/yiyiSmallti/precinct-alcove/internal/termsess"
)

// A hook may supply only the agent id. The follower must keep that identity
// even if another session in the same folder wrote a newer rollout.
func TestHostCodexTranscriptUsesHookIdentity(t *testing.T) {
	a, err := New(Config{DataDir: t.TempDir(), Secrets: &memSecrets{m: map[string][]byte{}}})
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	h := NewHostTerminals(a)
	w, err := a.Workspaces.Create("项目", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	home := t.TempDir()
	t.Setenv("CODEX_HOME", home)
	dir := filepath.Join(home, "sessions", now.Format("2006/01/02"))
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	write := func(id string, at time.Time) string {
		t.Helper()
		line, err := json.Marshal(map[string]any{"type": "session_meta", "payload": map[string]any{"id": id, "cwd": w.Dir, "timestamp": at}})
		if err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(dir, "rollout-"+id+".jsonl")
		if err := os.WriteFile(path, append(line, '\n'), 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	own := write("own-session", now)
	write("other-session", now.Add(time.Millisecond))
	term := &hostTerm{ws: w.ID, id: "term-codex", program: termsess.Codex, dir: w.Dir, since: now, stop: make(chan struct{}),
		rec: &termsess.Records{Dir: a.TerminalDir("term-codex")}, conv: termsess.NewConversation(termsess.Codex)}
	if err := a.Tasks.Put(w.ID, tasks.Task{ID: term.id, Terminal: &tasks.Terminal{Program: termsess.Codex}}); err != nil {
		t.Fatal(err)
	}
	h.hook(term, &termsess.Hook{Event: "UserPromptSubmit", Payload: json.RawMessage(`{"session_id":"own-session"}`)})
	// Run the follower's final read, through the same binding code as its live reads.
	close(term.stop)
	term.ended.Add(1)
	h.follow(term)
	meta, ok := a.Tasks.Get(w.ID, term.id)
	if !ok || meta.Terminal.AgentSession != "own-session" || meta.Terminal.Transcript != own {
		t.Fatalf("host persisted the wrong binding: %+v", meta.Terminal)
	}
}
