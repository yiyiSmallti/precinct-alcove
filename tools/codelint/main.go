// Command codelint checks how Alcove's Go code is written, for mistakes that
// spread by being copied. Run from the repository root:
//
//	go run ./tools/codelint          # check
//	go run ./tools/codelint update   # rewrite the sleep allowlist
//
// Rules, for non-test files under internal/ and cmd/:
//
//   - atomic-write: a function must not os.WriteFile a path and os.Rename the
//     same path; fsutil.WriteFile also syncs the file before the rename.
//   - core-layer: internal/core must not import the window or the app.
//   - sleep: a new time.Sleep says why with // sleep: <reason>, on its line
//     or alone on the line above. Older ones are in sleep-allowlist.txt, by
//     file, line content and count, never by line number.
package main

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

const (
	allowPath    = "tools/codelint/sleep-allowlist.txt"
	sleepComment = "// sleep:"
	modulePrefix = "github.com/yiyiSmallti/precinct-alcove/"
)

// aboveCore are the packages internal/core must not import.
var aboveCore = []string{
	"internal/app", "internal/shell", "internal/mesh",
	"internal/screen", "internal/webnative", "internal/openui",
}

type finding struct {
	file       string
	line       int
	rule, text string
	say        string
}

func (f finding) String() string {
	return fmt.Sprintf("%s:%d [%s] %s\n    %s", f.file, f.line, f.rule, f.text, f.say)
}

func (f finding) key() string { return f.file + "\t" + f.text }

func main() {
	all, err := scan(".")
	if err == nil && len(os.Args) > 1 && os.Args[1] == "update" {
		err = os.WriteFile(allowPath, []byte(allowlist(all)), 0o644)
		if err == nil {
			return
		}
	}
	var allow []byte
	if err == nil {
		allow, err = os.ReadFile(allowPath)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "codelint:", err)
		os.Exit(2)
	}
	if bad := apply(all, parseAllowlist(string(allow))); len(bad) > 0 {
		for _, f := range bad {
			fmt.Fprintln(os.Stderr, f)
		}
		os.Exit(1)
	}
}

// scan returns every finding under root, before the allowlist.
func scan(root string) ([]finding, error) {
	var out []finding
	for _, top := range []string{"internal", "cmd"} {
		err := filepath.WalkDir(filepath.Join(root, top), func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return nil
			}
			src, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			rel, err := filepath.Rel(root, path)
			if err != nil {
				return err
			}
			fs, err := checkFile(filepath.ToSlash(rel), src)
			out = append(out, fs...)
			return err
		})
		if err != nil {
			return nil, err
		}
	}
	return out, nil
}

func checkFile(name string, src []byte) ([]finding, error) {
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, name, src, parser.ParseComments)
	if err != nil {
		return nil, err
	}
	lines := strings.Split(string(src), "\n")
	var out []finding
	add := func(pos token.Pos, rule, say string) {
		line := fset.Position(pos).Line
		out = append(out, finding{name, line, rule, strings.TrimSpace(lines[line-1]), say})
	}

	if strings.HasPrefix(name, "internal/core/") {
		for _, spec := range file.Imports {
			path, _ := strconv.Unquote(spec.Path.Value)
			path = strings.TrimPrefix(path, modulePrefix)
			for _, up := range aboveCore {
				if path == up || strings.HasPrefix(path, up+"/") {
					add(spec.Pos(), "core-layer", "internal/core must not import "+up+": pass the value or a func in, or move this code up")
				}
			}
		}
	}

	reasoned := map[int]bool{}
	for _, group := range file.Comments {
		for _, c := range group.List {
			reason, ok := strings.CutPrefix(c.Text, sleepComment)
			if !ok || strings.TrimSpace(reason) == "" {
				continue
			}
			line := fset.Position(c.Pos()).Line
			if strings.HasPrefix(strings.TrimSpace(lines[line-1]), "//") {
				line++ // alone on its line: it speaks for the next one
			}
			reasoned[line] = true
		}
	}
	ast.Inspect(file, func(n ast.Node) bool {
		if call := pkgCall(n, "time", "Sleep"); call != nil && !reasoned[fset.Position(call.Pos()).Line] {
			add(call.Pos(), "sleep", "wait for the event itself (a channel, a callback, a context); if only time will do, say why: "+sleepComment+" <reason>")
		}
		return true
	})

	for _, decl := range file.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Body == nil {
			continue
		}
		text := func(e ast.Expr) string {
			return string(src[fset.Position(e.Pos()).Offset:fset.Position(e.End()).Offset])
		}
		renamed := map[string]bool{}
		ast.Inspect(fn.Body, func(n ast.Node) bool {
			if call := pkgCall(n, "os", "Rename"); call != nil && len(call.Args) == 2 {
				renamed[text(call.Args[0])] = true
			}
			return true
		})
		ast.Inspect(fn.Body, func(n ast.Node) bool {
			if call := pkgCall(n, "os", "WriteFile"); call != nil && len(call.Args) == 3 && renamed[text(call.Args[0])] {
				add(call.Pos(), "atomic-write", "use fsutil.WriteFile or fsutil.WriteJSON (internal/core/fsutil): it syncs before the rename, so a power cut cannot leave an empty file")
			}
			return true
		})
	}
	return out, nil
}

// pkgCall returns n as a call of pkg.name, else nil.
func pkgCall(n ast.Node, pkg, name string) *ast.CallExpr {
	call, ok := n.(*ast.CallExpr)
	if !ok {
		return nil
	}
	sel, ok := call.Fun.(*ast.SelectorExpr)
	if !ok || sel.Sel.Name != name {
		return nil
	}
	if x, ok := sel.X.(*ast.Ident); !ok || x.Name != pkg {
		return nil
	}
	return call
}

// apply drops the sleeps allow covers, and adds entries the code no longer
// matches, so the list only shrinks.
func apply(all []finding, allow map[string]int) []finding {
	left := map[string]int{}
	for k, n := range allow {
		left[k] = n
	}
	var out []finding
	for _, f := range all {
		if f.rule == "sleep" && left[f.key()] > 0 {
			left[f.key()]--
			continue
		}
		out = append(out, f)
	}
	for k, n := range left {
		if n > 0 {
			file, text, _ := strings.Cut(k, "\t")
			out = append(out, finding{file, 0, "sleep-stale", text,
				"no longer in the code: run go run ./tools/codelint update"})
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].file != out[j].file {
			return out[i].file < out[j].file
		}
		return out[i].line < out[j].line
	})
	return out
}

func parseAllowlist(s string) map[string]int {
	out := map[string]int{}
	for _, line := range strings.Split(s, "\n") {
		parts := strings.SplitN(strings.TrimRight(line, "\r"), "\t", 3)
		if len(parts) != 3 || strings.HasPrefix(line, "#") {
			continue
		}
		if n, err := strconv.Atoi(parts[1]); err == nil {
			out[parts[0]+"\t"+parts[2]] = n
		}
	}
	return out
}

func allowlist(all []finding) string {
	counts := map[string]int{}
	for _, f := range all {
		if f.rule == "sleep" {
			counts[f.key()]++
		}
	}
	var rows []string
	for k, n := range counts {
		file, text, _ := strings.Cut(k, "\t")
		rows = append(rows, fmt.Sprintf("%s\t%d\t%s\n", file, n, text))
	}
	sort.Strings(rows)
	return "# time.Sleep calls older than the rule: file, count, line. Do not add to it;\n" +
		"# give a new one a // sleep: <reason> comment instead.\n" + strings.Join(rows, "")
}
