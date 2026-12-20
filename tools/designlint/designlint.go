// Package designlint checks design values in Go UI code the way Eta checks
// them in TypeScript (apps/client/lint/ast-grep plus
// scripts/check-design-values.ts, MIT, github.com/0xfe-project/eta):
// colors come from the palette, spacing stays on the grid, corner radii
// and font sizes stay on the scales the codebase already uses. A line
// that keeps its own value says why with a trailing
// // design-value: <reason> comment (or alone on the line above).
// Existing violations are grandfathered through an allowlist keyed by
// file, line content and occurrence count, never by line number, so new
// code cannot add more without either fixing the value or saying why.
package designlint

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// Rules.
const (
	RuleColor    = "design-color"
	RuleSpacing  = "design-spacing"
	RuleRadius   = "design-radius"
	RuleFontSize = "type-scale"
	RuleSymbol   = "ui-symbol"
	RuleWord     = "ui-word"
	RuleColumn   = "layout-column"
	RuleReason   = "design-value-reason"
	RuleStale    = "design-value-stale"

	designValueComment = "design-value:"
	wordComment        = "ui-word:"
)

// internalWords are the names the code uses for its own parts. The window
// says what a thing does for the user instead: a person reading it has
// never heard of a worktree, and the package in the drawer is the plugin's
// own business. A line that must keep one says why with a trailing
// // ui-word: <reason> comment (or alone on the line above).
var internalWords = []struct{ word, instead string }{
	{"poteto-mode", "say what the mode does for the user, or leave it out"},
	{"pstack", "say what the plugin does (编码任务, 组织里的活)"},
	{"worktree", "say 分支 or 任务的分支文件夹"},
	{"工作树", "say 分支 or 任务的分支文件夹"},
	{"调参", "say 参数, or label the control that sets them"},
	{"签名索引", "say 插件市场, or where the plugins come from"},
	{"星核", "name the look in the user's words (环绕, 流光, 火星)"},
	{"gitea", "say 代码托管服务, or the host's own name"},
	{"基线版本", "say 起始版本"},
	{"写回版本", "say 改完的版本"},
	{"ticket", "say 任务 or 工单"},
	{"最近会话", "say 默认文件夹"},
}

// versionString matches a pre-release version like 0.1.0-alpha.0: a build
// number belongs in a hover, not in the line the user reads.
var versionString = regexp.MustCompile(`\d+\.\d+\.\d+-(alpha|beta|rc)`)

// RadiusScale is the set of corner radii in use: the rad* scale of
// internal/shell/surfaces.go, the sheet's own radius from widgets.go and
// the middle button rung's radius from buttons.go. 0 (square) is allowed.
var RadiusScale = []float64{0, 4, 6, 7, 8, 12, 14}

// radiusTokens names the radius scale's tokens for suggestions.
var radiusTokens = map[float64]string{
	4: "radS", 6: "radM", 8: "radL", 12: "radXL", 14: "sheetR", 7: "btnM.r",
}

// FontScale is the font-size table in use across internal/shell (the
// theme's 13 in theme.go sits in the middle of it). Sizes outside it are
// new steps of the scale and need a token, not a fresh literal.
var FontScale = []float64{10.5, 11, 11.5, 12, 12.5, 13, 13.5, 14, 15, 16, 17, 19, 20, 22}

// colorTokenFiles define colors: the palette lives in theme.go, so
// literal colors there are tokens being defined, not uses of them.
var colorTokenFiles = map[string]bool{"theme.go": true}

var spacingMethods = map[string]bool{
	"Gap": true, "Padding": true, "PaddingX": true, "PaddingY": true,
	"PaddingStart": true, "PaddingEnd": true, "Margin": true, "MarginX": true,
	"MarginY": true, "MarginStart": true, "MarginEnd": true, "Inset": true,
}

var colorConstructors = map[string]bool{
	"RGB": true, "RGBA": true, "Hex": true, "Oklch": true,
}

// Finding is one design value written in place of a token.
type Finding struct {
	File       string // path as scanned, slash-separated
	Line       int
	Rule       string
	Value      string // the literal value found
	Suggestion string // the token or on-scale value to use instead
	Text       string // trimmed source line, the allowlist key's other half
}

