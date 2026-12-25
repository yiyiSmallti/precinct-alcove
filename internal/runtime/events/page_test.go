package events

import (
	"encoding/json"
	"reflect"
	"testing"
)

// Every page has what AllEntries has at its places, whichever entries still
// stream, and leaves the snapshot as it was.
func TestSnapshotPage(t *testing.T) {
	names := func(list []Entry) []string {
		out := []string{}
		for _, e := range list {
			out = append(out, e.Text+e.Output)
		}
		return out
	}
	for mask := range 1 << 6 {
		snap := Snapshot{Live: &LiveState{Outputs: map[string]string{"c1": "!", "c4": "!"}}}
		for i := range 6 {
			e := Entry{Kind: Tool, Text: string(rune('a' + i)), CallID: "c" + string(rune('0'+i))}
			if mask>>i&1 == 1 {
				snap.Live.Entries = append(snap.Live.Entries, LiveEntry{At: i, Entry: e})
			} else {
				snap.Entries = append(snap.Entries, e)
			}
		}
		before, _ := json.Marshal(snap)
		all := names(snap.AllEntries())
		if snap.Len() != 6 {
			t.Fatal(snap.Len())
		}
		for start := 0; start <= 6; start++ {
			for end := start; end <= 6; end++ {
				page := snap.Page(start, end)
				got := names(page.AllEntries())
				if !reflect.DeepEqual(got, all[start:end]) {
					t.Fatalf("mask %b [%d:%d]: %q, want %q", mask, start, end, got, all[start:end])
				}
			}
		}
		if after, _ := json.Marshal(snap); string(after) != string(before) {
			t.Fatal("changed the snapshot")
		}
	}
}
