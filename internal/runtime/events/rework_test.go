package events

import (
	"encoding/json"
	"testing"
)

func TestEntryUIDStableAcrossRemovalSnapshotAndRestore(t *testing.T) {
	s := NewSession("sess")
	s.add(&Entry{Kind: User, Text: "first"})
	removed := &Entry{Kind: Assistant, Text: "removed"}
	s.add(removed)
	tool := &Entry{Kind: Tool, ToolName: "write", Args: `{"file_path":"a.md"}`}
	s.add(tool)
	removedUID := removed.UID
	if removedUID == "" || tool.UID == "" || removedUID == tool.UID {
		t.Fatalf("UIDs = %q %q", removedUID, tool.UID)
	}
	s.remove(removed)
	// Removing an entry leaves its UID unused; a new entry gets a fresh one.
	after := &Entry{Kind: Assistant, Text: "after removal"}
	s.add(after)
	if after.UID == removedUID || after.UID == tool.UID {
		t.Fatalf("UID reused after removal: %q (removed %q, tool %q)", after.UID, removedUID, tool.UID)
	}
	snap := s.Snapshot()
	raw, err := json.Marshal(snap)
	if err != nil {
		t.Fatal(err)
	}
	var loaded Snapshot
	if err := json.Unmarshal(raw, &loaded); err != nil {
		t.Fatal(err)
	}
	r := NewSession("sess")
	r.Restore(loaded)
	if len(r.Entries) != len(s.Entries) {
		t.Fatalf("restored %d entries, want %d", len(r.Entries), len(s.Entries))
	}
	for i := range s.Entries {
		if r.Entries[i].UID != s.Entries[i].UID || r.Entries[i].Key != s.Entries[i].UID {
			t.Errorf("entry %d UID/Key = %q/%q, want %q", i, r.Entries[i].UID, r.Entries[i].Key, s.Entries[i].UID)
		}
	}
	next := &Entry{Kind: User, Text: "next"}
	r.add(next)
	if next.UID == after.UID || next.UID == removedUID || next.UID == tool.UID {
		t.Errorf("new entry after restore collided: %q", next.UID)
	}
}