func (f Finding) String() string {
	return fmt.Sprintf("%s:%d [%s] %s: %s", f.File, f.Line, f.Rule, f.Value, f.Suggestion)
}

// AllowKey is a finding's allowlist identity: file plus line content.
// Line numbers shift as files are edited; content does not.
func (f Finding) AllowKey() string { return f.File + "\t" + f.Text }

// splitKey splits an allowlist key back into its file and line content.
func splitKey(key string) (file, text string) {
	if i := strings.Index(key, "\t"); i >= 0 {
		return key[:i], key[i+1:]
	}
	return key, ""
}

// ParseAllowlist reads allowlist lines of the form
// "file<TAB>count<TAB>line content" into key -> recorded count. Blank
// lines and lines starting with # are ignored.
func ParseAllowlist(content string) map[string]int {
	out := map[string]int{}
	for _, line := range strings.Split(content, "\n") {
		line = strings.TrimRight(line, "\r")
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		parts := strings.SplitN(line, "\t", 3)
		if len(parts) != 3 {
			continue
		}
		n, err := strconv.Atoi(parts[1])
		if err != nil || n < 1 {
			n = 1
		}
		out[parts[0]+"\t"+parts[2]] = n
	}
	return out
}

// AllowlistContent renders findings as an allowlist file, counting how
// many times each file + line content occurs, sorted so the file is
// stable across runs.
func AllowlistContent(findings []Finding) string {
	counts := map[string]int{}
	for _, f := range findings {
		counts[f.AllowKey()]++
	}
	keys := make([]string, 0, len(counts))
	for k := range counts {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var b strings.Builder
	b.WriteString("# Existing design value violations, grandfathered by file, line content and\n")
	b.WriteString("# occurrence count (never by line number). New code must not add entries, and\n")
	b.WriteString("# the code must not hold more occurrences than recorded: fix the value, use a\n")
	b.WriteString("# token, or keep it with a // design-value: <reason> comment.\n")
	b.WriteString("# Regenerate with DESIGNLINT_UPDATE=1 go test ./internal/shell/\n")
	for _, k := range keys {
		file, text := splitKey(k)
		b.WriteString(file + "\t" + strconv.Itoa(counts[k]) + "\t" + text + "\n")
	}
	return b.String()
}

// Check scans the .go files directly under dir (test files excluded) and
// reports every design value not covered by allow or a reasoned
// // design-value: comment, plus allowlist entries the code no longer
// matches (stale) and occurrences beyond what the allowlist records.
func Check(dir string, allow map[string]int) ([]Finding, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var names []string
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".go") || strings.HasSuffix(e.Name(), "_test.go") {
			continue
		}
		names = append(names, e.Name())
	}
	sort.Strings(names)
	var all []Finding
	for _, name := range names {
		fs, err := checkFile(filepath.Join(dir, name), name)
		if err != nil {
			return nil, err
		}
		all = append(all, fs...)
	}
	byKey := map[string][]Finding{}
	for _, f := range all {
		byKey[f.AllowKey()] = append(byKey[f.AllowKey()], f)
	}
	var out []Finding
	// Stale: the allowlist records more than the code still holds.
	for key, want := range allow {
		got := len(byKey[key])
		if got < want {
			file, text := splitKey(key)
			out = append(out, Finding{File: file, Text: text, Rule: RuleStale, Value: fmt.Sprintf("%d recorded, %d found", want, got),
				Suggestion: "delete the allowlist entry (or lower its count): the code no longer matches it"})
		}
	}
	// Excess: the code holds more than the allowlist records (a copied line).
	for key, fs := range byKey {
		if over := len(fs) - allow[key]; over > 0 {
			out = append(out, fs[len(fs)-over:]...)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].File != out[j].File {
			return out[i].File < out[j].File
		}
		if out[i].Line != out[j].Line {
			return out[i].Line < out[j].Line
		}
		return out[i].Value < out[j].Value
	})
	return out, nil
}

