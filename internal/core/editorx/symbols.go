package editorx

import (
	"bytes"
	"context"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// Symbol is one outline entry or symbol definition.
type Symbol struct {
	Name   string
	Kind   string // "func", "method", "type", "struct", "interface", "class", "const", "var", "heading"
	Detail string
	File   string
	Line   int // 1-based
	Col    int // 1-based
	Level  int // heading depth or nesting level
}

// Reference is one whole-word occurrence of an identifier.
type Reference struct {
	File    string
	Line    int // 1-based
	Col     int // 1-based
	Preview string
}

// KindLabel returns a short Chinese label for a symbol kind.
func (s Symbol) KindLabel() string {
	switch s.Kind {
	case "func":
		return "函数"
	case "method":
		return "方法"
	case "struct":
		return "结构体"
	case "interface":
		return "接口"
	case "type":
		return "类型"
	case "class":
		return "类"
	case "const":
		return "常量"
	case "var":
		return "变量"
	case "heading":
		return "标题"
	case "field":
		return "字段"
	case "enum":
		return "枚举"
	case "module":
		return "模块"
	default:
		return "符号"
	}
}

// WordAt extracts the identifier surrounding byte offset in text.
func WordAt(text string, offset int) (word string, start, end int) {
	if len(text) == 0 {
		return "", 0, 0
	}
	if offset < 0 {
		offset = 0
	}
	if offset > len(text) {
		offset = len(text)
	}
	// If caret is just after an identifier character, step left into it.
	if offset == len(text) || !isIdentByte(text[offset]) {
		if offset > 0 && isIdentByte(text[offset-1]) {
			offset--
		} else {
			return "", offset, offset
		}
	}
	start = offset
	for start > 0 && isIdentByte(text[start-1]) {
		start--
	}
	end = offset + 1
	for end < len(text) && isIdentByte(text[end]) {
		end++
	}
	return text[start:end], start, end
}

func isIdentByte(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9') || b == '_' || b == '$' || b >= 0x80
}

// Outline extracts top-level symbols or Markdown headings from text.
func Outline(filePath, text string) []Symbol {
	if len(text) > maxIndexFileSize {
		return nil
	}
	ext := strings.ToLower(filepath.Ext(filePath))
	switch ext {
	case ".go":
		if syms := outlineGo(filePath, text); len(syms) > 0 {
			return syms
		}
		return outlineGeneric(filePath, text, ext)
	case ".md", ".markdown", ".mdx":
		return outlineMarkdown(filePath, text)
	default:
		return outlineGeneric(filePath, text, ext)
	}
}

func outlineGo(filePath, text string) []Symbol {
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, filePath, text, parser.SkipObjectResolution)
	if f == nil || (err != nil && len(f.Decls) == 0) {
		return nil
	}
	var out []Symbol
	for _, decl := range f.Decls {
		switch d := decl.(type) {
		case *ast.FuncDecl:
			pos := fset.Position(d.Name.Pos())
			kind := "func"
			detail := ""
			if d.Recv != nil && len(d.Recv.List) > 0 {
				kind = "method"
				detail = exprString(d.Recv.List[0].Type)
			}
			out = append(out, Symbol{
				Name:   d.Name.Name,
				Kind:   kind,
				Detail: detail,
				File:   filePath,
				Line:   pos.Line,
				Col:    pos.Column,
			})
		case *ast.GenDecl:
			for _, spec := range d.Specs {
				switch s := spec.(type) {
				case *ast.TypeSpec:
					pos := fset.Position(s.Name.Pos())
					kind := "type"
					switch s.Type.(type) {
					case *ast.StructType:
						kind = "struct"
					case *ast.InterfaceType:
						kind = "interface"
					}
					out = append(out, Symbol{
						Name: s.Name.Name,
						Kind: kind,
						File: filePath,
						Line: pos.Line,
						Col:  pos.Column,
					})
				case *ast.ValueSpec:
					kind := "var"
					if d.Tok == token.CONST {
						kind = "const"
					}
					for _, name := range s.Names {
						if name.Name == "_" {
							continue
						}
						pos := fset.Position(name.Pos())
						out = append(out, Symbol{
							Name: name.Name,
							Kind: kind,
							File: filePath,
							Line: pos.Line,
							Col:  pos.Column,
						})
					}
				}
			}
		}
	}
	return out
}

func exprString(e ast.Expr) string {
	switch t := e.(type) {
	case *ast.Ident:
		return t.Name
	case *ast.StarExpr:
		return "*" + exprString(t.X)
	case *ast.IndexExpr:
		return exprString(t.X)
	case *ast.IndexListExpr:
		return exprString(t.X)
	default:
		return ""
	}
}

