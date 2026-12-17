// Package editorx is the built-in editor's logic without its UI: formatting
// with local tools, a light symbol and reference search, Markdown toolbar
// edits, CSV and Jupyter documents that keep what they do not change, a local
// Python kernel, and PDF text search.
package editorx

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	formatTimeout   = 10 * time.Second
	maxFormatOutput = 8 << 20
)

// FormatRequest is one file's text to format.
type FormatRequest struct {
	File    string // the file's path: tools pick their parser and config by it
	Root    string // the workspace or worktree it is in
	Text    string
	Command string // the user's own command, "" to pick a tool by extension
}

// FormatResult is what a formatter made of a text. Tool is "" when there is
// none for the file, and Text is the request's then.
type FormatResult struct {
	Text string
	Tool string
}

// ResolveLineEnding is the line ending of a text: its own when it has line
// breaks, else the one pref ("auto", "lf", "crlf") says.
func ResolveLineEnding(text, pref string, windows bool) string {
	if i := strings.IndexByte(text, '\n'); i >= 0 {
		if i > 0 && text[i-1] == '\r' {
			return "\r\n"
		}
		return "\n"
	}
	if pref == "crlf" || pref != "lf" && windows {
		return "\r\n"
	}
	return "\n"
}

// EnsureFinalNewline ends a text that has any with a newline.
func EnsureFinalNewline(text string) string {
	if strings.TrimPrefix(text, "\uFEFF") == "" || strings.HasSuffix(text, "\n") {
		return text
	}
	return text + "\n"
}

// Format runs the user's command, or the local tool for the file's type, over
// the text. The tool reads the text on its standard input and prints the
// result: nothing on disk changes. The text comes back with \n line endings.
func Format(ctx context.Context, r FormatRequest) (FormatResult, error) {
	same := FormatResult{Text: r.Text}
	if strings.TrimSpace(r.Text) == "" {
		return same, nil
	}
	if err := insideRoot(r.Root, r.File); err != nil {
		return same, err
	}
	ctx, cancel := context.WithTimeout(ctx, formatTimeout)
	defer cancel()
	var bin, tool string
	var args []string
	if strings.TrimSpace(r.Command) != "" {
		argv, err := formatterArgv(r.Command, r.File, r.Root)
		if err != nil {
			return same, err
		}
		tool, args = filepath.Base(argv[0]), argv[1:]
		if bin, err = FindTool(r.Root, r.File, argv[0]); err != nil {
			return same, fmt.Errorf("找不到格式化命令 %s", argv[0])
		}
	} else {
		for _, c := range formatters(r.File) {
			if p, err := FindTool(r.Root, r.File, c.name); err == nil {
				bin, tool, args = p, c.name, c.args
				break
			}
		}
		if bin == "" {
			if strings.EqualFold(filepath.Ext(r.File), ".json") {
				out, err := indentJSON(r.Text)
				if err != nil {
					return same, fmt.Errorf("JSON 有语法错误：%w", err)
				}
				return FormatResult{Text: out, Tool: "JSON 缩进"}, nil
			}
			return same, nil
		}
	}
	out, err := runFilter(ctx, r.Root, bin, args, r.Text, maxFormatOutput)
	if err != nil {
		return same, fmt.Errorf("%s：%w", tool, err)
	}
	if strings.TrimSpace(out) == "" {
		return same, fmt.Errorf("%s 没有输出内容", tool)
	}
	if !utf8.ValidString(out) {
		return same, fmt.Errorf("%s 的输出不是 UTF-8 文本", tool)
	}
	return FormatResult{Text: strings.ReplaceAll(out, "\r\n", "\n"), Tool: tool}, nil
}

type formatterChoice struct {
	name string
	args []string
}

// formatters are the tools for a file's type, the preferred first.
func formatters(file string) []formatterChoice {
	prettier := formatterChoice{"prettier", []string{"--stdin-filepath", file}}
	biome := formatterChoice{"biome", []string{"format", "--stdin-file-path=" + file}}
	switch strings.ToLower(filepath.Ext(file)) {
	case ".go":
		return []formatterChoice{{"gofmt", nil}}
	case ".js", ".jsx", ".ts", ".tsx", ".mjs", ".cjs", ".mts", ".cts", ".json", ".jsonc", ".css":
		return []formatterChoice{prettier, biome}
	case ".scss", ".less", ".html", ".htm", ".yaml", ".yml", ".md", ".mdx", ".markdown", ".vue", ".graphql", ".gql":
		return []formatterChoice{prettier}
	case ".py", ".pyi":
		return []formatterChoice{{"ruff", []string{"format", "--stdin-filename", file, "-"}}, {"black", []string{"-q", "--stdin-filename", file, "-"}}}
	case ".rs":
		return []formatterChoice{{"rustfmt", []string{"--edition", "2021"}}}
	case ".sh", ".bash":
		return []formatterChoice{{"shfmt", []string{"-filename", file}}}
	}
	return nil
}

func indentJSON(text string) (string, error) {
	var buf bytes.Buffer
	if err := json.Indent(&buf, []byte(text), "", "  "); err != nil {
		return "", err
	}
	return EnsureFinalNewline(strings.TrimSpace(buf.String())), nil
}

