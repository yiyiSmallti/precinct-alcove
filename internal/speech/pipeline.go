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

var (
	// English standalone fillers (case-insensitive, word-bounded, skips ALL-CAPS acronyms in mixed text).
	enFillerRe = regexp.MustCompile(`(?i)(^|[\s,.;:!?()\[\]"\x{3000}])(um+|uh+|er+m?|ah+m?|hmm+)([,.;:!?]?)(?=$|[\s,.;:!?()\[\]"\x{3000}])`)
	// CJK fillers followed by a pause/punctuation or at utterance boundaries.
	zhFillerRe   = regexp.MustCompile(`(^|[\s，。！？、；：])(?:嗯+|呃+|额+|啊+)(?:[，,、…\.]+|\s+|$)`)
	jaFillerRe   = regexp.MustCompile(`(^|[\s、。！？])(?:えーと|えっと|えー|あのー|うーん)(?:[、,\s]+|$)`)
	koFillerRe   = regexp.MustCompile(`(^|[\s,.!?])(?:음+|어+)(?:[,\s]+|$)`)
	multiSpaceRe = regexp.MustCompile(`[ \t]{2,}`)
)

// RemoveFillerWords removes standalone hesitation sounds while preserving
// sentence capitalization, ALL-CAPS acronyms, and an optional correction cue.
func RemoveFillerWords(text, lang, protectCue string) string {
	s := text
	hasLower := strings.IndexFunc(s, unicode.IsLower) >= 0
	cueLower := strings.ToLower(strings.TrimSpace(protectCue))

	// Check if a byte range overlaps protectCue.
	overlapsCue := func(src string, start, end int) bool {
		if cueLower == "" {
			return false
		}
		low := strings.ToLower(src)
		idx := 0
		for {
			pos := strings.Index(low[idx:], cueLower)
			if pos < 0 {
				return false
			}
			cStart := idx + pos
			cEnd := cStart + len(cueLower)
			if start < cEnd && end > cStart {
				return true
			}
			idx = cEnd
		}
	}

	// English fillers (apply for auto, en, or mixed-language utterances).
	if lang == "" || lang == "auto" || lang == "en" || lang == "zh" || lang == "yue" {
		s = replaceEnglishFillers(s, hasLower, overlapsCue)
	}
	if lang == "" || lang == "auto" || lang == "zh" || lang == "yue" {
		s = zhFillerRe.ReplaceAllString(s, "$1")
	}
	if lang == "" || lang == "auto" || lang == "ja" {
		s = jaFillerRe.ReplaceAllString(s, "$1")
	}
	if lang == "" || lang == "auto" || lang == "ko" {
		s = koFillerRe.ReplaceAllString(s, "$1")
	}

	s = multiSpaceRe.ReplaceAllString(s, " ")
	s = strings.TrimSpace(s)
	// Clean leading orphaned comma/pause left after removing an opening filler.
	s = strings.TrimLeft(s, ",，、 ")
	return strings.TrimSpace(s)
}

func replaceEnglishFillers(s string, hasLower bool, overlaps func(string, int, int) bool) string {
	// Run iteratively so consecutive fillers ("um, uh, hello") are all stripped.
	for range 4 {
		matches := enFillerRe.FindAllStringSubmatchIndex(s, -1)
		if len(matches) == 0 {
			break
		}
		var b strings.Builder
		last := 0
		changed := false
		for _, m := range matches {
			fullEnd := m[1]
			leadEnd := m[3]
			wordStart, wordEnd := m[4], m[5]
			word := s[wordStart:wordEnd]
			// Preserve ALL-CAPS acronyms (e.g. "ER", "UM") in mixed-case text.
			if hasLower && word == strings.ToUpper(word) && len(word) >= 2 {
				continue
			}
			if overlaps(s, wordStart, wordEnd) {
				continue
			}
			b.WriteString(s[last:leadEnd])
			last = fullEnd
			changed = true
		}
		if !changed {
			break
		}
		b.WriteString(s[last:])
		next := strings.TrimSpace(multiSpaceRe.ReplaceAllString(b.String(), " "))
		if next == s {
			break
		}
		s = next
	}
	return s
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
	if alias == "" || strings.EqualFold(alias, replacement) && strings.Contains(text, replacement) {
		return text
	}
	if containsCJK(alias) {
		// Unspaced scripts: direct case-insensitive replacement.
		re := regexp.MustCompile(`(?i)` + regexp.QuoteMeta(alias))
		return re.ReplaceAllString(text, replacement)
	}
	re := regexp.MustCompile(`(?i)(^|[^\p{L}\p{N}_])` + regexp.QuoteMeta(alias) + `($|[^\p{L}\p{N}_])`)
	return re.ReplaceAllString(text, "${1}"+replacement+"${2}")
}

func replaceNormalizedTerm(text, term string) string {
	if containsCJK(term) {
		return text
	}
	// Build a pattern that matches camelCase / separator variants like "my go" or "my-go" for "MyGo" / "my-go".
	parts := splitTermParts(term)
	if len(parts) < 2 {
		// Single Latin word: normalize exact case-insensitive match to canonical casing if term has uppercase letters.
		if term != strings.ToLower(term) {
			re := regexp.MustCompile(`(?i)(^|[^\p{L}\p{N}_])` + regexp.QuoteMeta(term) + `($|[^\p{L}\p{N}_])`)
			return re.ReplaceAllString(text, "${1}"+term+"${2}")
		}
		return text
	}
	var pat strings.Builder
	pat.WriteString(`(?i)(^|[^\p{L}\p{N}_])`)
	for i, p := range parts {
		if i > 0 {
			pat.WriteString(`[\s\-_./]*`)
		}
		pat.WriteString(regexp.QuoteMeta(p))
	}
	pat.WriteString(`($|[^\p{L}\p{N}_])`)
	re := regexp.MustCompile(pat.String())
	return re.ReplaceAllString(text, "${1}"+term+"${2}")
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

// AppendTranscript inserts transcribed text at the end of existing draft text
// using smart spacing (no extra spaces next to whitespace, CJK, or brackets).
func AppendTranscript(existing, addition string) string {
	add := strings.TrimSpace(addition)
	if add == "" {
		return existing
	}
	if existing == "" {
		return add
	}
	lastRune, _ := utf8.DecodeLastRuneInString(existing)
	firstRune, _ := utf8.DecodeRuneInString(add)
	if needsSpaceBetween(lastRune, firstRune) {
		return existing + " " + add
	}
	return existing + add
}

func needsSpaceBetween(prev, next rune) bool {
	if unicode.IsSpace(prev) || unicode.IsSpace(next) {
		return false
	}
	if isCJK(prev) || isCJK(next) {
		return false
	}
	switch prev {
	case '(', '[', '{', '/', '-', '"', '\'':
		return false
	}
	switch next {
	case '.', ',', ';', ':', '!', '?', '%', ')', ']', '}', '"', '\'':
		return false
	}
	return true
}
