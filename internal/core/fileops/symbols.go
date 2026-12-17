package fileops

import (
	"context"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"unicode"
)

const (
	maxSymbolFileBytes = 2 << 20
	symbolConcurrency  = 6
	maxSymbolFiles     = 80
)

// SymbolMatch is a code or document symbol found in a file.
type SymbolMatch struct {
	Name      string // symbol identifier or heading text
	Kind      string // fn, method, class, iface, struct, type, enum, const, var, mod, heading
	Path      string // absolute path
	RelPath   string // slash-separated relative path
	Line      int    // 1-based line number
	Column    int    // 1-based column
	Score     int    // higher is better
	InCurrent bool   // belongs to the currently open file
}

var codeSymbolExts = map[string]bool{
	".go": true, ".ts": true, ".tsx": true, ".mts": true, ".cts": true,
	".js": true, ".jsx": true, ".mjs": true, ".cjs": true,
	".py": true, ".pyi": true, ".rs": true, ".java": true,
	".c": true, ".h": true, ".cc": true, ".cpp": true, ".cxx": true, ".hpp": true, ".hxx": true,
	".cs": true, ".rb": true, ".php": true, ".swift": true, ".kt": true,
	".sh": true, ".bash": true, ".zsh": true, ".md": true,
}

// SearchSymbols searches symbols in activeFile (if any) and across the
// workspace root, scoring matches using Orca's symbol ranking rules.
func SearchSymbols(ctx context.Context, root, activeFile, query string, limit int) ([]SymbolMatch, error) {
	if limit <= 0 {
		limit = QuickOpenResultLimit
	}
	query = strings.TrimSpace(query)
	var all []SymbolMatch
	seen := map[string]bool{}

	addFileSymbols := func(absPath string, inCurrent bool) {
		if absPath == "" {
			return
		}
		clean := filepath.Clean(absPath)
		if seen[clean] {
			return
		}
		seen[clean] = true
		syms := ExtractFileSymbols(root, clean)
		for _, sym := range syms {
			sym.InCurrent = inCurrent
			if query == "" {
				sym.Score = 100
				if inCurrent {
					sym.Score += 500
				}
				all = append(all, sym)
				continue
			}
			if sc, ok := scoreSymbolMatch(sym.Name, sym.RelPath, query, inCurrent); ok {
				sym.Score = sc
				all = append(all, sym)
			}
		}
	}

	// Always inspect the active file first so `@` with empty query immediately
	// lists the current file's outline.
	if activeFile != "" {
		addFileSymbols(activeFile, true)
	}

	// The rest of the workspace is looked through only for a name: the files
	// with the text of the query in them.
	if root != "" && query != "" {
		candidates, err := symbolFiles(ctx, root, query)
		if err != nil {
			return nil, err
		}
		type fileSyms struct {
			path string
			syms []SymbolMatch
		}
		var work []string
		for _, c := range candidates {
			clean := filepath.Clean(c)
			if !seen[clean] {
				seen[clean] = true
				work = append(work, clean)
			}
		}
		results := make([]fileSyms, len(work))
		sem := make(chan struct{}, symbolConcurrency)
		var wg sync.WaitGroup
		for i, p := range work {
			if ctx.Err() != nil {
				break
			}
			wg.Add(1)
			go func(idx int, filePath string) {
				defer wg.Done()
				sem <- struct{}{}
				defer func() { <-sem }()
				if ctx.Err() != nil {
					return
				}
				results[idx] = fileSyms{path: filePath, syms: ExtractFileSymbols(root, filePath)}
			}(i, p)
		}
		wg.Wait()
		for _, r := range results {
			for _, sym := range r.syms {
				if query == "" {
					sym.Score = 50
					all = append(all, sym)
					continue
				}
				if sc, ok := scoreSymbolMatch(sym.Name, sym.RelPath, query, false); ok {
					sym.Score = sc
					all = append(all, sym)
				}
			}
		}
	}

	sort.SliceStable(all, func(i, j int) bool {
		if all[i].Score != all[j].Score {
			return all[i].Score > all[j].Score
		}
		if all[i].RelPath != all[j].RelPath {
			return all[i].RelPath < all[j].RelPath
		}
		return all[i].Line < all[j].Line
	})
	if len(all) > limit {
		all = all[:limit]
	}
	return all, nil
}

