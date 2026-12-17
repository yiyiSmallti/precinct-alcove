package editorx

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestFormat(t *testing.T) {
	dir := t.TempDir()
	format := func(name, text, command string) (FormatResult, error) {
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()
		return Format(ctx, FormatRequest{File: filepath.Join(dir, name), Root: dir, Text: text, Command: command})
	}
	if _, err := exec.LookPath("gofmt"); err == nil {
		got, err := format("a.go", "package a\nfunc  f( ){}\n", "")
		if err != nil || got.Text != "package a\n\nfunc f() {}\n" || got.Tool != "gofmt" {
			t.Errorf("gofmt: %+v, %v", got, err)
		}
		if _, err := format("a.go", "package a\nfunc {", ""); err == nil {
			t.Error("a file that does not parse formatted")
		}
	}
	if _, err := format("a.txt", "x", "tool --write {file}"); err == nil {
		t.Error("a command that writes the file itself was run")
	}
	if _, err := Format(t.Context(), FormatRequest{File: filepath.Join(t.TempDir(), "a.txt"), Root: dir, Text: "x", Command: "cat"}); err == nil {
		t.Error("a file outside the workspace was formatted")
	}
	if runtime.GOOS == "windows" {
		return
	}
	// The file's name is one argument whatever is in it.
	got, err := format("a; touch pwned", "x\n", `sh -c 'cat; echo "$1"' sh {relativeFile}`)
	if err != nil || got.Text != "x\na; touch pwned\n" {
		t.Errorf("command: %+v, %v", got, err)
	}
	if _, err := os.Stat(filepath.Join(dir, "pwned")); err == nil {
		t.Error("the file's name ran as a command")
	}
	if _, err := format("a.txt", "text\n", "true"); err == nil {
		t.Error("a formatter that printed nothing emptied the file")
	}
	// A formatter that hangs goes with what it started.
	ctx, cancel := context.WithTimeout(t.Context(), 300*time.Millisecond)
	defer cancel()
	from := time.Now()
	_, err = Format(ctx, FormatRequest{File: filepath.Join(dir, "a.txt"), Root: dir, Text: "x", Command: "sh -c 'sleep 30 & sleep 30'"})
	if err == nil || time.Since(from) > 5*time.Second {
		t.Errorf("a hanging formatter: %v after %v", err, time.Since(from))
	}
}

func TestDelta(t *testing.T) {
	for _, c := range [][2]string{{"", "a"}, {"abc", "abc"}, {"abc", "abd"}, {"你好", "你们好"}, {"一", "丁"}, {"aaa", "aa"}, {"a\nb\n", "a\n  b\n"}} {
		from, to, text := Delta(c[0], c[1])
		if got := c[0][:from] + text + c[0][to:]; got != c[1] {
			t.Errorf("Delta(%q, %q) gives %q", c[0], c[1], got)
		}
		if !strings.HasPrefix(c[1][from:], text) || strings.ContainsRune(strings.ToValidUTF8(text, "�"), '�') {
			t.Errorf("Delta(%q, %q) splits a character: %q", c[0], c[1], text)
		}
	}
}
