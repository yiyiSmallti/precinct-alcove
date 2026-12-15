package shell

import (
	"strings"

	"github.com/egoist/mygo/ui"
)

// The composer is one rounded card: the words, and under them a single row
// with every control the page needs, how the message goes on the left and
// what runs it on the right. A new task, a running task, a bot's
// conversation, a plugin's and a terminal's all draw this card, so a control
// is where it was in the last one.
//
// The foot never wraps: the levels of composerFits give up detail as the card
// narrows, and the model's name ellipsizes for whatever the levels still do
// not leave. The width the levels read is the card's own, not the window's: a
// window with the right column open is a narrower card, and the foot has to
// hold there too.

const (
	composerFootH float32 = 32 // the foot's line
	composerCtlH  float32 = 28 // a control in it
	composerPadX  float32 = 12 // the card's room at its sides
)

// cardGutter is either side of the page, what the first frame's width falls
// back to before the card has a box. The card is the page's one column
// (colW, in widgets.go): the words above it, the work's blocks, the cards
// that ask something and the box itself share its two edges.
const cardGutter float32 = 32

// composerFit says what a composer's foot shows at the card's width: each
// control keeps enough of itself to be found, and its words only while there
// is room for them.
type composerFit struct {
	executor   bool    // the executor's name beside its mark; else its mark alone
	permission bool    // the run settings' summary in their chip; else their sign alone
	effort     bool    // the effort's name beside its meter
	percent    bool    // the context's share beside its ring
	modelName  float32 // the widest the model's name gets; 0 is its mark alone
	nameMax    float32 // the widest a chip's words get; 0 is their own length
	chevron    bool    // the ▾ on a chip; else the chip is its sign alone
}

// composerFits is the foot by the card's own width, widest first: all of it at
// 600, then the model's name shorter and the chips' words shorter, then the
// effort's meter without its name, and under 280 (the window at its least
// with the right column open) the model's mark alone and the chips without
// their ▾. The foot is three chips — who runs it, how it runs (one 运行设置
// chip for the tier, the mode and the folder), and the model — so each keeps
// its words down to the narrowest card a page lays out: a sign alone does not
// say which executor, which tier or which model it is. The send button, the ＋
// and the ring are at every width, so the foot is one row at the narrowest
// card there is.
var composerFits = []struct {
	from float32
	fit  composerFit
}{
	{600, composerFit{executor: true, permission: true, effort: true, percent: true, modelName: 200, chevron: true}},
	{480, composerFit{executor: true, permission: true, effort: true, percent: true, modelName: 140, nameMax: 120, chevron: true}},
	{380, composerFit{executor: true, permission: true, effort: false, percent: false, modelName: 120, nameMax: 96, chevron: true}},
	{280, composerFit{executor: true, permission: true, effort: false, percent: false, modelName: 72, nameMax: 64, chevron: true}},
	{0, composerFit{executor: true, permission: true, effort: false, percent: false, modelName: 0, nameMax: 56}},
}

// wide is how wide a chip's words may grow at this fit: def where the card
// has room for their own length, nameMax where it does not.
func (f composerFit) wide(def float32) float32 {
	if f.nameMax > 0 && f.nameMax < def {
		return f.nameMax
	}
	return def
}

// composerFitAt is what the foot shows at a card w wide.
func composerFitAt(w float32) composerFit {
	for _, l := range composerFits {
		if w >= l.from {
			return l.fit
		}
	}
	return composerFits[len(composerFits)-1].fit
}

// composerSpec is what a page hands the card: the words, the ways it sends
// them, and what stands left (how they go) and right (what runs them) of its
// foot.
type composerSpec struct {
	files       composerFiles
	input       *string
	draft       string // what the box edits: a task, the page's draft, a bot's chat
	placeholder string
	lines       int
	busy        bool
	disabled    bool
	send        func(string)
	immediate   func(string) // Cmd+Enter: sent into the turn running now (nil: none)
	stop        func()
	stopTip     string                // the stop's tooltip when it ends more than the turn
	lead        func(fit composerFit) // ＋, who runs it, what it may do
	trail       func(fit composerFit) // the model, the context
}

// Different conversations deliver files through different transports.
type composerFiles struct {
	pending func() bool
	paste   func(ui.Services) bool
}

func (sp composerSpec) canSend(text string) bool {
	return !sp.busy && !sp.disabled && (text != "" || sp.files.pending != nil && sp.files.pending())
}

// composerEditor says which editor a box gets: the draft it edits and how
// often the shell has rewritten that draft. mygo keeps an element's state by
// its key, so a key without the draft is one editor for every box in the
// window: a task's box would keep the caret, the undo history and the native
// composition of the task shown before it. A rewrite of the draft (a send
// that failed put the words back, 撤回编辑) makes a new editor, since an
// editor holds its own text and does not take it from the string again.
type composerEditor struct {
	draft string
	gen   int
}