func outlineMarkdown(filePath, text string) []Symbol {
	lines := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	var out []Symbol
	inFence := false
	fenceChar := byte(0)
	for i, line := range lines {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "```") || strings.HasPrefix(trimmed, "~~~") {
			if !inFence {
				inFence = true
				fenceChar = trimmed[0]
			} else if trimmed[0] == fenceChar {
				inFence = false
			}
			continue
		}
		if inFence {
			continue
		}
		if !strings.HasPrefix(trimmed, "#") {
			continue
		}
		lvl := 0
		for lvl < len(trimmed) && lvl < 6 && trimmed[lvl] == '#' {
			lvl++
		}
		if lvl == 0 || lvl >= len(trimmed) || (trimmed[lvl] != ' ' && trimmed[lvl] != '\t') {
			continue
		}
		title := strings.TrimSpace(trimmed[lvl:])
		title = strings.TrimRight(title, "#")
		title = strings.TrimSpace(title)
		if title == "" {
			continue
		}
		out = append(out, Symbol{
			Name:  title,
			Kind:  "heading",
			File:  filePath,
			Line:  i + 1,
			Col:   1,
			Level: lvl,
		})
	}
	return out
}

var (
	rePyDef      = regexp.MustCompile(`^(\s*)(?:async\s+)?def\s+([A-Za-z_][A-Za-z0-9_]*)\s*\(`)
	rePyClass    = regexp.MustCompile(`^(\s*)class\s+([A-Za-z_][A-Za-z0-9_]*)\b`)
	reJSFunc     = regexp.MustCompile(`^\s*(?:export\s+(?:default\s+)?)?(?:async\s+)?function\s*\*?\s+([A-Za-z_$][A-Za-z0-9_$]*)\s*[\(<]`)
	reJSClass    = regexp.MustCompile(`^\s*(?:export\s+(?:default\s+)?)?(?:abstract\s+)?class\s+([A-Za-z_$][A-Za-z0-9_$]*)\b`)
	reTSIface    = regexp.MustCompile(`^\s*(?:export\s+)?interface\s+([A-Za-z_$][A-Za-z0-9_$]*)\b`)
	reTSType     = regexp.MustCompile(`^\s*(?:export\s+)?type\s+([A-Za-z_$][A-Za-z0-9_$]*)\s*[=<]`)
	reJSConstFn  = regexp.MustCompile(`^\s*(?:export\s+)?(?:const|let|var)\s+([A-Za-z_$][A-Za-z0-9_$]*)\s*=\s*(?:async\s*)?(?:\([^)]*\)|[A-Za-z_$][A-Za-z0-9_$]*)\s*=>`)
	reRustFn     = regexp.MustCompile(`^\s*(?:pub(?:\([^)]*\))?\s+)?(?:async\s+)?(?:unsafe\s+)?fn\s+([A-Za-z_][A-Za-z0-9_]*)\b`)
	reRustType   = regexp.MustCompile(`^\s*(?:pub(?:\([^)]*\))?\s+)?(struct|enum|trait|type)\s+([A-Za-z_][A-Za-z0-9_]*)\b`)
	reGoFallback = regexp.MustCompile(`^\s*func\s+(?:\([^)]*\)\s*)?([A-Za-z_][A-Za-z0-9_]*)\s*[\(\[]`)
	reGoTypeFB   = regexp.MustCompile(`^\s*type\s+([A-Za-z_][A-Za-z0-9_]*)\s+(struct|interface|\S+)`)
	reCStyleFn   = regexp.MustCompile(`^\s*(?:public|private|protected|static|final|virtual|inline|override|async|\s)*[A-Za-z_][\w<>\[\]*&\s]+\s+([A-Za-z_][A-Za-z0-9_]*)\s*\([^;]*\)\s*\{`)
	reCStyleCls  = regexp.MustCompile(`^\s*(?:public|private|protected|abstract|final|export|\s)*(class|struct|interface|enum)\s+([A-Za-z_][A-Za-z0-9_]*)\b`)
	reShellFn    = regexp.MustCompile(`^\s*(?:function\s+)?([A-Za-z_][A-Za-z0-9_-]*)\s*\(\)\s*\{`)
)

