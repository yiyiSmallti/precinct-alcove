//go:build e2e

package termsess

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// Two rollouts created in one folder before the first hook are ambiguous.
func TestCodexTranscriptWaitsForIdentity(t *testing.T) {
	home, ws := t.TempDir(), t.TempDir()
	t.Setenv("CODEX_HOME", home)
	now := time.Now().UTC()
	dir := filepath.Join(home, "sessions", now.Format("2006/01/02"))
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	write := func(id string, at time.Time) string {
		t.Helper()
		path := filepath.Join(dir, "rollout-"+id+".jsonl")
		line, err := json.Marshal(map[string]any{"type": "session_meta", "payload": map[string]any{"id": id, "cwd": ws, "timestamp": at}})
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, append(line, '\n'), 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	first := write("first", now)
	if path, id := FindCodexTranscript(ws, now); path != first || id != "first" {
		t.Fatalf("unique rollout: %q %q", path, id)
	}
	write("second", now.Add(time.Millisecond))
	if path, id := FindCodexTranscript(ws, now); path != "" || id != "" {
		t.Fatalf("guessed %q from two eligible rollouts: %s", id, path)
	}
}
