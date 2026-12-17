//go:build e2e

package app

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/yiyiSmallti/precinct-alcove/internal/sessexport"
)

// The log may advance after the manifest was read. Keep both files on
// disk with that exact boundary so the read cannot depend on scheduling.
func TestSessionsReadHonorsManifestBoundary(t *testing.T) {
	a, err := New(Config{DataDir: t.TempDir(), Secrets: &memSecrets{m: map[string][]byte{}}})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	w, err := a.Workspaces.Create("项目", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	const owner = "test-ledger"
	if err := a.Workspaces.SetOwner(w.ID, owner); err != nil {
		t.Fatal(err)
	}
	m := sessexport.Meta{SessionID: "conversation"}
	appendEvent := func() {
		t.Helper()
		if _, err := a.Export.AppendEvent(w.ID, "task", map[string]any{"type": "message", "role": "user", "text": "message"}, m); err != nil {
			t.Fatal(err)
		}
	}
	appendEvent()
	indexPath := filepath.Join(a.Export.Dir, w.ID, "index.json")
	oldIndex, err := os.ReadFile(indexPath)
	if err != nil {
		t.Fatal(err)
	}
	appendEvent()
	newIndex, err := os.ReadFile(indexPath)
	if err != nil {
		t.Fatal(err)
	}
	read := func(index []byte, from int) map[string]any {
		t.Helper()
		if err := os.WriteFile(indexPath, index, 0o600); err != nil {
			t.Fatal(err)
		}
		raw, err := json.Marshal(map[string]any{"workspaceId": w.ID, "sessionId": m.SessionID, "fromSeq": from, "limit": 1,
			"redaction": map[string]any{"key": base64.StdEncoding.EncodeToString(make([]byte, 16))}})
		if err != nil {
			t.Fatal(err)
		}
		page, err := a.sessionsCall(ctx, owner, "sessions.read", raw)
		if err != nil {
			t.Fatal(err)
		}
		return page.(map[string]any)
	}
	page := read(oldIndex, 1)
	if es := page["events"].([]map[string]any); len(es) != 1 || page["lastSeq"] != 1 || page["more"] != false {
		t.Errorf("first page crossed manifest boundary: %+v", page)
	}
	page = read(oldIndex, 2)
	if es := page["events"].([]map[string]any); len(es) != 0 || page["lastSeq"] != 1 || page["more"] != false {
		t.Errorf("page after the manifest crossed its boundary: %+v", page)
	}
	page = read(newIndex, 2)
	if es := page["events"].([]map[string]any); len(es) != 1 || es[0]["seq"] != float64(2) || page["lastSeq"] != 2 || page["more"] != false {
		t.Errorf("next snapshot did not expose the new event: %+v", page)
	}
}
