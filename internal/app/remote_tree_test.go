package app

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/fileops"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/githistory"
	"github.com/yiyiSmallti/precinct-alcove/internal/jsonrpc"
	"github.com/yiyiSmallti/precinct-alcove/internal/mesh"
)

func treeCall(t *testing.T, a *App, id, role string, method string, r mesh.TreeRequest) (*mesh.TreeResponse, error) {
	t.Helper()
	r.WorkspaceID = id
	raw, _ := json.Marshal(r)
	out, err := a.HandleRemoteRequest(context.Background(), mesh.TrustedPeer{Role: role, DeviceID: "peer"}, method, raw)
	if err != nil {
		return nil, err
	}
	return out.(*mesh.TreeResponse), nil
}

func treeCode(err error) int {
	var je *jsonrpc.Error
	if errors.As(err, &je) {
		return je.Code
	}
	return 0
}

func TestRemoteTreeReadsAndSaves(t *testing.T) {
	a, id, dir := mobileTestApp(t)
	if snap, err := a.BuildSnapshot(mesh.RoleFull); err != nil || !snap.Trees {
		t.Fatal("snapshot does not say it serves trees", err)
	}
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(os.MkdirAll(filepath.Join(dir, "src"), 0o755))
	must(os.WriteFile(filepath.Join(dir, "src", "a.go"), []byte("package a\n"), 0o644))
	must(os.WriteFile(filepath.Join(dir, ".env"), []byte("SECRET=1\n"), 0o644))
	outside := t.TempDir()
	must(os.WriteFile(filepath.Join(outside, "x.txt"), []byte("out"), 0o644))
	if runtime.GOOS != "windows" {
		must(os.Symlink(outside, filepath.Join(dir, "out")))
		must(os.Symlink(".env", filepath.Join(dir, "env")))
	}

	list, err := treeCall(t, a, id, mesh.RoleReadOnly, mesh.MethodTreeRead, mesh.TreeRequest{Op: mesh.TreeList})
	must(err)
	for _, e := range list.Entries {
		if e.Name == ".env" {
			t.Fatal("a read-only device sees hidden files")
		}
	}
	if len(list.Entries) == 0 || list.Entries[0].Name != "src" || !list.Entries[0].Dir {
		t.Fatalf("folders first: %+v", list.Entries)
	}
	full, err := treeCall(t, a, id, mesh.RoleFull, mesh.MethodTreeRead, mesh.TreeRequest{Op: mesh.TreeList})
	must(err)
	if !hasEntry(full.Entries, ".env") {
		t.Fatalf("full control sees dotfiles: %+v", full.Entries)
	}

	for _, p := range []string{"../x", "/etc/passwd", "C:/x", "src\\a.go", "src/../../x", ".git/config", ".env", "out/x.txt", "env"} {
		if _, err := treeCall(t, a, id, mesh.RoleReadOnly, mesh.MethodTreeRead, mesh.TreeRequest{Op: mesh.TreeFile, Path: p}); err == nil {
			t.Fatalf("read-only read %q", p)
		}
	}
	for _, p := range []string{"../x", "out/x.txt", ".git/config"} {
		if _, err := treeCall(t, a, id, mesh.RoleFull, mesh.MethodTreeRead, mesh.TreeRequest{Op: mesh.TreeFile, Path: p}); err == nil {
			t.Fatalf("full read %q", p)
		}
		if _, err := treeCall(t, a, id, mesh.RoleFull, mesh.MethodTreeWrite, mesh.TreeRequest{Op: mesh.TreeSave, Path: p, Data: []byte("x"), Force: true}); err == nil {
			t.Fatalf("full wrote %q", p)
		}
	}
	if b, _ := os.ReadFile(filepath.Join(outside, "x.txt")); string(b) != "out" {
		t.Fatal("wrote through a link out of the workspace")
	}

	f, err := treeCall(t, a, id, mesh.RoleReadOnly, mesh.MethodTreeRead, mesh.TreeRequest{Op: mesh.TreeFile, Path: "src/a.go"})
	must(err)
	if string(f.Data) != "package a\n" || f.Sum != fileops.Sum(f.Data) {
		t.Fatalf("%+v", f)
	}
	if same, _ := treeCall(t, a, id, mesh.RoleReadOnly, mesh.MethodTreeRead, mesh.TreeRequest{Op: mesh.TreeFile, Path: "src/a.go", Have: f.Sum}); !same.Same || same.Data != nil {
		t.Fatal("unchanged file sent again")
	}

	if _, err := treeCall(t, a, id, mesh.RoleReadOnly, mesh.MethodTreeWrite, mesh.TreeRequest{Op: mesh.TreeSave, Path: "src/a.go", Data: []byte("x"), Base: f.Sum}); err == nil {
		t.Fatal("read-only device saved")
	}
	saved, err := treeCall(t, a, id, mesh.RoleFull, mesh.MethodTreeWrite, mesh.TreeRequest{Op: mesh.TreeSave, Path: "src/a.go", Data: []byte("package b\n"), Base: f.Sum})
	must(err)
	if saved.Sum != fileops.Sum([]byte("package b\n")) {
		t.Fatal(saved.Sum)
	}
	// Saved from what was read before: someone else changed it since.
	_, err = treeCall(t, a, id, mesh.RoleFull, mesh.MethodTreeWrite, mesh.TreeRequest{Op: mesh.TreeSave, Path: "src/a.go", Data: []byte("package c\n"), Base: f.Sum})
	if treeCode(err) != mesh.CodeTreeChanged {
		t.Fatalf("conflict not told: %v", err)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "src", "a.go")); string(b) != "package b\n" {
		t.Fatal(string(b))
	}
	_, err = treeCall(t, a, id, mesh.RoleFull, mesh.MethodTreeWrite, mesh.TreeRequest{Op: mesh.TreeSave, Path: "src/a.go", Data: []byte("package c\n"), Force: true})
	must(err)

	if _, err := treeCall(t, a, id, mesh.RoleFull, mesh.MethodTreeRead, mesh.TreeRequest{Op: mesh.TreeFile, Path: "src/gone.go"}); treeCode(err) != mesh.CodeTreeGone {
		t.Fatalf("missing file: %v", err)
	}

	res, err := treeCall(t, a, id, mesh.RoleReadOnly, mesh.MethodTreeRead, mesh.TreeRequest{Op: mesh.TreeSearch, Search: &fileops.SearchOptions{Query: "SECRET"}})
	must(err)
	if res.Search.Total != 0 {
		t.Fatal("search showed a hidden file to a read-only device")
	}
	res, err = treeCall(t, a, id, mesh.RoleReadOnly, mesh.MethodTreeRead, mesh.TreeRequest{Op: mesh.TreeSearch, Search: &fileops.SearchOptions{Query: "package"}})
	must(err)
	if res.Search.Total != 1 || res.Search.Files[0].RelPath != "src/a.go" || res.Search.Files[0].Path != "" {
		t.Fatalf("%+v", res.Search)
	}
	for _, within := range []string{"out", "env", ".env", "src/../.."} {
		res, err := treeCall(t, a, id, mesh.RoleReadOnly, mesh.MethodTreeRead, mesh.TreeRequest{Op: mesh.TreeSearch, Search: &fileops.SearchOptions{Query: "[a-zA-Z]", Regex: true, Within: within}})
		if err == nil {
			t.Fatalf("searched in %q: %+v", within, res.Search)
		}
	}
	res, err = treeCall(t, a, id, mesh.RoleReadOnly, mesh.MethodTreeRead, mesh.TreeRequest{Op: mesh.TreeSearch, Search: &fileops.SearchOptions{Query: "package", Within: "src"}})
	must(err)
	if res.Search.Total != 1 {
		t.Fatalf("%+v", res.Search)
	}
	files, err := treeCall(t, a, id, mesh.RoleReadOnly, mesh.MethodTreeRead, mesh.TreeRequest{Op: mesh.TreeFiles})
	must(err)
	for _, p := range files.Files {
		if p == ".env" {
			t.Fatal("quick open lists a hidden file to a read-only device")
		}
	}
	if !contains(files.Files, "src/a.go") {
		t.Fatal(files.Files)
	}
}