// symbolFiles returns the files most likely to declare query, which may name
// a method with its type.
func symbolFiles(ctx context.Context, root, query string) ([]string, error) {
	if i := strings.LastIndex(query, "."); i >= 0 && i+1 < len(query) {
		query = query[i+1:]
	}
	globs := make([]string, 0, len(codeSymbolExts))
	for ext := range codeSymbolExts {
		globs = append(globs, "*"+ext)
	}
	sort.Strings(globs)
	res, err := Search(ctx, SearchOptions{Root: root, Query: query, Include: strings.Join(globs, ","), MaxResults: 5000})
	if err != nil {
		return nil, err
	}
	type ranked struct {
		path  string
		score int
	}
	files := make([]ranked, 0, len(res.Files))
	for _, f := range res.Files {
		r := ranked{path: f.Path}
		for _, m := range f.Matches {
			if looksLikeDeclLine(m.Before + m.Text) {
				r.score = 100
				break
			}
		}
		if isTestLikePath(f.RelPath) {
			r.score -= 25
		}
		files = append(files, r)
	}
	sort.SliceStable(files, func(i, j int) bool { return files[i].score > files[j].score })
	out := make([]string, 0, maxSymbolFiles)
	for _, f := range files[:min(len(files), maxSymbolFiles)] {
		out = append(out, f.path)
	}
	return out, nil
}

func looksLikeDeclLine(line string) bool {
	l := strings.TrimSpace(line)
	for _, kw := range []string{
		"func ", "type ", "const ", "var ",
		"function ", "class ", "interface ", "enum ", "export ",
		"def ", "async def ",
		"fn ", "pub fn ", "struct ", "trait ", "impl ", "mod ",
		"#",
	} {
		if strings.HasPrefix(l, kw) {
			return true
		}
	}
	return false
}

func isTestLikePath(rel string) bool {
	l := strings.ToLower(rel)
	return strings.Contains(l, "_test.") ||
		strings.Contains(l, ".test.") ||
		strings.Contains(l, ".spec.") ||
		strings.Contains(l, "/mock") ||
		strings.Contains(l, "/fixture")
}

// scoreSymbolMatch scores name, and the method's own name in "Type.Method",
// and takes the better.
func scoreSymbolMatch(name, relPath, query string, inCurrent bool) (int, bool) {
	score, ok := scoreSymbolName(name, relPath, query, inCurrent)
	if i := strings.LastIndex(name, "."); i >= 0 && !strings.Contains(query, ".") {
		if s, yes := scoreSymbolName(name[i+1:], relPath, query, inCurrent); yes && (!ok || s > score) {
			return s, true
		}
	}
	return score, ok
}

// scoreSymbolName scores a symbol name against query (higher = better),
// following Orca's scoreWorkspaceSymbolMatch tiers plus an active-file boost.
func scoreSymbolName(name, relPath, query string, inCurrent bool) (int, bool) {
	if query == "" {
		return 100, true
	}
	lowerName := strings.ToLower(name)
	lowerQuery := strings.ToLower(query)

	score := 0
	matched := false
	switch {
	case name == query:
		score, matched = 1000, true
	case lowerName == lowerQuery:
		score, matched = 900, true
	case strings.HasPrefix(name, query):
		score, matched = 800-min(200, len(name)-len(query)), true
	case strings.HasPrefix(lowerName, lowerQuery):
		score, matched = 700-min(200, len(lowerName)-len(lowerQuery)), true
	default:
		if idx := strings.Index(lowerName, lowerQuery); idx >= 0 {
			matched = true
			if isSymbolWordBoundary(name, idx) {
				score = 550 - min(150, idx*3+len(name))
			} else {
				score = 400 - min(150, idx*3+len(name))
			}
		} else if fuzzySubseqMatch(lowerName, lowerQuery) {
			matched = true
			score = 250 - min(150, len(name))
		}
	}
	if !matched {
		return 0, false
	}
	if isTestLikePath(relPath) {
		score -= 40
	}
	if inCurrent {
		score += 150
	}
	return score, true
}

func isSymbolWordBoundary(name string, idx int) bool {
	if idx <= 0 || idx >= len(name) {
		return true
	}
	prev := rune(name[idx-1])
	cur := rune(name[idx])
	return prev == '_' || prev == '-' || prev == ' ' || (unicode.IsLower(prev) && unicode.IsUpper(cur))
}

func fuzzySubseqMatch(target, query string) bool {
	tr := []rune(target)
	qr := []rune(query)
	ti := 0
	for _, q := range qr {
		found := false
		for ti < len(tr) {
			if tr[ti] == q {
				ti++
				found = true
				break
			}
			ti++
		}
		if !found {
			return false
		}
	}
	return true
}

