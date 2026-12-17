package speech

import (
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

// NormalizeTerm trims and enforces length caps on a vocabulary entry.
func NormalizeTerm(t Term) (Term, bool) {
	term := trimToRunes(strings.TrimSpace(t.Term), MaxVocabularyChars)
	if term == "" {
		return Term{}, false
	}
	heard := trimToRunes(strings.TrimSpace(t.HeardAs), MaxVocabularyChars)
	return Term{Term: term, HeardAs: heard, Hint: t.Hint}, true
}

func trimToRunes(s string, maxRunes int) string {
	if maxRunes <= 0 || utf8.RuneCountInString(s) <= maxRunes {
		return s
	}
	r := []rune(s)
	return string(r[:maxRunes])
}

// MergeTerms combines repo/workspace terms, personal vocabulary, and an optional
// workspace-name hint, deduplicating while preserving higher-priority order.
func MergeTerms(repoTerms, personalTerms []Term, repoName string, includeRepoHint bool) []Term {
	var out []Term
	seen := map[string]bool{}
	add := func(t Term) {
		nt, ok := NormalizeTerm(t)
		if !ok {
			return
		}
		key := strings.ToLower(nt.Term) + "\x00" + strings.ToLower(nt.HeardAs)
		if seen[key] {
			return
		}
		seen[key] = true
		out = append(out, nt)
	}
	for _, t := range repoTerms {
		add(t)
	}
	for _, t := range personalTerms {
		add(t)
	}
	if includeRepoHint {
		if name := strings.TrimSpace(repoName); name != "" {
			add(Term{Term: name, Hint: true})
		}
	}
	return out
}

// BuildWhisperPrompt formats merged vocabulary terms as a Whisper initial prompt.
// Higher-priority terms are placed at the end (reversed) so Whisper preserves
// them even if the prompt approaches its token budget.
func BuildWhisperPrompt(terms []Term) string {
	if len(terms) == 0 {
		return ""
	}
	seen := map[string]bool{}
	var uniq []string
	for _, t := range terms {
		w := strings.TrimSpace(t.Term)
		if w == "" {
			continue
		}
		k := strings.ToLower(w)
		if seen[k] {
			continue
		}
		seen[k] = true
		uniq = append(uniq, w)
		if len(uniq) >= MaxCleanupVocabularyTerms {
			break
		}
	}
	if len(uniq) == 0 {
		return ""
	}
	for i, j := 0, len(uniq)-1; i < j; i, j = i+1, j-1 {
		uniq[i], uniq[j] = uniq[j], uniq[i]
	}
	return strings.Join(uniq, ", ") + "."
}

// PostProcess applies filler-word removal and deterministic vocabulary spelling
// replacements to raw transcription output.
func PostProcess(text string, opts PostProcessOptions) string {
	s := strings.TrimSpace(text)
	if s == "" {
		return ""
	}
	if opts.RemoveFillers {
		s = RemoveFillerWords(s, opts.Language, opts.ProtectCue)
	}
	if len(opts.Terms) > 0 {
		s = ApplyVocabulary(s, opts.Terms)
	}
	return strings.TrimSpace(s)
}

// PostProcessOptions controls deterministic post-ASR text cleanup.
type PostProcessOptions struct {
	RemoveFillers bool
	Language      string
	ProtectCue    string // spoken correction cue to protect when AI cleanup is on
	Terms         []Term
}

// ApplyVocabulary applies deterministic vocabulary replacements:
// 1. Explicit HeardAs aliases (supports both CJK unspaced and Latin word-bounded forms).
// 2. Normalized multi-word / separator-agnostic matches (e.g. "my go" or "my-go" -> "MyGo").
func ApplyVocabulary(text string, terms []Term) string {
	s := text
	for _, raw := range terms {
		t, ok := NormalizeTerm(raw)
		if !ok {
			continue
		}
		if t.HeardAs != "" {
			s = replaceAlias(s, t.HeardAs, t.Term)
		}
		// Separator-normalized match for multi-token or punctuated terms (e.g. "whisper.cpp", "MyGo").
		if !t.Hint || strings.ContainsAny(t.Term, " -_./") {
			s = replaceNormalizedTerm(s, t.Term)
		}
	}
	return s
}

func replaceAlias(text, alias, replacement string) string {
	re := regexp.MustCompile(`(?i)` + regexp.QuoteMeta(alias))
	if containsCJK(alias) {
		// Scripts written without spaces have no word edges to respect.
		return re.ReplaceAllLiteralString(text, replacement)
	}
	return replaceWhole(text, re, replacement)
}

func replaceNormalizedTerm(text, term string) string {
	if containsCJK(term) {
		return text
	}
	parts := splitTermParts(term)
	if len(parts) == 0 || len(parts) == 1 && term == strings.ToLower(term) {
		return text // nothing to spell differently
	}
	for i := range parts {
		parts[i] = regexp.QuoteMeta(parts[i])
	}
	// One separator at most: "my. Go" is two sentences, not a name.
	return replaceWhole(text, regexp.MustCompile(`(?i)`+strings.Join(parts, `[\s\-_./]?`)), term)
}

// replaceWhole replaces the matches of re that stand alone. A Latin word next
// to Chinese or Japanese stands alone too: 「用mygo写」 holds the word mygo.
func replaceWhole(text string, re *regexp.Regexp, replacement string) string {
	joins := func(r rune) bool {
		return r == '_' || unicode.IsDigit(r) || unicode.IsLetter(r) && !isCJK(r)
	}
	var b strings.Builder
	last := 0
	for _, m := range re.FindAllStringIndex(text, -1) {
		before, n := utf8.DecodeLastRuneInString(text[:m[0]])
		after, k := utf8.DecodeRuneInString(text[m[1]:])
		if n > 0 && joins(before) || k > 0 && joins(after) {
			continue
		}
		b.WriteString(text[last:m[0]])
		b.WriteString(replacement)
		last = m[1]
	}
	b.WriteString(text[last:])
	return b.String()
}

func splitTermParts(term string) []string {
	var parts []string
	var cur []rune
	flush := func() {
		if len(cur) > 0 {
			parts = append(parts, string(cur))
			cur = cur[:0]
		}
	}
	runes := []rune(term)
	for i, r := range runes {
		if r == ' ' || r == '-' || r == '_' || r == '.' || r == '/' {
			flush()
			continue
		}
		if i > 0 && unicode.IsUpper(r) && unicode.IsLower(runes[i-1]) {
			flush()
		}
		cur = append(cur, r)
	}
	flush()
	return parts
}

func containsCJK(s string) bool {
	for _, r := range s {
		if isCJK(r) {
			return true
		}
	}
	return false
}

func isCJK(r rune) bool {
	return unicode.Is(unicode.Han, r) ||
		unicode.Is(unicode.Hiragana, r) ||
		unicode.Is(unicode.Katakana, r) ||
		unicode.Is(unicode.Hangul, r) ||
		(r >= 0x3000 && r <= 0x303F) || // CJK punctuation
		(r >= 0xFF00 && r <= 0xFFEF) // Fullwidth forms
}

// InsertTranscript puts dictated text into a draft after rune at, with the
// space it needs on either side, and returns the new draft and the rune the
// caret goes to.
func InsertTranscript(draft, text string, at int) (string, int) {
	text = strings.TrimSpace(text)
	r := []rune(draft)
	at = max(0, min(at, len(r)))
	if text == "" {
		return draft, at
	}
	before, after := string(r[:at]), string(r[at:])
	lead, trail := "", ""
	if needsSpaceBetween(before, text) {
		lead = " "
	}
	if needsSpaceBetween(text, after) {
		trail = " "
	}
	return before + lead + text + trail + after, at + utf8.RuneCountInString(lead+text+trail)
}

// AppendTranscript is InsertTranscript at the end of the draft.
func AppendTranscript(existing, addition string) string {
	out, _ := InsertTranscript(existing, addition, utf8.RuneCountInString(existing))
	return out
}

// needsSpaceBetween reports whether two pieces of text need a space where
// they meet: not next to a space, Chinese or Japanese, or punctuation that
// binds them.
func needsSpaceBetween(before, after string) bool {
	prev, n := utf8.DecodeLastRuneInString(before)
	next, k := utf8.DecodeRuneInString(after)
	if n == 0 || k == 0 || unicode.IsSpace(prev) || unicode.IsSpace(next) || unspaced(prev) || unspaced(next) {
		return false
	}
	return !strings.ContainsRune("([{（《「『“‘«„", prev) && !strings.ContainsRune(",.;:!?%。，、！？；：）)]}”’»", next)
}

// unspaced is isCJK without Hangul: Korean puts spaces between words.
func unspaced(r rune) bool { return isCJK(r) && !unicode.Is(unicode.Hangul, r) }
