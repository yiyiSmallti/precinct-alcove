package shell

import (
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
)

// The composer is one rounded card: the words, and under them the controls
// the page needs, how the message goes on the left and
// what runs it on the right. A new task, a running task, a bot's
// conversation, a plugin's and a terminal's all draw this card, so a control
// is where it was in the last one.
//
// A narrow page's card with a stop splits the controls into two rows; the
// compact card (看板's detail) never does. Each row gives up detail as the card
// narrows, and the model's name ellipsizes for whatever the levels still do
// not leave; in a narrow compact card it goes, leaving the model's mark. The width the levels read is the card's own, not the window's: a
// window with the right column open is a narrower card, and the foot has to
// hold there too.

const (
	composerFootH float32 = 32 // the foot's line
	composerCtlH  float32 = 28 // a control in it
	composerSendH float32 = 32 // the send, and the stop beside it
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
	directory  float32 // space for the new task’s directory name, cut short with … but never gone
	permission bool    // the run settings' summary in their chip; else their sign alone
	effort     bool    // the effort's name in the model's chip
	percent    bool    // the context's share beside its ring
	modelName  float32 // the widest the model's name gets; 0 is its mark alone
	nameMax    float32 // the widest a chip's words get; 0 is their own length
	chevron    bool    // the ▾ on a chip; else the chip is its sign alone
}