func checkFile(path, base string) ([]Finding, error) {
	src, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, path, src, parser.ParseComments)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	lines := strings.Split(string(src), "\n")
	trimLine := func(n int) string {
		if n-1 < 0 || n-1 >= len(lines) {
			return ""
		}
		return strings.TrimSpace(strings.TrimRight(lines[n-1], "\r"))
	}
	// trailing marks a line with a comment on it; standalone marks the line
	// below a comment that stands alone. Each covers exactly its own line:
	// a trailing comment does not reach the next line, a standalone comment
	// does not reach the line after.
	trailing := map[int]bool{}
	standalone := map[int]bool{}
	// The same for // ui-word: <reason>, which keeps an internal word where
	// there is a reason for it.
	wordTrailing := map[int]bool{}
	wordStandalone := map[int]bool{}
	var findings []Finding
	add := func(f Finding) { findings = append(findings, f) }
	for _, group := range file.Comments {
		for _, c := range group.List {
			line := fset.Position(c.Pos()).Line
			mark := func(marker, name string, trail, alone map[int]bool) bool {
				i := strings.Index(c.Text, marker)
				if i < 0 {
					return false
				}
				reason := strings.TrimSpace(c.Text[i+len(marker):])
				reason = strings.TrimSuffix(reason, "*/")
				reason = strings.TrimSpace(reason)
				if reason == "" {
					add(Finding{File: base, Line: line, Rule: RuleReason,
						Value: marker, Text: trimLine(line),
						Suggestion: "`" + marker + "` needs a reason after it, e.g. // " + marker + " <why this line keeps it>"})
					return false
				}
				if isCommentOnlyLine(trimLine(line)) {
					alone[line+1] = true
				} else {
					trail[line] = true
				}
				return true
			}
			if mark(designValueComment, "design-value", trailing, standalone) {
				continue
			}
			mark(wordComment, "ui-word", wordTrailing, wordStandalone)
		}
	}
	suppressed := func(line int) bool { return trailing[line] || standalone[line] }
	wordKept := func(line int) bool { return wordTrailing[line] || wordStandalone[line] }

	// Import paths and struct tags name code, not the window: a package or a
	// json key may hold any word without a user ever reading it.
	code := map[token.Pos]bool{}
	for _, spec := range file.Imports {
		code[spec.Path.Pos()] = true
	}
	ast.Inspect(file, func(n ast.Node) bool {
		if f, ok := n.(*ast.Field); ok && f.Tag != nil {
			code[f.Tag.Pos()] = true
		}
		return true
	})

	ast.Inspect(file, func(n ast.Node) bool {
		switch node := n.(type) {
		case *ast.CallExpr:
			sel, ok := node.Fun.(*ast.SelectorExpr)
			if !ok {
				return true
			}
			// The line is the method/id token, not the receiver: a call
			// chained across lines belongs to the line its method is on.
			line := fset.Position(sel.Sel.Pos()).Line
			if suppressed(line) {
				return true
			}
			if X, ok := sel.X.(*ast.Ident); ok && X.Name == "ui" && colorConstructors[sel.Sel.Name] && !colorTokenFiles[base] {
				if lit, found := firstLiteral(node.Args); found {
					add(Finding{File: base, Line: line, Rule: RuleColor, Value: lit, Text: trimLine(line),
						Suggestion: "take the color from the palette (theme.go palette / Theme) instead of writing it here"})
				}
				return true
			}
			method := sel.Sel.Name
			for _, arg := range node.Args {
				v, ok := constFloat(arg)
				if !ok {
					continue
				}
				switch {
				case spacingMethods[method]:
					if !onSpacingGrid(v) {
						add(Finding{File: base, Line: line, Rule: RuleSpacing, Value: formatNum(v), Text: trimLine(line),
							Suggestion: fmt.Sprintf("spacing is 0, 1, 2 or a multiple of 4; nearest on-grid value is %s (or t.Space(n))", formatNum(nearestSpacing(v)))})
					}
				case method == "Radius":
					if !inScale(v, RadiusScale) {
						add(Finding{File: base, Line: line, Rule: RuleRadius, Value: formatNum(v), Text: trimLine(line),
							Suggestion: fmt.Sprintf("corner radii come from the rad* scale (%s)", radiusSuggestion(v))})
					}
				case method == "FontSize":
					if !inScale(v, FontScale) {
						add(Finding{File: base, Line: line, Rule: RuleFontSize, Value: formatNum(v), Text: trimLine(line),
							Suggestion: fmt.Sprintf("text sizes come from the font scale; nearest step is %s", formatNum(nearestInScale(v, FontScale)))})
					}
				case (method == "Width" || method == "MaxWidth") && v >= columnWidthFloor && rootedAtColumn(sel.X):
					add(Finding{File: base, Line: line, Rule: RuleColumn, Value: formatNum(v), Text: trimLine(line),
						Suggestion: "a page's column takes its width from colW (or wideW for a page of tables): the words, the work's blocks, the cards and the composer share its two edges, so a block that sets its own width sits off that line"})
				}
			}
		case *ast.BasicLit:
			if node.Kind != token.STRING {
				return true
			}
			v, err := strconv.Unquote(node.Value)
			if err != nil {
				return true
			}
			line := fset.Position(node.Pos()).Line
			if suppressed(line) {
				return true
			}
			for _, r := range v {
				name := uiSymbol(r)
				if name == "" {
					continue
				}
				add(Finding{File: base, Line: line, Rule: RuleSymbol, Value: fmt.Sprintf("%q", r), Text: trimLine(line),
					Suggestion: name + ": draw an ic* icon with ui.Icon, or say it in words"})
				break
			}
			if code[node.Pos()] || wordKept(line) {
				return true
			}
			lower := strings.ToLower(v)
			for _, iw := range internalWords {
				if !strings.Contains(lower, iw.word) {
					continue
				}
				add(Finding{File: base, Line: line, Rule: RuleWord, Value: iw.word, Text: trimLine(line),
					Suggestion: iw.instead + " (or keep it with // ui-word: <reason>)"})
				break
			}
			if loc := versionString.FindString(v); loc != "" {
				add(Finding{File: base, Line: line, Rule: RuleWord, Value: loc, Text: trimLine(line),
					Suggestion: "a build number like this belongs in a hover, not in the line the user reads (or keep it with // ui-word: <reason>)"})
			}
		case *ast.CompositeLit:
			if colorTokenFiles[base] {
				return true
			}
			sel, ok := node.Type.(*ast.SelectorExpr)
			if !ok || sel.Sel.Name != "Color" {
				return true
			}
			if X, ok := sel.X.(*ast.Ident); !ok || X.Name != "ui" {
				return true
			}
			line := fset.Position(sel.Sel.Pos()).Line
			if suppressed(line) || len(node.Elts) == 0 {
				return true
			}
			var lits []string
			for _, e := range node.Elts {
				if kv, ok := e.(*ast.KeyValueExpr); ok {
					e = kv.Value
				}
				if lit, found := firstLiteral([]ast.Expr{e}); found {
					lits = append(lits, lit)
				}
			}
			if len(lits) > 0 {
				add(Finding{File: base, Line: line, Rule: RuleColor, Value: strings.Join(lits, ", "), Text: trimLine(line),
					Suggestion: "take the color from the palette (theme.go palette / Theme) instead of a ui.Color literal"})
			}
		}
		return true
	})
	return findings, nil
}

