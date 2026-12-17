package speech

import (
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

// fillersByLanguage are the sounds people make while thinking, never words
// with a meaning (那个, like).
var fillersByLanguage = map[string]string{
	"en": `u+m+|u+h+m*|er|e+r+m+|h+m+|m{3,}`,
	"de": `ä+h+m*|ö+h+m*|e+h+m+|h+m+|m{3,}`,
	"es": `e+h{2,}|e+h+m+|e+m+|h+m+|m{3,}`,
	"fr": `e+u+h+|h+e+u+|h+u+m+|h+m+|m{3,}`,
	"it": `e+h{2,}|e+h+m+|u+h+m+|h+m+|m{3,}`,
	"pt": `h+ã+|ã+h+|h+u+m+|h+m+|m{3,}`,
	"nl": `e+h+m*|u+h+m*|h+m+|m{3,}`,
	"ru": `э+м*|х+м+|м{3,}`,
	"ja": `え[ーえっ]*と|えー+|あのー+|うー+ん|んー+`,
	"ko": `으*음+|흠+`,
	"zh": `嗯+|呃+|[额額]+`,
	// For a language not known: English fillers that are no word elsewhere
	// ("um" is German and Portuguese, "er" German).
	"": `u+h+m*|u+m{2,}|e+r+m+|h+m+|m{3,}`,
}

var fillerRes = func() map[string]*regexp.Regexp {
	out := map[string]*regexp.Regexp{}
	for lang, list := range fillersByLanguage {
		re := regexp.MustCompile(`(?i)(?:` + list + `)`)
		// The whole sound, whichever alternative names it: "erm", not "er".
		re.Longest()
		out[lang] = re
	}
	return out
}()

var (
	// The comma or ellipsis after a filler goes with it.
	fillerPauseRe    = regexp.MustCompile(`^(\s*(?:[,，、…]|\.{3}))?\s*`)
	sentenceEndRe    = regexp.MustCompile(`^[.!?。！？]+\s*`)
	danglingCommaRe  = regexp.MustCompile(`[\s,，、]+$`)
	commaBeforeGapRe = regexp.MustCompile(`[,，、](\s*)$`)
)

// fillerLanguage is the list a text's fillers are looked up in: the language
// chosen, else the one its script gives away.
func fillerLanguage(text, lang string) string {
	if lang == "yue" {
		lang = "zh"
	}
	if fillersByLanguage[lang] != "" {
		return lang
	}
	if lang != "" && lang != "auto" {
		return ""
	}
	has := func(tables ...*unicode.RangeTable) bool {
		return strings.IndexFunc(text, func(r rune) bool { return unicode.In(r, tables...) }) >= 0
	}
	switch {
	case has(unicode.Hiragana, unicode.Katakana):
		return "ja"
	case has(unicode.Hangul):
		return "ko"
	case has(unicode.Han):
		return "zh"
	}
	return ""
}

// RemoveFillerWords drops standalone filler sounds and the pause after them.
// A filler stands alone when no word joins it and no question or call is made
// of it ("hm?"). A 嗯 goes only before a pause: by itself it means yes. Where
// the correction cue is said nothing is dropped, so AI cleanup can act on it.
func RemoveFillerWords(text, lang, cue string) string {
	lang = fillerLanguage(text, lang)
	matches := fillerRes[lang].FindAllStringIndex(text, -1)
	if len(matches) == 0 {
		return text
	}
	cues := cueRanges(text, cue)
	// Some models write everything in capitals, where "UM" is still a sound.
	caseless := text == strings.ToUpper(text)
	var out string
	cursor := 0
	capitalize := false
	keep := func(segment string) {
		if segment == "" {
			return
		}
		if capitalize {
			segment = capitalizeFirst(segment)
		}
		out += segment
		capitalize = false
	}
	for _, m := range matches {
		filler := text[m[0]:m[1]]
		if m[0] < cursor || !standsAlone(text, m[0], m[1]) ||
			!caseless && len(filler) > 1 && filler == strings.ToUpper(filler) && filler != strings.ToLower(filler) ||
			slices.ContainsFunc(cues, func(r []int) bool { return m[0] < r[1] && m[1] > r[0] }) {
			continue
		}
		rest := text[m[1]:]
		pause := fillerPauseRe.FindStringSubmatchIndex(rest)
		paused := pause[2] >= 0
		if strings.HasPrefix(filler, "嗯") && !paused {
			continue
		}
		keep(text[cursor:m[0]])
		cursor = m[1] + pause[1]
		before := strings.TrimRightFunc(out, unicode.IsSpace)
		last, _ := utf8.DecodeLastRuneInString(before)
		atStart := before == "" || strings.ContainsRune(".!?。！？", last)
		end := sentenceEndRe.FindString(text[cursor:])
		switch {
		case end != "" && atStart: // "Um." on its own goes entirely
			cursor += len(end)
		case end != "": // "we should, um." keeps its full stop
			out = danglingCommaRe.ReplaceAllString(out, "")
		case paused: // "we should, uh, ship" needs neither comma
			out = commaBeforeGapRe.ReplaceAllString(out, "$1")
		}
		first, _ := utf8.DecodeRuneInString(filler)
		capitalize = capitalize || atStart && unicode.IsUpper(first)
	}
	if cursor == 0 {
		return text
	}
	if cursor == len(text) {
		out = danglingCommaRe.ReplaceAllString(out, "")
	} else {
		keep(text[cursor:])
	}
	return strings.TrimSpace(out)
}

// standsAlone reports whether text[from:to] is joined to no word, to no name
// by a dot (um.txt), and is no question or call.
func standsAlone(text string, from, to int) bool {
	word := func(r rune) bool {
		return unicode.In(r, unicode.L, unicode.N, unicode.M) || strings.ContainsRune("_/'’-", r)
	}
	before, after := text[:from], text[to:]
	if r, n := utf8.DecodeLastRuneInString(before); n > 0 {
		if word(r) {
			return false
		}
		if r == '.' {
			if p, k := utf8.DecodeLastRuneInString(before[:len(before)-1]); k > 0 && word(p) {
				return false
			}
		}
	}
	if r, n := utf8.DecodeRuneInString(after); n > 0 {
		if word(r) {
			return false
		}
		if r == '.' {
			if p, k := utf8.DecodeRuneInString(after[1:]); k > 0 && word(p) {
				return false
			}
		}
	}
	next, _ := utf8.DecodeRuneInString(strings.TrimLeftFunc(after, unicode.IsSpace))
	return !strings.ContainsRune("?？!！", next)
}

// cueRanges is where the correction cue is said.
func cueRanges(text, cue string) [][]int {
	words := strings.Fields(cue)
	if len(words) == 0 {
		return nil
	}
	for i := range words {
		words[i] = regexp.QuoteMeta(words[i])
	}
	return regexp.MustCompile(`(?i)`+strings.Join(words, `[\s,，、]+`)).FindAllStringIndex(text, -1)
}

// capitalizeFirst capitalizes a first word that is all lowercase.
func capitalizeFirst(s string) string {
	end := strings.IndexFunc(s, func(r rune) bool { return !unicode.IsLetter(r) })
	if end < 0 {
		end = len(s)
	}
	if word := s[:end]; word == "" || word != strings.ToLower(word) {
		return s
	}
	r, n := utf8.DecodeRuneInString(s)
	return string(unicode.ToUpper(r)) + s[n:]
}
