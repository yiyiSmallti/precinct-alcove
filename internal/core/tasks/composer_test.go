package tasks

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestComposerIsolationAndRemoval(t *testing.T) {
	dir := t.TempDir()
	s := &Store{Dir: filepath.Join(dir, "transcripts"), Path: filepath.Join(dir, "tasks.json")}
	d := Composer{Draft: "一\n二", Files: []string{"a b.md"}, Queue: []PendingMessage{{"id", "排队"}}}
	if err := s.SaveComposer("A", "../chat", d); err != nil {
		t.Fatal(err)
	}
	if got, err := s.LoadComposer("A", "../chat"); err != nil || !reflect.DeepEqual(got, d) {
		t.Fatalf("round trip: %+v %v", got, err)
	}
	for _, key := range [][2]string{{"a", "../chat"}, {"A", ""}, {"A", "chat"}} {
		if got, err := s.LoadComposer(key[0], key[1]); err != nil || got.Draft != "" {
			t.Fatalf("leaked to %v", key)
		}
	}
	if err := s.Remove("A", "../chat"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(s.composerPath("A", "../chat")); !os.IsNotExist(err) {
		t.Fatalf("retained after removal: %v", err)
	}
}
