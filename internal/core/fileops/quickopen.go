package fileops

import (
	"bufio"
	"context"
	"io"
	"io/fs"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"unicode"
)

const (
	QuickOpenMaxListFiles = 20000
	QuickOpenResultLimit  = 50
)

// QuickOpenMode indicates how the Quick Open input is interpreted.
type QuickOpenMode int

const (
	QuickOpenFiles   QuickOpenMode = iota // fuzzy file matching (optional :line[:col])
	QuickOpenSymbols                      // @ or # symbol search
)

// QuickOpenQuery is the parsed representation of what the user typed in ⌘P.
type QuickOpenQuery struct {
	Raw        string
	Mode       QuickOpenMode
	PathQuery  string // for QuickOpenFiles: query without :line[:col]
	SymbolTerm string // for QuickOpenSymbols: query after @ or #
	Line       int    // 1-based target line, 0 if absent
	Column     int    // 1-based target column, 0 if absent
}

var lineSuffixRe = regexp.MustCompile(`^(.*?):([0-9]+)(?::([0-9]+))?$`)

// ParseQuickOpenQuery parses ⌘P input into file or symbol mode plus optional
// :line or :line:col location.
func ParseQuickOpenQuery(raw string) QuickOpenQuery {
	trimmed := strings.TrimSpace(raw)
	if strings.HasPrefix(trimmed, "@") {
		return QuickOpenQuery{
			Raw:        raw,
			Mode:       QuickOpenSymbols,
			SymbolTerm: strings.TrimSpace(trimmed[1:]),
		}
	}
	if strings.HasPrefix(trimmed, "#") {
		return QuickOpenQuery{
			Raw:        raw,
			Mode:       QuickOpenSymbols,
			SymbolTerm: strings.TrimSpace(trimmed[1:]),
		}
	}

	q := QuickOpenQuery{
		Raw:       raw,
		Mode:      QuickOpenFiles,
		PathQuery: trimmed,
	}
	if m := lineSuffixRe.FindStringSubmatch(trimmed); m != nil {
		prefix := m[1]
		// Guard against empty prefix, single-letter Windows drive (C:12), or "foo::10".
		if prefix != "" && !strings.HasSuffix(prefix, ":") && !(len(prefix) == 1 && isASCIILetter(prefix[0])) {
			line, err := strconv.Atoi(m[2])
			if err == nil && line >= 1 {
				q.PathQuery = prefix
				q.Line = line
				if m[3] != "" {
					if col, cerr := strconv.Atoi(m[3]); cerr == nil && col >= 1 {
						q.Column = col
					}
				}
			}
		}
	}
	return q
}

func isASCIILetter(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z')
}

// hiddenDirBlocklist matches Orca's Quick Open excluded directories while
// deliberately keeping user dotfiles like .env, .github, .config.
var hiddenDirBlocklist = map[string]bool{
	".git":        true,
	".jj":         true,
	".next":       true,
	".nuxt":       true,
	".cache":      true,
	".stably":     true,
	".vscode":     true,
	".idea":       true,
	".yarn":       true,
	".pnpm-store": true,
	".terraform":  true,
	".docker":     true,
	".husky":      true,
	".npm":        true,
	".npm-global": true,
	".gvfs":       true,
	".venv":       true,
	"__pycache__": true,
	"node_modules": true,
}

// ListWorkspaceFiles returns slash-separated relative paths of files under
// root, preferring `rg --files` and falling back to filepath.WalkDir.
func ListWorkspaceFiles(ctx context.Context, root string, maxFiles int) ([]string, bool, error) {
	if maxFiles <= 0 {
		maxFiles = QuickOpenMaxListFiles
	}
	if rgPath := FindRipgrep(); rgPath != "" {
		files, trunc, err := listFilesWithRG(ctx, rgPath, root, maxFiles)
		if err == nil {
			return files, trunc, nil
		}
		if ctx.Err() != nil {
			return nil, false, ctx.Err()
		}
	}
	return listFilesWithGo(ctx, root, maxFiles)
}

