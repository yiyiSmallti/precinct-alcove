package shell

import (
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/agents"
	"github.com/yiyiSmallti/precinct-alcove/internal/runtime/events"
)

// The box's prediction: what the user's own past words in this conversation
// go on with, drawn as one dim line above the words; Tab puts it in. Local
// only: no model is asked, nothing leaves the window, and nothing is sent by
// itself.
//
// Ways it can go wrong, and what guards against each:
//   - Tab lands on a key another part of the box wanted: an editor hook, the
//     「/」 menu's slashKey and voice.takesKey run ahead of predictKey in
//     every composer, so a key they take never comes here; the box's own
//     next-message hint (suggest) asks for an empty box, where no
//     prediction shows, and none is drawn while a command is being typed
//     (predictRow);
//   - a suffix drawn for words no longer in the box fills into words the
//     user did not type: the drawn suffix only takes Tab on the very words
//     it was drawn for, and words that ran ahead of the frame ask history
//     again, the way the 「/」 menu re-matches its list (predictKey);
//   - Enter fills instead of sending: only Tab fills, and Enter goes the way
//     it went;
//   - Esc meant for a panel above: the line takes Esc only while it shows,
//     and words other than the ones it was closed on clear the closing, so
//     coming back to them shows it again (predictRow).
type predictState struct {
	text      string // the words the suffix was shown for
	suffix    string // what Tab puts in after them
	dismissed string // the words Esc closed it on; other words showing clears it
}

// predictStates are the composers' predictions as last drawn, by composer
// (UI thread: frames and OnTextKey both run there).
var predictStates = map[*string]*predictState{}

// dropPredict forgets input's prediction: none shows now.
func dropPredict(input *string) { delete(predictStates, input) }

// Prefer a whole-message prefix, newest first. Preserve exactly what
// the user typed, even if the casing of a product name differs.
func predictSuffix(history []string, text string) string {
	text = strings.TrimLeftFunc(text, unicode.IsSpace)
	if text == "" || slashTyped(text) {
		return ""
	}
	for i := len(history) - 1; i >= 0; i-- {
		h := strings.TrimLeftFunc(history[i], unicode.IsSpace)
		if len(h) > len(text) && strings.EqualFold(h[:len(text)], text) && strings.TrimSpace(h[len(text):]) != "" {
			return h[len(text):]
		}
	}
	return predictPhrase(history, text)
}

// Match the end of a differently worded prompt. Look up the last four
// letters first, then extend backwards to prefer longer matches. Only
// offer the rest of this clause, never a whole unrelated paragraph.
func predictPhrase(history []string, text string) string {
	const minPhrase = 4
	start := len(text)
	for range minPhrase {
		r, n := utf8.DecodeLastRuneInString(text[:start])
		if !unicode.IsLetter(r) && !unicode.IsDigit(r) {
			return ""
		}
		start -= n
	}
	anchor := text[start:]
	best, suffix := 0, ""
	for i := len(history) - 1; i >= 0; i-- {
		h := history[i]
		if strings.HasPrefix(h, "/") || len(h) > 8192 {
			continue
		}
		for end := len(h); end >= len(anchor); {
			at := strings.LastIndex(h[:end], anchor)
			if at < 0 {
				break
			}
			end = at
			matched := minPhrase
			for left, right := start, at; left > 0 && right > 0 && matched < 40; matched++ {
				r, n := utf8.DecodeLastRuneInString(text[:left])
				if r == '\n' || right < n || h[right-n:right] != text[left-n:left] {
					break
				}
				left -= n
				right -= n
			}
			if matched <= best {
				continue
			}
			rest := h[at+len(anchor):]
			const maxSuffix = 80
			// Keep the scan bounded even when a long paste repeats the anchor.
			window := rest[:min(len(rest), maxSuffix*utf8.UTFMax+1)]
			if j := strings.IndexAny(window, "，。！？；、,!?;\r\n"); j >= 0 {
				rest = rest[:j]
			} else if len(window) < len(rest) {
				continue
			}
			rest = strings.TrimRightFunc(rest, unicode.IsSpace)
			if rest == "" || utf8.RuneCountInString(rest) > maxSuffix {
				continue
			}
			best, suffix = matched, rest
		}
	}
	return suffix
}

// predictKey is a composer's key while a prediction shows for the words in
// it: Tab puts the suffix in (the caret ends after it), Escape closes it
// until the words change. It reports whether it took k. Words that ran ahead
// of the last drawn frame ask history what they go on with, so Tab fills on
// the very keystroke it comes on, the way the 「/」 menu re-matches its list.
func predictKey(input *string, k ui.TextKey, history func() []string) bool {
	p := predictStates[input]
	if p == nil || k.Mods != 0 || history == nil || (k.Key != ui.KeyTab && k.Key != ui.KeyEscape) {
		return false
	}
	text := k.Text()
	if p.dismissed == text || slashTyped(text) {
		return false
	}
	suffix := p.suffix
	if text != p.text {
		suffix = predictSuffix(history(), text)
	}
	switch k.Key {
	case ui.KeyTab:
		if suffix == "" {
			return false
		}
		k.SetText(text + suffix)
		// The editor made anew puts the caret after the words.
		refocusInput = input
		return true
	case ui.KeyEscape:
		// The drawn line takes Esc; a suffix asked anew has none to close.
		if text != p.text {
			return false
		}
		p.dismissed = text
		return true
	}
	return false
}

// predictRow draws a composer's prediction: one dim line above the words,
// what Tab would put in. history is asked only while the box holds words of
// its own.
func predictRow(c *ui.Context, pal *palette, input *string, history func() []string) {
	if input == nil || history == nil {
		return
	}
	text := *input
	suffix := ""
	if strings.TrimSpace(text) != "" && !slashTyped(text) {
		suffix = predictSuffix(history(), text)
	}
	p := predictStates[input]
	if suffix == "" {
		if p != nil {
			dropPredict(input)
		}
		return
	}
	if p == nil {
		p = &predictState{}
		predictStates[input] = p
	}
	p.text, p.suffix = text, suffix
	if p.dismissed == text {
		return
	}
	// Other words showing clear the closing, the 「/」 menu's way: Esc
	// closed the line for the words it was closed on, not for good.
	p.dismissed = ""
	row := ui.Row(c).Key("predict-row").Label(tx("预测")).Cursor(ui.CursorPointer).Gap(8).AlignItems(ui.Center)
	row.Children(func() {
		ui.Text(c, tx("预测")).FontSize(11.5).TextColor(c.Theme().Accent).Shrink(0)
		ui.Text(c, suffix).FontSize(12.5).TextColor(c.Theme().TextMuted).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
		ui.Text(c, tx("Tab 填入 · Esc 关闭")).FontSize(11).TextColor(pal.subtle).Shrink(0)
	})
	if row.Clicked() && *input == text {
		setDraft(input, text+suffix)
		dropPredict(input)
	}
}

// userWords are the words the user sent into tk's session, oldest first,
// each without its files.
func userWords(tk *taskView) []string {
	if tk == nil || tk.session == nil {
		return nil
	}
	var out []string
	for _, e := range tk.session.Entries {
		if e.Kind != events.User || e.From != "" || e.WorkRound > 1 || planConfirm(e) {
			continue
		}
		if _, ok := dispatchFor(tk, e); ok {
			continue
		}
		text, _ := splitAttachments(agents.StripRebuild(e.Text))
		if tk.isACP() {
			text, _, _ = strings.Cut(text, "\n附件 · ")
		}
		if strings.TrimSpace(text) != "" {
			out = append(out, text)
		}
	}
	return out
}
