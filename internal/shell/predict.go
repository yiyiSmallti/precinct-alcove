package shell

import (
	"strings"

	"github.com/egoist/mygo/ui"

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

// predictSuffix continues text from history, a conversation's own words
// oldest first: the newest message that starts with text and goes on gives
// what goes on. "" when none does, or what goes on is space alone.
func predictSuffix(history []string, text string) string {
	if strings.TrimSpace(text) == "" {
		return ""
	}
	for i := len(history) - 1; i >= 0; i-- {
		h := history[i]
		if len(h) > len(text) && strings.HasPrefix(h, text) && strings.TrimSpace(h[len(text):]) != "" {
			return h[len(text):]
		}
	}
	return ""
}

// predictKey is a composer's key while a prediction shows for the words in
// it: Tab puts the suffix in (the caret ends after it), Escape closes it
// until the words change. It reports whether it took k. Words that ran ahead
// of the last drawn frame ask history what they go on with, so Tab fills on
// the very keystroke it comes on, the way the 「/」 menu re-matches its list.
func predictKey(input *string, k ui.TextKey, history func() []string) bool {
	p := predictStates[input]
	if p == nil || k.Mods != 0 || history == nil {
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
	ui.Row(c).Key("predict-row").Label(tx("预测")).Gap(8).AlignItems(ui.Center).Children(func() {
		ui.Text(c, suffix).FontSize(12.5).TextColor(pal.subtle).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
		ui.Text(c, tx("Tab 填入 · Esc 关闭")).FontSize(11).TextColor(pal.subtle).Shrink(0)
	})
}

// userWords are the words the user sent into tk's session, oldest first,
// each without its files.
func userWords(tk *taskView) []string {
	if tk == nil {
		return nil
	}
	var out []string
	for _, e := range tk.session.Entries {
		if e.Kind != events.User {
			continue
		}
		text, _ := splitAttachments(e.Text)
		if strings.TrimSpace(text) != "" {
			out = append(out, text)
		}
	}
	return out
}
