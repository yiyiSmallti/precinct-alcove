package shell

import (
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"

	alrt "github.com/yiyiSmallti/precinct-alcove/internal/runtime"
	"github.com/yiyiSmallti/precinct-alcove/internal/runtime/events"
)

// Slips are what a task waits on the user for, pinned over the composer:
// an approval of a step past the workspace's bounds, and the agent's
// questions.

// approvalCard asks the user to allow a step past the workspace's bounds,
// or to refuse it: what it is about to do, why, and the command itself, two
// lines of it until the user asks for all of it. It stands at the top of
// the composer's place, over the queue, and does not move with the
// conversation; once answered it leaves, and the conversation keeps a line
// of what was chosen.
func (s *Shell) approvalCard(c *ui.Context, pal *palette, v *wsView, a *approval) {
	s.approvalCardIn(c, pal, v, a, true, nil)
}

// approvalCardPlain is the same card, still the same card: on 待处理 the
// preview frames it inside the page's own card, with the line for an answer
// of the user's own inside it, where it belongs.
func (s *Shell) approvalCardPlain(c *ui.Context, pal *palette, v *wsView, a *approval, foot func(*ui.Context, *palette)) {
	s.approvalCardIn(c, pal, v, a, true, foot)
}

// approvalCardBody is the card without its own title, for a page that
// already names the thing above it: the step it asks about is said once.
func (s *Shell) approvalCardBody(c *ui.Context, pal *palette, v *wsView, a *approval, foot func(*ui.Context, *palette)) {
	s.approvalCardIn(c, pal, v, a, false, foot)
}

func (s *Shell) approvalCardIn(c *ui.Context, pal *palette, v *wsView, a *approval, titled bool, foot func(*ui.Context, *palette)) {
	if a.term != nil {
		s.terminalApprovalCard(c, pal, v, a, titled, foot)
		return
	}
	t := c.Theme()
	reason := a.req.DisplayReason.Text(s.Lang)
	if reason == "" {
		reason = a.req.Reason
	}
	tk, _, _ := v.owner(a.req.SessionID)
	var call *events.Entry
	if tk != nil {
		call = tk.session.Call(a.req.CallID)
	}
	ink := pal.waiting
	var cmd, what string
	if call != nil {
		cmd = firstString(call.Args, "command", "cmd")
		if cmd == "" {
			what = toolSummary(call.Args)
		}
	}
	title := approvalTitle(a.req.ToolName, reason)
	// Paper with a hairline edge, wherever the card stands. The slip's metal
	// edge carried a streak of the accent color round its rim, and on a card
	// this wide that read as a blue halo over its top and bottom halves.
	card := func(body func()) {
		cardBox(c, pal, cardPlain).Key("ask:"+a.req.RequestID).Gap(8).Padding(12, 16).Children(body)
	}
	card(func() {
		details := func() {
			s.agentSource(c, pal, v, a.req.SessionID)
			ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
				slipMark(c, ink.Alpha(0.16), func() { ui.Icon(c, stepIcon(a.req.ToolName)).Size(13, 13).TextColor(ink.Mix(t.Text, 0.25)) })
				if titled {
					ui.Text(c, title).FontSize(13.5).Bold().SingleLine().Ellipsis("…").Shrink(1).MinWidth(0)
				}
			})
			if reason != "" {
				ui.Text(c, reason).FontSize(13).TextColor(t.TextMuted).SingleLine().Ellipsis("…").Tooltip(reason)
			}
			long := false
			switch {
			case cmd != "":
				long = approvalLong(c, pal, cmd, approvalCommand(c, pal, cmd, a.expanded))
			case what != "":
				codeBoxPreview(c, pal, what, true)
			}
			if long {
				label := "完整命令"
				if a.expanded {
					label = "收起命令"
				}
				if smallButton(c, btnGhost, label).Key("cmd-toggle").Clicked() {
					a.expanded = !a.expanded
				}
			}
		}
		// An expanded body scrolls in a bounded box, so 允许/拒绝 stay in the
		// window and clickable however long the command is.
		if a.expanded {
			approvalScrollBody(c, details)
		} else {
			details()
		}
		ui.Row(c).Gap(8).Padding(2, 0, 0).AlignItems(ui.Center).Children(func() {
			if button(c, btnPrimary, "允许").Tooltip(s.keyTip(a, "允许")).Clicked() {
				s.decide(v, tk, a, "允许", cmd, what)
				answer(a, alrt.AllowedOnce)
			}
			// 拒绝 is the quiet one: one main action on a card, and going
			// back is not the end of anything.
			if button(c, btnSecondary, "拒绝").Clicked() {
				s.decide(v, tk, a, "拒绝", cmd, what)
				answer(a, alrt.Rejected)
			}
			s.slipKeyHint(c, pal, a, "允许")
		})
		if foot != nil {
			foot(c, pal)
		}
	})
}

