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

// approvalCard asks the user to allow a step once or refuse it: which step
// and why, and, when the request names a call of the conversation, exactly
// what it runs. Only the call the request names is shown, never a guess at
// which it might be.
func (s *Shell) approvalCard(c *ui.Context, pal *palette, v *wsView, a *approval) {
	if a.term != nil {
		s.terminalApprovalCard(c, pal, v, a)
		return
	}
	t := c.Theme()
	reason := a.req.DisplayReason.Text(s.Lang)
	if reason == "" {
		reason = a.req.Reason
	}
	var call *events.Entry
	stopped := ""
	if tk := v.tasks[a.req.SessionID]; tk != nil {
		call = tk.session.Call(a.req.CallID)
		if n := stepOfTurn(tk.session.Entries, call); n > 0 {
			stopped = fmt.Sprintf("%s 停在第 %d 步", s.executorName(tk), n)
		}
	}
	ink := pal.waiting
	var cmd, what string
	if call != nil {
		cmd = firstString(call.Args, "command", "cmd")
		if cmd == "" {
			what = toolSummary(call.Args)
		}
	}
	collapsible := approvalCollapsible(reason, cmd, what)
	compact := collapsible && !a.expanded
	slip(c, pal, "ask:"+a.req.RequestID).Children(func() {
		s.agentSource(c, pal, v, a.req.SessionID)
		ui.Row(c).Gap(10).AlignItems(ui.Center).Children(func() {
			slipMark(c, ink.Alpha(0.16), func() { ui.Icon(c, stepIcon(a.req.ToolName)).Size(13, 13).TextColor(ink.Mix(t.Text, 0.25)) })
			ui.Text(c, "需要你确认").FontSize(13.5).Bold().Shrink(0)
			ui.Text(c, toolVerb(a.req.ToolName)).FontSize(13).TextColor(t.TextMuted).SingleLine().Shrink(1).MinWidth(0)
			if stopped != "" || collapsible {
				ui.Spacer(c)
			}
			if stopped != "" {
				ui.Text(c, stopped).FontSize(12).FontFeatures("tnum").TextColor(pal.subtle).SingleLine().Shrink(0)
			}
			if collapsible {
				label := "展开详情"
				if a.expanded {
					label = "收起"
				}
				if smallButton(c, btnGhost, label).Key("toggle").Shrink(0).Clicked() {
					a.expanded = !a.expanded
				}
			}
		})
		body := func() {
			if reason != "" {
				txt := ui.Text(c, reason).FontSize(13.5).LineHeight(1.5).Selectable()
				if compact {
					txt.MaxLines(2).Ellipsis("…")
				}
			}
			switch {
			case cmd != "" && compact:
				terminalPreview(c, pal, clip(cmd, 2000))
			case cmd != "":
				terminal(c, pal, clip(cmd, 2000), "")
			case what != "" && compact:
				codeBoxPreview(c, pal, what, true)
			case what != "":
				codeBox(c, pal, what, true)
			}
		}
		if collapsible && a.expanded {
			approvalScrollBody(c, body)
		} else {
			body()
		}
		ui.Row(c).Gap(8).Padding(2, 0, 0).AlignItems(ui.Center).Children(func() {
			if button(c, btnPrimary, "允许这一次").Tooltip(s.keyTip(a, "允许这一次")).Clicked() {
				answer(a, alrt.AllowedOnce)
			}
			if button(c, btnSecondary, "拒绝").Clicked() {
				answer(a, alrt.Rejected)
			}
			s.slipKeyHint(c, pal, a, "允许")
		})
	})
}

const approvalExpandedMaxH = 260

// approvalCollapsible reports whether an approval card's body is long enough
// to start folded in compact mode with an expand/collapse toggle.
func approvalCollapsible(texts ...string) bool {
	totalLines := 0
	totalRunes := 0
	for _, s := range texts {
		s = strings.TrimSpace(s)
		if s == "" {
			continue
		}
		lines := strings.Count(s, "\n") + 1
		runes := len([]rune(s))
		if lines > 3 || runes > 180 {
			return true
		}
		totalLines += lines
		totalRunes += runes
	}
	return totalLines > 4 || totalRunes > 240
}

// approvalScrollBody bounds an expanded approval card's detail body so its
// action buttons remain pinned and clickable.
func approvalScrollBody(c *ui.Context, body func()) {
	ui.Column(c).MaxHeight(approvalExpandedMaxH).Children(func() {
		ui.Scroll(c).Children(func() {
			ui.Column(c).Gap(10).Children(body)
		})
	})
}

// terminalPreview shows the first few lines of a command in compact mode.
func terminalPreview(c *ui.Context, pal *palette, cmd string) {
	ui.Column(c).Padding(8, 12).Radius(radL).Background(pal.term).Children(func() {
		ui.Row(c).Gap(8).AlignItems(ui.Start).Children(func() {
			ui.Text(c, "$").FontSize(12).Font(pal.mono).TextColor(pal.termText.Alpha(0.45))
			ui.Text(c, cmd).FontSize(12).Font(pal.mono).LineHeight(1.45).TextColor(pal.termText).MaxLines(3).Ellipsis("…").Selectable().Grow(1).MinWidth(0)
		})
	})
}

// codeBoxPreview shows the first few lines of code or text in compact mode.
func codeBoxPreview(c *ui.Context, pal *palette, text string, mono bool) {
	ui.Column(c).Padding(8, 12).Radius(8).Background(pal.code).Border(1, pal.hairline).Children(func() {
		txt := ui.Text(c, text).FontSize(12).LineHeight(1.45).MaxLines(3).Ellipsis("…").Selectable()
		if mono {
			txt.Font(pal.mono)
		}
	})
}

// stepOfTurn is which step of its turn call is, counting the tool calls
// since the user's last message; 0 when call is not among them.
func stepOfTurn(es []*events.Entry, call *events.Entry) int {
	if call == nil {
		return 0
	}
	n := 0
	for _, e := range es {
		switch {
		case e.Kind == events.User:
			n = 0
		case e.Kind == events.Tool:
			n++
			if e == call {
				return n
			}
		}
	}
	return 0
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
	t := c.Theme()
	ink := t.Accent
	// In the ink the mark is solid, the one dark spot on the slip.
	mark, sign := ink.Alpha(0.16), ink
	if pal.inkAccent {
		mark, sign = ink, t.AccentText
	}
	slip(c, pal, "ask:"+q.req.RequestID).Children(func() {
		s.agentSource(c, pal, v, q.req.SessionID)
		ui.Row(c).Gap(10).AlignItems(ui.Center).Children(func() {
			slipMark(c, mark, func() { ui.Text(c, "?").FontSize(14).Bold().Font(pal.display).TextColor(sign) })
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
				textField(c, pal, &q.custom[i], btnM, true).Placeholder("其他（可选）")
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
	return ui.Column(c).Key(key).Gap(10).Padding(14, 16).Radius(slipR).Background(pal.content).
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
	ui.Column(c).Size(26, 26).Radius(13).Background(bg).AlignItems(ui.Center).Justify(ui.Center).Shrink(0).Children(mark)
}

// optionRow is one option of a question: a radio (or, multi, a box to
// tick), its label, and what it means; it reports a click.
func optionRow(c *ui.Context, pal *palette, key int, label, about string, on, multi bool) bool {
	t := c.Theme()
	r := ui.Row(c).Key(fmt.Sprint("opt", key)).Padding(9, 12).Gap(10).AlignItems(ui.Start).Radius(10).Cursor(ui.CursorPointer).Focusable().Label(label).Transition(fade)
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
