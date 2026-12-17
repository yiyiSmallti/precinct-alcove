package fileops

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// bothEngines runs f with the search in Go and, where there is one, ripgrep.
func bothEngines(t *testing.T, f func(t *testing.T, noRG bool)) {
	t.Run("go", func(t *testing.T) { f(t, true) })
	t.Run("rg", func(t *testing.T) {
		if FindRipgrep() == "" {
			t.Skip("ripgrep is not installed")
		}
		f(t, false)
	})
}

func find(t *testing.T, o SearchOptions) SearchResult {
	t.Helper()
	res, err := Search(context.Background(), o)
	if err != nil {
		t.Fatal(err)
	}
	return res
}

func TestSearch(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "src/alpha.go", "package src\n\n\t// hello world\n\thello := 1\r\n\t_ = helloWorld\n")
	write(t, dir, "src/beta.ts", "const Hello = 'hello';\n")
	write(t, dir, "docs/笔记.md", "搜索文件 和 文件\n")
	write(t, dir, "bin.dat", "hello\x00")
	write(t, dir, ".git/x", "hello")
	write(t, dir, ".env", "hello=1")
	bothEngines(t, func(t *testing.T, no bool) {
		for _, c := range []struct {
			o           SearchOptions
			files, hits int
		}{
			{SearchOptions{Query: "hello"}, 3, 6},
			{SearchOptions{Query: "hello", CaseSensitive: true}, 3, 5},
			{SearchOptions{Query: "hello", CaseSensitive: true, WholeWord: true}, 3, 4},
			{SearchOptions{Query: "文件", WholeWord: true}, 1, 1},
			{SearchOptions{Query: "文件"}, 1, 2},
			{SearchOptions{Query: `hello\w+`, Regex: true}, 1, 1},
			{SearchOptions{Query: `1$`, Regex: true}, 2, 2},
			{SearchOptions{Query: `x*`, Regex: true, Include: "*.ts"}, 0, 0},
			{SearchOptions{Query: "a.b"}, 0, 0},
			{SearchOptions{Query: "hello", Include: "*.go,*.ts", Exclude: "alpha.go"}, 1, 2},
			{SearchOptions{Query: "hello", Within: "src"}, 2, 5},
			{SearchOptions{Query: "hello", Within: "src/beta.ts"}, 1, 2},
		} {
			c.o.Root, c.o.noRipgrep = dir, no
			if res := find(t, c.o); len(res.Files) != c.files || res.Total != c.hits {
				t.Errorf("%+v: %d files, %d matches, want %d, %d", c.o, len(res.Files), res.Total, c.files, c.hits)
			}
		}
		m := find(t, SearchOptions{Root: dir, Query: "world", Within: "src", noRipgrep: no, CaseSensitive: true}).Files[0].Matches[0]
		if m.Line != 3 || m.Column != 11 || m.Before != "// hello " || m.Text != "world" || m.After != "" {
			t.Errorf("%+v", m)
		}
		for _, o := range []SearchOptions{{Query: "("}, {Query: ""}, {Query: "a\nb"}, {Query: "a", Within: "../x"}} {
			o.Root, o.Regex, o.noRipgrep = dir, true, no
			if _, err := Search(context.Background(), o); err == nil {
				t.Errorf("%+v passed", o)
			}
		}
	})
}

func TestSearchLeavesOutIgnoredFiles(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip()
	}
	dir := t.TempDir()
	git := func(at string, args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-c", "user.name=t", "-c", "user.email=t@t"}, args...)...)
		cmd.Dir = at
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %s", args, out)
		}
	}
	git(dir, "init", "-q")
	write(t, dir, ".gitignore", "out/\n")
	write(t, dir, "out/a.txt", "needle")
	write(t, dir, "tracked.txt", "needle")
	git(dir, "add", ".")
	write(t, dir, "new 文件.txt", "needle")
	write(t, dir, "sub/nested/n.txt", "needle")
	git(filepath.Join(dir, "sub", "nested"), "init", "-q")
	outside := write(t, t.TempDir(), "o.txt", "needle")
	symlink(t, outside, filepath.Join(dir, "link.txt"))
	bothEngines(t, func(t *testing.T, no bool) {
		var got []string
		for _, f := range find(t, SearchOptions{Root: dir, Query: "needle", noRipgrep: no}).Files {
			got = append(got, f.RelPath)
		}
		if s := strings.Join(got, "|"); s != "new 文件.txt|sub/nested/n.txt|tracked.txt" {
			t.Error(s)
		}
	})
	// A workspace that is a folder of the repository has its own files only.
	if res := find(t, SearchOptions{Root: filepath.Join(dir, "sub"), Query: "needle", noRipgrep: true}); len(res.Files) != 1 {
		t.Errorf("%+v", res.Files)
	}
}

