package termsess

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestTailChunks(t *testing.T) {
	t.Setenv("ANTIGRAVITY_CLI_HOME", t.TempDir())
	whole := AgyTranscript("c")
	dir := filepath.Join(filepath.Dir(whole), "chunks", "transcript_full")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	put := func(name, text string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	tail := &Tail{Path: dir}
	read := func(wantReset bool, want ...string) {
		t.Helper()
		lines, reset, err := tail.Read()
		var got []string
		for _, l := range lines {
			got = append(got, string(l))
		}
		if err != nil || reset != wantReset || !reflect.DeepEqual(got, want) {
			t.Fatalf("%q, reset %v, %v; want %q, reset %v", got, reset, err, want, wantReset)
		}
	}
	read(false)
	if AgyTranscript("c") != whole {
		t.Fatal("an empty series taken for a transcript")
	}
	put("chunk_10.jsonl", "three\npart")
	put("chunk_2.jsonl", "one\ntwo") // ended by the next chunk, not a newline
	if AgyTranscript("c") != dir {
		t.Fatal(AgyTranscript("c"))
	}
	read(false, "one", "two", "three")
	if size, err := TranscriptSize(dir); err != nil || size != tail.Consumed() || tail.Offset() != size-int64(len("part")) {
		t.Fatal(size, tail.Consumed(), tail.Offset(), err)
	}
	read(false)
	put("chunk_10.jsonl", "three\npartial\n")
	read(false, "partial")
	put("chunk_11.jsonl", "")
	read(false)
	put("chunk_11.jsonl", "four\nlast")
	read(false, "four")
	if size, _ := TranscriptSize(dir); size != tail.Consumed() {
		t.Fatal(size, tail.Consumed())
	}
	tail.Final = true
	read(false, "last")
	put("chunk_2.jsonl", "again\n") // rewritten: from the start
	read(true, "again", "three", "partial", "four", "last")
	if err := os.WriteFile(whole, nil, 0o600); err != nil || AgyTranscript("c") != whole {
		t.Fatal("the whole transcript comes first", err)
	}
}