// approvalTitle is what an approval is about in one sentence: the kind of
// step it is, and that it goes past the workspace when its reason says so.
func approvalTitle(tool, reason string) string {
	verb := toolVerb(tool)
	if strings.Contains(reason, "工作区外") {
		return "要在工作区外" + verb
	}
	return "要" + verb
}

const approvalExpandedMaxH = 260

// approvalScrollBody bounds an expanded approval card's details so its
// action buttons stay pinned and clickable.
func approvalScrollBody(c *ui.Context, body func()) {
	ui.Column(c).MaxHeight(approvalExpandedMaxH).Children(func() {
		ui.Scroll(c).Children(func() {
			ui.Column(c).Gap(8).Children(body)
		})
	})
}

// approvalLong reports whether a command needs the whole-command toggle: more
// than the box's two lines, measured in the room the box itself gives the
// text, in the font it draws it: a Chinese character counts its width, and a
// line of the command that wraps by itself counts the lines it takes.
func approvalLong(c *ui.Context, pal *palette, cmd string, txt ui.Element) bool {
	if strings.TrimSpace(cmd) == "" {
		return false
	}
	lines := strings.Split(strings.TrimRight(cmd, "\n"), "\n")
	if len(lines) > 2 {
		return true
	}
	usable := txt.LayoutBounds().W
	if usable <= 0 {
		// The first frame, before the box is laid out: the conversation's
		// column on a window this wide, less the sidebar, the side panel and
		// the padding the card and the box take.
		w, _ := c.Size()
		usable = max(160, min(660, w-2*gutter-sideW-sidePanelW-2*32-2*16-2*12-24))
	}
	n := 0
	for _, line := range lines {
		fw, _ := c.MeasureText(0, ui.Span{Text: line, Font: pal.mono, Size: 12})
		n += max(1, int(math.Ceil(float64(fw/usable))))
		if n > 2 {
			return true
		}
	}
	return n > 2
}

// approvalCommand is the command an approval runs: two lines of it, until
// the user asks for all of it. It returns the text, whose width from the last
// frame is the room the command had.
func approvalCommand(c *ui.Context, pal *palette, cmd string, expanded bool) ui.Element {
	var txt ui.Element
	box := ui.Column(c).Padding(8, 12, 8).Radius(radL).Background(pal.term)
	if pal.termEdge.A > 0 {
		box.Border(1, pal.termEdge)
	}
	box.Children(func() {
		ui.Row(c).Gap(8).AlignItems(ui.Start).Children(func() {
			ui.Text(c, "$").FontSize(12).Font(pal.mono).TextColor(pal.termText.Alpha(0.45))
			txt = ui.Text(c, cmd).FontSize(12).Font(pal.mono).LineHeight(1.45).TextColor(pal.termText).Selectable().Grow(1).MinWidth(0)
			if !expanded {
				txt.MaxLines(2).Ellipsis("…")
			}
		})
	})
	return txt
}

