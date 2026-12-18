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
// rows of it, its end among them, until the user asks for all of it. It is one card wherever it
// stands (in the task over the composer, on 待处理, in 看板's preview): the
// same frame, head, buttons and spacing; foot is what a place adds over the
// buttons, which come last (待处理's line for an answer of the user's own,
// where no composer stands under the card). Once answered it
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
	// Paths read from the task's folder, or ~, or beside it; the command
	// summed up without its plumbing, as it is only once the card is opened.
	dir := ""
	if tk != nil {
		dir = taskDir(v, tk)
	}
	short := workPaths(commandGist(cmd), dir)
	to := writeTarget(cmd)
	waitCard(c, pal, "ask:"+a.req.RequestID).Children(func() {
		details := func() {
			s.agentSource(c, pal, v, a.req.SessionID)
			approvalHead(c, pal, a.req.ToolName, approvalTitle(a.req.ToolName, reason), nil)
			// Why it asks, said once: where it writes, when the command says
			// that (the title already says it is outside the workspace),
			// else the words of the one asking; what it would run is under
			// it.
			switch {
			case to != "":
				name, where := placeOf(to, dir)
				targetLine(c, pal, name, where, absIn(dir, to))
			case why != "":
				ui.Text(c, why).FontSize(13).LineHeight(1.5).TextColor(t.Text).MaxLines(3).Ellipsis("…").Tooltip(why)
			}
			long := false
			switch {
			case cmd != "":
				shown := short
				if a.expanded {
					shown = cmd
				}
				// 完整命令 is there while the box cuts the command short;
				// one it shows whole but for its plumbing (a sleep) and its
				// paths said from the task's folder has the whole of it in
				// its tooltip, not behind a link that would show the same.
				box := approvalCommand(c, pal, shown, a.expanded)
				long = approvalLong(c, pal, shown, box) || a.expanded
				if short != cmd && !a.expanded {
					box.Tooltip(cmd)
				}
			case what != "":
				codeBoxPreview(c, pal, what, true)
			}
			if long {
				label := tx("完整命令")
				if a.expanded {
					label = tx("收起命令")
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
		if foot != nil {
			foot(c, pal)
		}
		s.approvalButtons(c, pal, a, func(choice string) {
			s.decide(v, tk, a, choice, cmd, what)
			if tk != nil {
				focusInput = &tk.input
			}
		}, nil)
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

// approvalButtons are an approval's answers: 允许 first and filled, its
// tooltip naming ⌘↵ on the card the key answers, and 拒绝 beside it in the
// outline every refusal has (pushButton).
// decided records the choice before the answer goes; more is what a place
// adds at the end of the row. The row is keyed: its buttons stay the same
// ones whatever the card shows above them, so a press is released on the
// button it began on.
func (s *Shell) approvalButtons(c *ui.Context, pal *palette, a *approval, decided func(string), more func()) {
	ui.Row(c).Key("answers").Gap(8).Padding(2, 0, 0).AlignItems(ui.Center).Children(func() {
		if s.slipButton(c, pal, a, tx("允许")).Clicked() {
			decided("允许")
			answer(a, alrt.AllowedOnce)
		}
		// 拒绝 is the outlined one: one main action on a card, and the
		// refusal told from it by its 朱砂 edge, not by a second fill.
		if button(c, btnSecondary, tx("拒绝")).Clicked() {
			decided("拒绝")
			answer(a, alrt.Rejected)
			s.denyReason(a)
		}
		if more != nil {
			ui.Spacer(c)
			more()
		}
	})
}

// slipButton is a slip's main button. A primary button holds its words
// alone: on the slip ⌘↵ answers, the key is in its tooltip and its
// accessible name, so it reads as this button's and no other's.
func (s *Shell) slipButton(c *ui.Context, pal *palette, slip any, label string) ui.Element {
	tip := s.keyTip(slip, label)
	return button(c, btnPrimary, label).Tooltip(tip).Label(tip)
}

// approvalTitle is what an approval is about in one sentence: the kind of
// step it is, and that it goes past the workspace when its reason says so.
func approvalTitle(tool, reason string) string {
	verb := tx(toolVerb(tool))
	if strings.Contains(reason, "工作区外") || strings.Contains(reason, "沙盒外") {
		return tx("要在工作区外") + verb
	}
	return tx("要") + verb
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
		return workspaceWords(head)
	}
	return oneLine(desc)
}

// workspaceWords is the runtime's words for where a step runs as the window
// says it: what it calls the sandbox is the workspace (工作区外, never 沙盒外),
// the word the card's title, the mode and the box all use.
func workspaceWords(s string) string {
	return strings.NewReplacer("工作区沙盒", "工作区", "沙盒", "工作区").Replace(s)
}

// namesShown reports whether the end of a reason names what the card shows
// under it: the command itself, or the same file.
func namesShown(tail, shown string) bool {
	if tail == "" || shown == "" {
		return false
	}
	return strings.Contains(shown, tail) || strings.Contains(tail, shown) || filepath.Base(tail) == filepath.Base(shown)
}

// targetLine says where a command writes, as a person names the place
// (placeOf): the file, then where it is in the muted ink when that is
// outside the task's folder, in the words' own face, wrapping rather than
// cut; the whole path is its tooltip.
func targetLine(c *ui.Context, pal *palette, name, where, full string) {
	t := c.Theme()
	ui.Row(c).Gap(8).AlignItems(ui.Start).Tooltip(full).Children(func() {
		ui.Text(c, tx("写到")).FontSize(13).LineHeight(1.5).TextColor(t.TextMuted).Shrink(0)
		ui.Text(c, name).FontSize(13).LineHeight(1.5).TextColor(t.Text).Selectable().Shrink(1).MinWidth(0)
		if where != "" {
			ui.Text(c, where).FontSize(13).LineHeight(1.5).TextColor(t.TextMuted).Shrink(0)
		}
		ui.Spacer(c)
	})
}

// commandGist is a command as an approval sums it up: its parts, joined as
// they were by && or ;, without the plumbing that does nothing the user is
// asked about (a sleep, a true, a wait). The whole command is one click
// away under 完整命令.
func commandGist(cmd string) string {
	type part struct{ text, sep string }
	var parts []part
	var cur strings.Builder
	quote := byte(0)
	for i := 0; i < len(cmd); i++ {
		ch := cmd[i]
		switch {
		case quote != 0:
			if ch == quote {
				quote = 0
			}
		case ch == '\'' || ch == '"':
			quote = ch
		case ch == '\n':
			return cmd
		case ch == ';' || strings.HasPrefix(cmd[i:], "&&"):
			sep := ";"
			if ch == '&' {
				sep, i = "&&", i+1
			}
			parts = append(parts, part{strings.TrimSpace(cur.String()), sep})
			cur.Reset()
			continue
		}
		cur.WriteByte(ch)
	}
	parts = append(parts, part{strings.TrimSpace(cur.String()), ""})
	var kept []part
	for _, p := range parts {
		switch head, _, _ := strings.Cut(p.text, " "); head {
		case "sleep", "true", ":", "wait", "":
			continue
		}
		kept = append(kept, p)
	}
	if len(kept) == 0 || len(kept) == len(parts) {
		return cmd
	}
	var b strings.Builder
	for i, p := range kept {
		b.WriteString(p.text)
		switch {
		case i == len(kept)-1:
		case p.sep == ";":
			b.WriteString("; ")
		default:
			b.WriteString(" && ")
		}
	}
	return b.String()
}

// workPath is a path as the window says it: inside the task's folder (dir)
// from there, inside the home folder from ~, beside the task's folder from
// .., and a long one elsewhere by its head and its last parts, …
// between; the whole path stays one click or a tooltip away wherever it is
// shortened.
func workPath(p, dir string) string {
	if !filepath.IsAbs(p) {
		return p
	}
	if dir != "" {
		if r, ok := pathUnder(dir, p); ok {
			return r
		}
	}
	if h := shortDir(p); h != p {
		return h
	}
	// Beside the task's folder: a step up from it, where the user knows it.
	if up := filepath.Dir(dir); dir != "" && up != filepath.Dir(up) {
		if r, ok := pathUnder(up, p); ok {
			return filepath.Join("..", r)
		}
	}
	// Elsewhere, a long path keeps where it starts and where it ends: its
	// middle goes, never its head, which says where the place is.
	if parts := strings.Split(strings.Trim(p, "/"), "/"); len(p) > longPath && len(parts) > 4 {
		return "/" + parts[0] + "/…/" + strings.Join(parts[len(parts)-3:], "/")
	}
	return p
}

// placeOf is a file as the window names it to the user, in a changed file's
// row, an approval's 写到 and a step's words: inside the task's folder (dir)
// by its path from there; anywhere else by its name, where it is said as a
// place (交付 文件夹 · 工作区外), never as a path climbing out of the folder
// (../交付/…). The whole path stays in the tooltip of whatever shows it.
func placeOf(p, dir string) (name, where string) {
	abs := absIn(dir, p)
	if dir == "" || !filepath.IsAbs(abs) {
		return workPath(p, dir), ""
	}
	if r, ok := pathUnder(dir, abs); ok {
		return r, ""
	}
	return filepath.Base(abs), folderPlace(filepath.Dir(abs)) + " · " + tx("工作区外")
}

// placeText is placeOf in one line: the name, then where it is.
func placeText(p, dir string) string {
	name, where := placeOf(p, dir)
	if where == "" {
		return name
	}
	return name + " · " + where
}

// homeFolders are the folders of a Mac's home by the names Finder gives
// them.
var homeFolders = map[string]string{"Desktop": "桌面", "Downloads": "下载", "Documents": "文稿"}

// folderPlace names a folder as a place: its name and 文件夹 (交付 文件夹),
// a home folder's Desktop by Finder's name for it (桌面 文件夹).
func folderPlace(d string) string {
	name := filepath.Base(d)
	if zh, ok := homeFolders[name]; ok && shortDir(d) == "~/"+name {
		name = tx(zh)
	}
	return name + tx(" 文件夹")
}

// pathUnder is p from inside base, when it is there. The Mac's /tmp and
// /var are /private's: a folder read through its real path and a path
// written through the alias are one place.
func pathUnder(base, p string) (string, bool) {
	unalias := func(q string) string {
		if t := strings.TrimPrefix(q, "/private"); t != q && (strings.HasPrefix(t, "/tmp/") || strings.HasPrefix(t, "/var/")) {
			return t
		}
		return q
	}
	r, err := filepath.Rel(unalias(base), unalias(p))
	return r, err == nil && r != "." && r != ".." && !strings.HasPrefix(r, ".."+string(filepath.Separator))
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

// pathParts splits a word after each '/', so a path wraps between its
// folders, never inside a name (交付 stays one word).
func pathParts(word string) []string {
	var out []string
	start := 0
	for i := 0; i < len(word); i++ {
		if word[i] == '/' {
			out = append(out, word[start:i+1])
			start = i + 1
		}
	}
	if start < len(word) {
		out = append(out, word[start:])
	}
	return out
}

// commandUsable is the room a command's box gives the text: its width from
// the last frame, else the conversation's column on a window this wide
// less what the card and the box take.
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

// middleCut is word shortened in its middle to what fits: a path keeps its
// first folder and as many of its last as fit, joined by 「…/」, so where
// it ends (the file a command writes) is always seen; a word with no
// folders keeps its two ends.
func middleCut(word string, fits func(string) bool) string {
	if parts := pathParts(word); len(parts) >= 3 {
		head, tail := parts[0], ""
		i := len(parts) - 1
		for ; i > 0 && fits(head+"…/"+parts[i]+tail); i-- {
			tail = parts[i] + tail
		}
		if tail != "" {
			for j := 1; j <= i && fits(head+parts[j]+"…/"+tail); j++ {
				head += parts[j]
			}
			return head + "…/" + tail
		}
	}
	r := []rune(word)
	lo, hi := 1, len(r)/2
	for lo < hi {
		mid := (lo + hi + 1) / 2
		if fits(string(r[:mid]) + "…" + string(r[len(r)-mid:])) {
			lo = mid
		} else {
			hi = mid - 1
		}
	}
	return string(r[:lo]) + "…" + string(r[len(r)-lo:])
}

// commandLayout lays a command out in rows of usable width, as its box
// draws them. A row breaks at a space or, inside a path wider than the
// row, after a '/'; a part wider than a whole row is cut by glyphs, never
// through one. Folded, a word wider than a row is shortened in its middle
// (middleCut) and a command of more than approvalRows rows keeps its first
// rows and its last, an ellipsis between: its tail, where it writes, is
// never what goes. cut is whether the folded rows leave anything out.
func commandLayout(c *ui.Context, pal *palette, cmd string, usable float32, folded bool) (rows []string, cut bool) {
	measure := func(s string) float32 {
		w, _ := c.MeasureText(0, ui.Span{Text: s, Font: pal.mono, Size: 12})
		return w
	}
	fits := func(s string) bool { return measure(s) <= usable }
	spW := spaceWidth(c, pal)
	for _, line := range strings.Split(strings.TrimRight(cmd, "\n"), "\n") {
		var row strings.Builder
		cur := float32(0)
		put := func(piece string, spaces int) {
			pw := measure(piece)
			if cur > 0 && cur+pw > usable {
				rows = append(rows, strings.TrimRight(row.String(), " "))
				row.Reset()
				cur = 0
			}
			row.WriteString(piece)
			row.WriteString(strings.Repeat(" ", spaces))
			cur += pw + float32(spaces)*spW
		}
		for _, part := range commandParts(line) {
			word := strings.TrimRight(part, " ")
			spaces := len(part) - len(word)
			switch {
			case fits(word):
				put(word, spaces)
			case folded:
				cut = true
				put(middleCut(word, fits), spaces)
			default:
				pieces := pathParts(word)
				for i, piece := range pieces {
					sp := 0
					if i == len(pieces)-1 {
						sp = spaces
					}
					for !fits(piece) {
						r := []rune(piece)
						n := 1
						for n < len(r) && fits(string(r[:n+1])) {
							n++
						}
						put(string(r[:n]), 0)
						piece = string(r[n:])
					}
					put(piece, sp)
				}
			}
		}
		rows = append(rows, strings.TrimRight(row.String(), " "))
	}
	if folded && len(rows) > approvalRows {
		rows = append(append(rows[:approvalRows-2:approvalRows-2], "…"), rows[len(rows)-1])
		cut = true
	}
	return rows, cut
}

// approvalRows is how many rows of a command an approval shows before the
// user asks for all of it: enough for most commands whole.
const approvalRows = 4

// approvalLong reports whether a command needs the whole-command toggle:
// folded in the room its box gives it, in the font it draws it, it leaves
// something out (commandLayout).
func approvalLong(c *ui.Context, pal *palette, cmd string, txt ui.Element) bool {
	if strings.TrimSpace(cmd) == "" {
		return false
	}
	_, cut := commandLayout(c, pal, cmd, commandUsable(c, txt), true)
	return cut
}

// approvalCommand is the command an approval runs: its folded rows until
// the user asks for all of it (commandLayout). It returns the element
// holding the command, whose width from the last frame is the room the
// command had.
func approvalCommand(c *ui.Context, pal *palette, cmd string, expanded bool) ui.Element {
	var txt ui.Element
	box := ui.Column(c).Padding(8, 12, 8).Radius(radL).Background(pal.term)
	if pal.termEdge.A > 0 {
		box.Border(1, pal.termEdge)
	}
	box.Children(func() {
		ui.Row(c).Gap(8).AlignItems(ui.Start).Children(func() {
			ui.Text(c, "$").FontSize(12).Font(pal.mono).TextColor(pal.termText.Alpha(0.45)).Shrink(0)
			// The column is named the whole command: the rows it splits
			// into are for the eyes, the name for a screen reader (and a
			// test looking the command up).
			txt = ui.Column(c).Grow(1).MinWidth(0).Label(cmd)
			rows, _ := commandLayout(c, pal, cmd, commandUsable(c, txt), !expanded)
			txt.Children(func() {
				for i, row := range rows {
					if row == "" {
						row = " "
					}
					ui.Text(c, row).Key(fmt.Sprintf("cmd:%d", i)).FontSize(12).Font(pal.mono).LineHeight(1.45).
						TextColor(pal.termText).SingleLine().Selectable()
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
		doing = tx(toolVerb(a.req.ToolName))
	}
	// The line says what was let through: where it writes, when the command
	// names that, else why it asked; the command itself is behind its click.
	dir := taskDir(v, tk)
	about := ""
	if to := writeTarget(cmd); to != "" {
		about = tx("写到 ") + placeText(to, dir)
	}
	if about == "" {
		about = oneLine(why)
	}
	if about == "" {
		about = workPaths(oneLine(doing), dir)
	}
	tk.decidedN++
	tk.decided = append(tk.decided, decision{turn: decisionTurn(tk, a.req.CallID), call: a.req.CallID,
		choice: choice, doing: doing, command: cmd != "", text: "你" + choice + "了：" + clip(about, 80), n: tk.decidedN})
}

// decision is one answer the user gave on an approval, the turn it belongs
// to (the message that started it), the call it answered, and its place
// among the task's answers: two answers of one turn may read the same.
// choice is the answer (允许, 拒绝) and doing what it answered, the command
// whole (command says it is one); text is the line the conversation keeps
// of it.
type decision struct {
	turn, call, text string
	choice, doing    string
	command          bool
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
// tick) and, last among them, 自己写一个答案, which opens the one line to
// type it in (a single pick it stands in for); a question with no options
// is answered on that line alone. 提交 sends them all, the card's last
// control. foot is what a place adds over 提交.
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
			ui.Text(c, tx("想先问你")).FontSize(13.5).Bold()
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
				if len(qq.Options) == 0 {
					textField(c, pal, &q.custom[i], btnM, true).Placeholder(tx("写下你的答案"))
					return
				}
				for j, o := range qq.Options {
					on := q.choice[i] == j
					if qq.MultiSelect {
						on = q.multi[i][j]
					}
					if optionRow(c, pal, j, o.Label, o.Description, on, qq.MultiSelect) {
						if qq.MultiSelect {
							q.multi[i][j] = !q.multi[i][j]
						} else {
							q.choice[i] = j
						}
					}
				}
				own := ownAnswer(q, i)
				if optionRow(c, pal, len(qq.Options), tx("自己写一个答案"), "", own, qq.MultiSelect) {
					if qq.MultiSelect {
						q.multi[i] = append(q.multi[i][:len(qq.Options)], !own)
					} else {
						q.choice[i] = len(qq.Options)
					}
				}
				if own {
					textField(c, pal, &q.custom[i], btnM, true).Placeholder(tx("写下你的答案")).Label(tx("你的答案"))
				}
			})
		}
		if foot != nil {
			foot(c, pal)
		}
		ui.Row(c).Padding(2, 0, 0).Gap(8).AlignItems(ui.Center).Children(func() {
			if q.term != nil {
				// A terminal session's: its own dialog can take it instead.
				defer func() {
					ui.Spacer(c)
					if button(c, btnSecondary, tx("在终端里回答")).Clicked() {
						select {
						case q.answer <- nil:
							q.answered = true
						default:
						}
					}
				}()
			}
			if !answersReady(q) {
				usableButton(c, btnPrimary, tx("提交"), false)
			} else if s.slipButton(c, pal, q, tx("提交")).Clicked() {
				submitAnswers(q)
				if _, tk := s.taskForSession(q.req.SessionID); tk != nil {
					focusInput = &tk.input
				}
			}
		})
	})
}

// answersReady reports whether a question's slip can be sent: an answer of
// the user's own that was asked for and is still empty holds 提交 (and ⌘↵)
// back, for it would send nothing for that question.
func answersReady(q *question) bool {
	for i, qq := range q.req.Questions {
		if (len(qq.Options) == 0 || ownAnswer(q, i)) && strings.TrimSpace(q.custom[i]) == "" {
			return false
		}
	}
	return true
}

// ownAnswer reports whether question i is to be answered in the user's own
// words: its 自己写一个答案 picked (one past its options) or ticked.
func ownAnswer(q *question, i int) bool {
	n := len(q.req.Questions[i].Options)
	if q.req.Questions[i].MultiSelect {
		return len(q.multi[i]) > n && q.multi[i][n]
	}
	return q.choice[i] == n
}

// submitAnswers sends the answers picked and typed on a question's slip,
// once; the slip leaves at once (answered).
func submitAnswers(q *question) {
	var out []alrt.Answer
	for i, qq := range q.req.Questions {
		a := alrt.Answer{ID: qq.ID}
		if len(qq.Options) == 0 || ownAnswer(q, i) {
			a.Custom = strings.TrimSpace(q.custom[i])
		}
		switch {
		case qq.MultiSelect:
			for j, on := range q.multi[i] {
				if on && j < len(qq.Options) {
					a.Selected = append(a.Selected, qq.Options[j].Label)
				}
			}
		case q.choice[i] >= 0 && q.choice[i] < len(qq.Options):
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