// An include narrows the search; it never brings back what Git ignores, in a
// search or a replacement.
func TestSearchIncludeLeavesOutIgnoredFiles(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip()
	}
	dir := t.TempDir()
	cmd := exec.Command("git", "init", "-q")
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git init: %s", out)
	}
	write(t, dir, ".gitignore", "gen.js\n.env.js\ndist/\nnode_modules/\n*.log\n!keep.log\n")
	for _, f := range []string{
		"a.js", "gen.js", ".env.js", "dist/b.js", "node_modules/m/i.js", "keep.log", "x.log",
		"src/c.js", "src/d.ts", "pkg/src/e.js", ".github/w.js", "#n.md",
	} {
		write(t, dir, f, "needle")
	}
	bothEngines(t, func(t *testing.T, no bool) {
		for _, c := range []struct{ include, exclude, within, want string }{
			{"*.js", "", "", ".github/w.js|a.js|pkg/src/e.js|src/c.js"},
			{"*", "", "", "#n.md|.github/w.js|a.js|keep.log|pkg/src/e.js|src/c.js|src/d.ts"},
			{"dist", "", "", ""},
			{"dist/", "", "", ""},
			{"gen.js, .env.js", "", "", ""},
			{"*.log", "", "", "keep.log"},
			{"src", "", "", "pkg/src/e.js|src/c.js|src/d.ts"},
			{"src/", "", "", "pkg/src/e.js|src/c.js|src/d.ts"},
			{"./src", "", "", "src/c.js|src/d.ts"},
			{"src/*.js", "", "", "src/c.js"},
			{"src/*.{js,ts}", "*.ts", "", "src/c.js"},
			{"src", "src/", "", ""},
			{"*.js", "", "src", "src/c.js"},
			{"/src/*.js", "", "src", "src/c.js"},
			{"*.ts", "", "src/c.js", ""},
			{"#n.md", "", "", "#n.md"},
			{"/", "", "", ""},
		} {
			o := SearchOptions{Root: dir, Query: "needle", Include: c.include, Exclude: c.exclude, Within: c.within, noRipgrep: no}
			var got []string
			for _, f := range find(t, o).Files {
				got = append(got, f.RelPath)
			}
			if s := strings.Join(got, "|"); s != c.want {
				t.Errorf("include %q, exclude %q in %q: %s, want %s", c.include, c.exclude, c.within, s, c.want)
			}
			if p := plan(t, o, "thread"); len(p.Files) != len(got) {
				t.Errorf("include %q: a replacement of %d files, the search has %d", c.include, len(p.Files), len(got))
			}
		}
	})
	if FindRipgrep() == "" {
		return
	}
	_, err := Search(context.Background(), SearchOptions{Root: dir, Query: "needle", Include: "[a"})
	if err == nil || !strings.Contains(err.Error(), "包含或排除的写法不对") || strings.Contains(err.Error(), "alcove-search") {
		t.Errorf("a bad include: %v", err)
	}
}

func TestSearchLongLine(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "min.js", strings.Repeat("ab文", 800000))
	bothEngines(t, func(t *testing.T, no bool) {
		began := time.Now()
		res := find(t, SearchOptions{Root: dir, Query: "b", noRipgrep: no})
		if !res.Truncated || res.Total != maxSearchResults {
			t.Errorf("%d matches, truncated %v", res.Total, res.Truncated)
		}
		for _, m := range res.Files[0].Matches {
			if len(m.Before)+len(m.Text)+len(m.After) > 400 {
				t.Fatal("a preview is as long as the line")
			}
		}
		if d := time.Since(began); d > 20*time.Second {
			t.Errorf("took %v", d)
		}
	})
}