// decide records what the user chose on a slip: the line the conversation
// keeps of it, and the reason the task's line in the sidebar changes from
// 等你 to 在跑 as the answer lands.
func (s *Shell) decide(v *wsView, tk *taskView, a *approval, choice, cmd, what string) {
	if tk == nil {
		return
	}
	doing := strings.TrimSpace(cmd)
	if doing == "" {
		doing = strings.TrimSpace(what)
	}
	if doing == "" {
		doing = toolVerb(a.req.ToolName)
	}
	tk.decidedN++
	tk.decided = append(tk.decided, decision{turn: decisionTurn(tk, a.req.CallID), text: "你选了" + choice + "：" + clip(oneLine(doing), 80), n: tk.decidedN})
}

// decision is one answer the user gave on an approval, the turn it belongs
// to (the message that started it) and its place among the task's answers:
// two answers of one turn may read the same.
type decision struct {
	turn, text string
	n          int
}

// decisionTurn is the turn an approval's call was made in: the key of the
// user message that started it, even when another message came in before
// the answer. The call is found by the runtime's call id, which names it in
// the session's own map: an entry's key is never a call id.
func decisionTurn(tk *taskView, callID string) string {
	es := tk.session.Entries
	if call := tk.session.Call(callID); call != nil {
		for i := len(es) - 1; i >= 0; i-- {
			if es[i] != call {
				continue
			}
			for j := i; j >= 0; j-- {
				if es[j].Kind == events.User {
					return es[j].Key
				}
			}
			break
		}
	}
	return lastTurnKey(es)
}

// codeBoxPreview shows the first few lines of code or text in compact mode.
func codeBoxPreview(c *ui.Context, pal *palette, text string, mono bool) {
	ui.Column(c).Padding(8, 12).Radius(8).Background(pal.code).Border(1, pal.edge).Children(func() {
		txt := ui.Text(c, text).FontSize(12).LineHeight(1.45).MaxLines(3).Ellipsis("…").Selectable()
		if mono {
			txt.Font(pal.mono)
		}
	})
}

// firstString is the first of keys that is a non-empty string field of
// the JSON object raw, or "".
func firstString(raw string, keys ...string) string {
	for _, k := range keys {
		if v := jsonString(raw, k); strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}

// answer gives an approval its outcome, once. The slip leaves at once
// (answered); the request itself goes when the runtime takes the answer.
func answer(a *approval, outcome string) {
	select {
	case a.answer <- outcome:
		a.answered = true
	default: // already answered
	}
}

// questionCard is the agent's questions on a slip: each with its options
// (one to pick, or several to tick) and a line for an answer of the user's
// own, which stands in for a single pick; 提交 sends them all.
func (s *Shell) questionCard(c *ui.Context, pal *palette, v *wsView, q *question) {
	s.questionCardIn(c, pal, v, q, false, nil)
}

// questionCardPlain is questionCard without the slip's metal edge, for the
// preview on 待处理.
func (s *Shell) questionCardPlain(c *ui.Context, pal *palette, v *wsView, q *question, foot func(*ui.Context, *palette)) {
	s.questionCardIn(c, pal, v, q, true, foot)
}

func (s *Shell) questionCardIn(c *ui.Context, pal *palette, v *wsView, q *question, plain bool, foot func(*ui.Context, *palette)) {
	t := c.Theme()
	ink := t.Accent
	// In the ink the mark is solid, the one dark spot on the slip.
	mark, sign := ink.Alpha(0.16), ink
	if pal.inkAccent {
		mark, sign = ink, t.AccentText
	}
	card := func(body func()) {
		if plain {
			cardBox(c, pal, cardPlain).Key("ask:"+q.req.RequestID).Gap(8).Padding(12, 16).Children(body)
			return
		}
		slip(c, pal, "ask:"+q.req.RequestID).Children(body)
	}
	card(func() {
		s.agentSource(c, pal, v, q.req.SessionID)
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			slipMark(c, mark, func() { ui.Text(c, "?").FontSize(14).Bold().TextColor(sign) })
			ui.Text(c, "想先问你").FontSize(13.5).Bold()
		})
		for i, qq := range q.req.Questions {
			ui.Column(c).Key(i).Gap(8).Children(func() {
				if qq.Header != "" {
					ui.Text(c, qq.Header).FontSize(11.5).FontWeight(600).TextColor(pal.subtle)
				}
				ui.Text(c, qq.Question).FontSize(14).FontWeight(600).LineHeight(1.45).Selectable()
				if qq.Detail != "" {
					// Details may be Markdown: a plan from plan mode is.
					ui.Column(c).Key("detail").Children(func() { markdown.View(c, qq.Detail, pal.md) })
				}
				// A single pick counts only while no answer is typed.
				own := strings.TrimSpace(q.custom[i]) != ""
				for j, o := range qq.Options {
					on := q.choice[i] == j && !own
					if qq.MultiSelect {
						on = q.multi[i][j]
					}
					if optionRow(c, pal, j, o.Label, o.Description, on, qq.MultiSelect) {
						if qq.MultiSelect {
							q.multi[i][j] = !q.multi[i][j]
						} else {
							q.choice[i], q.custom[i] = j, ""
						}
					}
				}
				textField(c, pal, &q.custom[i], btnM, true).Placeholder("或自己写一个答案（可选）")
			})
		}
		ui.Row(c).Padding(2, 0, 0).Gap(8).AlignItems(ui.Center).Children(func() {
			if q.term != nil {
				// A terminal session's: its own dialog can take it instead.
				defer func() {
					ui.Spacer(c)
					if button(c, btnSecondary, "在终端里回答").Clicked() {
						select {
						case q.answer <- nil:
							q.answered = true
						default:
						}
					}
				}()
			}
			if button(c, btnPrimary, "提交").Tooltip(s.keyTip(q, "提交")).Clicked() {
				submitAnswers(q)
			}
			s.slipKeyHint(c, pal, q, "提交")
		})
		if foot != nil {
			foot(c, pal)
		}
	})
}

