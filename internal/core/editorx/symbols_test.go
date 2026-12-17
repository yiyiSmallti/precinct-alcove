package editorx

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestSymbols(t *testing.T) {
	dir, outside := t.TempDir(), t.TempDir()
	write := func(path, text string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write(filepath.Join(dir, "b.go"), "package a\n\nfunc Target() {}\n")
	write(filepath.Join(dir, "node_modules", "x.go"), "package x\n\nfunc Target() {}\n")
	write(filepath.Join(dir, "notes.py"), "def Target():\n  pass\n")
	write(filepath.Join(outside, "c.go"), "package c\n\nfunc Target() {}\n")
	if runtime.GOOS != "windows" {
		if err := os.Symlink(outside, filepath.Join(dir, "link")); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(filepath.Join(outside, "c.go"), filepath.Join(dir, "c.go")); err != nil {
			t.Fatal(err)
		}
	}
	file := filepath.Join(dir, "a.go")
	write(file, "package a\n")
	// The text being edited counts, not the one on disk.
	text := "package a\n\nfunc main() {\n\tTarget()\n\tMyTarget()\n}\n"
	defs := FindDefinitions(t.Context(), dir, file, text, "Target")
	if len(defs.Symbols) != 1 || filepath.Base(defs.Symbols[0].File) != "b.go" || defs.Symbols[0].Line != 3 {
		t.Errorf("definitions: %+v", defs)
	}
	refs := FindReferences(t.Context(), dir, file, text, "Target", 100)
	if len(refs.References) != 2 || refs.References[0].Line != 4 || refs.Partial {
		t.Errorf("references: %+v", refs)
	}
	if r := FindReferences(t.Context(), dir, file, text, "Target", 1); len(r.References) != 1 || !r.Partial {
		t.Errorf("a cut list does not say so: %+v", r)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if r := FindReferences(ctx, dir, file, text, "Target", 100); !r.Partial {
		t.Errorf("a stopped search does not say so: %+v", r)
	}
}

func TestOutline(t *testing.T) {
	names := func(file, text string) string {
		var out []string
		for _, s := range Outline(file, text) {
			out = append(out, s.Name)
		}
		return strings.Join(out, " ")
	}
	for _, c := range [][3]string{
		{"a.go", "package a\ntype T struct{}\nfunc (t *T) M() {}\nconst C = 1\n", "T M C"},
		{"a.md", "# 一\n```\n# 不是标题\n```\n## 二\n", "一 二"},
		{"a.py", "class A:\n    def b(self):\n        if x():\n            pass\n", "A b"},
		{"a.ts", "export class A {}\nexport function $b() {}\nconst c = () => 1\n", "A $b c"},
		{"a.txt", "func a() {}\n", ""},
	} {
		if got := names(c[0], c[1]); got != c[2] {
			t.Errorf("%s: %q, want %q", c[0], got, c[2])
		}
	}
	// A minified file is one line no one jumps within.
	if got := names("a.js", strings.Repeat("function a(){}", 100000)); got != "" {
		t.Errorf("minified: %q", Clip(got, 40))
	}
}

func TestMarkdownFormat(t *testing.T) {
	for _, c := range []struct {
		action   MarkdownAction
		in, want string // [ and ] are the selection
	}{
		{MDBold, "a [b] c", "a **[b]** c"},
		{MDBold, "a **[b]** c", "a [b] c"},
		{MDItalic, "a **[b]** c", "a ***[b]*** c"},
		{MDOrdered, "[x\n\ny]", "1. x\n\n2. y"},
		{MDUnordered, "[1. x\n2. y]", "- x\n- y"},
		{MDUnordered, "[- x\n- y]", "x\ny"},
		{MDHeading2, "[# 题]", "## 题"},
		{MDQuote, "[x]", "> x"},
	} {
		from := strings.Index(c.in, "[")
		to := strings.Index(c.in, "]") - 1
		got, a, b := ApplyMarkdownFormat(strings.NewReplacer("[", "", "]", "").Replace(c.in), from, to, c.action)
		if strings.Contains(c.want, "[") {
			got = got[:a] + "[" + got[a:b] + "]" + got[b:]
		}
		if got != c.want {
			t.Errorf("%s %q: %q, want %q", c.action, c.in, got, c.want)
		}
	}
}