func TestSearchStops(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "a", "a")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	bothEngines(t, func(t *testing.T, no bool) {
		if _, err := Search(ctx, SearchOptions{Root: dir, Query: "a", noRipgrep: no}); err == nil {
			t.Error("a stopped search gave results")
		}
	})
}

func plan(t *testing.T, o SearchOptions, with string) *ReplacePlan {
	t.Helper()
	p, err := PlanReplace(context.Background(), o, with)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestReplace(t *testing.T) {
	for _, c := range []struct {
		o                SearchOptions
		text, with, want string
	}{
		{SearchOptions{Query: "cat"}, "cat Cat\r\nconcat\n", "$1", "$1 $1\r\ncon$1\n"},
		{SearchOptions{Query: "cat", WholeWord: true, CaseSensitive: true}, "cat Cat concat", "dog", "dog Cat concat"},
		{SearchOptions{Query: `(\w+)=(\w+)`, Regex: true}, "a=b\nc=d", "$2_x=$1$$$&", "b_x=a$a=b\nd_x=c$c=d"},
		{SearchOptions{Query: `(a)`, Regex: true}, "a", "$12 $9 ${0} $", "a2 $9 a $"},
		{SearchOptions{Query: `a$`, Regex: true}, "aa\r\na", "b", "ab\r\nb"},
		{SearchOptions{Query: "文件"}, "打开文件夹", "资料", "打开资料夹"},
	} {
		dir := t.TempDir()
		f := write(t, dir, "f.txt", c.text)
		c.o.Root = dir
		p := plan(t, c.o, c.with)
		if read(t, f) != c.text {
			t.Fatal("the plan wrote the file")
		}
		out := p.Apply(context.Background(), nil)
		if got := read(t, f); got != c.want || out.Matches != p.Matches || len(out.Changed) != 1 {
			t.Errorf("%q → %q: %q, want %q (%+v)", c.o.Query, c.with, got, c.want, out)
		}
	}
}

func TestReplaceLeavesWhatChanged(t *testing.T) {
	dir := t.TempDir()
	a, b, c, d := write(t, dir, "a.txt", "old"), write(t, dir, "b.txt", "old"), write(t, dir, "c.txt", "old"), write(t, dir, "d.txt", "old")
	p := plan(t, SearchOptions{Root: dir, Query: "old"}, "new")
	if p.Matches != 4 || p.Files[0].Before != "old" || p.Files[0].After != "new" {
		t.Fatalf("%+v", p.Files)
	}
	write(t, dir, "b.txt", "old, and what the user just saved")
	os.Chmod(d, 0o444)
	out := p.Apply(context.Background(), func(p string) string {
		if p == c {
			return "有没保存的修改"
		}
		return ""
	})
	if read(t, a) != "new" || read(t, b) != "old, and what the user just saved" || read(t, c) != "old" || read(t, d) != "old" {
		t.Error(read(t, a), read(t, b), read(t, c), read(t, d))
	}
	if len(out.Changed) != 1 || len(out.Skipped) != 3 {
		t.Errorf("%+v", out)
	}
}

func TestReplaceStaysInTheRoot(t *testing.T) {
	outside := write(t, t.TempDir(), "o.txt", "old")
	dir := t.TempDir()
	f := write(t, dir, "d/o.txt", "old")
	p := plan(t, SearchOptions{Root: dir, Query: "old"}, "new")
	// The folder becomes a link to outside between the plan and the click.
	os.RemoveAll(filepath.Dir(f))
	symlink(t, filepath.Dir(outside), filepath.Dir(f))
	if out := p.Apply(context.Background(), nil); len(out.Changed) != 0 || read(t, outside) != "old" {
		t.Errorf("%+v", out)
	}
}

func TestReplaceRefusesCutResults(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "a", strings.Repeat("x\n", 10))
	if _, err := PlanReplace(context.Background(), SearchOptions{Root: dir, Query: "x", MaxResults: 5}, "y"); err == nil {
		t.Error("planned a replacement of only some matches")
	}
}
