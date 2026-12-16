package shell

import (
	"fmt"
	"math"
	"path/filepath"
	"strings"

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
// lines of it until the user asks for all of it. It is one card wherever it
// stands (in the task over the composer, on 待处理, in 看板's preview): the
// same frame, head, buttons and spacing; foot is what a place adds under the
// buttons (待处理's line for an answer of the user's own). Once answered it
// leaves, and the conversation keeps a line of what was chosen.
func (s *Shell) approvalCard(c *ui.Context, pal *palette, v *wsView, a *approval, foot func(*ui.Context, *palette)) {
	if a.term != nil {
		s.terminalApprovalCard(c, pal, v, a, foot)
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
	var cmd, what string
	if call != nil {
		cmd = firstString(call.Args, "command", "cmd")
		if cmd == "" {
			what = toolSummary(call.Args)
		}
	}
	why := approvalWhy(reason, call, cmd+what)
	// Paths read from the task's folder, or ~, or by their last parts; the
	// command as it is only once the card is opened.
	dir := ""
	if tk != nil {
		dir = taskDir(v, tk)
	}
	short := workPaths(cmd, dir)
	waitCard(c, pal, "ask:"+a.req.RequestID).Children(func() {
		details := func() {
			s.agentSource(c, pal, v, a.req.SessionID)
			approvalHead(c, pal, a.req.ToolName, approvalTitle(a.req.ToolName, reason), nil)
			// Why it asks comes first, in the words of the one asking; what
			// it would run is under it, once.
			if why != "" {
				ui.Text(c, why).FontSize(13).LineHeight(1.5).TextColor(t.Text).MaxLines(3).Ellipsis("…").Tooltip(why)
			}
			long := false
			switch {
			case cmd != "":
				// Where it writes is what the user is asked about: that path
				// gets a line of its own, over the command.
				if to := writeTarget(cmd); to != "" {
					targetLine(c, pal, workPath(to, dir), to)
				}
				shown := short
				if a.expanded {
					shown = cmd
				}
				long = approvalLong(c, pal, shown, approvalCommand(c, pal, shown, a.expanded)) || short != cmd
			case what != "":
				codeBoxPreview(c, pal, what, true)
			}
			if long {
				label := "完整命令"
				if a.expanded {
					label = "收起命令"
				}
				if disclosureButton(c, label, a.expanded).Key("cmd-toggle").AlignSelf(ui.Start).Clicked() {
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
		s.approvalButtons(c, pal, a, func(choice string) { s.decide(v, tk, a, choice, cmd, what) }, nil)
		if foot != nil {
			foot(c, pal)
		}
	})
}

// waitCard is the frame of everything that waits on the user's answer (an
// approval, a question): paper on the sheet, edged in the 等你 tone so it is
// told from the conversation's own cards at a glance.
func waitCard(c *ui.Context, pal *palette, key any) ui.Element {
	return cardBox(c, pal, cardPlain).Key(key).Gap(8).Padding(12, 16).Border(1, pal.waitEdge)
}

// approvalHead is an approval's first line: the step's mark and what the
// step is about, and, at the end, what the place adds (who asks).
func approvalHead(c *ui.Context, pal *palette, tool, title string, end func()) {
	t := c.Theme()
	ink := pal.waiting
	ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
		slipMark(c, ink.Alpha(0.16), func() { ui.Icon(c, stepIcon(tool)).Size(13, 13).TextColor(ink.Mix(t.Text, 0.25)) })
		ui.Text(c, title).FontSize(13.5).Bold().SingleLine().Ellipsis("…").Shrink(1).MinWidth(0)
		if end != nil {
			ui.Spacer(c)
			end()
		}
	})
}

// approvalButtons are an approval's answers: 允许 first and filled, with
// ⌘↵'s keycap in it on the card the key answers, and 拒绝 quiet beside it.
// decided records the choice before the answer goes; more is what a place
// adds at the end of the row. The row is keyed: its buttons stay the same
// ones whatever the card shows above them, so a press is released on the
// button it began on.
func (s *Shell) approvalButtons(c *ui.Context, pal *palette, a *approval, decided func(string), more func()) {
	ui.Row(c).Key("answers").Gap(8).Padding(2, 0, 0).AlignItems(ui.Center).Children(func() {
		if s.slipButton(c, pal, a, "允许").Clicked() {
			decided("允许")
			answer(a, alrt.AllowedOnce)
		}
		// 拒绝 is the quiet one: one main action on a card, and going
		// back is not the end of anything.
		if button(c, btnSecondary, "拒绝").Clicked() {
			decided("拒绝")
			answer(a, alrt.Rejected)
		}
		if more != nil {
			ui.Spacer(c)
			more()
		}
	})
}

// slipButton is a slip's main button. On the slip ⌘↵ answers it carries
// the keycap, so the key reads as this button's and no other's.
func (s *Shell) slipButton(c *ui.Context, pal *palette, slip any, label string) ui.Element {
	keyed := slip == s.slipTarget
	ink := accentFill(c.Theme()).fg
	b := pushButtonBody(c, btnPrimary, btnM, label, true, tintNone, func() {
		ui.Text(c, label).FontSize(btnM.font).SingleLine()
		if keyed {
			ui.Text(c, keyHint("↵", false)).FontSize(11).Font(pal.mono).TextColor(ink.Alpha(0.8)).Padding(0, 4).
				Radius(radS).Border(1, ink.Alpha(0.35)).SingleLine().Shrink(0)
		}
	}).Tooltip(s.keyTip(slip, label))
	if keyed {
		b.Gap(8)
	}
	return b
}

// approvalTitle is what an approval is about in one sentence: the kind of
// step it is, and that it goes past the workspace when its reason says so.
func approvalTitle(tool, reason string) string {
	verb := toolVerb(tool)
	if strings.Contains(reason, "工作区外") || strings.Contains(reason, "沙盒外") {
		return "要在工作区外" + verb
	}
	return "要" + verb
}

// approvalWhy is why a step asks, in a person's words: the model's own
// reason for going past the workspace, else the runtime's reason without
// the command or path it ends on (shown, which the card draws whole under
// it) — only the part in brackets when that carries the model's reason —
// else what the step says it does.
func approvalWhy(reason string, call *events.Entry, shown string) string {
	desc := ""
	if call != nil {
		if j := firstString(call.Args, "justification"); j != "" {
			return oneLine(j)
		}
		desc = firstString(call.Args, "description")
	}
	head := strings.TrimSpace(reason)
	for _, sep := range []string{"：", ": "} {
		if i := strings.Index(head, sep); i >= 0 && namesShown(strings.TrimSpace(head[i+len(sep):]), strings.TrimSpace(shown)) {
			head = strings.TrimSpace(head[:i])
			break
		}
	}
	for _, br := range [][2]string{{"（", "）"}, {"(", ")"}} {
		if i := strings.Index(head, br[0]); i >= 0 && strings.HasSuffix(head, br[1]) {
			if inner := strings.TrimSpace(head[i+len(br[0]) : len(head)-len(br[1])]); inner != "" {
				return inner
			}
		}
	}
	if head != "" {
		return head
	}
	return oneLine(desc)
}

// namesShown reports whether the end of a reason names what the card shows
// under it: the command itself, or the same file.
func namesShown(tail, shown string) bool {
	if tail == "" || shown == "" {
		return false
	}
	return strings.Contains(shown, tail) || strings.Contains(tail, shown) || filepath.Base(tail) == filepath.Base(shown)
}

// targetLine says where a command writes, short (workPath), wrapping rather
// than cut; the whole path is its tooltip.
func targetLine(c *ui.Context, pal *palette, shown, full string) {
	t := c.Theme()
	ui.Row(c).Gap(8).AlignItems(ui.Start).Tooltip(full).Children(func() {
		ui.Text(c, "写到").FontSize(12).LineHeight(1.45).TextColor(t.TextMuted).Shrink(0)
		ui.Text(c, shown).FontSize(12).LineHeight(1.45).Font(pal.mono).Selectable().Grow(1).MinWidth(0)
	})
}

// workPath is a path as the window says it: inside the task's folder (dir)
// from there, inside the home folder from ~, and a long one elsewhere by its
// last two parts after …, which is enough to tell where it goes; the whole
// path stays one click or a tooltip away wherever it is shortened.
func workPath(p, dir string) string {
	if !filepath.IsAbs(p) {
		return p
	}
	if dir != "" {
		if r, err := filepath.Rel(dir, p); err == nil && r != "." && r != ".." && !strings.HasPrefix(r, ".."+string(filepath.Separator)) {
			return r
		}
	}
	if h := shortDir(p); h != p {
		return h
	}
	if parts := strings.Split(strings.Trim(p, "/"), "/"); len(p) > longPath && len(parts) > 3 {
		return "…/" + strings.Join(parts[len(parts)-2:], "/")
	}
	return p
}

// longPath is how long a path outside the task's folder and the home folder
// gets before it is said by its last parts.
const longPath = 40

// workPaths is text with each absolute path in it said as workPath says it.
func workPaths(text, dir string) string {
	if !strings.Contains(text, "/") {
		return text
	}
	var b strings.Builder
	for i := 0; i < len(text); {
		if text[i] == '/' && (i == 0 || strings.IndexByte(" \t\n\"'=(:", text[i-1]) >= 0) {
			j := i
			for j < len(text) && strings.IndexByte(" \t\n\"'`;|&)<>", text[j]) < 0 {
				j++
			}
			b.WriteString(workPath(text[i:j], dir))
			i = j
			continue
		}
		b.WriteByte(text[i])
		i++
	}
	return b.String()
}

// writeTarget is the file a command writes by a redirect or tee, the last it
// names; "" when it names none (a redirect to /dev/null is no file).
func writeTarget(cmd string) string {
	toks := shellTokens(cmd)
	target := ""
	for i, tk := range toks {
		switch {
		case tk.op && (tk.s == ">" || tk.s == ">>"):
			if i+1 < len(toks) && !toks[i+1].op {
				target = toks[i+1].s
			}
		case !tk.op && tk.s == "tee":
			for _, arg := range toks[i+1:] {
				if arg.op {
					break
				}
				if !strings.HasPrefix(arg.s, "-") {
					target = arg.s
					break
				}
			}
		}
	}
	if target == "/dev/null" {
		return ""
	}
	return target
}

// shellTok is one word of a command line, its quotes taken off, or one of
// the shell's operators (op): a pipe, a redirect, a separator.
type shellTok struct {
	s  string
	op bool
}

// shellTokens splits a command line into words and operators, for reading
// it only: nothing is expanded. A redirect of another descriptor (2>) is
// marked so it is not taken for the file the command writes.
func shellTokens(cmd string) []shellTok {
	var out []shellTok
	var cur strings.Builder
	word := false
	flush := func() {
		if word {
			out = append(out, shellTok{s: cur.String()})
			cur.Reset()
			word = false
		}
	}
	for i := 0; i < len(cmd); i++ {
		switch ch := cmd[i]; ch {
		case '\'', '"':
			j := strings.IndexByte(cmd[i+1:], ch)
			if j < 0 {
				j = len(cmd) - i - 1
			}
			cur.WriteString(cmd[i+1 : i+1+j])
			word = true
			i += j + 1
		case ' ', '\t', '\n':
			flush()
		case '>', '<', '|', ';', '&':
			fd := word && strings.Trim(cur.String(), "0123456789") == ""
			if fd {
				cur.Reset()
				word = false
			} else {
				flush()
			}
			j := i + 1
			for j < len(cmd) && strings.IndexByte(">|&", cmd[j]) >= 0 {
				j++
			}
			op := cmd[i:j]
			if fd {
				op = "fd" + op
			}
			out = append(out, shellTok{s: op, op: true})
			i = j - 1
		default:
			cur.WriteByte(ch)
			word = true
		}
	}
	flush()
	return out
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

// commandParts splits line at spaces, each part keeping the spaces after
// its word: a wrap between parts is a wrap at a space, so a path or a flag
// is never cut inside.
func commandParts(line string) []string {
	var out []string
	start := 0
	for i := 0; i < len(line); i++ {
		if line[i] == ' ' {
			out = append(out, line[start:i+1])
			start = i + 1
		}
	}
	out = append(out, line[start:])
	return out
}

// commandUsable is the room a command's box gives the text: its width from
// the last frame, else the conversation's column on a window this wide
// less what the card and the box take (as approvalLong estimates it).
func commandUsable(c *ui.Context, txt ui.Element) float32 {
	if w := txt.LayoutBounds().W; w > 0 {
		return w
	}
	w, _ := c.Size()
	return max(160, min(660, w-2*gutter-sideW-sidePanelW-2*32-2*16-2*12-24))
}

// spaceWidth is a space's width in the command's font: MeasureText drops
// whitespace at a text's edges, so it comes from two mid-text measures.
func spaceWidth(c *ui.Context, pal *palette) float32 {
	wide, _ := c.MeasureText(0, ui.Span{Text: "e e", Font: pal.mono, Size: 12})
	thin, _ := c.MeasureText(0, ui.Span{Text: "ee", Font: pal.mono, Size: 12})
	return max(wide-thin, 1)
}

// commandRows is how many rows one line of a command takes at usable: a
// word that does not fit starts a new row; a word wider than the room
// wraps inside itself over the rows it needs, never cut. Spaces are their
// own unit: they fill the row's end but never open a row of their own.
func commandRows(c *ui.Context, pal *palette, line string, usable float32) int {
	spW := spaceWidth(c, pal)
	rows := 0
	cur := float32(0)
	for _, part := range commandParts(line) {
		word := strings.TrimRight(part, " ")
		spaces := float32(len(part) - len(word))
		pw, _ := c.MeasureText(0, ui.Span{Text: word, Font: pal.mono, Size: 12})
		if cur > 0 && cur+pw > usable {
			rows++
			cur = 0
		}
		if pw > usable {
			rows += wideRows(pw, usable)
			cur = 0
			continue // its spaces stay off the next row's start
		}
		cur += pw + spaces*spW
		if cur > usable {
			cur = usable
		}
	}
	if cur > 0 {
		rows++
	}
	return max(rows, 1)
}

// wideRows is how many rows a word wider than usable takes, wrapped inside
// itself: a row breaks before the glyph that would cross its edge, so each
// gives up to a glyph of its width.
func wideRows(pw, usable float32) int {
	return max(1, int(math.Ceil(float64(pw/max(usable-12, 1)))))
}

// approvalRows is how many rows of a command an approval shows before the
// user asks for all of it: enough for most commands whole, with where they
// write.
const approvalRows = 4

// approvalLong reports whether a command needs the whole-command toggle: more
// than the box's rows, measured in the room the box itself gives the text,
// in the font it draws it: a Chinese character counts its width, and a line
// of the command that wraps by itself counts the lines it takes.
func approvalLong(c *ui.Context, pal *palette, cmd string, txt ui.Element) bool {
	if strings.TrimSpace(cmd) == "" {
		return false
	}
	usable := commandUsable(c, txt)
	n := 0
	for _, line := range strings.Split(strings.TrimRight(cmd, "\n"), "\n") {
		n += commandRows(c, pal, line, usable)
		if n > approvalRows {
			return true
		}
	}
	return false
}

// approvalCommand is the command an approval runs: its first rows, until
// the user asks for all of it. It returns the element holding the command,
// whose width from the last frame is the room the command had. A command
// wraps at spaces — a path or a flag stays whole on its line — and a part
// wider than the line wraps inside itself, so where a command writes is
// never cut off.
func approvalCommand(c *ui.Context, pal *palette, cmd string, expanded bool) ui.Element {
	var txt ui.Element
	box := ui.Column(c).Padding(8, 12, 8).Radius(radL).Background(pal.term)
	if pal.termEdge.A > 0 {
		box.Border(1, pal.termEdge)
	}
	box.Children(func() {
		ui.Row(c).Gap(8).AlignItems(ui.Start).Children(func() {
			ui.Text(c, "$").FontSize(12).Font(pal.mono).TextColor(pal.termText.Alpha(0.45)).Shrink(0)
			// The column is named the whole command: the parts it splits
			// into are for the eyes, the name for a screen reader (and a
			// test looking the command up).
			txt = ui.Column(c).Grow(1).MinWidth(0).Label(cmd)
			usable := commandUsable(c, txt)
			// The collapsed card shows the first rows the command takes;
			// 完整命令 opens all of it (that button is the cue there is more,
			// so a cut row carries no tail of its own).
			rowsLeft := -1
			if !expanded {
				rowsLeft = approvalRows
			}
			txt.Children(func() {
				stop := false
				for i, line := range strings.Split(strings.TrimRight(cmd, "\n"), "\n") {
					if stop || rowsLeft == 0 {
						break
					}
					ui.Row(c).Key(fmt.Sprintf("cmd:%d", i)).Wrap().Grow(1).Children(func() {
						cur := float32(0)
						if line == "" {
							ui.Text(c, " ").FontSize(12).Font(pal.mono).LineHeight(1.45)
							rowsLeft--
							return
						}
						// A part's spaces draw as a spacer: a text's
						// trailing spaces draw no width of their own.
						spW := spaceWidth(c, pal)
						for _, part := range commandParts(line) {
							word := strings.TrimRight(part, " ")
							spaces := float32(len(part) - len(word))
							pw, _ := c.MeasureText(0, ui.Span{Text: word, Font: pal.mono, Size: 12})
							if cur > 0 && cur+pw > usable {
								rowsLeft--
								cur = 0
							}
							if rowsLeft == 0 {
								stop = true
								return
							}
							if word != "" {
								t := ui.Text(c, word).FontSize(12).Font(pal.mono).LineHeight(1.45).TextColor(pal.termText).Selectable()
								if pw > usable {
									// Wider than the line, it takes whole rows
									// of its own and wraps inside itself; its
									// spaces stay off the next row's start.
									n := wideRows(pw, usable)
									t.Width(usable)
									if rowsLeft > 0 && n >= rowsLeft {
										t.MaxLines(rowsLeft).Ellipsis("…")
										rowsLeft = 0
										stop = true
										return
									}
									rowsLeft -= n
									cur = 0
									continue
								}
								t.SingleLine().Shrink(0)
							}
							cur += pw
							if spaces > 0 {
								sw := spaces * spW
								if cur+sw <= usable {
									ui.Box(c).Width(sw).Height(1)
									cur += sw
								} else {
									cur = usable
								}
							}
						}
						// The row the line ends on, unless a wide part
						// closed it.
						if cur > 0 {
							rowsLeft--
						}
					})
				}
			})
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
	reason := a.req.DisplayReason.Text(s.Lang)
	if reason == "" {
		reason = a.req.Reason
	}
	var call *events.Entry
	if a.term == nil {
		call = tk.session.Call(a.req.CallID)
	}
	why := approvalWhy(reason, call, cmd+what)
	doing := strings.TrimSpace(cmd)
	if doing == "" {
		doing = strings.TrimSpace(what)
	}
	if doing == "" {
		doing = toolVerb(a.req.ToolName)
	}
	// The line says what was let through in the card's own words (why it
	// asked); the command itself is its tooltip.
	about := oneLine(why)
	if about == "" {
		about = workPaths(oneLine(doing), taskDir(v, tk))
	}
	tk.decidedN++
	tk.decided = append(tk.decided, decision{turn: decisionTurn(tk, a.req.CallID), call: a.req.CallID,
		choice: choice, doing: doing, text: "已" + choice + " · " + clip(about, 80), n: tk.decidedN})
}

// decision is one answer the user gave on an approval, the turn it belongs
// to (the message that started it), the call it answered, and its place
// among the task's answers: two answers of one turn may read the same.
// choice is the answer (允许, 拒绝) and doing what it answered, the command
// whole; text is the line the conversation keeps of it.
type decision struct {
	turn, call, text string
	choice, doing    string
	n                int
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

// questionCard is the agent's questions, in the frame every card that
// waits on the user has: each with its options (one to pick, or several to
// tick) and a line for an answer of the user's own, which stands in for a
// single pick; 提交 sends them all. foot is what a place adds under it.
func (s *Shell) questionCard(c *ui.Context, pal *palette, v *wsView, q *question, foot func(*ui.Context, *palette)) {
	t := c.Theme()
	ink := t.Accent
	// In the ink the mark is solid, the one dark spot on the card.
	mark, sign := ink.Alpha(0.16), ink
	if pal.inkAccent {
		mark, sign = ink, t.AccentText
	}
	card := func(body func()) { waitCard(c, pal, "ask:"+q.req.RequestID).Children(body) }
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
			if s.slipButton(c, pal, q, "提交").Clicked() {
				submitAnswers(q)
			}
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
// the bottom right. Nothing moves round it: a light that ran along the edge
// read as a stray line of color at the card's top and bottom.
func slip(c *ui.Context, pal *palette, key any) ui.Element {
	return ui.Column(c).Key(key).Gap(8).Padding(12, 16).Radius(slipR).Background(pal.content).
		Shadow(0, 14, 36, -14, pal.shadow.Alpha(3)).Shadow(0, 1, 2, 0, pal.shadow).
		Transition(ui.ElementTransition{Enter: &ui.Motion{Opacity: 0, Y: 8}}).
		Draw(func(p *ui.Painter, r ui.Rect) { metalEdge(p, pal, r) })
}

// slipR is a slip's radius.
const slipR = 14

// metalEdge paints a 1 DIP metal edge round r, the bevel, then the paper
// inside.
func metalEdge(p *ui.Painter, pal *palette, r ui.Rect) {
	p.FillConicGradient(r, bevelGradient(pal), slipR)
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