// uiSymbol names the character r is when the window must not spell it out:
// emoji, check marks and crosses, and the geometric shapes that stand in for
// an icon. The window speaks one icon language (the ic* set in icons.go), so
// a string that carries one of these draws a symbol in another hand, in the
// text's own color and size. Everything else, arrows in prose and the ⌘ ⇧ ↵
// of a shortcut included, is text and reads as text.
func uiSymbol(r rune) string {
	switch {
	case r >= 0x1F000 && r <= 0x1FAFF:
		return "an emoji"
	case r == 0x231A || r == 0x231B || (r >= 0x23E9 && r <= 0x23FA):
		return "a clock or media emoji"
	case r >= 0x25A0 && r <= 0x25FF:
		return "a geometric shape standing in for an icon"
	case r >= 0x2600 && r <= 0x27BF:
		return "an emoji, a check mark or a cross"
	case r >= 0x2B00 && r <= 0x2BFF:
		return "an emoji"
	case r == 0x2197 || r == 0x2198:
		return "an arrow standing in for an icon"
	case r == 0xFE0F || r == 0x200D:
		return "an emoji's joiner"
	}
	return ""
}

// isCommentOnlyLine reports whether a trimmed source line begins with a
// comment and nothing else, i.e. the comment stands alone on its line.
func isCommentOnlyLine(trimmed string) bool {
	return strings.HasPrefix(trimmed, "//") || strings.HasPrefix(trimmed, "/*")
}

