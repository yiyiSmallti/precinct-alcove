//go:build e2e

package sessexport

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/yiyiSmallti/precinct-alcove/internal/runtime/events"
)

// The log can commit while the index rename fails. A retry in the same
// process must neither reuse a sequence nor duplicate an exported entry.
func TestLedgerRetriesAfterIndexSaveFailure(t *testing.T) {
	s := &Store{Dir: t.TempDir()}
	const ws, task = "workspace", "task"
	m := Meta{SessionID: "conversation"}
	entries := []events.Entry{{Kind: events.User, Text: "first"}, {Kind: events.Assistant, Text: "second"}}
	_, _, err := s.AppendEntries(ws, task, 0, entries[:1], m, StatusRunning)
	if err != nil {
		t.Fatal(err)
	}
	indexPath := filepath.Join(s.Dir, ws, "index.json")
	s.Secrets = func() []Secret {
		// The callback runs during the append, after the old index was loaded.
		if err := os.Rename(indexPath, indexPath+".saved"); err != nil {
			t.Fatal(err)
		}
		if err := os.Mkdir(indexPath, 0o700); err != nil {
			t.Fatal(err)
		}
		return nil
	}
	if _, _, err := s.AppendEntries(ws, task, 0, entries, m, StatusRunning); err == nil {
		t.Fatal("index save should fail")
	}
	s.Secrets = nil
	if err := os.Remove(indexPath); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(indexPath+".saved", indexPath); err != nil {
		t.Fatal(err)
	}
	entries[1].Text = "second, revised"
	rec, added, err := s.AppendEntries(ws, task, 0, entries, m, StatusIdle)
	if err != nil {
		t.Fatal(err)
	}
	lines, _, err := s.Read(ws, m.SessionID, 1, 100, 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	var seqs []int
	var last struct {
		Seq  int
		Type string
		Ref  int
	}
	for _, line := range lines {
		last = struct {
			Seq  int
			Type string
			Ref  int
		}{}
		if err := json.Unmarshal(line, &last); err != nil {
			t.Fatal(err)
		}
		seqs = append(seqs, last.Seq)
	}
	if !slices.Equal(seqs, []int{1, 2, 3}) || rec.Seq != 3 || added != 1 || last.Type != "revise" || last.Ref != 2 {
		t.Fatalf("retry seqs=%v index=%d added=%d last=%+v", seqs, rec.Seq, added, last)
	}
	if _, added, err := s.AppendEntries(ws, task, 0, entries, m, StatusIdle); err != nil || added != 0 {
		t.Fatalf("identical retry added %d events: %v", added, err)
	}
}