// ExtractFileSymbols parses top-level and member declarations from a source or
// Markdown file. Go files use go/parser for exact AST extraction; other
// languages use fast, language-specific line patterns.
func ExtractFileSymbols(root, absPath string) []SymbolMatch {
	info, err := os.Stat(absPath)
	if err != nil || !info.Mode().IsRegular() || info.Size() > maxSymbolFileBytes {
		return nil
	}
	data, err := os.ReadFile(absPath)
	if err != nil || isBinaryData(data) {
		return nil
	}
	rel := filepath.Base(absPath)
	if root != "" {
		if r, rerr := filepath.Rel(root, absPath); rerr == nil && !strings.HasPrefix(r, "..") {
			rel = filepath.ToSlash(r)
		}
	}
	ext := strings.ToLower(filepath.Ext(absPath))
	switch ext {
	case ".go":
		return extractGoSymbols(absPath, rel, data)
	case ".md":
		return extractMarkdownSymbols(absPath, rel, string(data))
	default:
		return extractGenericCodeSymbols(absPath, rel, ext, string(data))
	}
}

func extractGoSymbols(absPath, rel string, src []byte) []SymbolMatch {
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, absPath, src, 0)
	if err != nil && file == nil {
		return extractGenericCodeSymbols(absPath, rel, ".go", string(src))
	}
	var out []SymbolMatch
	for _, decl := range file.Decls {
		switch d := decl.(type) {
		case *ast.FuncDecl:
			pos := fset.Position(d.Name.Pos())
			kind := "fn"
			name := d.Name.Name
			if d.Recv != nil && len(d.Recv.List) > 0 {
				kind = "method"
				if recv := recvTypeName(d.Recv.List[0].Type); recv != "" {
					name = recv + "." + name
				}
			}
			out = append(out, SymbolMatch{
				Name:    name,
				Kind:    kind,
				Path:    absPath,
				RelPath: rel,
				Line:    pos.Line,
				Column:  pos.Column,
			})
		case *ast.GenDecl:
			for _, spec := range d.Specs {
				switch sp := spec.(type) {
				case *ast.TypeSpec:
					pos := fset.Position(sp.Name.Pos())
					kind := "type"
					switch sp.Type.(type) {
					case *ast.StructType:
						kind = "struct"
					case *ast.InterfaceType:
						kind = "iface"
					}
					out = append(out, SymbolMatch{
						Name:    sp.Name.Name,
						Kind:    kind,
						Path:    absPath,
						RelPath: rel,
						Line:    pos.Line,
						Column:  pos.Column,
					})
				case *ast.ValueSpec:
					kind := "var"
					if d.Tok == token.CONST {
						kind = "const"
					}
					for _, id := range sp.Names {
						if id.Name == "_" {
							continue
						}
						pos := fset.Position(id.Pos())
						out = append(out, SymbolMatch{
							Name:    id.Name,
							Kind:    kind,
							Path:    absPath,
							RelPath: rel,
							Line:    pos.Line,
							Column:  pos.Column,
						})
					}
				}
			}
		}
	}
	return out
}

func recvTypeName(expr ast.Expr) string {
	switch t := expr.(type) {
	case *ast.StarExpr:
		return recvTypeName(t.X)
	case *ast.Ident:
		return t.Name
	case *ast.IndexExpr:
		return recvTypeName(t.X)
	case *ast.IndexListExpr:
		return recvTypeName(t.X)
	}
	return ""
}