func TestRemoteTreeChanges(t *testing.T) {
	a, id, dir := mobileTestApp(t)
	a.TrashItem = func(p string) error { return os.Rename(p, filepath.Join(t.TempDir(), "gone")) }
	write := func(r mesh.TreeRequest) *mesh.TreeResponse {
		t.Helper()
		out, err := treeCall(t, a, id, mesh.RoleFull, mesh.MethodTreeWrite, r)
		if err != nil {
			t.Fatal(r.Op, err)
		}
		return out
	}
	if out := write(mesh.TreeRequest{Op: mesh.TreeNewFolder, Name: "docs"}); out.Path != "docs" {
		t.Fatal(out.Path)
	}
	if out := write(mesh.TreeRequest{Op: mesh.TreeNewFile, Path: "docs", Name: "a.md"}); out.Path != "docs/a.md" {
		t.Fatal(out.Path)
	}
	for _, name := range []string{"../b.md", "x/y", ""} {
		if _, err := treeCall(t, a, id, mesh.RoleFull, mesh.MethodTreeWrite, mesh.TreeRequest{Op: mesh.TreeRename, Path: "docs/a.md", Name: name}); err == nil {
			t.Fatalf("renamed to %q", name)
		}
	}
	if _, err := treeCall(t, a, id, mesh.RoleFull, mesh.MethodTreeWrite, mesh.TreeRequest{Op: mesh.TreeNewFile, Name: ".git"}); err == nil {
		t.Fatal("made .git")
	}
	out := write(mesh.TreeRequest{Op: mesh.TreeRename, Path: "docs/a.md", Name: "b.md"})
	if out.Path != "docs/b.md" {
		t.Fatal(out.Path)
	}
	if out.Undo != "" {
		write(mesh.TreeRequest{Op: mesh.TreeUndo, Token: out.Undo})
		if _, err := os.Stat(filepath.Join(dir, "docs", "a.md")); err != nil {
			t.Fatal("undo did not take the rename back")
		}
		write(mesh.TreeRequest{Op: mesh.TreeRename, Path: "docs/a.md", Name: "b.md"})
	}
	if _, err := treeCall(t, a, id, mesh.RoleFull, mesh.MethodTreeWrite, mesh.TreeRequest{Op: mesh.TreeTrash}); err == nil {
		t.Fatal("trashed the workspace folder")
	}
	write(mesh.TreeRequest{Op: mesh.TreeTrash, Path: "docs/b.md"})
	if _, err := os.Stat(filepath.Join(dir, "docs", "b.md")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("not deleted")
	}
	// Another device cannot take back this one's change.
	if out.Undo != "" {
		if _, err := a.HandleRemoteRequest(context.Background(), mesh.TrustedPeer{Role: mesh.RoleFull, DeviceID: "other"}, mesh.MethodTreeWrite,
			mustJSON(mesh.TreeRequest{WorkspaceID: id, Op: mesh.TreeUndo, Token: out.Undo})); err == nil {
			t.Fatal("undo by another device")
		}
	}
}