func outlineGeneric(filePath, text, ext string) []Symbol {
	if !isIndexableExt(ext) {
		return nil
	}
	lines := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	var out []Symbol
	for i, line := range lines {
		if len(line) > maxSymbolLine {
			continue
		}
		lineNo := i + 1
		switch ext {
		case ".py":
			if m := rePyClass.FindStringSubmatch(line); m != nil {
				out = append(out, Symbol{Name: m[2], Kind: "class", File: filePath, Line: lineNo, Col: strings.Index(line, m[2]) + 1, Level: len(m[1]) / 4})
			} else if m := rePyDef.FindStringSubmatch(line); m != nil {
				kind := "func"
				if len(m[1]) > 0 {
					kind = "method"
				}
				out = append(out, Symbol{Name: m[2], Kind: kind, File: filePath, Line: lineNo, Col: strings.Index(line, m[2]) + 1, Level: len(m[1]) / 4})
			}
		case ".js", ".jsx", ".ts", ".tsx", ".mjs", ".cjs", ".mts", ".cts", ".vue", ".svelte":
			if m := reJSFunc.FindStringSubmatch(line); m != nil {
				out = append(out, Symbol{Name: m[1], Kind: "func", File: filePath, Line: lineNo, Col: strings.Index(line, m[1]) + 1})
			} else if m := reJSClass.FindStringSubmatch(line); m != nil {
				out = append(out, Symbol{Name: m[1], Kind: "class", File: filePath, Line: lineNo, Col: strings.Index(line, m[1]) + 1})
			} else if m := reTSIface.FindStringSubmatch(line); m != nil {
				out = append(out, Symbol{Name: m[1], Kind: "interface", File: filePath, Line: lineNo, Col: strings.Index(line, m[1]) + 1})
			} else if m := reTSType.FindStringSubmatch(line); m != nil {
				out = append(out, Symbol{Name: m[1], Kind: "type", File: filePath, Line: lineNo, Col: strings.Index(line, m[1]) + 1})
			} else if m := reJSConstFn.FindStringSubmatch(line); m != nil {
				out = append(out, Symbol{Name: m[1], Kind: "func", File: filePath, Line: lineNo, Col: strings.Index(line, m[1]) + 1})
			}
		case ".rs":
			if m := reRustFn.FindStringSubmatch(line); m != nil {
				out = append(out, Symbol{Name: m[1], Kind: "func", File: filePath, Line: lineNo, Col: strings.Index(line, m[1]) + 1})
			} else if m := reRustType.FindStringSubmatch(line); m != nil {
				kind := m[1]
				if kind == "trait" {
					kind = "interface"
				}
				out = append(out, Symbol{Name: m[2], Kind: kind, File: filePath, Line: lineNo, Col: strings.Index(line, m[2]) + 1})
			}
		case ".go":
			if m := reGoFallback.FindStringSubmatch(line); m != nil {
				out = append(out, Symbol{Name: m[1], Kind: "func", File: filePath, Line: lineNo, Col: strings.Index(line, m[1]) + 1})
			} else if m := reGoTypeFB.FindStringSubmatch(line); m != nil {
				kind := "type"
				if m[2] == "struct" || m[2] == "interface" {
					kind = m[2]
				}
				out = append(out, Symbol{Name: m[1], Kind: kind, File: filePath, Line: lineNo, Col: strings.Index(line, m[1]) + 1})
			}
		case ".sh", ".bash", ".zsh":
			if m := reShellFn.FindStringSubmatch(line); m != nil {
				out = append(out, Symbol{Name: m[1], Kind: "func", File: filePath, Line: lineNo, Col: strings.Index(line, m[1]) + 1})
			}
		default:
			if m := reCStyleCls.FindStringSubmatch(line); m != nil {
				out = append(out, Symbol{Name: m[2], Kind: m[1], File: filePath, Line: lineNo, Col: strings.Index(line, m[2]) + 1})
			} else if m := reCStyleFn.FindStringSubmatch(line); m != nil {
				if !isControlKeyword(m[1]) {
					out = append(out, Symbol{Name: m[1], Kind: "func", File: filePath, Line: lineNo, Col: strings.Index(line, m[1]) + 1})
				}
			}
		}
	}
	return out
}

func isControlKeyword(s string) bool {
	switch s {
	case "if", "for", "while", "switch", "catch", "else", "return", "sizeof":
		return true
	}
	return false
}

const (
	// A lookup stops at these, and says so (Lookup.Partial).
	maxIndexFiles    = 20000
	maxIndexFileSize = 2 << 20
	maxIndexTime     = 15 * time.Second
	// maxSymbolLine is the longest line a symbol is looked for in: longer
	// ones are generated or minified.
	maxSymbolLine  = 2000
	maxDefinitions = 200
)

var skipIndexDirs = map[string]bool{
	"node_modules": true, "vendor": true, "dist": true, "build": true, "out": true,
	"target": true, "venv": true, "__pycache__": true, "Pods": true,
}

func isIndexableExt(ext string) bool {
	switch ext {
	case ".go", ".js", ".jsx", ".ts", ".tsx", ".mjs", ".cjs", ".mts", ".cts",
		".py", ".pyi", ".rs", ".java", ".kt", ".c", ".h", ".cpp", ".cc", ".hpp",
		".cs", ".php", ".swift", ".sh", ".bash", ".zsh", ".vue", ".svelte":
		return true
	}
	return false
}

