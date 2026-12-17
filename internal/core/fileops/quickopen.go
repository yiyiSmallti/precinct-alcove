package fileops

import (
	"context"
	"path"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	QuickOpenResultLimit = 50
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
		// "C:12" is a drive on Windows, and "foo::10" no place in a file.
		// ":10" alone is a line of the file being shown.
		if !strings.HasSuffix(prefix, ":") && !(len(prefix) == 1 && isASCIILetter(prefix[0])) {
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

// FileMatch is one ranked result from FuzzyMatchFiles.
type FileMatch struct {
	RelPath string
	Name    string
	Dir     string
	Score   int
	Recent  bool
}

// FuzzyMatchFiles returns the best limit of files for query, a lower score
// being better, with the matching ones of recent before all others in their
// order. It gives up when ctx is done.
func FuzzyMatchFiles(ctx context.Context, files []string, query string, recent []string, limit int) []FileMatch {
	if limit <= 0 {
		limit = QuickOpenResultLimit
	}
	terms := parseQuickOpenTerms(normalizeQuickOpenQuery(query))

	// Only files that are still there show as recent.
	order := make(map[string]int, len(recent))
	for _, f := range recent {
		if _, ok := order[f]; !ok {
			order[f] = len(order)
		}
	}
	first := make([]*FileMatch, len(order))
	var best []FileMatch
	for i, f := range files {
		if i%4096 == 0 && ctx.Err() != nil {
			return nil
		}
		at, isRecent := order[f]
		if !isRecent && len(terms) == 0 && len(best) == limit {
			continue
		}
		score, ok := scorePathTerms(f, terms)
		if !ok {
			continue
		}
		if isRecent {
			m := makeFileMatch(f, score, true)
			first[at] = &m
			continue
		}
		// Only the best are kept, so one letter matching every file does not
		// sort them all.
		if len(best) == limit && score > best[limit-1].Score {
			continue
		}
		m := makeFileMatch(f, score, false)
		at = len(best)
		if len(terms) > 0 {
			at = sort.Search(len(best), func(i int) bool { return betterMatch(m, best[i]) })
		}
		if at == limit {
			continue
		}
		if len(best) == limit {
			best = best[:limit-1]
		}
		best = slices.Insert(best, at, m)
	}
	var out []FileMatch
	for _, m := range first {
		if m != nil {
			out = append(out, *m)
		}
	}
	out = append(out, best...)
	return out[:min(len(out), limit)]
}

func betterMatch(a, b FileMatch) bool {
	if a.Score != b.Score {
		return a.Score < b.Score
	}
	if c := CompareFileNames(a.Name, b.Name); c != 0 {
		return c < 0
	}
	return a.RelPath < b.RelPath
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
	if term == "" {
		return 0, true
	}
	// Places are in bytes, which spares turning every path into runes.
	score := 0
	next := 0
	for n, r := range term {
		i := strings.IndexRune(lowerPath[next:], r)
		if i < 0 {
			return 0, false
		}
		if n > 0 {
			score += i
		}
		found := next + i
		if found == 0 || isPathBoundary(rune(lowerPath[found-1])) {
			score -= 5
		}
		next = found + utf8.RuneLen(r)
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
