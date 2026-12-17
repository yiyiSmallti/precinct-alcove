package editorx

import (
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
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9') || b == '_' || b >= 0x80
}

// Outline extracts top-level symbols or Markdown headings from text.
func Outline(filePath, text string) []Symbol {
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
	lines := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	var out []Symbol
	for i, line := range lines {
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
	maxIndexFiles    = 600
	maxIndexFileSize = 512 << 10
	maxIndexBudget   = 350 * time.Millisecond
)

var skipIndexDirs = map[string]bool{
	".git": true, "node_modules": true, "vendor": true, "dist": true,
	"build": true, "target": true, ".venv": true, "venv": true,
	"__pycache__": true, ".next": true, ".nuxt": true, ".idea": true,
}

func isIndexableExt(ext string) bool {
	switch ext {
	case ".go", ".js", ".jsx", ".ts", ".tsx", ".mjs", ".cjs", ".mts", ".cts",
		".py", ".rs", ".java", ".kt", ".c", ".h", ".cpp", ".cc", ".hpp",
		".cs", ".rb", ".php", ".swift", ".sh", ".bash", ".zsh", ".vue", ".svelte",
		".md", ".markdown":
		return true
	}
	return false
}

// FindDefinitions locates symbol declarations matching name in the current
// buffer first, then across workspace source files.
func FindDefinitions(workspaceDir, currentPath, currentText, name string) []Symbol {
	if name == "" {
		return nil
	}
	var out []Symbol
	cleanCur := filepath.Clean(currentPath)
	for _, sym := range Outline(cleanCur, currentText) {
		if sym.Name == name {
			out = append(out, sym)
		}
	}
	if workspaceDir == "" {
		return out
	}
	deadline := time.Now().Add(maxIndexBudget)
	visited := 0
	_ = filepath.WalkDir(workspaceDir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			if skipIndexDirs[d.Name()] {
				return filepath.SkipDir
			}
			return nil
		}
		if visited >= maxIndexFiles || time.Now().After(deadline) {
			return filepath.SkipAll
		}
		if filepath.Clean(path) == cleanCur {
			return nil
		}
		ext := strings.ToLower(filepath.Ext(path))
		if !isIndexableExt(ext) {
			return nil
		}
		info, err := d.Info()
		if err != nil || info.Size() > maxIndexFileSize {
			return nil
		}
		visited++
		data, err := os.ReadFile(path)
		if err != nil {
			return nil
		}
		src := string(data)
		// Fast pre-check before parsing.
		if !strings.Contains(src, name) {
			return nil
		}
		for _, sym := range Outline(path, src) {
			if sym.Name == name {
				out = append(out, sym)
			}
		}
		return nil
	})
	return out
}

// FindReferences locates whole-word occurrences of name in the current buffer
// and across workspace source files, up to limit (default 200).
func FindReferences(workspaceDir, currentPath, currentText, name string, limit int) []Reference {
	if name == "" {
		return nil
	}
	if limit <= 0 {
		limit = 200
	}
	var out []Reference
	cleanCur := filepath.Clean(currentPath)
	out = appendRefs(out, cleanCur, currentText, name, limit)
	if len(out) >= limit || workspaceDir == "" {
		return out
	}
	deadline := time.Now().Add(maxIndexBudget)
	visited := 0
	_ = filepath.WalkDir(workspaceDir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			if skipIndexDirs[d.Name()] {
				return filepath.SkipDir
			}
			return nil
		}
		if len(out) >= limit || visited >= maxIndexFiles || time.Now().After(deadline) {
			return filepath.SkipAll
		}
		if filepath.Clean(path) == cleanCur {
			return nil
		}
		ext := strings.ToLower(filepath.Ext(path))
		if !isIndexableExt(ext) {
			return nil
		}
		info, err := d.Info()
		if err != nil || info.Size() > maxIndexFileSize {
			return nil
		}
		visited++
		data, err := os.ReadFile(path)
		if err != nil {
			return nil
		}
		src := string(data)
		if !strings.Contains(src, name) {
			return nil
		}
		out = appendRefs(out, path, src, name, limit)
		return nil
	})
	return out
}

func appendRefs(out []Reference, filePath, text, name string, limit int) []Reference {
	lines := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	for i, line := range lines {
		if !strings.Contains(line, name) {
			continue
		}
		searchFrom := 0
		for {
			idx := strings.Index(line[searchFrom:], name)
			if idx < 0 {
				break
			}
			pos := searchFrom + idx
			end := pos + len(name)
			leftOK := pos == 0 || !isWordRuneAtEnd(line[:pos])
			rightOK := end == len(line) || !isWordRuneAtStart(line[end:])
			if leftOK && rightOK {
				preview := strings.TrimSpace(line)
				if len(preview) > 120 {
					preview = preview[:120] + "…"
				}
				out = append(out, Reference{
					File:    filePath,
					Line:    i + 1,
					Col:     pos + 1,
					Preview: preview,
				})
				if len(out) >= limit {
					return out
				}
			}
			searchFrom = end
		}
	}
	return out
}

func isWordRuneAtEnd(s string) bool {
	runes := []rune(s)
	if len(runes) == 0 {
		return false
	}
	r := runes[len(runes)-1]
	return unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_'
}

func isWordRuneAtStart(s string) bool {
	for _, r := range s {
		return unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_'
	}
	return false
}