func listFilesWithRG(ctx context.Context, rgPath, root string, maxFiles int) ([]string, bool, error) {
	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	args := []string{"--files", "--no-config", "--null", "--hidden", "--path-separator", "/"}
	for dir := range hiddenDirBlocklist {
		args = append(args, "--glob", "!"+dir, "--glob", "!"+dir+"/**")
	}
	cmd := exec.CommandContext(runCtx, rgPath, args...)
	cmd.Dir = root
	hideConsoleWindow(cmd)

	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, false, err
	}
	if err := cmd.Start(); err != nil {
		return nil, false, err
	}

	var files []string
	truncated := false
	reader := bufio.NewReaderSize(stdout, 64*1024)
	for {
		entry, rerr := reader.ReadString(0)
		if len(entry) > 0 {
			entry = strings.TrimSuffix(entry, "\x00")
			entry = strings.TrimPrefix(filepath.ToSlash(entry), "./")
			if entry != "" {
				if len(files) >= maxFiles {
					truncated = true
					cancel()
					break
				}
				files = append(files, entry)
			}
		}
		if rerr != nil {
			break
		}
	}
	if truncated {
		_, _ = io.Copy(io.Discard, reader)
	}
	waitErr := cmd.Wait()
	if !truncated && waitErr != nil && len(files) == 0 {
		if ctx.Err() != nil {
			return nil, false, ctx.Err()
		}
		// Exit code 1 means empty directory / no files; treat as empty list.
		if exitErr, ok := waitErr.(*exec.ExitError); !ok || exitErr.ExitCode() != 1 {
			return nil, false, waitErr
		}
	}
	return files, truncated, nil
}

func listFilesWithGo(ctx context.Context, root string, maxFiles int) ([]string, bool, error) {
	var files []string
	truncated := false
	errStop := io.EOF
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, werr error) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if werr != nil {
			return nil
		}
		if d.IsDir() {
			if p != root && hiddenDirBlocklist[d.Name()] {
				return filepath.SkipDir
			}
			return nil
		}
		if !d.Type().IsRegular() {
			return nil
		}
		rel, rerr := filepath.Rel(root, p)
		if rerr != nil {
			return nil
		}
		if len(files) >= maxFiles {
			truncated = true
			return errStop
		}
		files = append(files, filepath.ToSlash(rel))
		return nil
	})
	if err != nil && err != errStop {
		return nil, false, err
	}
	return files, truncated, nil
}

// FileMatch is one ranked result from FuzzyMatchFiles.
type FileMatch struct {
	RelPath string
	Name    string
	Dir     string
	Score   int
	Recent  bool
}

// FuzzyMatchFiles ranks files against query (lower score = better), placing
// matching recent files ahead of non-recent results in strict recency order
// (matching Orca's quick-open-history-ranking and quick-open-path-search).
func FuzzyMatchFiles(files []string, query string, recent []string, limit int) []FileMatch {
	if limit <= 0 {
		limit = QuickOpenResultLimit
	}
	norm := normalizeQuickOpenQuery(query)
	terms := parseQuickOpenTerms(norm)

	// Build a set of listed files so recent history only surfaces files that exist.
	listed := make(map[string]bool, len(files))
	for _, f := range files {
		listed[f] = true
	}

	var recentMatches []FileMatch
	seen := make(map[string]bool, len(recent))
	for _, rf := range recent {
		rf = strings.TrimPrefix(filepath.ToSlash(rf), "./")
		if rf == "" || seen[rf] || !listed[rf] {
			continue
		}
		if len(terms) == 0 {
			seen[rf] = true
			recentMatches = append(recentMatches, makeFileMatch(rf, 0, true))
			continue
		}
		if sc, ok := scorePathTerms(rf, terms); ok {
			seen[rf] = true
			recentMatches = append(recentMatches, makeFileMatch(rf, sc, true))
		}
	}

	if len(recentMatches) >= limit {
		return recentMatches[:limit]
	}

	var rest []FileMatch
	for _, f := range files {
		if seen[f] {
			continue
		}
		if len(terms) == 0 {
			rest = append(rest, makeFileMatch(f, 0, false))
			if len(recentMatches)+len(rest) >= limit*4 {
				break
			}
			continue
		}
		if sc, ok := scorePathTerms(f, terms); ok {
			rest = append(rest, makeFileMatch(f, sc, false))
		}
	}

	sort.SliceStable(rest, func(i, j int) bool {
		if rest[i].Score != rest[j].Score {
			return rest[i].Score < rest[j].Score
		}
		if cmp := CompareFileNames(rest[i].Name, rest[j].Name); cmp != 0 {
			return cmp < 0
		}
		return rest[i].RelPath < rest[j].RelPath
	})

	out := append(recentMatches, rest...)
	if len(out) > limit {
		out = out[:limit]
	}
	return out
}

func makeFileMatch(rel string, score int, recent bool) FileMatch {
	dir := path.Dir(rel)
	if dir == "." {
		dir = ""
	}
	return FileMatch{
		RelPath: rel,
		Name:    path.Base(rel),
		Dir:     dir,
		Score:   score,
		Recent:  recent,
	}
}

func normalizeQuickOpenQuery(q string) string {
	q = strings.ReplaceAll(strings.TrimSpace(q), "\\", "/")
	return strings.ToLower(q)
}