// Lookup is what a search of a project's sources found. Partial says it
// stopped early: too many files, too many hits, or out of time.
type Lookup struct {
	Symbols    []Symbol
	References []Reference
	Partial    bool
}

// family is the files a symbol of ext may be declared or used in: a name in
// a .go file is not looked for in Python.
func family(ext string) string {
	switch ext {
	case ".js", ".jsx", ".ts", ".tsx", ".mjs", ".cjs", ".mts", ".cts", ".vue", ".svelte":
		return "js"
	case ".c", ".h", ".cpp", ".cc", ".hpp":
		return "c"
	case ".java", ".kt":
		return "jvm"
	case ".py", ".pyi":
		return "py"
	case ".sh", ".bash", ".zsh":
		return "sh"
	}
	return ext
}

// FindDefinitions looks for the declarations of name, in the open text first,
// then in the sources of the same language under root.
func FindDefinitions(ctx context.Context, root, file, text, name string) Lookup {
	var l Lookup
	add := func(path, src string) bool {
		for _, sym := range Outline(path, src) {
			if sym.Name == name {
				l.Symbols = append(l.Symbols, sym)
			}
		}
		return len(l.Symbols) < maxDefinitions
	}
	l.Partial = eachSource(ctx, root, file, text, name, add)
	return l
}

// FindReferences looks for name as a whole word the same way, up to limit
// hits. It reads text, not scopes: another thing of the same name is a hit.
func FindReferences(ctx context.Context, root, file, text, name string, limit int) Lookup {
	var l Lookup
	l.Partial = eachSource(ctx, root, file, text, name, func(path, src string) bool {
		l.References = appendRefs(l.References, path, src, name, limit)
		return len(l.References) < limit
	})
	return l
}

// eachSource calls fn with the texts that have name in them until fn says to
// stop, and reports whether it missed some. Links are not followed, so the
// search stays in root.
func eachSource(ctx context.Context, root, file, text, name string, fn func(path, src string) bool) (partial bool) {
	if name == "" {
		return false
	}
	file = filepath.Clean(file)
	if !fn(file, text) {
		return true
	}
	if root == "" {
		return false
	}
	ctx, cancel := context.WithTimeout(ctx, maxIndexTime)
	defer cancel()
	fam := family(strings.ToLower(filepath.Ext(file)))
	seen := 0
	_ = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if ctx.Err() != nil {
			partial = true
			return filepath.SkipAll
		}
		if err != nil {
			return nil
		}
		if d.IsDir() {
			if path != root && (skipIndexDirs[d.Name()] || strings.HasPrefix(d.Name(), ".")) {
				return filepath.SkipDir
			}
			return nil
		}
		ext := strings.ToLower(filepath.Ext(path))
		if !d.Type().IsRegular() || !isIndexableExt(ext) || family(ext) != fam || filepath.Clean(path) == file {
			return nil
		}
		if seen++; seen > maxIndexFiles {
			partial = true
			return filepath.SkipAll
		}
		info, err := d.Info()
		if err != nil || info.Size() > maxIndexFileSize {
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil || !bytes.Contains(data, []byte(name)) {
			return nil
		}
		if !fn(path, string(data)) {
			partial = true
			return filepath.SkipAll
		}
		return nil
	})
	return partial
}

func appendRefs(out []Reference, file, text, name string, limit int) []Reference {
	line, lineStart := 1, 0
	for at := 0; ; {
		i := strings.Index(text[at:], name)
		if i < 0 {
			return out
		}
		pos := at + i
		for {
			nl := strings.IndexByte(text[lineStart:pos], '\n')
			if nl < 0 {
				break
			}
			lineStart += nl + 1
			line++
		}
		end := pos + len(name)
		before, _ := utf8.DecodeLastRuneInString(text[:pos])
		after, _ := utf8.DecodeRuneInString(text[end:])
		if !isWordRune(before) && !isWordRune(after) {
			out = append(out, Reference{File: file, Line: line, Col: pos - lineStart + 1, Preview: previewAt(text, lineStart, pos)})
			if len(out) >= limit {
				return out
			}
		}
		at = end
	}
}

// previewAt is the line around pos, short enough for a row.
func previewAt(text string, lineStart, pos int) string {
	from := lineStart
	if pos-from > 80 {
		from = pos - 60
		for from < pos && !utf8.RuneStart(text[from]) {
			from++
		}
	}
	to := min(len(text), pos+200)
	if nl := strings.IndexByte(text[pos:to], '\n'); nl >= 0 {
		to = pos + nl
	}
	for to > pos && to < len(text) && !utf8.RuneStart(text[to]) {
		to--
	}
	return Clip(strings.TrimSpace(text[from:to]), 160)
}

func isWordRune(r rune) bool {
	return r != utf8.RuneError && (unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_' || r == '$')
}
