package fileops

import (
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"
	"unicode/utf16"
)

func write(t *testing.T, root, rel, text string) string {
	t.Helper()
	p := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func read(t *testing.T, p string) string {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func gone(p string) bool {
	_, err := os.Lstat(p)
	return errors.Is(err, os.ErrNotExist)
}

func openRoot(t *testing.T, dir string) *Root {
	t.Helper()
	r, err := OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func symlink(t *testing.T, target, link string) {
	t.Helper()
	if err := os.Symlink(target, link); err != nil {
		t.Skip("no symlinks here:", err)
	}
}

// fakeTrash is a system trash of the test's own.
func fakeTrash(t *testing.T) func(string) error {
	bin, n := t.TempDir(), 0
	return func(p string) error {
		n++
		return os.Rename(p, filepath.Join(bin, fmt.Sprint(n)))
	}
}

func TestReadDirHasNoCap(t *testing.T) {
	dir := t.TempDir()
	for i := range 1200 {
		write(t, dir, fmt.Sprintf("f%d.txt", i), "")
	}
	write(t, dir, ".env", "")
	write(t, dir, ".git/HEAD", "")
	write(t, dir, "zdir/x", "")
	got, err := ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1202 {
		t.Fatalf("%d entries, want 1202 without .git", len(got))
	}
	if !got[0].Dir || got[0].Name != "zdir" {
		t.Errorf("first is %+v, want the folder", got[0])
	}
	two := slices.IndexFunc(got, func(e Entry) bool { return e.Name == "f2.txt" })
	ten := slices.IndexFunc(got, func(e Entry) bool { return e.Name == "f10.txt" })
	if two > ten {
		t.Error("f10.txt is before f2.txt")
	}
}

func TestChangesUndo(t *testing.T) {
	dir := t.TempDir()
	r := openRoot(t, dir)
	trash := fakeTrash(t)

	c, err := r.CreateFile(dir, "a.txt")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.CreateFile(dir, "a.txt"); err == nil {
		t.Error("a second a.txt was made")
	}
	if err := os.WriteFile(c.Path, []byte("text"), 0o644); err != nil {
		t.Fatal(err)
	}
	if c.Undo() == nil || gone(c.Path) {
		t.Fatal("undoing the new file took away what was written in it")
	}

	ren, err := r.Rename(c.Path, "b.txt")
	if err != nil || read(t, ren.Path) != "text" {
		t.Fatal(ren, err)
	}
	// Someone takes the old name: undo must leave both.
	write(t, dir, "a.txt", "other")
	if ren.Undo() == nil || read(t, c.Path) != "other" || read(t, ren.Path) != "text" {
		t.Fatal("undoing the rename replaced a file")
	}
	os.Remove(c.Path)
	if err := ren.Undo(); err != nil || read(t, c.Path) != "text" {
		t.Fatal(err)
	}

	sub, err := r.CreateDir(dir, "sub")
	if err != nil {
		t.Fatal(err)
	}
	mv, err := r.Move(c.Path, sub.Path)
	if err != nil || read(t, filepath.Join(sub.Path, "a.txt")) != "text" {
		t.Fatal(err)
	}
	if sub.Undo() == nil {
		t.Error("undid a folder with a file in it")
	}
	if err := mv.Undo(); err != nil {
		t.Fatal(err)
	}

	cp, err := r.Copy(c.Path, dir, trash)
	if err != nil || filepath.Base(cp.Path) != "a copy.txt" {
		t.Fatal(cp.Path, err)
	}
	if err := cp.Undo(); err != nil || !gone(cp.Path) || gone(c.Path) {
		t.Fatal("undoing the copy:", err)
	}
	if _, err := r.Copy(sub.Path, sub.Path, trash); err == nil {
		t.Error("copied a folder into itself")
	}
	if _, err := r.Move(sub.Path, sub.Path); err == nil {
		t.Error("moved a folder into itself")
	}
}

func TestNothingIsReplaced(t *testing.T) {
	dir := t.TempDir()
	r := openRoot(t, dir)
	a, b := write(t, dir, "a", "A"), write(t, dir, "b", "B")
	in := write(t, dir, "sub/a", "inner")
	if _, err := r.Rename(a, "b"); err == nil || !strings.Contains(err.Error(), "已经有") {
		t.Error("rename:", err)
	}
	if _, err := r.Move(a, filepath.Dir(in)); err == nil {
		t.Error("move replaced a file")
	}
	if read(t, a) != "A" || read(t, b) != "B" || read(t, in) != "inner" {
		t.Error("a file was replaced")
	}
	// Only the case of the name.
	c, err := r.Rename(a, "A")
	if err != nil {
		t.Fatal(err)
	}
	names, _ := os.ReadDir(dir)
	if names[0].Name() != "A" || read(t, c.Path) != "A" {
		t.Error("the case of the name did not change:", names)
	}
}

func TestTrashUndo(t *testing.T) {
	dir := t.TempDir()
	r := openRoot(t, dir)
	trash := fakeTrash(t)
	write(t, dir, "d/one.txt", "1")
	write(t, dir, "d/deep/two.txt", "2")
	d := filepath.Join(dir, "d")

	c, err := r.Trash(d, trash)
	if err != nil || !gone(d) || c.Undo == nil {
		t.Fatal(err, c.Undo == nil)
	}
	// A new folder at its place is never replaced.
	write(t, dir, "d/new.txt", "new")
	if c.Undo() == nil || read(t, filepath.Join(d, "new.txt")) != "new" || !gone(filepath.Join(d, "one.txt")) {
		t.Fatal("undo mixed into a new folder")
	}
	os.RemoveAll(d)
	if err := c.Undo(); err != nil || read(t, filepath.Join(d, "deep", "two.txt")) != "2" {
		t.Fatal(err)
	}

	if _, err := r.Trash(d, func(string) error { return errors.New("no") }); err == nil || gone(d) {
		t.Error("a failed trash lost the folder")
	}
	if _, err := r.Trash(d, func(string) error { return nil }); err == nil {
		t.Error("a trash that did nothing passed as done")
	}
	if _, err := r.Trash(dir, trash); err == nil || gone(dir) {
		t.Error("trashed the workspace itself")
	}
}

func TestChangesStayInTheRoot(t *testing.T) {
	outside := t.TempDir()
	secret := write(t, outside, "secret.txt", "s")
	repo := t.TempDir()
	dir := filepath.Join(repo, "sub") // a workspace below a repository
	own := write(t, dir, "own.txt", "o")
	sibling := write(t, repo, "sibling.txt", "x")
	write(t, dir, ".git/config", "c")
	link := filepath.Join(dir, "link")
	symlink(t, outside, link)
	r := openRoot(t, dir)
	trash := fakeTrash(t)

	through := filepath.Join(link, "secret.txt")
	dotdot := dir + string(filepath.Separator) + ".." + string(filepath.Separator) + "sibling.txt"
	git := filepath.Join(dir, ".git", "config")
	for _, p := range []string{secret, sibling, through, dotdot, git, filepath.Join(dir, ".git"), dir, "own.txt", "~/own.txt"} {
		if _, err := r.Rename(p, "n"); err == nil {
			t.Errorf("renamed %s", p)
		}
		if _, err := r.Trash(p, trash); err == nil {
			t.Errorf("trashed %s", p)
		}
		if _, err := r.Copy(p, dir, trash); err == nil {
			t.Errorf("copied %s", p)
		}
	}
	for _, d := range []string{outside, repo, link, filepath.Join(dir, ".git")} {
		if _, err := r.CreateFile(d, "n"); err == nil {
			t.Errorf("made a file in %s", d)
		}
		if _, err := r.Move(own, d); err == nil {
			t.Errorf("moved a file to %s", d)
		}
	}
	if read(t, secret) != "s" || read(t, sibling) != "x" || read(t, git) != "c" {
		t.Error("a file outside changed")
	}
	// The link itself is in the workspace; what it points to is not touched.
	if _, err := r.Trash(link, trash); err != nil || read(t, secret) != "s" {
		t.Error("trashing the link:", err)
	}
}

func TestFolderNamedTilde(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "~/x.txt", "x")
	r := openRoot(t, dir)
	c, err := r.CreateFile(filepath.Join(dir, "~"), "n.txt")
	if err != nil || c.Path != filepath.Join(dir, "~", "n.txt") || gone(c.Path) {
		t.Fatal(c.Path, err)
	}
	if _, err := r.Trash(filepath.Join(dir, "~"), fakeTrash(t)); err != nil {
		t.Fatal(err)
	}
	if home, _ := os.UserHomeDir(); gone(home) {
		t.Fatal("home is gone")
	}
}

func TestValidateEntryName(t *testing.T) {
	for _, n := range []string{"", " ", ".", "..", "a/b", `a\b`, ".git", ".GIT", "a\x00", "a\nb", strings.Repeat("x", 256)} {
		if ValidateEntryName(n) == nil {
			t.Errorf("%q passed", n)
		}
	}
	for _, n := range []string{"CON", "nul.txt", "a.", "a?"} {
		if validateEntryName("windows", n) == nil {
			t.Errorf("%q passed on Windows", n)
		}
	}
	for _, n := range []string{"a", "~", ".env", "中文 名.txt", ".gitignore"} {
		if err := validateEntryName("windows", n); err != nil {
			t.Errorf("%q: %v", n, err)
		}
	}
}

func TestCopyLeavesNothingOnFailure(t *testing.T) {
	if runtime.GOOS == "windows" || os.Getuid() == 0 {
		t.Skip()
	}
	dir := t.TempDir()
	write(t, dir, "src/a", "a")
	bad := write(t, dir, "src/b", "b")
	os.Chmod(bad, 0)
	if _, err := copyEntry(filepath.Join(dir, "src"), filepath.Join(dir, "dst")); err == nil {
		t.Fatal("copied an unreadable file")
	}
	os.RemoveAll(filepath.Join(dir, "dst"))
	// An item already at dst stays, whatever happens.
	write(t, dir, "dst/keep", "k")
	if copyItem(filepath.Join(dir, "src"), filepath.Join(dir, "dst")) == nil || read(t, filepath.Join(dir, "dst", "keep")) != "k" {
		t.Error("copying over a folder changed it")
	}
}

func TestRecycledItem(t *testing.T) {
	at := time.Date(2026, 5, 1, 12, 0, 0, 0, time.UTC)
	path := `C:\工作\a.txt`
	u := append(utf16.Encode([]rune(path)), 0)
	b := binary.LittleEndian.AppendUint64(nil, 2)
	b = binary.LittleEndian.AppendUint64(b, 5)
	b = binary.LittleEndian.AppendUint64(b, uint64(at.UnixNano()/100+116444736000000000))
	b = binary.LittleEndian.AppendUint32(b, uint32(len(u)))
	for _, c := range u {
		b = binary.LittleEndian.AppendUint16(b, c)
	}
	got, when, ok := recycledItem(b)
	if !ok || got != path || !when.Equal(at) {
		t.Errorf("%q %v %v", got, when, ok)
	}
	for n := range b {
		recycledItem(b[:n]) // cut short, it must not panic
	}
}

// A move to another disk says so, by each system's own error for it.
func TestMoveToAnotherDiskSaysSo(t *testing.T) {
	code := syscall.EXDEV
	if runtime.GOOS == "windows" {
		code = 17 // ERROR_NOT_SAME_DEVICE
	}
	err := renameErr(&os.LinkError{Op: "rename", Old: "a", New: "b", Err: code}, "b")
	if err == nil || !strings.Contains(err.Error(), "不在同一个磁盘上") {
		t.Errorf("%v", err)
	}
	if renameErr(nil, "b") != nil {
		t.Error("a rename that went well failed")
	}
}