// submitAnswers sends the answers picked and typed on a question's slip,
// once; the slip leaves at once (answered).
func submitAnswers(q *question) {
	var out []alrt.Answer
	for i, qq := range q.req.Questions {
		a := alrt.Answer{ID: qq.ID, Custom: strings.TrimSpace(q.custom[i])}
		switch {
		case qq.MultiSelect:
			for j, on := range q.multi[i] {
				if on {
					a.Selected = append(a.Selected, qq.Options[j].Label)
				}
			}
		case len(qq.Options) > 0 && a.Custom == "":
			a.Selected = []string{qq.Options[q.choice[i]].Label}
		}
		out = append(out, a)
	}
	select {
	case q.answer <- out:
		q.answered = true
	default:
	}
}

// slip is the paper of a slip, the one large card in the window that
// waits on the user: paper lifted off the sheet, edged in metal. Its mark
// carries the slip's color; its edge is lit at the top left, in shade at
// the bottom right, and a streak of light goes round it once in 8 seconds
// (still when the system asks for less motion).
func slip(c *ui.Context, pal *palette, key any) ui.Element {
	still := c.Preferences().ReduceMotion
	return ui.Column(c).Key(key).Gap(8).Padding(12, 16).Radius(slipR).Background(pal.content).
		Shadow(0, 14, 36, -14, pal.shadow.Alpha(3)).Shadow(0, 1, 2, 0, pal.shadow).
		Transition(ui.ElementTransition{Enter: &ui.Motion{Opacity: 0, Y: 8}}).
		Draw(func(p *ui.Painter, r ui.Rect) { metalEdge(p, pal, r, still) })
}

// slipR is a slip's radius.
const slipR = 14

// sweepTurn is how long the streak of light takes to go round a slip.
const sweepTurn = 8 * time.Second

// metalEdge paints a 1 DIP metal edge round r: the bevel, the streak of
// light and, half as bright, its counterpart across, then the paper inside.
func metalEdge(p *ui.Painter, pal *palette, r ui.Rect, still bool) {
	turn := float32(0.92) // where a still streak rests: by the top left corner
	if !still {
		turn = float32(p.Now().UnixNano()%int64(sweepTurn)) / float32(sweepTurn)
		p.AnimationFrameRate(30)
	}
	p.FillConicGradient(r, bevelGradient(pal), slipR)
	p.FillConicGradient(r, ui.ConicGradient{Angle: turn * 360, Stops: streakStops(pal.streak)}, slipR)
	p.Fill(ui.Rect{X: r.X + 1, Y: r.Y + 1, W: r.W - 2, H: r.H - 2}, pal.content, slipR-1)
}

