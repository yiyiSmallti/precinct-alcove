package chatcheckpoint

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func put0(t *testing.T, dir, name, body string) {
	t.Helper()
	p := filepath.Join(dir, filepath.FromSlash(name))
	if err := os.MkdirAll(filepath.Dir(p), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(body), 0644); err != nil {
		t.Fatal(err)
	}
}

func gitIn(t *testing.T, dir string, args ...string) string {
	t.Helper()
	c := exec.Command("git", args...)
	c.Dir = dir
	out, err := c.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return string(out)
}

func blobs(s Store) (n int) {
	_ = filepath.WalkDir(filepath.Join(s.base(), "blobs"), func(_ string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			n++
		}
		return nil
	})
	return n
}

// The same contents are stored once, whatever number of snapshots hold them,
// and go with the last of those.
func TestFolderSnapshotsShareContents(t *testing.T) {
	s := Store{t.TempDir(), t.TempDir()}
	put0(t, s.Dir, "same", "same")
	for i := range pruneAt + 1 {
		put0(t, s.Dir, "edited", fmt.Sprint("version ", i))
		id := fmt.Sprint("m", i)
		if err := s.Capture(t.Context(), id); err != nil {
			t.Fatal(err)
		}
		at := time.Now().Add(time.Duration(i-1000) * time.Second)
		if err := os.Chtimes(s.manifest(id), at, at); err != nil {
			t.Fatal(err)
		}
		if i < pruneAt && blobs(s) != i+2 {
			t.Fatalf("%d blobs after %d snapshots", blobs(s), i+1)
		}
	}
	if s.Available("m0") || !s.Available(fmt.Sprint("m", pruneAt)) || blobs(s) != keep+1 {
		t.Fatalf("pruned wrongly: %d blobs", blobs(s))
	}
	r, err := s.Prepare(t.Context(), fmt.Sprint("m", pruneAt-5))
	if err != nil {
		t.Fatal(err)
	}
	if err := r.Apply(func() error { return nil }); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(filepath.Join(s.Dir, "edited")); string(b) != fmt.Sprint("version ", pruneAt-5) {
		t.Fatalf("restored %q", b)
	}
	if b, _ := os.ReadFile(filepath.Join(r.Backup, "edited")); string(b) != fmt.Sprint("version ", pruneAt) {
		t.Fatalf("backup holds %q", b)
	}
	s.Clear(t.Context(), s.Dir)
	if s.Available(fmt.Sprint("m", pruneAt)) || blobs(s) != 0 {
		t.Fatal("not cleared")
	}
	if _, err := os.Stat(r.Backup); err != nil {
		t.Fatal("cleared the user's backup", err)
	}
}

// A file that did not move is taken from the cache; one rewritten at the
// same size is not.
func TestStatCache(t *testing.T) {
	for _, git := range []bool{false, true} {
		s := Store{t.TempDir(), t.TempDir()}
		if git {
			gitIn(t, s.Dir, "init", "-q")
		}
		old := time.Now().Add(-time.Hour)
		for _, name := range []string{"still", "moved"} {
			put0(t, s.Dir, name, "one")
			if err := os.Chtimes(filepath.Join(s.Dir, name), old, old); err != nil {
				t.Fatal(err)
			}
		}
		if err := s.Capture(t.Context(), "a"); err != nil {
			t.Fatal(err)
		}
		before, _, err := s.scan(t.Context(), git, false)
		if err != nil {
			t.Fatal(err)
		}
		put0(t, s.Dir, "moved", "two")
		// Changed behind the cache's back: seen only were it read again.
		put0(t, s.Dir, "still", "two")
		if err := os.Chtimes(filepath.Join(s.Dir, "still"), old, old); err != nil {
			t.Fatal(err)
		}
		after, _, err := s.scan(t.Context(), git, true)
		if err != nil {
			t.Fatal(err)
		}
		if before["still"].Hash != after["still"].Hash || before["moved"].Hash == after["moved"].Hash {
			t.Fatalf("git=%v: %v %v", git, before, after)
		}
	}
}

