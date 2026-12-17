package fileops

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

func TestParseQuickOpenQuery(t *testing.T) {
	for in, want := range map[string]QuickOpenQuery{
		"src/app.go:42:8": {PathQuery: "src/app.go", Line: 42, Column: 8},
		" app.go:42 ":     {PathQuery: "app.go", Line: 42},
		":7":              {Line: 7},
		"C:12":            {PathQuery: "C:12"},
		"a:":              {PathQuery: "a:"},
		"@ Open":          {Mode: QuickOpenSymbols, SymbolTerm: "Open"},
		"#Open":           {Mode: QuickOpenSymbols, SymbolTerm: "Open"},
	} {
		want.Raw = in
		if got := ParseQuickOpenQuery(in); got != want {
			t.Errorf("%q: %+v, want %+v", in, got, want)
		}
	}
}

func TestFuzzyMatchFiles(t *testing.T) {
	files := []string{"internal/shell/shell.go", "internal/shell/file_explorer.go", "internal/app/file_handler.go", "internal/shell/FileTree.go", ".env", "README.md", "文档/说明.md"}
	for q, want := range map[string]string{
		"env": ".env", "file-explorer": "internal/shell/file_explorer.go", "shgo": "internal/shell/shell.go",
		"readme": "README.md", "说明": "文档/说明.md", "app file": "internal/app/file_handler.go", "filetree": "internal/shell/FileTree.go",
	} {
		if m := FuzzyMatchFiles(context.Background(), files, q, nil, 10); len(m) == 0 || m[0].RelPath != want {
			t.Errorf("%q: %+v, want %s first", q, m, want)
		}
	}
	if m := FuzzyMatchFiles(context.Background(), files, "zzz", nil, 10); len(m) != 0 {
		t.Error(m)
	}
	m := FuzzyMatchFiles(context.Background(), files, "file", []string{"gone.go", "internal/app/file_handler.go"}, 10)
	if len(m) != 3 || m[0].RelPath != "internal/app/file_handler.go" || !m[0].Recent {
		t.Errorf("recent: %+v", m)
	}
	m = FuzzyMatchFiles(context.Background(), files, "", []string{"README.md"}, 3)
	if len(m) != 3 || m[0].RelPath != "README.md" {
		t.Errorf("nothing typed: %+v", m)
	}
}

func TestFuzzyMatchManyFiles(t *testing.T) {
	var files []string
	for i := range 200000 {
		files = append(files, fmt.Sprintf("some/folder/of/pkg%d/component_%d.tsx", i%997, i))
	}
	began := time.Now()
	if m := FuzzyMatchFiles(context.Background(), files, "c", nil, 50); len(m) != 50 {
		t.Fatal(len(m))
	}
	if m := FuzzyMatchFiles(context.Background(), files, "component_77777", nil, 50); len(m) == 0 || m[0].Name != "component_77777.tsx" {
		t.Error(m)
	}
	if d := time.Since(began); d > 10*time.Second {
		t.Errorf("took %v", d)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if FuzzyMatchFiles(ctx, files, "c", nil, 50) != nil {
		t.Error("went on after it was stopped")
	}
}

func TestListWorkspaceFiles(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "a.go", "")
	write(t, dir, ".env", "")
	write(t, dir, "node_modules/x/i.js", "")
	write(t, dir, "~/t.txt", "")
	got, cut, err := ListWorkspaceFiles(context.Background(), dir)
	slices.Sort(got)
	if err != nil || cut || !slices.Equal(got, []string{".env", "a.go", "~/t.txt"}) {
		t.Error(got, cut, err)
	}
	if _, err := exec.LookPath("git"); err != nil {
		return
	}
	cmd := exec.Command("git", "init", "-q")
	cmd.Dir = dir
	if err := cmd.Run(); err != nil {
		t.Fatal(err)
	}
	got, _, err = ListWorkspaceFiles(context.Background(), dir)
	slices.Sort(got)
	if err != nil || !slices.Equal(got, []string{".env", "a.go", "~/t.txt"}) {
		t.Error("in a repository:", got, err)
	}
	if l := (&fileList{limit: 1}); l.walk(context.Background(), dir) != nil || !l.cut || len(l.files) != 1 {
		t.Error("the limit:", l.files, l.cut)
	}
}