// firstLiteral returns the first basic literal inside exprs, if any.
func firstLiteral(exprs []ast.Expr) (string, bool) {
	for _, e := range exprs {
		switch x := e.(type) {
		case *ast.BasicLit:
			return x.Value, true
		case *ast.ParenExpr:
			if lit, ok := firstLiteral([]ast.Expr{x.X}); ok {
				return lit, true
			}
		case *ast.UnaryExpr:
			if lit, ok := firstLiteral([]ast.Expr{x.X}); ok {
				return lit, true
			}
		}
	}
	return "", false
}

// constFloat evaluates an argument made only of numeric literals and
// + - * / over them. Anything through a name (a token, a variable, a
// call like t.Space(2)) is not a literal and returns false: a value
// reached through a name is said once, where the name is defined.
func constFloat(e ast.Expr) (float64, bool) {
	switch x := e.(type) {
	case *ast.BasicLit:
		if x.Kind != token.FLOAT && x.Kind != token.INT {
			return 0, false
		}
		v, err := strconv.ParseFloat(strings.ReplaceAll(x.Value, "_", ""), 64)
		return v, err == nil
	case *ast.ParenExpr:
		return constFloat(x.X)
	case *ast.UnaryExpr:
		if x.Op != token.SUB {
			return 0, false
		}
		v, ok := constFloat(x.X)
		return -v, ok
	case *ast.BinaryExpr:
		a, ok1 := constFloat(x.X)
		b, ok2 := constFloat(x.Y)
		if !ok1 || !ok2 {
			return 0, false
		}
		switch x.Op {
		case token.ADD:
			return a + b, true
		case token.SUB:
			return a - b, true
		case token.MUL:
			return a * b, true
		case token.QUO:
			if b == 0 {
				return 0, false
			}
			return a / b, true
		}
	}
	return 0, false
}

// columnWidthFloor is the narrowest a page's column gets: a Width or MaxWidth
// at or above it is a page column, and takes its value from the column token
// (colW, or wideW for a page of tables) rather than a number of its own. A
// card, a dialog and a bubble are narrower than this and may set their own.
const columnWidthFloor = 560

// rootedAtColumn reports whether sel is a method chained onto ui.Column(...)
// or ui.Scroll(...): the elements a page lays itself out in.
func rootedAtColumn(e ast.Expr) bool {
	for {
		call, ok := e.(*ast.CallExpr)
		if !ok {
			return false
		}
		sel, ok := call.Fun.(*ast.SelectorExpr)
		if !ok {
			return false
		}
		if x, ok := sel.X.(*ast.Ident); ok && x.Name == "ui" {
			return sel.Sel.Name == "Column" || sel.Sel.Name == "Scroll"
		}
		e = sel.X
	}
}

func onSpacingGrid(v float64) bool {
	a := v
	if a < 0 {
		a = -a
	}
	if a == 0 || a == 1 || a == 2 {
		return true
	}
	return a == float64(int64(a)) && int64(a)%4 == 0
}

func nearestSpacing(v float64) float64 {
	best, bestD := 0.0, 1e18
	for _, c := range []float64{0, 1, 2, 4, 8, 12, 16, 20, 24, 28, 32, 36, 40, 44, 48, 64, 96} {
		d := abs(v - c)
		if d < bestD {
			best, bestD = c, d
		}
	}
	if v < 0 {
		return -best
	}
	return best
}

func inScale(v float64, scale []float64) bool {
	for _, s := range scale {
		if abs(v-s) < 1e-9 {
			return true
		}
	}
	return false
}

func nearestInScale(v float64, scale []float64) float64 {
	best, bestD := scale[0], 1e18
	for _, s := range scale {
		d := abs(v - s)
		if d < bestD {
			best, bestD = s, d
		}
	}
	return best
}

func radiusSuggestion(v float64) string {
	near := nearestInScale(v, RadiusScale)
	if name, ok := radiusTokens[near]; ok {
		return fmt.Sprintf("nearest is %s (%s)", formatNum(near), name)
	}
	return "nearest is " + formatNum(near)
}

func formatNum(v float64) string {
	if v == float64(int64(v)) {
		return strconv.FormatInt(int64(v), 10)
	}
	return strconv.FormatFloat(v, 'f', -1, 64)
}

func abs(v float64) float64 {
	if v < 0 {
		return -v
	}
	return v
}