// Contents are kept byte for byte although the repository converts line
// endings and runs a filter on what is committed.
func TestGitSnapshotIsRaw(t *testing.T) {
	s := Store{t.TempDir(), t.TempDir()}
	gitIn(t, s.Dir, "init", "-q")
	gitIn(t, s.Dir, "config", "filter.x.clean", "tr a b")
	gitIn(t, s.Dir, "config", "filter.x.smudge", "tr b a")
	put0(t, s.Dir, ".gitattributes", "*.txt text eol=lf filter=x\n")
	put0(t, s.Dir, "sub/a.txt", "abab\r\n")
	index := gitIn(t, s.Dir, "status", "--porcelain")
	if err := s.Capture(t.Context(), "a"); err != nil {
		t.Fatal(err)
	}
	if got := gitIn(t, s.Dir, "status", "--porcelain"); got != index {
		t.Fatalf("capture changed the status: %q", got)
	}
	if err := os.RemoveAll(filepath.Join(s.Dir, "sub")); err != nil {
		t.Fatal(err)
	}
	r, err := s.Prepare(t.Context(), "a")
	if err != nil {
		t.Fatal(err)
	}
	if err := r.Apply(func() error { return nil }); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(filepath.Join(s.Dir, "sub", "a.txt")); string(b) != "abab\r\n" {
		t.Fatalf("restored %q", b)
	}
	if r.Backup != "" {
		t.Fatal("an empty backup")
	}
	s.Clear(t.Context(), s.Dir)
	if refs := gitIn(t, s.Dir, "for-each-ref", refPrefix); refs != "" {
		t.Fatalf("left refs: %s", refs)
	}
}

// What a snapshot could not hold is never deleted by restoring it.
func TestRestoreLeavesWhatItSkipped(t *testing.T) {
	for _, git := range []bool{false, true} {
		s := Store{t.TempDir(), t.TempDir()}
		if git {
			gitIn(t, s.Dir, "init", "-q")
		}
		put0(t, s.Dir, "real", "x")
		link := filepath.Join(s.Dir, "link")
		if err := os.Symlink("real", link); err != nil {
			t.Skip(err)
		}
		if err := s.Capture(t.Context(), "a"); err != nil {
			t.Fatal(err)
		}
		if err := os.Remove(link); err != nil {
			t.Fatal(err)
		}
		put0(t, s.Dir, "link", "now a file")
		r, err := s.Prepare(t.Context(), "a")
		if err != nil {
			t.Fatal(err)
		}
		if r.Changed() != 0 {
			t.Fatalf("git=%v would change %v", git, r.changes)
		}
	}
}

// A folder its repository ignores is saved like one outside any.
func TestIgnoredFolder(t *testing.T) {
	top := t.TempDir()
	gitIn(t, top, "init", "-q")
	put0(t, top, ".gitignore", "scratch/\n")
	put0(t, top, "scratch/a", "one")
	s := Store{t.TempDir(), filepath.Join(top, "scratch")}
	if err := s.Capture(t.Context(), "a"); err != nil {
		t.Fatal(err)
	}
	put0(t, top, "scratch/a", "two")
	r, err := s.Prepare(t.Context(), "a")
	if err != nil || r.Changed() != 1 {
		t.Fatal(err, r)
	}
}

// A folder that keeps failing is left alone, and the message says why it
// has no snapshot.
func TestCaptureGivesUp(t *testing.T) {
	s := Store{t.TempDir(), t.TempDir()}
	put0(t, s.Dir, "a", "a")
	gone, cancel := context.WithCancel(t.Context())
	cancel()
	for range failLimit {
		if err := s.Capture(gone, "late"); err == nil || !strings.Contains(s.Why("late"), "超时") {
			t.Fatal(err, s.Why("late"))
		}
	}
	if err := s.Capture(t.Context(), "next"); !errors.Is(err, errPaused) || s.Available("next") {
		t.Fatal(err)
	}
	s.state().last = time.Now().Add(-2 * failPause)
	if err := s.Capture(t.Context(), "later"); err != nil || !s.Available("later") {
		t.Fatal(err)
	}
	if home := (Store{filepath.Join(s.Dir, "data"), s.Dir}); home.Capture(t.Context(), "x") == nil {
		t.Fatal("captured Alcove's own data")
	}
}