func TestSymbols(t *testing.T) {
	dir := t.TempDir()
	goFile := write(t, dir, "sample.go", "package sample\n\ntype Explorer struct{}\n\nfunc (e *Explorer) OpenFile() {}\nfunc helper() {}\n")
	write(t, dir, "widget.ts", "export interface FileNode { name: string }\nexport async function loadTree() {}\n")
	md := write(t, dir, "guide.md", "# Overview\n```\n# not\n```\n## Quick Open\n")
	find := func(active, q string) []SymbolMatch {
		t.Helper()
		s, err := SearchSymbols(context.Background(), dir, active, q, 20)
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	if s := find(goFile, ""); len(s) != 3 || s[1].Name != "Explorer.OpenFile" || s[1].Line != 5 || !s[1].InCurrent {
		t.Errorf("outline: %+v", s)
	}
	if s := find("", ""); len(s) != 0 {
		t.Errorf("nothing asked: %+v", s)
	}
	if s := find("", "loadTree"); len(s) != 1 || s[0].Kind != "fn" || s[0].Line != 2 || s[0].RelPath != "widget.ts" {
		t.Errorf("%+v", s)
	}
	for _, q := range []string{"openfile", "Explorer.Open"} {
		if s := find("", q); len(s) == 0 || s[0].Name != "Explorer.OpenFile" {
			t.Errorf("%s: %+v", q, s)
		}
	}
	if s := ExtractFileSymbols(dir, md); len(s) != 2 || s[1].Name != "Quick Open" || s[1].Line != 5 {
		t.Errorf("%+v", s)
	}
}

func TestGitStatus(t *testing.T) {
	raw := " M src/a/foo.go\x00?? src/b/\x00 D src/c/gone.go\x00!! dist/\x00R  src/d/new.go\x00src/d/old.go\x00"
	root := filepath.FromSlash("/repo/src")
	m := parseGitStatus(root, "src/", []byte(raw))
	for p, want := range map[string]GitFileStatus{
		"a/foo.go": GitModified, "a/other.go": GitNone, "b/x/new.go": GitUntracked, "d/new.go": GitRenamed, "d/old.go": GitNone, "../dist/a": GitNone,
	} {
		if got := m.StatusOf(filepath.Join(root, filepath.FromSlash(p)), false); got != want {
			t.Errorf("%s: %q, want %q", p, got, want)
		}
	}
	for p, want := range map[string]GitFileStatus{"a": GitModified, "b": GitUntracked, "c": GitNone} {
		if got := m.StatusOf(filepath.Join(root, p), true); got != want {
			t.Errorf("folder %s: %q, want %q", p, got, want)
		}
	}

	if _, err := exec.LookPath("git"); err != nil {
		return
	}
	repo := t.TempDir()
	if m, err := ReadGitStatus(context.Background(), repo); m != nil || err != nil {
		t.Error("no repository:", m, err)
	}
	cmd := exec.Command("git", "init", "-q")
	cmd.Dir = repo
	if err := cmd.Run(); err != nil {
		t.Fatal(err)
	}
	write(t, repo, "web/.gitignore", "out\n")
	write(t, repo, "web/out/deep/x", "")
	write(t, repo, "web/新.txt", "")
	// The workspace is a folder of the repository, named through a link.
	link := filepath.Join(t.TempDir(), "ws")
	symlink(t, filepath.Join(repo, "web"), link)
	m, err := ReadGitStatus(context.Background(), link)
	if err != nil {
		t.Fatal(err)
	}
	if got := m.StatusOf(filepath.Join(link, "新.txt"), false); got != GitUntracked {
		t.Errorf("新.txt: %q", got)
	}
	if got := m.StatusOf(filepath.Join(link, "out", "deep", "x"), false); got != GitIgnored {
		t.Errorf("out/deep/x: %q", got)
	}
	if _, err := os.Stat(filepath.Join(repo, ".git", "index.lock")); err == nil {
		t.Error("left a lock")
	}
}