// insideRoot refuses a file that is, or links to, something outside the
// workspace: a formatter runs with the workspace's configuration.
func insideRoot(root, file string) error {
	if root == "" {
		return errors.New("文件不在工作区里")
	}
	rr, err := filepath.EvalSymlinks(root)
	if err != nil {
		return err
	}
	rf, err := filepath.EvalSymlinks(file)
	if err != nil {
		dir, derr := filepath.EvalSymlinks(filepath.Dir(file))
		if derr != nil {
			return err
		}
		rf = filepath.Join(dir, filepath.Base(file))
	}
	if !Within(rr, rf) {
		return errors.New("文件在工作区外，不格式化")
	}
	return nil
}

// Within reports whether path is root or under it, both already resolved.
func Within(root, path string) bool {
	rel, err := filepath.Rel(root, path)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel)
}

// formatterArgv splits the user's command and puts the file's path in for
// {file} and {relativeFile} after splitting, so a path never becomes syntax.
func formatterArgv(command, file, root string) ([]string, error) {
	argv, err := splitCommand(command)
	if err != nil {
		return nil, err
	}
	if len(argv) == 0 {
		return nil, errors.New("格式化命令是空的")
	}
	for _, a := range argv[1:] {
		if a == "-w" || a == "--write" || a == "-i" || a == "--in-place" {
			return nil, fmt.Errorf("格式化命令要从标准输入读、向标准输出写，不能带 %s", a)
		}
	}
	rel, err := filepath.Rel(root, file)
	if err != nil {
		rel = filepath.Base(file)
	}
	for i := range argv {
		argv[i] = strings.NewReplacer("${file}", file, "{file}", file, "${relativeFile}", filepath.ToSlash(rel), "{relativeFile}", filepath.ToSlash(rel)).Replace(argv[i])
	}
	return argv, nil
}

// splitCommand splits a command on blanks, keeping what quotes hold together.
func splitCommand(s string) ([]string, error) {
	var out []string
	var cur strings.Builder
	var quote rune
	in := false
	for _, r := range s {
		switch {
		case quote != 0 && r == quote:
			quote = 0
		case quote != 0:
			cur.WriteRune(r)
		case r == '\'' || r == '"':
			quote, in = r, true
		case r == ' ' || r == '\t' || r == '\n' || r == '\r':
			if in {
				out = append(out, cur.String())
				cur.Reset()
				in = false
			}
		default:
			cur.WriteRune(r)
			in = true
		}
	}
	if quote != 0 {
		return nil, errors.New("格式化命令里的引号没有闭合")
	}
	if in {
		out = append(out, cur.String())
	}
	return out, nil
}

// FindTool finds a program: a path as it is, else the project's own
// (node_modules/.bin and virtual environments, from the file's folder up to
// root), else one on PATH.
func FindTool(root, file, name string) (string, error) {
	if strings.ContainsAny(name, `/\`) {
		if !filepath.IsAbs(name) {
			name = filepath.Join(root, name)
		}
		return exec.LookPath(name)
	}
	sub := []string{filepath.Join("node_modules", ".bin"), filepath.Join(".venv", "bin"), filepath.Join("venv", "bin")}
	exts := []string{""}
	if runtime.GOOS == "windows" {
		sub = []string{filepath.Join("node_modules", ".bin"), filepath.Join(".venv", "Scripts"), filepath.Join("venv", "Scripts")}
		exts = []string{".exe", ".cmd", ".bat"}
		if filepath.Ext(name) != "" {
			exts = []string{""}
		}
	}
	for _, dir := range foldersUp(root, filepath.Dir(file)) {
		for _, d := range sub {
			for _, ext := range exts {
				p := filepath.Join(dir, d, name+ext)
				if st, err := os.Stat(p); err == nil && st.Mode().IsRegular() {
					return p, nil
				}
			}
		}
	}
	return exec.LookPath(name)
}

// foldersUp is dir and the folders above it up to root; root alone when dir
// is not under it.
func foldersUp(root, dir string) []string {
	root, dir = filepath.Clean(root), filepath.Clean(dir)
	if !Within(root, dir) {
		return []string{root}
	}
	var out []string
	for {
		out = append(out, dir)
		up := filepath.Dir(dir)
		if dir == root || up == dir {
			return out
		}
		dir = up
	}
}

// Delta is the one replacement that turns old into new: the bytes
// [start, end) of old become text. Applying it instead of the whole text
// keeps the carets and folds outside what changed. It is empty (start ==
// end, text == "") when nothing changed, and never splits a rune.
func Delta(old, new string) (start, end int, text string) {
	n := min(len(old), len(new))
	p := 0
	for p < n && old[p] == new[p] {
		p++
	}
	for p > 0 && (p < len(old) && !utf8.RuneStart(old[p]) || p < len(new) && !utf8.RuneStart(new[p])) {
		p--
	}
	q := 0
	for q < n-p && old[len(old)-1-q] == new[len(new)-1-q] {
		q++
	}
	for q > 0 && (!utf8.RuneStart(old[len(old)-q]) || !utf8.RuneStart(new[len(new)-q])) {
		q--
	}
	return p, len(old) - q, new[p : len(new)-q]
}

// FirstLine is the first line of an error, short enough for a status bar.
func FirstLine(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = s[:i]
	}
	return Clip(s, 160)
}

// Clip is s cut to at most n runes, with an ellipsis when it was longer.
func Clip(s string, n int) string {
	if len(s) <= n {
		return s
	}
	i := 0
	for at := range s {
		if i == n {
			return s[:at] + "…"
		}
		i++
	}
	return s
}
