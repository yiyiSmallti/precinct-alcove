package fileops

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestGlobSplitAndMatch(t *testing.T) {
	got := SplitGlobs(`*.go, src/{a,b}/*.ts, [a,b].txt, foo\,bar.md`)
	want := []string{"*.go", "src/{a,b}/*.ts", "[a,b].txt", `foo\,bar.md`}
	if len(got) != len(want) {
		t.Fatalf("SplitGlobs = %#v, want %#v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("SplitGlobs[%d] = %q, want %q", i, got[i], want[i])
		}
	}

	cases := []struct {
		pat  string
		path string
		want bool
	}{
		{"*.go", "internal/app/app.go", true},
		{"*.go", "README.md", false},
		{"src/{a,b}/*.ts", "src/b/index.ts", true},
		{"src/{a,b}/*.ts", "src/c/index.ts", false},
		{"./docs/", "docs/SPEC.md", true},
		{"./docs/", "sub/docs/SPEC.md", false},
		{"vendor", "vendor/pkg/a.go", true},
		{"*.min.js, dist/", "dist/bundle.js", true},
		{"*.min.js, dist/", "src/main.js", false},
	}
	for _, tc := range cases {
		if got := MatchGlobs(tc.pat, tc.path); got != tc.want {
			t.Errorf("MatchGlobs(%q, %q) = %v, want %v", tc.pat, tc.path, got, tc.want)
		}
	}
}