func TestRemoteTreeHistory(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	a, id, dir := mobileTestApp(t)
	git := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-c", "user.name=Tester", "-c", "user.email=t@example.invalid", "-c", "commit.gpgsign=false"}, args...)...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatal(string(out), err)
		}
	}
	git("init", "-q")
	if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte("one\ntwo\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	git("add", "a.txt")
	git("commit", "-q", "-m", "第一次")
	read := func(r mesh.TreeRequest) *mesh.TreeResponse {
		t.Helper()
		out, err := treeCall(t, a, id, mesh.RoleReadOnly, mesh.MethodTreeRead, r)
		if err != nil {
			t.Fatal(r.Op, err)
		}
		return out
	}
	h := read(mesh.TreeRequest{Op: mesh.TreeHistory, History: &githistory.HistoryOptions{Filter: githistory.FilterHead, Limit: 10}})
	if len(h.History.Items) != 1 || h.History.Items[0].Subject != "第一次" || h.History.Items[0].Author != "Tester" {
		t.Fatalf("%+v", h.History)
	}
	c := read(mesh.TreeRequest{Op: mesh.TreeCommit, Query: h.History.Items[0].ID})
	if len(c.Commit.Files) != 1 || c.Commit.Files[0].Path != "a.txt" || c.Commit.Files[0].Added != 2 {
		t.Fatalf("%+v", c.Commit)
	}
	if _, err := treeCall(t, a, id, mesh.RoleReadOnly, mesh.MethodTreeRead, mesh.TreeRequest{Op: mesh.TreeCommit, Query: "--output=/tmp/x"}); err == nil {
		t.Fatal("an option passed as a commit")
	}
	b := read(mesh.TreeRequest{Op: mesh.TreeBlame, Path: "a.txt"})
	if b.Blame.Kind != githistory.BlameReady || len(b.Blame.Lines) != 2 || b.Blame.Commits[0].Author != "Tester" {
		t.Fatalf("%+v", b.Blame)
	}
}

func hasEntry(es []mesh.TreeEntry, name string) bool {
	for _, e := range es {
		if e.Name == name {
			return true
		}
	}
	return false
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

func mustJSON(v any) json.RawMessage {
	b, _ := json.Marshal(v)
	return b
}