// composerFits is the foot by the card's own width, widest first: all of it at
// 600, then the model's name shorter and the chips' words shorter, then the
// model's chip without the effort's name, and under 380 the words go: a chip cut to
// 「工作区…」 names nothing, so it collapses to its mark alone, and its
// tooltip still says the words (a sign alone does not say which executor or
// tier either — the mark and its tooltip carry it). The send button, the ＋
// and the ring are at every width, so the foot is one row at the narrowest
// card there is.
var composerFits = []struct {
	from float32
	fit  composerFit
}{
	{600, composerFit{executor: true, permission: true, effort: true, percent: true, modelName: 200, chevron: true}},
	{480, composerFit{executor: true, permission: true, effort: true, percent: true, modelName: 140, nameMax: 120, chevron: true}},
	{380, composerFit{executor: true, permission: true, effort: false, percent: false, modelName: 120, nameMax: 96, chevron: true}},
	{280, composerFit{executor: true, permission: false, effort: false, percent: false, modelName: 72, nameMax: 64, chevron: true}},
	{0, composerFit{executor: false, permission: false, effort: false, percent: false, modelName: 0}},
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
	editor      editorHook
	files       composerFiles
	input       *string
	draft       string // what the box edits: a task, the page's draft, a bot's chat
	placeholder string
	lines       int
	busy        bool
	disabled    bool
	send        func(string)
	suggest     string          // what the user may say next, offered in the empty box (Tab takes it)
	history     func() []string // the page's own past words, for the prediction's line; nil: none
	immediate   func(string)    // Cmd+Enter: the way send does not take while a turn runs, in it or after it (nil: none)
	stop        func()
	stopTip     string                // the stop's tooltip when it ends more than the turn
	stopQuiet   bool                  // the turn waits on a card above: no stop in the box
	head        *composerHead         // the mode the task runs in, as a bar over the words (nil: none)
	lead        func(fit composerFit) // ＋, who runs it, what it may do
	trail       func(fit composerFit) // the model, the context
	// compact is the card where a page has a narrow column for it (the
	// board's detail): the same parts in the same order, without the room
	// and the shadow a page's own box has.
	compact bool
	newTask bool // the foot has a directory picker after run settings
	// fly is a box that goes from one page to the next as one box
	// (composerMatch): the new task's, and its task's while the first
	// message is on its way.
	fly bool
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

// composerMatch is the identity the new task's box shares with its task's:
// the first message of a new task takes the box from the middle of the
// page, where the new task asked for it, to the foot of the task's page, as
// the one box moving there rather than one going and another coming.
type composerMatch struct{}

// composerMove eases the box's colors as fade does, and moves it from where
// the page before had it (composerMatch).
var composerMove = ui.ElementTransition{Duration: fade.Duration + 100*time.Millisecond, Colors: true, Match: composerMatch{}}

// composerCard draws sp's input box at the reading width the conversation
// keeps, centered in the page: with the right column folded away the page is
// wide enough for a line too long to follow.
func composerCard(c *ui.Context, pal *palette, sp composerSpec) {
	t := c.Theme()
	voice := composerVoice(pal, &sp)
	hint := sp.placeholder
	if sp.suggest != "" {
		hint = sp.suggest + "　Tab ⇥"
	}
	// Keyed: a card or menu showing up above it (the 「/」 menu as "/" is
	// typed) must not take the typing away. The card keeps colW and
	// centers itself in the page, which can be wider than that.
	move := fade
	if sp.fly {
		move = composerMove
	}
	box := cardBox(c, pal, cardPlain).Key("message-box").Width(pal.chatW()).MaxWidthPercent(100).AlignSelf(ui.Center).Padding(t.Space(3)).Gap(8).Transition(move)
	if sp.compact {
		box.Padding(t.Space(2))
	}
	// Typing lights the box in the accent.
	focused := box.FocusWithin()
	if focused {
		box.Border(1, t.Accent.Alpha(0.5))
	}
	if !sp.compact {
		castShadow(box, pal, shadowRest)
	}
	// The foot's levels are the card's own width's, and that is the frame
	// before's: the page gives the card its width (the column's, the right
	// column's aside), so the window alone does not say how much room a
	// control has.
	cardW := composerCardW(c, pal, box)
	// A board preview is narrower than its host window even on its first
	// frame.
	if sp.compact {
		cardW = min(cardW, 376)
	}
	wordsW := cardW - 2*t.Space(3) - 2
	cardW -= voice.room()
	fit := composerFitAt(cardW)
	if sp.newTask {
		// Reserve room for both menus and the send button. The directory
		// name shrinks first, then the effort goes, before controls
		// collide; the name keeps a few characters and its …, for a bare
		// mark does not say where the task will run.
		fit.directory = 48
		if cardW >= 640 {
			fit.directory = max(48, min(124, cardW-592))
		}
		fit.effort = cardW >= 560
		fit.permission = cardW >= 450
		fit.executor = cardW >= 320
	}
	// A compact card keeps its foot one row however narrow: who runs it,
	// what it may do and the model go to their marks, the model's name
	// hidden rather than cut to half of itself; its tooltip still says it.
	if sp.compact && cardW < 480 {
		// Under 340 the chips' ⌄ go too: the marks still open their menus.
		fit = composerFit{chevron: cardW >= 340}
	}
	stack := sp.lead != nil && sp.trail != nil && !sp.compact && cardW < 540 && sp.stop != nil
	if stack {
		fit.permission = true
		fit.nameMax = min(110, max(64, (cardW-160)/2))
		fit.modelName = min(130, max(48, cardW-206))
		fit.effort, fit.percent = false, false
		fit.chevron = cardW >= 320
	}
	box.Children(func() {
		if sp.head != nil {
			composerHeadBar(c, pal, *sp.head)
		}
		voice.strip(c, pal)
		// The prediction's line above the words, when the page has words of
		// its own to go on with.
		if sp.disabled {
			dropPredict(sp.input)
		} else if sp.history != nil {
			predictRow(c, pal, sp.input, sp.history)
		}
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
		// A box that cannot send (its executor is gone) reads as off at a
		// glance: the words and the foot fade, not only the send.
		dim := func(e ui.Element) ui.Element {
			if sp.disabled {
				e.Opacity(0.5)
			}
			return e
		}
		dim(ui.Column(c).Key(composerEditor{draft: sp.draft, gen: composerGen[sp.input]}).MinHeight(0)).Children(func() {
			area := bareArea(c, sp.input, composerFont, sp.lines).
				Placeholder(composerPlaceholder(hint, wordsW, func(t string) float32 {
					w, _ := c.MeasureText(0, ui.Span{Text: t, Size: composerFont})
					return w
				})).
				Label(tx("消息")).Disabled(sp.disabled)
			if refocus || focusInput == sp.input {
				area.Focus()
				focusInput = nil
			}
			voice.area(area)
			if pal.chat.markdown {
				area.TextRanges(markdownRanges(pal, t.Accent, *sp.input)...)
			}
			if !sp.disabled && sp.files.paste != nil {
				services := c.Services()
				area.OnPaste(func(string) bool { return sp.files.paste(services) })
			}
			var extra func(ui.TextKey) bool
			if sp.editor != nil && !sp.disabled {
				extra = sp.editor(c, pal, area, sp.input)
			}
			area.OnTextKey(func(k ui.TextKey) bool {
				if extra != nil && extra(k) {
					return true
				}
				if slashKey(sp.input, k) {
					return true
				}
				if voice.takesKey(k) {
					return true
				}
				if predictKey(sp.input, k, sp.history) {
					return true
				}
				if k.Key == ui.KeyEscape && k.Mods == 0 && k.Text() == "" && sp.stop != nil && !sp.stopQuiet {
					sp.stop()
					return true
				}
				if k.Key == ui.KeyTab && k.Mods == 0 && k.Text() == "" && sp.suggest != "" {
					k.SetText(sp.suggest)
					return true
				}
				if k.Key != ui.KeyEnter {
					return false
				}
				sends, now := ui.Modifiers(0), ui.Cmd
				if pal.chat.modEnter {
					sends, now = ui.Cmd, ui.Cmd|ui.Shift
				}
				text := strings.TrimSpace(k.Text())
				switch {
				case k.Mods == sends:
					if sp.canSend(text) {
						k.SetText("")
						sp.send(text)
					}
					return true
				case k.Mods == now && sp.immediate != nil && sp.canSend(text):
					k.SetText("")
					sp.immediate(text)
					return true
				}
				return false
			})
		})
		// The foot's two groups: how it goes on the left, what runs it on the
		// right. One gap inside a group, the same on both sides, and the
		// room left over between them; the send keeps that gap from the ring
		// too, so the end of the row is spaced like the rest of it.
		//
		// Pressing a control of the foot leaves the keyboard in the box: the
		// menu it opens gives it back there as it closes.
		gap := t.Space(1)
		if stack {
			dim(ui.Row(c).KeepFocus().Height(composerFootH).Gap(gap).AlignItems(ui.Center)).Children(func() { sp.lead(fit) })
		}
		// Keyed: a bar showing up over the words must not take the press
		// from a button held in the foot.
		dim(ui.Row(c).Key("composer-foot").KeepFocus().Height(composerFootH).Gap(0).AlignItems(ui.Center)).Children(func() {
			if sp.lead != nil && !stack {
				ui.Row(c).Gap(gap).AlignItems(ui.Center).Shrink(1).MinWidth(0).Children(func() { sp.lead(fit) })
			}
			// The groups never touch: with wide type the folder's name, the
			// one part that gives, is cut shorter instead.
			ui.Box(c).Width(gap).Height(1).Shrink(0)
			ui.Spacer(c)
			if sp.trail != nil {
				ui.Row(c).Gap(gap).AlignItems(ui.Center).Children(func() { sp.trail(fit) })
			}
			ui.Box(c).Width(gap).Height(1).Shrink(0)
			if voice != nil {
				voice.button(c, pal)
				ui.Box(c).Width(gap).Height(1).Shrink(0)
			}
			composerSend(c, pal, sp)
		})
	})
}

// composerCardW is the card's own width: the box it had the frame before or,
// on the first frame, the room a conversation's column gives it.
func composerCardW(c *ui.Context, pal *palette, box ui.Element) float32 {
	if w := box.LayoutBounds().W; w > 0 {
		return w
	}
	win, _ := c.Size()
	return min(pal.chatW(), max(win-2*cardGutter, composerCtlH*6))
}

// composerSend is the foot's end: the stop of the turn running, tinted, and
// the send only once there are words or files to send — two grey buttons side by side
// say nothing about which one runs. Enter sends; a page that can send into the
// turn running now takes Cmd+Enter for that, queued words otherwise, which
// the box's placeholder says.
func composerSend(c *ui.Context, pal *palette, sp composerSpec) {
	text := strings.TrimSpace(*sp.input)
	off := !sp.canSend(text)
	// While the turn waits on a card above, nothing runs: the box shows no
	// stop, which would read as work going on, but its send, for words that
	// go after the turn (the card answers; 停止任务 is in the task's menu).
	if sp.stop != nil && !sp.stopQuiet {
		if stopButton(c, pal, sp.stopTip) {
			sp.stop()
		}
		if off {
			return
		}
	}
	if sendButton(c, pal, off) {
		setDraft(sp.input, "")
		sp.send(text)
	}
}

// sendButton is the foot's send: the main button's fill round its arrow.
// Off, with nothing to send, it is the disabled button's flat wash with the
// arrow in the faint ink, and takes neither the pointer nor the focus.
func sendButton(c *ui.Context, pal *palette, off bool) bool {
	f := accentFill(c.Theme())
	b := ui.Row(c).Size(composerSendH, composerSendH).Radius(radL).AlignItems(ui.Center).Justify(ui.Center).Shrink(0).
		Label(tx("发送")).Tooltip(tx("发送")).Transition(fade)
	bg, ink := f.bg, f.fg
	if off {
		bg, ink = pal.btn, pal.subtle
	} else {
		b.Cursor(ui.CursorPointer).Focusable()
		switch {
		case b.Pressed():
			bg = f.press
			b.Scale(0.98, 0.98)
		case b.Hovered():
			bg = f.hover
		}
	}
	b.Background(bg).Children(func() { ui.Icon(c, icSend).Size(16, 16).TextColor(ink) })
	return !off && b.Clicked()
}

// stopButton is the foot's stop while a turn runs: a neutral button, the
// pressed button's ground under an edge, with the square of a stop in the
// words' ink. It is the one filled thing in the foot, so it reads as the
// way to end the turn and not as a send that is off, without the glare of a
// black one on paper or a white one in the dark.
func stopButton(c *ui.Context, pal *palette, tip string) bool {
	if tip == "" {
		tip = tx("停止这一轮（Esc）")
	}
	t := c.Theme()
	bg, ink := pal.btnPress, t.Text
	b := ui.Row(c).Size(composerSendH, composerSendH).Radius(radL).AlignItems(ui.Center).Justify(ui.Center).Border(1, pal.edge).
		Label(tx("停止")).Tooltip(tip).Cursor(ui.CursorPointer).Focusable().Transition(fade)
	if b.Hovered() {
		bg, ink = pal.btnPress.Over(pal.btnHover), t.Text
	}
	b.Background(bg).Children(func() { ui.Icon(c, icStop).Size(12, 12).TextColor(ink) })
	return b.Clicked()
}

// composerHead is the bar over a composer's words while the task runs in a
// mode of its own (目标模式, 循环模式, 计划模式): the mode, how far it is, what
// comes next, and the one way out of it. Every mode draws the same bar.
type composerHead struct {
	icon   *ui.SVG
	mode   string   // 目标模式
	parts  []string // 第 2/5 轮, 下一轮 15:20: what the mode is at, in order
	note   string   // what sending now does to it, said while it holds
	tip    string   // the words the mode runs on
	extras func()   // the mode's own settings while it is being chosen
	action string   // 停止自动执行, 退出模式
	onAct  func()
	close  bool // the action is the bar's ×, not a word
}

// composerHeadBar draws h at the top of the card, inside its edge: one line
// on the accent's faintest ground, the parts joined by one separator.
func composerHeadBar(c *ui.Context, pal *palette, h composerHead) {
	t := c.Theme()
	ui.Row(c).Key("composer-head").Height(composerCtlH).Padding(0, 4, 0, 8).Gap(8).AlignItems(ui.Center).
		Radius(radL).Background(t.Accent.Alpha(0.07)).Tooltip(h.tip).Children(func() {
		ui.Icon(c, h.icon).Size(14, 14).TextColor(t.Accent).Shrink(0)
		ui.Text(c, h.mode).FontSize(12).FontWeight(600).TextColor(t.Accent).SingleLine().Ellipsis("…").MinWidth(0)
		for _, p := range h.parts {
			ui.Text(c, "·").FontSize(12).TextColor(pal.subtle).Shrink(0)
			ui.Text(c, p).FontSize(12).FontFeatures("tnum").TextColor(t.Text).SingleLine().Shrink(0)
		}
		if h.extras != nil {
			h.extras()
		}
		ui.Spacer(c)
		if h.note != "" {
			ui.Text(c, h.note).FontSize(12).TextColor(t.TextMuted).SingleLine().Ellipsis("…").MinWidth(0).Shrink(1)
		}
		if h.onAct == nil {
			return
		}
		if h.close {
			if composerIconButton(c, pal, icClose, h.action, 24).Clicked() {
				h.onAct()
			}
			return
		}
		if smallButton(c, btnSecondary, h.action).Shrink(0).Clicked() {
			h.onAct()
		}
	})
}

// lockedRun is the foot's who-runs-it where the user has nothing to pick: a
// bot whose settings are kept elsewhere, and a plugin's inbox, which runs on
// the plugin's. It is a task's executor chip — the mark and the name, in the
// same place right after the ＋ — without the ⌄, since there is no menu; the
// tooltip says why.
func lockedRun(c *ui.Context, pal *palette, fit composerFit, name, tip string, mark func()) {
	t := c.Theme()
	ui.Row(c).Key("rt-locked").Height(composerCtlH).Padding(0, t.Space(1.5)).Gap(4).AlignItems(ui.Center).Shrink(0).Tooltip(tip).Children(func() {
		mark()
		if fit.executor && name != "" {
			ui.Text(c, name).FontSize(12).FontWeight(600).TextColor(t.Text).SingleLine().Ellipsis("…").MaxWidth(fit.wide(180))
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
