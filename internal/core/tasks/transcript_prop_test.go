package tasks

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"pgregory.net/rapid"
)

// taskID draws ids as tasks and plugins make them, and the awkward ones a
// plugin may send: separators, '%', '~', dots, non-ASCII, and long ids.
func taskID() *rapid.Generator[string] {
	part := rapid.SampledFrom([]string{"a", "B", "_", "-", "/", `\`, ":", "%", "~", ".", "..", "%2F", "é", "任务", "\x00", " "})
	short := rapid.Map(rapid.SliceOfN(part, 1, 8), func(p []string) string { return strings.Join(p, "") })
	long := rapid.Map(rapid.IntRange(60, 400), func(n int) string { return "task-" + strings.Repeat("x/", n/2) })
	return rapid.OneOf(short, short, long, rapid.Map(short, func(s string) string { return "task-" + s }))
}

// TestProp_TranscriptPerTask: any set of distinct task ids in any workspaces
// gets one transcript each: every save succeeds and every load returns that
// task's own snapshot. Covers 16af68b (ids mapped '/', '\', ':' to '_', so
// "task-a:b" and "task-a_b" shared a file) and f7803da (a long id made a file
// name past the 255-byte limit and the save failed).
func TestProp_TranscriptPerTask(t *testing.T) {
	root := t.TempDir()
	rapid.Check(t, func(t *rapid.T) {
		dir, err := os.MkdirTemp(root, "t")
		if err != nil {
			t.Fatal(err)
		}
		s := &Store{Dir: dir}
		type key struct{ ws, id string }
		keys := rapid.SliceOfNDistinct(rapid.Custom(func(t *rapid.T) key {
			return key{rapid.SampledFrom([]string{"w1", "w/1", "w:1", "w_1"}).Draw(t, "ws"), taskID().Draw(t, "id")}
		}), 1, 6, func(k key) key { return k }).Draw(t, "keys")
		for _, k := range keys {
			if err := s.SaveTranscript(k.ws, k.id, k.ws+"\x01"+k.id); err != nil {
				t.Fatalf("save %q/%q: %v", k.ws, k.id, err)
			}
		}
		for _, k := range keys {
			var got string
			if err := s.LoadTranscript(k.ws, k.id, &got); err != nil || got != k.ws+"\x01"+k.id {
				t.Fatalf("load %q/%q = %q, %v", k.ws, k.id, got, err)
			}
		}
	})
}

// TestProp_TranscriptNameShape: a transcript name is one path element, never
// "." or "..", and short enough for its temporary file to fit in 255 bytes.
func TestProp_TranscriptNameShape(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		id := taskID().Draw(t, "id")
		n := safe(id)
		if n == "" || n == "." || n == ".." || strings.ContainsAny(n, "/\\\x00:") {
			t.Fatalf("safe(%q) = %q is not one path element", id, n)
		}
		if len("."+n+".json-")+20 > 255 {
			t.Fatalf("safe(%q) is %d bytes", id, len(n))
		}
	})
}

// TestProp_TranscriptNamesCaseInsensitive: on macOS and Windows the file
// system ignores case, so distinct ids must stay distinct after case folding
// (found by this test: "A" and "a" shared one transcript there).
func TestProp_TranscriptNamesCaseInsensitive(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		a := taskID().Draw(t, "a")
		mask := rapid.SliceOfN(rapid.Bool(), len(a), len(a)).Draw(t, "mask")
		bb := []byte(a)
		for i, flip := range mask {
			if c := bb[i]; flip && (c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z') {
				bb[i] = c ^ 0x20
			}
		}
		b := string(bb)
		if a != b && strings.EqualFold(safe(a), safe(b)) {
			t.Fatalf("ids %q and %q share %q on a case-insensitive file system", a, b, safe(a))
		}
	})
}

// TestTranscriptMovedFromLegacyName: a transcript saved under its name from
// before upper-case letters were escaped is still loaded, and moved to its
// new name; another task's file is never taken for it.
func TestTranscriptMovedFromLegacyName(t *testing.T) {
	s := &Store{Path: filepath.Join(t.TempDir(), "tasks.json"), Dir: t.TempDir()}
	ws, id := "Ws1", "task-0a1b2c3d-Report"
	old := filepath.Join(s.Dir, legacySafe(ws), legacySafe(id)+".json")
	if err := os.MkdirAll(filepath.Dir(old), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(old, []byte(`"saved before"`), 0o600); err != nil {
		t.Fatal(err)
	}
	// a lower-case twin whose new name is the old name of id, lower-cased
	twin := "task-0a1b2c3d-report"
	if err := s.SaveTranscript(ws, twin, "twin"); err != nil {
		t.Fatal(err)
	}
	var got string
	if err := s.LoadTranscript(ws, id, &got); err != nil || got != "saved before" {
		t.Fatalf("load %q = %q, %v", id, got, err)
	}
	if _, err := os.Stat(old); !os.IsNotExist(err) {
		t.Fatalf("old file still there: %v", err)
	}
	if err := s.LoadTranscript(ws, twin, &got); err != nil || got != "twin" {
		t.Fatalf("load %q = %q, %v", twin, got, err)
	}
	var none string
	if err := s.LoadTranscript(ws, "task-0a1b2c3d-Other", &none); !os.IsNotExist(err) {
		t.Fatalf("missing transcript: %v", err)
	}
}