func extractMarkdownSymbols(absPath, rel, text string) []SymbolMatch {
	var out []SymbolMatch
	inFence := false
	for i, line := range strings.Split(text, "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "```") || strings.HasPrefix(trimmed, "~~~") {
			inFence = !inFence
			continue
		}
		if inFence {
			continue
		}
		if strings.HasPrefix(trimmed, "#") {
			hashes := 0
			for hashes < len(trimmed) && trimmed[hashes] == '#' {
				hashes++
			}
			if hashes >= 1 && hashes <= 6 && hashes < len(trimmed) && trimmed[hashes] == ' ' {
				title := strings.TrimSpace(trimmed[hashes+1:])
				if title != "" {
					out = append(out, SymbolMatch{
						Name:    title,
						Kind:    "heading",
						Path:    absPath,
						RelPath: rel,
						Line:    i + 1,
						Column:  1,
					})
				}
			}
		}
	}
	return out
}

type symPattern struct {
	re   *regexp.Regexp
	kind string
}

var (
	tsSymPatterns = []symPattern{
		{regexp.MustCompile(`^\s*(?:export\s+)?(?:default\s+)?(?:async\s+)?function\s*\*?\s+([A-Za-z_$][A-Za-z0-9_$]*)`), "fn"},
		{regexp.MustCompile(`^\s*(?:export\s+)?(?:default\s+)?(?:abstract\s+)?class\s+([A-Za-z_$][A-Za-z0-9_$]*)`), "class"},
		{regexp.MustCompile(`^\s*(?:export\s+)?interface\s+([A-Za-z_$][A-Za-z0-9_$]*)`), "iface"},
		{regexp.MustCompile(`^\s*(?:export\s+)?type\s+([A-Za-z_$][A-Za-z0-9_$]*)\s*(?:<[^>]*>)?\s*=`), "type"},
		{regexp.MustCompile(`^\s*(?:export\s+)?(?:const\s+)?enum\s+([A-Za-z_$][A-Za-z0-9_$]*)`), "enum"},
		{regexp.MustCompile(`^\s*(?:export\s+)?const\s+([A-Za-z_$][A-Za-z0-9_$]*)\s*=\s*(?:async\s+)?(?:\([^)]*\)|[A-Za-z_$][A-Za-z0-9_$]*)\s*=>`), "fn"},
	}
	pySymPatterns = []symPattern{
		{regexp.MustCompile(`^\s*(?:async\s+)?def\s+([A-Za-z_][A-Za-z0-9_]*)`), "fn"},
		{regexp.MustCompile(`^\s*class\s+([A-Za-z_][A-Za-z0-9_]*)`), "class"},
	}
	rustSymPatterns = []symPattern{
		{regexp.MustCompile(`^\s*(?:pub(?:\([^)]*\))?\s+)?(?:async\s+)?(?:unsafe\s+)?fn\s+([A-Za-z_][A-Za-z0-9_]*)`), "fn"},
		{regexp.MustCompile(`^\s*(?:pub(?:\([^)]*\))?\s+)?struct\s+([A-Za-z_][A-Za-z0-9_]*)`), "struct"},
		{regexp.MustCompile(`^\s*(?:pub(?:\([^)]*\))?\s+)?enum\s+([A-Za-z_][A-Za-z0-9_]*)`), "enum"},
		{regexp.MustCompile(`^\s*(?:pub(?:\([^)]*\))?\s+)?trait\s+([A-Za-z_][A-Za-z0-9_]*)`), "iface"},
		{regexp.MustCompile(`^\s*(?:pub(?:\([^)]*\))?\s+)?type\s+([A-Za-z_][A-Za-z0-9_]*)`), "type"},
		{regexp.MustCompile(`^\s*(?:pub(?:\([^)]*\))?\s+)?mod\s+([A-Za-z_][A-Za-z0-9_]*)`), "mod"},
		{regexp.MustCompile(`^\s*(?:pub(?:\([^)]*\))?\s+)?const\s+([A-Za-z_][A-Za-z0-9_]*)`), "const"},
	}
	genericSymPatterns = []symPattern{
		{regexp.MustCompile(`^\s*(?:public|private|protected|internal|static|final|abstract|override|async|virtual|export|\s)*\bclass\s+([A-Za-z_][A-Za-z0-9_]*)`), "class"},
		{regexp.MustCompile(`^\s*(?:public|private|protected|internal|export|\s)*\binterface\s+([A-Za-z_][A-Za-z0-9_]*)`), "iface"},
		{regexp.MustCompile(`^\s*(?:public|private|protected|internal|export|\s)*\bstruct\s+([A-Za-z_][A-Za-z0-9_]*)`), "struct"},
		{regexp.MustCompile(`^\s*(?:public|private|protected|internal|export|\s)*\benum\s+([A-Za-z_][A-Za-z0-9_]*)`), "enum"},
		{regexp.MustCompile(`^\s*(?:func|function|def|fn|sub)\s+([A-Za-z_][A-Za-z0-9_]*)`), "fn"},
	}
)

func extractGenericCodeSymbols(absPath, rel, ext, text string) []SymbolMatch {
	var pats []symPattern
	switch ext {
	case ".ts", ".tsx", ".mts", ".cts", ".js", ".jsx", ".mjs", ".cjs":
		pats = tsSymPatterns
	case ".py", ".pyi":
		pats = pySymPatterns
	case ".rs":
		pats = rustSymPatterns
	default:
		pats = genericSymPatterns
	}
	var out []SymbolMatch
	for i, line := range strings.Split(text, "\n") {
		if len(line) > 512 {
			continue
		}
		for _, p := range pats {
			if m := p.re.FindStringSubmatchIndex(line); m != nil && len(m) >= 4 {
				name := line[m[2]:m[3]]
				out = append(out, SymbolMatch{
					Name:    name,
					Kind:    p.kind,
					Path:    absPath,
					RelPath: rel,
					Line:    i + 1,
					Column:  m[2] + 1,
				})
				break
			}
		}
	}
	return out
}
