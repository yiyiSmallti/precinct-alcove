package fileops

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestReplaceUndo(t *testing.T) {
	dir := t.TempDir()
	a, b := write(t, dir, "a.txt", "old\r\nold"), write(t, dir, "b.txt", "old b")
	gone, held := write(t, dir, "gone.txt", "old"), write(t, dir, "held.txt", "old")
	if runtime.GOOS != "windows" {
		os.Chmod(a, 0o755)
	}
	out := plan(t, SearchOptions{Root: dir, Query: "old"}, "new").Apply(context.Background(), nil)
	if len(out.Changed) != 4 || out.Undo == nil || out.Undo.Files() != 4 {
		t.Fatalf("%+v", out)
	}
	kept := out.Undo.dir
	write(t, dir, "b.txt", "new b, and more")
	os.Remove(gone)
	busy := true
	back := out.Undo.Undo(context.Background(), func(p string) string {
		if busy && p == held {
			return "有没保存的修改"
		}
		return ""
	})
	if read(t, a) != "old\r\nold" || read(t, b) != "new b, and more" || read(t, held) != "new" {
		t.Error(read(t, a), read(t, b), read(t, held))
	}
	if _, err := os.Lstat(gone); err == nil {
		t.Error("a deleted file came back")
	}
	if info, _ := os.Stat(a); runtime.GOOS != "windows" && info.Mode().Perm() != 0o755 {
		t.Error("mode", info.Mode())
	}
	if len(back.Changed) != 1 || back.Matches != 2 || len(back.Skipped) != 3 || out.Undo.Files() != 1 {
		t.Fatalf("%+v, %d left", back, out.Undo.Files())
	}
	// What was only in the way can be taken back later, what changed not.
	busy = false
	if back = out.Undo.Undo(context.Background(), nil); len(back.Changed) != 1 || read(t, held) != "old" || out.Undo.Files() != 0 {
		t.Errorf("%+v", back)
	}
	if _, err := os.Lstat(kept); err == nil {
		t.Error("the kept texts stay on disk")
	}
}

func TestReplaceUndoStaysInTheRoot(t *testing.T) {
	outside := write(t, t.TempDir(), "o.txt", "new")
	dir := t.TempDir()
	f := write(t, dir, "d/o.txt", "old")
	out := plan(t, SearchOptions{Root: dir, Query: "old"}, "new").Apply(context.Background(), nil)
	os.RemoveAll(filepath.Dir(f))
	symlink(t, filepath.Dir(outside), filepath.Dir(f))
	if back := out.Undo.Undo(context.Background(), nil); len(back.Changed) != 0 || read(t, outside) != "new" {
		t.Errorf("%+v", back)
	}
	out.Undo.Forget()
}

func TestReplaceKeepsNothingWhenNothingChanged(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "a.txt", "old")
	p := plan(t, SearchOptions{Root: dir, Query: "old"}, "new")
	if out := p.Apply(context.Background(), func(string) string { return "x" }); out.Undo != nil {
		t.Error("offers to take back nothing")
	}
}

// What is copied aside for undo has a limit for all the items together.
func TestTrashBackupsShareALimit(t *testing.T) {
	dir := t.TempDir()
	a, b := write(t, dir, "a.txt", "1234567"), write(t, dir, "b.txt", "1234567")
	r, err := OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	r.keptBytes = maxBackupBytes - 10
	if !r.smallItem(a) || r.smallItem(b) {
		t.Error("the limit is not shared")
	}
}
