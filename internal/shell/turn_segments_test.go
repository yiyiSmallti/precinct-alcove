package shell

import (
	"testing"

	"github.com/yiyiSmallti/precinct-alcove/internal/runtime/events"
)

// segKinds spells a cut-out turn back into one string per segment: letters
// for the words (a, b, ...) and digits for the items (1, 2, ...), in the
// order they came, so a test can see the whole timeline at a glance.
func segKinds(segs []turnSegment) []string {
	out := make([]string, 0, len(segs))
	for _, s := range segs {
		line := ""
		for range s.Texts {
			line += "t"
		}
		for _, e := range s.Items {
			if e.Kind == events.Notice {
				line += "n"
			} else {
				line += "s"
			}
		}
		out = append(out, line)
	}
	return out
}

func TestTurnSegments(t *testing.T) {
	tool := func(key string) *events.Entry {
		return &events.Entry{Key: key, Kind: events.Tool, ToolName: "Bash", Done: true}
	}
	text := func(key string) *events.Entry {
		return &events.Entry{Key: key, Kind: events.Assistant, Text: "say " + key}
	}
	notice := func(key string) *events.Entry {
		return &events.Entry{Key: key, Kind: events.Notice, Text: "ended"}
	}
	reasoning := func(key string) *events.Entry {
		return &events.Entry{Key: key, Kind: events.Reasoning, Text: "think"}
	}
	user := &events.Entry{Key: "u", Kind: events.User, Text: "go"}

	cases := []struct {
		name string
		run  []*events.Entry
		want []string
	}{
		{
			name: "empty",
			run:  nil,
			want: nil,
		},
		{
			name: "turn opens with work that has no words above it",
			run:  []*events.Entry{tool("1"), tool("2")},
			want: []string{"ss"},
		},
		{
			name: "words then the work under them",
			run:  []*events.Entry{text("a"), tool("1"), tool("2"), tool("3")},
			want: []string{"tsss"},
		},
		{
			name: "two replies with nothing between them stay in one segment",
			run:  []*events.Entry{text("a"), text("b")},
			want: []string{"tt"},
		},
		{
			name: "work between two replies splits the turn",
			run:  []*events.Entry{text("a"), tool("1"), text("b"), tool("2")},
			want: []string{"ts", "ts"},
		},
		{
			name: "a notice holds its place between the steps",
			run:  []*events.Entry{text("a"), tool("1"), notice("n"), tool("2")},
			want: []string{"tsns"},
		},
		{
			name: "a turn still at work ends with steps and no words",
			run:  []*events.Entry{text("a"), tool("1"), tool("2")},
			want: []string{"tss"},
		},
		{
			name: "reasoning and compaction are work, not words",
			run:  []*events.Entry{text("a"), reasoning("r"), tool("1"), &events.Entry{Key: "c", Kind: events.Compaction}, text("b")},
			want: []string{"tsss", "t"},
		},
		{
			name: "work, words, work, words",
			run:  []*events.Entry{tool("1"), text("a"), tool("2"), notice("n"), text("b")},
			want: []string{"s", "tsn", "t"},
		},
		{
			name: "the user's own message is left out",
			run:  []*events.Entry{user, text("a")},
			want: []string{"t"},
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := segKinds(turnSegments(c.run))
			if len(got) != len(c.want) {
				t.Fatalf("segments = %v, want %v", got, c.want)
			}
			for i := range got {
				if got[i] != c.want[i] {
					t.Fatalf("segment %d = %q, want %q (all: %v)", i, got[i], c.want[i], got)
				}
			}
		})
	}
}

func TestTurnSegmentsKeepsOrder(t *testing.T) {
	run := []*events.Entry{
		{Key: "a", Kind: events.Assistant, Text: "first"},
		{Key: "1", Kind: events.Tool, ToolName: "Read"},
		{Key: "n", Kind: events.Notice, Text: "mode"},
		{Key: "2", Kind: events.Tool, ToolName: "Bash"},
		{Key: "b", Kind: events.Assistant, Text: "second"},
		{Key: "3", Kind: events.Tool, ToolName: "Edit"},
	}
	segs := turnSegments(run)
	if len(segs) != 2 {
		t.Fatalf("segments = %d, want 2", len(segs))
	}
	if got := segs[0].Texts[0].Text; got != "first" {
		t.Fatalf("first words = %q", got)
	}
	wantItems := []string{"1", "n", "2"}
	if len(segs[0].Items) != len(wantItems) {
		t.Fatalf("first items = %d, want %d", len(segs[0].Items), len(wantItems))
	}
	for i, k := range wantItems {
		if segs[0].Items[i].Key != k {
			t.Fatalf("item %d = %q, want %q", i, segs[0].Items[i].Key, k)
		}
	}
	if steps := segs[0].Steps(); len(steps) != 2 || steps[0].Key != "1" || steps[1].Key != "2" {
		t.Fatalf("steps = %v", steps)
	}
	if got := segs[1].Texts[0].Text; got != "second" {
		t.Fatalf("second words = %q", got)
	}
	if steps := segs[1].Steps(); len(steps) != 1 || steps[0].Key != "3" {
		t.Fatalf("second steps = %v", steps)
	}
}

func TestTurnBlocks(t *testing.T) {
	tool := func(key string) *events.Entry {
		return &events.Entry{Key: key, Kind: events.Tool, ToolName: "Read", Done: true}
	}
	text := func(key string) *events.Entry { return &events.Entry{Key: key, Kind: events.Assistant, Text: key} }
	notice := func(key string) *events.Entry { return &events.Entry{Key: key, Kind: events.Notice, Text: key} }

	// Words, two calls, a notice, one more call: the notice splits the work
	// under the words, so the words open one block with the first two calls
	// and the third call comes back in a block of its own.
	blocks := turnBlocks(turnSegments([]*events.Entry{text("a"), tool("1"), tool("2"), notice("n"), tool("3"), text("b")}))
	if len(blocks) != 4 {
		t.Fatalf("blocks = %d, want 4: %+v", len(blocks), blocks)
	}
	if len(blocks[0].Texts) != 1 || blocks[0].Texts[0].Key != "a" {
		t.Fatalf("first block words = %v", blocks[0].Texts)
	}
	if len(blocks[0].Steps) != 2 {
		t.Fatalf("first block steps = %d, want 2", len(blocks[0].Steps))
	}
	if blocks[1].Notice == nil || blocks[1].Notice.Key != "n" {
		t.Fatalf("second block = %+v, want the notice", blocks[1])
	}
	if len(blocks[2].Steps) != 1 || blocks[2].Steps[0].Key != "3" {
		t.Fatalf("third block = %+v, want the last call", blocks[2])
	}
	// The words of "b" open a block with no work under them.
	if blocks[3].Texts == nil || blocks[3].Texts[0].Key != "b" || len(blocks[3].Steps) != 0 {
		t.Fatalf("fourth block = %+v", blocks[3])
	}
}