// bevelGradient is the edge's metal round its middle: lightest toward the
// top left, darkest toward the bottom right.
func bevelGradient(pal *palette) ui.ConicGradient {
	const n = 24
	stops := make([]ui.GradientStop, n+1)
	for i := range stops {
		at := float32(i) / n
		lit := (cosf(2*math.Pi*(at-0.875)) + 1) / 2
		stops[i] = ui.GradientStop{Color: pal.bevelLo.Mix(pal.bevelHi, lit), At: at}
	}
	return ui.ConicGradient{Stops: stops}
}

// streakStops is the streak at the turn's start, fading out to either
// side, and its counterpart, half as bright, half a turn on.
func streakStops(c ui.Color) []ui.GradientStop {
	clear := c.Alpha(0)
	return []ui.GradientStop{
		{Color: c, At: 0}, {Color: c.Alpha(0.35), At: 0.025}, {Color: clear, At: 0.07},
		{Color: clear, At: 0.43}, {Color: c.Alpha(0.5), At: 0.5}, {Color: clear, At: 0.57},
		{Color: clear, At: 0.93}, {Color: c.Alpha(0.35), At: 0.975}, {Color: c, At: 1},
	}
}

// slipMark is the round mark that leads a slip's title, on bg.
func slipMark(c *ui.Context, bg ui.Color, mark func()) {
	// design-value: 圆形标记: 半径是边长的一半
	ui.Column(c).Size(26, 26).Radius(13).Background(bg).AlignItems(ui.Center).Justify(ui.Center).Shrink(0).Children(mark)
}

// optionRow is one option of a question: a radio (or, multi, a box to
// tick), its label, and what it means; it reports a click.
func optionRow(c *ui.Context, pal *palette, key int, label, about string, on, multi bool) bool {
	t := c.Theme()
	r := ui.Row(c).Key(fmt.Sprint("opt", key)).Padding(8, 12).Gap(8).AlignItems(ui.Start).Radius(radL).Cursor(ui.CursorPointer).Focusable().Label(label).Transition(fade)
	switch {
	case on && pal.inkAccent:
		// Chosen in the ink: outlined in it, not grayed.
		r.Background(pal.content).Border(1, t.Accent.Alpha(0.85))
	case on:
		r.Background(t.Accent.Alpha(0.08)).Border(1, t.Accent.Alpha(0.55))
	case r.Hovered():
		r.Background(pal.hover).Border(1, pal.hairline.Alpha(1.6))
	default:
		r.Background(pal.content).Border(1, pal.hairline.Alpha(1.6))
	}
	r.Children(func() {
		mark := ui.Column(c).Size(16, 16).Margin(1, 0, 0).Shrink(0).AlignItems(ui.Center).Justify(ui.Center)
		if multi {
			mark.Radius(4)
		} else {
			mark.Radius(8)
		}
		if on {
			mark.Background(t.Accent)
		} else {
			mark.Border(1.5, pal.subtle)
		}
		mark.Children(func() {
			switch {
			case on && multi:
				ui.Icon(c, icCheck).Size(11, 11).TextColor(t.AccentText)
			case on:
				// design-value: 圆点: 半径是边长的一半
				ui.Box(c).Size(6, 6).Radius(3).Background(t.AccentText)
			}
		})
		ui.Column(c).Gap(2).Grow(1).MinWidth(0).Children(func() {
			ui.Text(c, label).FontSize(13.5).FontWeight(500)
			if about != "" {
				ui.Text(c, about).FontSize(12).LineHeight(1.45).TextColor(t.TextMuted)
			}
		})
	})
	return r.Clicked()
}