// setDraft puts text into a box's draft and gives that draft a new editor,
// so that what the shell wrote shows at once, with the caret after it.
func setDraft(input *string, text string) {
	if input == nil {
		return
	}
	*input = text
	composerGen[input]++
	refocusInput = input
}

// composerFont is the size of the words in the box, the placeholder's too.
const composerFont float32 = 14

// composerPlaceholder is the placeholder as the box's width has room for it:
// what does not fit is cut, ending with an ellipsis rather than at half a
// character, which is what a text area's wrapping placeholder does in a
// narrow window. measure says how wide a run of it is drawn.
func composerPlaceholder(s string, w float32, measure func(string) float32) string {
	if s == "" || w <= 0 || measure == nil {
		return s
	}
	fits := func(t string) bool { return measure(t) <= w }
	if fits(s) {
		return s
	}
	// The longest head that fits with the ellipsis after it: about log2 of
	// the runes, and the box is measured only while it is too narrow.
	r := []rune(s)
	lo, hi := 1, len(r)-1
	for lo < hi {
		mid := (lo + hi + 1) / 2
		if fits(string(r[:mid]) + "…") {
			lo = mid
		} else {
			hi = mid - 1
		}
	}
	return string(r[:lo]) + "…"
}

// composerCard draws sp's input box at the reading width the conversation
// keeps, centered in the page: with the right column folded away the page is
// wide enough for a line too long to follow.
func composerCard(c *ui.Context, pal *palette, sp composerSpec) {
	t := c.Theme()
	// Keyed: a card or menu showing up above it (the 「/」 menu as "/" is
	// typed) must not take the typing away. The card keeps colW and
	// centers itself in the page, which can be wider than that.
	box := cardBox(c, pal, cardPlain).Key("message-box").Width(colW).MaxWidthPercent(100).AlignSelf(ui.Center).Padding(t.Space(3)).Gap(8).Transition(fade)
	// Typing lights the box in the accent.
	focused := box.FocusWithin()
	if focused {
		box.Border(1, t.Accent.Alpha(0.5))
	}
	castShadow(box, pal, shadowRest)
	// The foot's levels are the card's own width's, and that is the frame
	// before's: the page gives the card its width (the column's, the right
	// column's aside), so the window alone does not say how much room a
	// control has.
	cardW := composerCardW(c, box)
	fit := composerFitAt(cardW)
	box.Children(func() {
		// A text area reports no Submitted: Enter sends through OnTextKey,
		// Shift+Enter (any modifier) breaks the line, and an input method's
		// own Enter never reaches it.
		refocus := refocusInput == sp.input
		if refocus {
			// Something put text in for the user (a command from the 「/」
			// menu): typing goes on here, after it.
			composerGen[sp.input]++
			refocusInput = nil
		}
		ui.Column(c).Key(composerEditor{draft: sp.draft, gen: composerGen[sp.input]}).MinHeight(0).Children(func() {
			area := bareArea(c, sp.input, composerFont, sp.lines).
				Placeholder(composerPlaceholder(sp.placeholder, cardW-2*t.Space(3)-2, func(t string) float32 {
					w, _ := c.MeasureText(0, ui.Span{Text: t, Size: composerFont})
					return w
				})).
				Label("消息").Disabled(sp.disabled)
			if refocus {
				area.Focus()
			}
			if !sp.disabled && sp.files.paste != nil {
				services := c.Services()
				area.OnPaste(func(string) bool { return sp.files.paste(services) })
			}
			area.OnTextKey(func(k ui.TextKey) bool {
				if slashKey(sp.input, k) {
					return true
				}
				if k.Key != ui.KeyEnter {
					return false
				}
				if sp.immediate != nil && k.Mods == ui.Cmd {
					if text := strings.TrimSpace(k.Text()); sp.canSend(text) {
						k.SetText("")
						sp.immediate(text)
						return true
					}
					return false
				}
				if k.Mods != 0 {
					return false
				}
				if text := strings.TrimSpace(k.Text()); sp.canSend(text) {
					k.SetText("")
					sp.send(text)
				}
				return true
			})
		})
		// The foot's two groups: how it goes on the left, what runs it on the
		// right. One gap inside a group, the same on both sides, and the
		// room left over between them; the send keeps that gap from the ring
		// too, so the end of the row is spaced like the rest of it.
		gap := t.Space(1)
		ui.Row(c).Height(composerFootH).Gap(0).AlignItems(ui.Center).Children(func() {
			if sp.lead != nil {
				ui.Row(c).Gap(gap).AlignItems(ui.Center).Children(func() { sp.lead(fit) })
			}
			ui.Spacer(c)
			if sp.trail != nil {
				ui.Row(c).Gap(gap).AlignItems(ui.Center).Children(func() { sp.trail(fit) })
			}
			ui.Box(c).Width(gap).Height(1).Shrink(0)
			composerSend(c, pal, sp)
		})
	})
}