func parseQuickOpenTerms(norm string) []string {
	rawFields := strings.Fields(norm)
	if len(rawFields) == 0 {
		return nil
	}
	seen := make(map[string]bool, len(rawFields))
	var terms []string
	for _, f := range rawFields {
		if f != "./" {
			f = strings.TrimPrefix(f, "./")
		}
		if f == "" || seen[f] {
			continue
		}
		seen[f] = true
		terms = append(terms, f)
	}
	return terms
}

// scorePathTerms scores relPath against all terms (lower is better).
func scorePathTerms(relPath string, terms []string) (int, bool) {
	lowerPath := strings.ToLower(relPath)
	base := path.Base(relPath)
	lowerBase := strings.ToLower(base)
	total := 0
	for _, term := range terms {
		sc, ok := scoreSingleTerm(lowerPath, lowerBase, relPath, term)
		if !ok {
			return 0, false
		}
		total += sc
	}
	return total, true
}

func scoreSingleTerm(lowerPath, lowerBase, origPath, term string) (int, bool) {
	if sc, ok := fuzzyScoreLiteral(lowerPath, lowerBase, term); ok {
		return sc, true
	}
	// Separator-equivalence fallback (-, _, space, camelCase boundary) with +10 penalty.
	if strings.ContainsAny(term, "-_") {
		if sc, ok := fuzzyScoreSeparatorEquiv(origPath, lowerPath, lowerBase, term); ok {
			return sc + 10, true
		}
	}
	return 0, false
}

func fuzzyScoreLiteral(lowerPath, lowerBase, term string) (int, bool) {
	pRunes := []rune(lowerPath)
	tRunes := []rune(term)
	if len(tRunes) == 0 {
		return 0, true
	}
	score := 0
	lastIdx := -1
	pi := 0
	for _, tr := range tRunes {
		found := -1
		for pi < len(pRunes) {
			if pRunes[pi] == tr {
				found = pi
				pi++
				break
			}
			pi++
		}
		if found < 0 {
			return 0, false
		}
		if lastIdx >= 0 {
			score += found - lastIdx - 1
		}
		if found == 0 || isPathBoundary(pRunes[found-1]) {
			score -= 5
		}
		lastIdx = found
	}

	if strings.Contains(lowerBase, term) {
		score -= 100
		effectiveBase := lowerBase
		if !strings.HasPrefix(term, ".") {
			effectiveBase = strings.TrimPrefix(effectiveBase, ".")
		}
		stem := effectiveBase
		if dot := strings.LastIndex(effectiveBase, "."); dot > 0 {
			stem = effectiveBase[:dot]
		}
		switch {
		case effectiveBase == term || stem == term:
			score -= 100
		case strings.HasPrefix(effectiveBase, term):
			score -= 50
		}
	}
	return score, true
}

func fuzzyScoreSeparatorEquiv(origPath, lowerPath, lowerBase, term string) (int, bool) {
	origRunes := []rune(origPath)
	pRunes := []rune(lowerPath)
	tRunes := []rune(term)

	score := 0
	lastIdx := -1
	pi := 0
	for ti := 0; ti < len(tRunes); ti++ {
		tr := tRunes[ti]
		if tr == '-' || tr == '_' {
			// Match '-', '_', ' ', or a camelCase boundary (zero-width, +2 penalty).
			if pi < len(pRunes) && (pRunes[pi] == '-' || pRunes[pi] == '_' || pRunes[pi] == ' ') {
				if lastIdx >= 0 {
					score += pi - lastIdx - 1
				}
				lastIdx = pi
				pi++
				continue
			}
			// Zero-width camelCase boundary check at next matching char.
			if ti+1 < len(tRunes) {
				next := tRunes[ti+1]
				for k := pi; k < len(pRunes); k++ {
					if pRunes[k] == next && k > 0 && unicode.IsLower(origRunes[k-1]) && unicode.IsUpper(origRunes[k]) {
						score += 2
						pi = k
						break
					}
				}
				continue
			}
			continue
		}
		found := -1
		for pi < len(pRunes) {
			if pRunes[pi] == tr {
				found = pi
				pi++
				break
			}
			pi++
		}
		if found < 0 {
			return 0, false
		}
		if lastIdx >= 0 {
			score += found - lastIdx - 1
		}
		if found == 0 || isPathBoundary(pRunes[found-1]) {
			score -= 5
		}
		lastIdx = found
	}
	if strings.Contains(strings.NewReplacer("-", "", "_", "").Replace(lowerBase), strings.NewReplacer("-", "", "_", "").Replace(term)) {
		score -= 80
	}
	return score, true
}

func isPathBoundary(r rune) bool {
	return r == '/' || r == '.' || r == '-' || r == '_' || r == ' '
}
