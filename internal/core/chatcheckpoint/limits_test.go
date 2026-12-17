package chatcheckpoint

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

func bigFile(t *testing.T, path string, size int64) {
	t.Helper()
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Truncate(size); err != nil {
		f.Close()
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
}

func readManifest(t *testing.T, path string) manifest {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var m manifest
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	return m
}

// Files over 50 MB are left out of snapshots and restoring never deletes
// or overwrites them, in a folder or a repository.
func TestLargeFilesSkipped(t *testing.T) {
	for _, git := range []bool{false, true} {
		t.Run(map[bool]string{false: "folder", true: "git"}[git], func(t *testing.T) {
			s := Store{Home: t.TempDir(), Dir: t.TempDir()}
			if git {
				gitIn(t, s.Dir, "init", "-q")
			}
			put0(t, s.Dir, "small", "before")
			put0(t, s.Dir, "grows", "before")
			bigFile(t, filepath.Join(s.Dir, "big-existing"), maxFileBytes+1)
			if err := s.Capture(t.Context(), "a"); err != nil {
				t.Fatal(err)
			}
			m := readManifest(t, s.manifest("a"))
			if _, ok := m.Files["big-existing"]; ok || !slices.Contains(m.Large, "big-existing") || !m.Skipped["big-existing"] {
				t.Fatalf("large file in snapshot: %+v", m)
			}
			bigFile(t, filepath.Join(s.Dir, "big-new"), maxFileBytes+2)
			bigFile(t, filepath.Join(s.Dir, "grows"), maxFileBytes+3)
			put0(t, s.Dir, "small", "after")
			r, err := s.Prepare(t.Context(), "a")
			if err != nil {
				t.Fatal(err)
			}
			if r.Changed() != 1 || r.Deleted != 0 || !r.SkippedLarge {
				t.Fatalf("changes=%v deleted=%d large=%v", r.changes, r.Deleted, r.SkippedLarge)
			}
			if err := r.Apply(func() error { return nil }); err != nil {
				t.Fatal(err)
			}
			if b, _ := os.ReadFile(filepath.Join(s.Dir, "small")); string(b) != "before" {
				t.Fatalf("small restored as %q", b)
			}
			for name, size := range map[string]int64{"big-existing": maxFileBytes + 1, "big-new": maxFileBytes + 2} {
				fi, err := os.Stat(filepath.Join(s.Dir, name))
				if err != nil || fi.Size() != size {
					t.Fatalf("%s changed: %v %v", name, fi, err)
				}
			}
		})
	}
}

// In a repository only untracked or changed files over 50 MB are left out;
// an unchanged tracked file is already in the repository.
func TestGitLargeTrackedFiles(t *testing.T) {
	s := Store{Home: t.TempDir(), Dir: t.TempDir()}
	gitIn(t, s.Dir, "init", "-q")
	gitIn(t, s.Dir, "config", "user.email", "test@example.invalid")
	gitIn(t, s.Dir, "config", "user.name", "Test")
	put0(t, s.Dir, "changed", "old")
	bigFile(t, filepath.Join(s.Dir, "clean"), maxFileBytes+1)
	gitIn(t, s.Dir, "add", "changed", "clean")
	gitIn(t, s.Dir, "commit", "-q", "-m", "base")
	bigFile(t, filepath.Join(s.Dir, "changed"), maxFileBytes+1)
	if err := s.Capture(t.Context(), "a"); err != nil {
		t.Fatal(err)
	}
	m := readManifest(t, s.manifest("a"))
	if !slices.Contains(m.Large, "changed") || slices.Contains(m.Large, "clean") {
		t.Fatalf("large = %v", m.Large)
	}
	if want := gitIn(t, s.Dir, "ls-tree", "--name-only", m.Commit); want != "clean\n" {
		t.Fatalf("checkpoint tree = %q", want)
	}
}

// Folder snapshots keep their total disk use under 2 GiB by dropping the
// oldest, while always keeping the newest snapshot.
func TestFolderDiskPrune(t *testing.T) {
	makeSnap := func(t *testing.T, s Store, id string, size int64, at time.Time) string {
		t.Helper()
		hash := fmt.Sprintf("%x", sha256.Sum256([]byte(id)))
		path := s.blob(hash)
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		bigFile(t, path, size)
		m := manifest{Files: tree{"f": {Mode: 0644, Size: size, Hash: hash}}}
		b, err := json.Marshal(m)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(s.manifest(id), b, 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(s.manifest(id), at, at); err != nil {
			t.Fatal(err)
		}
		return hash
	}
	s := Store{Home: t.TempDir(), Dir: t.TempDir()}
	now := time.Now()
	var hashes []string
	for i := range 4 {
		hashes = append(hashes, makeSnap(t, s, fmt.Sprint("m", i), 600<<20, now.Add(time.Duration(i-100)*time.Second)))
	}
	s.prune(t.Context())
	if s.Available("m0") {
		t.Fatal("kept the oldest snapshot over the disk limit")
	}
	for i := 1; i < 4; i++ {
		if !s.Available(fmt.Sprint("m", i)) {
			t.Fatalf("dropped snapshot m%d", i)
		}
	}
	if _, err := os.Stat(s.blob(hashes[0])); !os.IsNotExist(err) {
		t.Fatal("left the pruned snapshot's blob")
	}

	// A single newest snapshot is kept even when it alone is over the limit.
	s = Store{Home: t.TempDir(), Dir: t.TempDir()}
	makeSnap(t, s, "old", 1, now.Add(-time.Hour))
	makeSnap(t, s, "new", maxFolderDiskBytes+1, now)
	s.prune(t.Context())
	if s.Available("old") || !s.Available("new") {
		t.Fatal("did not keep the newest snapshot")
	}
}