// composerCardW is the card's own width: the box it had the frame before or,
// on the first frame, the room a conversation's column gives it.
func composerCardW(c *ui.Context, box ui.Element) float32 {
	if w := box.LayoutBounds().W; w > 0 {
		return w
	}
	win, _ := c.Size()
	return min(colW, max(win-2*cardGutter, composerCtlH*6))
}

// composerSend is the foot's end: the stop of the turn running, tinted, and
// the send only once there are words or files to send — two grey circles side by side
// say nothing about which one runs. Enter sends; a page that can send into the
// turn running now takes Cmd+Enter for that, queued words otherwise, which
// the box's placeholder says.
func composerSend(c *ui.Context, pal *palette, sp composerSpec) {
	text := strings.TrimSpace(*sp.input)
	off := !sp.canSend(text)
	if sp.stop != nil {
		if stopButton(c, pal, sp.stopTip) {
			sp.stop()
		}
		if off {
			return
		}
	}
	if roundButton(c, pal, icSend, "发送", true, off) && !off {
		setDraft(sp.input, "")
		sp.send(text)
	}
}

// stopButton is the foot's stop while a turn runs: the send's circle in the
// accent's tint, so the one action the box has then is not a second grey
// circle beside a send that does nothing.
func stopButton(c *ui.Context, pal *palette, tip string) bool {
	if tip == "" {
		tip = "停止这一轮"
	}
	t := c.Theme()
	bg := t.Accent.Alpha(0.12)
	// design-value: 圆形按钮: 半径是边长的一半
	b := ui.Row(c).Size(32, 32).Radius(16).AlignItems(ui.Center).Justify(ui.Center).
		Label("停止").Tooltip(tip).Cursor(ui.CursorPointer).Focusable().Transition(fade)
	if b.Hovered() {
		bg = t.Accent.Alpha(0.2)
	}
	b.Background(bg).Children(func() { ui.Icon(c, icStop).Size(15, 15).TextColor(t.Accent) })
	return b.Clicked()
}

// lockedRun is the foot's who-runs-it where the user has nothing to pick: a
// bot's own conversation runs on that bot's settings, and a plugin's inbox on
// the plugin's. The mark and its words stand where a task's executor chip
// does, so the foot reads the same on every page, and the tooltip says why
// there is no picker.
func lockedRun(c *ui.Context, pal *palette, fit composerFit, words, tip string, mark func()) {
	t := c.Theme()
	ui.Row(c).Key("rt-locked").Gap(4).AlignItems(ui.Center).Shrink(0).Tooltip(tip).Children(func() {
		mark()
		if fit.executor && words != "" {
			ui.Text(c, words).FontSize(11.5).TextColor(t.TextMuted).SingleLine().Ellipsis("…").MaxWidth(fit.wide(180))
		}
	})
}

// composerChip is a control of the composer's foot: composerCtlH high, its
// words ellipsized rather than pushing the row about.
func composerChip(c *ui.Context, pal *palette, key any, label string, on bool) ui.Element {
	t := c.Theme()
	e := ui.Row(c).Key(key).Height(composerCtlH).Padding(0, t.Space(1.5)).Gap(4).AlignItems(ui.Center).
		Radius(radL).Cursor(ui.CursorPointer).Focusable().Label(label).Transition(fade).MinWidth(0)
	switch {
	case on:
		e.Background(t.Accent.Alpha(0.12))
	case e.Hovered():
		e.Background(pal.hover)
	}
	return e
}

// composerIconButton is a control of the foot with no words: the ＋, a mark
// alone, a button the levels cut down to its sign.
func composerIconButton(c *ui.Context, pal *palette, ic *ui.SVG, label string, size float32) ui.Element {
	t := c.Theme()
	e := ui.Row(c).Size(size, size).Shrink(0).AlignItems(ui.Center).Justify(ui.Center).Radius(radL).
		Cursor(ui.CursorPointer).Focusable().Label(label).Tooltip(label).Transition(fade)
	if e.Hovered() {
		e.Background(pal.hover)
	}
	e.Children(func() { ui.Icon(c, ic).Size(16, 16).TextColor(t.TextMuted) })
	return e
}

// composerSquare is the ＋ of the foot, or another icon the page puts there:
// one size, one place, whatever the page.
func composerSquare(c *ui.Context, pal *palette, ic *ui.SVG, label string) ui.Element {
	e := composerIconButton(c, pal, ic, label, composerCtlH)
	return e
}