func TestSearchAndReplace_GoAndRG(t *testing.T) {
	dir := t.TempDir()
	mustWrite := func(rel, content string) {
		t.Helper()
		p := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	mustWrite("src/alpha.go", "package src\n\nfunc HelloWorld() {\n\t// hello world\n\thello := 1\n\t_ = hello\n}\n")
	mustWrite("src/beta.ts", "export const helloWorld = 'hello';\nexport const helloworld2 = 'hi';\n")
	mustWrite("docs/note.md", "# Hello\nhello again\n")
	mustWrite("bin.dat", "hello\x00binary")

	engines := []bool{true}
	if FindRipgrep() != "" {
		engines = append(engines, false)
	}

	for _, fallback := range engines {
		label := "rg"
		if fallback {
			label = "go"
		}
		t.Run(label+"/case-insensitive", func(t *testing.T) {
			res, err := Search(context.Background(), SearchOptions{
				Root: dir, Query: "hello", UseFallback: fallback,
			})
			if err != nil {
				t.Fatal(err)
			}
			// bin.dat must be skipped; 3 text files match.
			if len(res.Files) != 3 {
				t.Fatalf("got %d files (%+v), want 3", len(res.Files), res.Files)
			}
		})

		t.Run(label+"/case-sensitive-whole-word", func(t *testing.T) {
			res, err := Search(context.Background(), SearchOptions{
				Root: dir, Query: "hello", CaseSensitive: true, WholeWord: true, UseFallback: fallback,
			})
			if err != nil {
				t.Fatal(err)
			}
			// alpha.go has 3 whole-word lowercase "hello", beta.ts has 1 ('hello'), note.md has 1.
			if res.TotalMatches != 5 {
				t.Fatalf("got %d matches (%+v), want 5", res.TotalMatches, res.Files)
			}
		})

		t.Run(label+"/regex-include-exclude", func(t *testing.T) {
			res, err := Search(context.Background(), SearchOptions{
				Root: dir, Query: `hello\w+`, Regex: true, Include: "*.ts, *.go", Exclude: "src/alpha.go", UseFallback: fallback,
			})
			if err != nil {
				t.Fatal(err)
			}
			if len(res.Files) != 1 || res.Files[0].RelPath != "src/beta.ts" || len(res.Files[0].Matches) != 2 {
				t.Fatalf("unexpected regex+glob result: %+v", res.Files)
			}
		})
	}

	// PreviewReplace + ReplaceAll (literal) + ReplaceAll (regex capture group).
	preview, err := PreviewReplace(context.Background(), SearchOptions{
		Root: dir, Query: "hello", CaseSensitive: true, WholeWord: true, Include: "*.md", UseFallback: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if preview.Files != 1 || preview.Matches != 1 {
		t.Fatalf("preview = %+v, want 1 file / 1 match", preview)
	}
	out, err := ReplaceAll(context.Background(), SearchOptions{
		Root: dir, Query: "hello", CaseSensitive: true, WholeWord: true, Include: "*.md", UseFallback: true,
	}, "greetings")
	if err != nil {
		t.Fatal(err)
	}
	if out.FilesChanged != 1 || out.MatchesReplaced != 1 {
		t.Fatalf("replace out = %+v, want 1/1", out)
	}
	gotMD, _ := os.ReadFile(filepath.Join(dir, "docs/note.md"))
	if string(gotMD) != "# Hello\ngreetings again\n" {
		t.Fatalf("replaced md = %q", string(gotMD))
	}

	// Regex capture-group replace in single file.
	n, err := ReplaceInFile(SearchOptions{
		Root: dir, Query: `const (\w+) =`, Regex: true,
	}, filepath.Join(dir, "src/beta.ts"), `let $1 =`)
	if err != nil || n != 2 {
		t.Fatalf("ReplaceInFile n=%d err=%v", n, err)
	}
	gotTS, _ := os.ReadFile(filepath.Join(dir, "src/beta.ts"))
	if !strings.Contains(string(gotTS), "let helloWorld =") || !strings.Contains(string(gotTS), "let helloworld2 =") {
		t.Fatalf("regex replace unexpected: %q", string(gotTS))
	}
}

func TestQuickOpenQueryAndFuzzyRanking(t *testing.T) {
	q1 := ParseQuickOpenQuery("src/app.go:42:8")
	if q1.Mode != QuickOpenFiles || q1.PathQuery != "src/app.go" || q1.Line != 42 || q1.Column != 8 {
		t.Fatalf("q1 = %+v", q1)
	}
	q2 := ParseQuickOpenQuery("@HandleRequest")
	if q2.Mode != QuickOpenSymbols || q2.SymbolTerm != "HandleRequest" {
		t.Fatalf("q2 = %+v", q2)
	}
	q3 := ParseQuickOpenQuery("#SearchFiles")
	if q3.Mode != QuickOpenSymbols || q3.SymbolTerm != "SearchFiles" {
		t.Fatalf("q3 = %+v", q3)
	}
	// Single-letter Windows drive should not be treated as :line.
	q4 := ParseQuickOpenQuery("C:12")
	if q4.Line != 0 || q4.PathQuery != "C:12" {
		t.Fatalf("q4 = %+v", q4)
	}

	files := []string{
		"internal/shell/shell.go",
		"internal/shell/file_explorer.go",
		"internal/app/file_handler.go",
		".env",
		"README.md",
	}
	// Exact stem / dotfile match.
	m := FuzzyMatchFiles(files, "env", nil, 10)
	if len(m) == 0 || m[0].RelPath != ".env" {
		t.Fatalf("expected .env first for 'env', got %+v", m)
	}
	// Separator equivalence (file-explorer matches file_explorer.go).
	m2 := FuzzyMatchFiles(files, "file-explorer", nil, 10)
	if len(m2) == 0 || m2[0].RelPath != "internal/shell/file_explorer.go" {
		t.Fatalf("expected file_explorer.go for separator-equiv query, got %+v", m2)
	}
	// Recent history precedence over non-recent fuzzy rank.
	m3 := FuzzyMatchFiles(files, "file", []string{"internal/app/file_handler.go"}, 10)
	if len(m3) < 2 || m3[0].RelPath != "internal/app/file_handler.go" || !m3[0].Recent {
		t.Fatalf("expected recent file first, got %+v", m3)
	}
}

func TestSymbolExtractionAndSearch(t *testing.T) {
	dir := t.TempDir()
	goFile := filepath.Join(dir, "sample.go")
	tsFile := filepath.Join(dir, "widget.ts")
	mdFile := filepath.Join(dir, "guide.md")
	_ = os.WriteFile(goFile, []byte("package sample\n\ntype Explorer struct{}\nfunc (e *Explorer) OpenFile() {}\nfunc TopLevelHelper() {}\n"), 0o644)
	_ = os.WriteFile(tsFile, []byte("export interface FileNode { name: string }\nexport async function loadTree() {}\n"), 0o644)
	_ = os.WriteFile(mdFile, []byte("# Overview\n## Quick Open\n"), 0o644)

	syms, err := SearchSymbols(context.Background(), dir, goFile, "", 50)
	if err != nil {
		t.Fatal(err)
	}
	if len(syms) < 3 || !syms[0].InCurrent {
		t.Fatalf("expected active file symbols first, got %+v", syms)
	}

	hit, err := SearchSymbols(context.Background(), dir, "", "loadTree", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(hit) == 0 || hit[0].Name != "loadTree" || hit[0].Kind != "fn" || hit[0].Line != 2 {
		t.Fatalf("expected loadTree fn at line 2, got %+v", hit)
	}

	mdSyms := ExtractFileSymbols(dir, mdFile)
	if len(mdSyms) != 2 || mdSyms[1].Name != "Quick Open" {
		t.Fatalf("markdown headings unexpected: %+v", mdSyms)
	}
}

func TestTreeOpsUnlimitedAndTrashUndo(t *testing.T) {
	dir := t.TempDir()

	// Verify > 500 entries and > 8 levels work with no cap.
	for i := 1; i <= 520; i++ {
		name := filepath.Join(dir, "file"+string(rune('0'+(i/100)%10))+string(rune('0'+(i/10)%10))+string(rune('0'+i%10))+".txt")
		if err := os.WriteFile(name, nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	_ = os.WriteFile(filepath.Join(dir, ".env"), []byte("A=1"), 0o644)
	_ = os.Mkdir(filepath.Join(dir, ".git"), 0o755)

	withoutDots, err := ReadDir(dir, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(withoutDots) != 520 {
		t.Fatalf("expected all 520 entries (no 500 cap), got %d", len(withoutDots))
	}
	withDots, err := ReadDir(dir, true)
	if err != nil {
		t.Fatal(err)
	}
	if len(withDots) != 521 { // .env included, .git still excluded
		t.Fatalf("expected 521 entries with dotfiles (.env shown, .git hidden), got %d", len(withDots))
	}

	// Natural sorting check.
	if CompareFileNames("file2.txt", "file10.txt") >= 0 {
		t.Fatalf("expected natural sort file2.txt < file10.txt")
	}

	// Create, rename, duplicate, copy, move, trash + undo restore.
	sub := t.TempDir()
	f1, err := CreateFile(sub, "hello.txt")
	if err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(f1, []byte("secret data"), 0o644)

	f2, err := Rename(f1, "world.txt")
	if err != nil || filepath.Base(f2) != "world.txt" {
		t.Fatalf("Rename failed: %s %v", f2, err)
	}
	dup, err := Duplicate(f2)
	if err != nil || filepath.Base(dup) != "world copy.txt" {
		t.Fatalf("Duplicate failed: %s %v", dup, err)
	}
	d1, err := CreateDir(sub, "folder")
	if err != nil {
		t.Fatal(err)
	}
	copied, err := CopyToDir(f2, d1)
	if err != nil || filepath.Dir(copied) != d1 {
		t.Fatalf("CopyToDir failed: %s %v", copied, err)
	}
	moved, err := MoveToDir(dup, d1)
	if err != nil || filepath.Dir(moved) != d1 {
		t.Fatalf("MoveToDir failed: %s %v", moved, err)
	}

	// Fake trash function moves to a temp trash dir (never touches real ~/.Trash).
	fakeTrash := t.TempDir()
	rec, err := Trash(f2, func(p string) error {
		return os.Rename(p, filepath.Join(fakeTrash, filepath.Base(p)))
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(f2); !os.IsNotExist(err) {
		t.Fatalf("expected trashed file to be removed from orig path")
	}
	if err := rec.Restore(); err != nil {
		t.Fatal(err)
	}
	restored, err := os.ReadFile(f2)
	if err != nil || string(restored) != "secret data" {
		t.Fatalf("restored content mismatch: %q %v", string(restored), err)
	}

	// Directory trash + undo restore.
	recDir, err := Trash(d1, func(p string) error {
		return os.RemoveAll(p)
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := recDir.Restore(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(d1, "world.txt")); err != nil {
		t.Fatalf("expected restored folder child: %v", err)
	}
}

func TestGitStatusParsingAndPropagation(t *testing.T) {
	root := filepath.FromSlash("/repo")
	raw := strings.Join([]string{
		" M src/a/foo.go",
		"?? src/b/new.go",
		" D src/c/gone.go",
		"!! dist/out.js",
		"R  src/d/newname.go",
		"src/d/oldname.go",
	}, "\x00") + "\x00"
	m := ParseGitStatusPorcelainZ(root, []byte(raw))

	if st, _ := m.StatusOf(filepath.Join(root, "src/a/foo.go"), false); st != GitModified {
		t.Fatalf("foo.go = %q, want modified", st)
	}
	if st, _ := m.StatusOf(filepath.Join(root, "src/a"), true); st != GitModified {
		t.Fatalf("src/a folder = %q, want modified", st)
	}
	if st, _ := m.StatusOf(filepath.Join(root, "src/b"), true); st != GitUntracked {
		t.Fatalf("src/b folder = %q, want untracked", st)
	}
	// Deleted must NOT propagate to ancestor folders (matching Orca).
	if st, _ := m.StatusOf(filepath.Join(root, "src/c"), true); st != GitNone {
		t.Fatalf("src/c folder = %q, want empty (deleted does not propagate)", st)
	}
	if _, ign := m.StatusOf(filepath.Join(root, "dist/out.js"), false); !ign {
		t.Fatalf("dist/out.js should be marked ignored")
	}
	if st, _ := m.StatusOf(filepath.Join(root, "src/d/newname.go"), false); st != GitRenamed {
		t.Fatalf("newname.go = %q, want renamed", st)
	}

	// Real git repo integration check if git is installed.
	if _, err := exec.LookPath("git"); err == nil {
		repo := t.TempDir()
		run := func(args ...string) {
			cmd := exec.Command("git", args...)
			cmd.Dir = repo
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("git %v: %v\n%s", args, err, out)
			}
		}
		run("init")
		_ = os.WriteFile(filepath.Join(repo, "untracked.txt"), []byte("hi"), 0o644)
		gm, err := ReadGitStatus(context.Background(), repo)
		if err != nil || gm == nil {
			t.Fatalf("ReadGitStatus: %v %v", gm, err)
		}
		if st, _ := gm.StatusOf(filepath.Join(repo, "untracked.txt"), false); st != GitUntracked {
			t.Fatalf("real git untracked.txt = %q, want untracked", st)
		}
	}
}

func TestDirWatcherNotifiesOnChange(t *testing.T) {
	dir := t.TempDir()
	var hits atomic.Int32
	w := NewDirWatcher(func(dirs []string) {
		hits.Add(1)
	})
	defer w.Close()

	w.SetDirs([]string{dir})
	// Give kqueue/backend a moment to register.
	time.Sleep(30 * time.Millisecond)

	if err := os.WriteFile(filepath.Join(dir, "created.txt"), []byte("ok"), 0o644); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if hits.Load() > 0 {
			return
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatal("DirWatcher did not fire after file creation")
}

func TestExternalEditorBuildLaunchArgs(t *testing.T) {
	cases := []struct {
		name     string
		goos     string
		ed       ExternalEditor
		resolved string
		target   LaunchTarget
		wantExe  string
		wantArgs []string
	}{
		{
			name:     "vscode with line",
			goos:     "darwin",
			ed:       ExternalEditor{ID: "vscode", Label: "VS Code", Command: "code"},
			resolved: "/usr/local/bin/code",
			target:   LaunchTarget{Path: "/ws/main.go", Line: 42, Column: 5},
			wantExe:  "/usr/local/bin/code",
			wantArgs: []string{"--goto", "/ws/main.go:42:5"},
		},
		{
			name:     "cursor with line",
			goos:     "darwin",
			ed:       ExternalEditor{ID: "cursor", Label: "Cursor", Command: "cursor"},
			resolved: "/usr/local/bin/cursor",
			target:   LaunchTarget{Path: "/ws/main.go", Line: 10},
			wantExe:  "/usr/local/bin/cursor",
			wantArgs: []string{"--goto", "/ws/main.go:10"},
		},
		{
			name:     "cursor dir uses new-window",
			goos:     "darwin",
			ed:       ExternalEditor{ID: "cursor", Label: "Cursor", Command: "cursor"},
			resolved: "/usr/local/bin/cursor",
			target:   LaunchTarget{Path: "/ws", IsDir: true},
			wantExe:  "/usr/local/bin/cursor",
			wantArgs: []string{"--new-window", "/ws"},
		},
		{
			name:     "zed with line",
			goos:     "darwin",
			ed:       ExternalEditor{ID: "zed", Label: "Zed", Command: "zed"},
			resolved: "/usr/local/bin/zed",
			target:   LaunchTarget{Path: "/ws/main.go", Line: 99},
			wantExe:  "/usr/local/bin/zed",
			wantArgs: []string{"/ws/main.go:99"},
		},
		{
			name:     "windows cmd shim wrapped via cmd.exe",
			goos:     "windows",
			ed:       ExternalEditor{ID: "vscode", Label: "VS Code", Command: "code"},
			resolved: `C:\VSCode\bin\code.cmd`,
			target:   LaunchTarget{Path: `C:\ws\a.go`, Line: 7},
			wantExe:  "cmd.exe",
			wantArgs: []string{"/d", "/c", `C:\VSCode\bin\code.cmd`, "--goto", `C:\ws\a.go:7`},
		},
		{
			name:     "custom template placeholders",
			goos:     "darwin",
			ed:       ExternalEditor{ID: "custom1", Label: "MyEd", Command: "myed --open {file} --line {line}"},
			resolved: "",
			target:   LaunchTarget{Path: "/ws/a.go", Line: 15},
			wantExe:  "myed",
			wantArgs: []string{"--open", "/ws/a.go", "--line", "15"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			exe, args, err := BuildLaunchCommand(tc.goos, tc.ed, tc.resolved, tc.target)
			if err != nil {
				t.Fatal(err)
			}
			if exe != tc.wantExe {
				t.Fatalf("exe = %q, want %q", exe, tc.wantExe)
			}
			if strings.Join(args, "\x00") != strings.Join(tc.wantArgs, "\x00") {
				t.Fatalf("args = %#v, want %#v", args, tc.wantArgs)
			}
		})
	}
}
