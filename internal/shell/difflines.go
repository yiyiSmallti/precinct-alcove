package shell

import (
	"fmt"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/linediff"
)

// The diff, drawn the one way wherever it shows: a step's edit in the
// conversation, a patch beside a terminal, a task's whole diff in the
// overlay. A head names the file and what it gained and lost; under it its
// lines, in two columns of numbers, the added ones on the done tone and the
// removed ones on danger, the words that changed within them deeper still.
// The lines between two hunks are left out until a click opens them, and a
// long change folds after diffFold of them.

const (
	diffFont  = 11.5
	diffLead  = 1.5
	diffRowH  = 18
	diffSignW = 14
	// diffFold is as many changed lines as a preview shows before the rest
	// folds behind 展开剩下 N 行.
	diffFold = 30
	// diffCtx is as many unchanged lines as a hunk keeps on either side.
	diffCtx = 3
)

// diffDraw is one diff as a page draws it.
type diffDraw struct {
	lines []linediff.Line
	// path names the file in the head, workspace relative; "" draws no head.
	path string
	// noHead leaves the head out where the line above already names the
	// file and says what changed in it: a step's own row does, so its diff
	// does not say the name a second time.
	noHead bool
	// dir is where path is relative to, and ws the workspace 打开 opens it
	// in; ws "" draws no way to open it.
	dir, ws string
	// key names this diff in open, which holds what the reader opened in
	// it: the gaps between its hunks, and the rest of one past the fold.
	key  string
	open map[string]bool
	// context is how many unchanged lines each hunk keeps around it; 0
	// draws the lines as they come, as a patch already cut them.
	context int
	// fold is how many changed lines show before the rest folds; 0 for all.
	fold int
	// pick makes a numbered line take a click, reporting the line a comment
	// counts by, and label names its row; ground is the ground a line takes
	// over its own (the ones a comment is on, or the range being picked).
	pick   func(l linediff.Line)
	label  func(l linediff.Line) string
	ground func(l linediff.Line) ui.Color
	// afterAll draws under the whole diff, as the box a comment on it is
	// written in: under the lines, so that it keeps the width it needs and
	// does not scroll with them.
	afterAll func()
}

// diffColors is what a diff's lines are drawn in: the ground both kinds
// take, the deeper ground of the words that changed, and those words on it.
type diffColors struct {
	addBg, delBg     ui.Color
	addWord, delWord ui.Color
	addInk, delInk   ui.Color
	addTone, delTone ui.Color
	same             ui.Color
}

func diffColorsOf(th *ui.Theme, pal *palette) diffColors {
	add, del := pal.editor.added, pal.editor.deleted
	if add == (ui.Color{}) {
		add = pal.done
	}
	if del == (ui.Color{}) {
		del = th.Danger
	}
	same := th.Text.Mix(th.TextMuted, 0.45)
	if pal.editor.text != (ui.Color{}) {
		same = inkOn(th, pal.editor.text.Mix(th.TextMuted, 0.45), pal.code)
	}
	return diffColors{
		addBg:   add.Alpha(0.12),
		delBg:   del.Alpha(0.12),
		addWord: add.Alpha(0.28),
		delWord: del.Alpha(0.28),
		addInk:  inkOn(th, add, add.Alpha(0.28).Over(pal.code)),
		delInk:  inkOn(th, del, del.Alpha(0.28).Over(pal.code)),
		addTone: inkOn(th, add, pal.code),
		delTone: inkOn(th, del, pal.code),
		same:    same,
	}
}

// diffItem is one row a diff draws: a line of it, a gap its hunks leave
// out, or the note that the rest of it folded.
type diffItem struct {
	line int    // the line's index; -1 for a gap, -2 for the fold's note
	gap  int    // the lines a gap stands for
	key  string // the gap's state key in open; "" for one that cannot open
	rest int    // the changed lines the fold leaves, for its note
}

// diffItems is what a diff shows, in the order it reads.
func diffItems(d diffDraw) []diffItem {
	var items []diffItem
	add := func(from, to int) {
		for i := from; i < to && i < len(d.lines); i++ {
			if d.lines[i].Kind == linediff.Gap {
				items = append(items, diffItem{line: -1, gap: d.lines[i].Omitted})
				continue
			}
			items = append(items, diffItem{line: i})
		}
	}
	if d.context <= 0 {
		add(0, len(d.lines))
	} else {
		end := 0
		for i, h := range linediff.Hunks(d.lines, d.context) {
			if h.Skip > 0 {
				key := fmt.Sprintf("%s:gap:%d", d.key, i)
				if d.open[key] {
					add(end, h.From)
				} else {
					items = append(items, diffItem{line: -1, gap: h.Skip, key: key})
				}
			}
			add(h.From, h.To)
			end = h.To
		}
	}
	if d.fold <= 0 || d.open[d.key+":all"] {
		return items
	}
	shown := 0
	for i, it := range items {
		if it.line < 0 || d.lines[it.line].Kind == linediff.Same {
			continue
		}
		if shown == d.fold {
			rest := 0
			for _, r := range items[i:] {
				if r.line >= 0 && d.lines[r.line].Kind != linediff.Same {
					rest++
				}
			}
			return append(items[:i], diffItem{line: -2, rest: rest})
		}
		shown++
	}
	return items
}

// drawDiff draws a diff: its head, then its lines.
func (s *Shell) drawDiff(c *ui.Context, pal *palette, d diffDraw) {
	t := c.Theme()
	added, removed := linediff.Count(d.lines)
	// Both columns take the same width, so a number in one sits on the same
	// line as the number beside it however many digits each side has.
	oldW, newW := diffNums(d.lines)
	oldW = max(oldW, newW)
	newW = oldW
	col := diffColorsOf(t, pal)
	well(c, pal).Clip().Children(func() {
		if d.path != "" && !d.noHead {
			s.diffHead(c, pal, d, added, removed)
		}
		if len(d.lines) == 0 {
			ui.Text(c, tx("没有改动")).FontSize(12).TextColor(t.TextMuted).Padding(8, 8)
			return
		}
		ui.ScrollHorizontal(c).AlignSelf(ui.Stretch).Children(func() {
			ui.Column(c).Shrink(0).Padding(4, 8, 4).Children(func() {
				for _, it := range diffItems(d) {
					switch {
					case it.line == -2:
						diffMore(c, pal, d, it.rest)
					case it.line == -1:
						diffGap(c, pal, d, it)
					default:
						diffLine(c, pal, &col, d, it.line, oldW, newW)
					}
				}
			})
		})
		if d.afterAll != nil {
			ui.Column(c).Padding(0, 8, 4).Children(d.afterAll)
		}
	})
}

// diffHead names the file a diff is of: its path, what it gained and lost,
// and a way to open it.
func (s *Shell) diffHead(c *ui.Context, pal *palette, d diffDraw, added, removed int) {
	t := c.Theme()
	ui.Row(c).Height(28).Padding(0, 8, 0, 4).Gap(8).AlignItems(ui.Center).
		BorderWidth(0, 0, 1, 0).BorderColor(pal.hairline).Children(func() {
		fileTypeIcon(c, pal, d.path, 12)
		ui.Text(c, d.path).FontSize(11.5).TextColor(t.TextMuted).SingleLine().
			Ellipsis("…").Grow(1).MinWidth(0).Selectable()
		fileTypeTag(c, pal, d.path)
		changeStat(c, pal, pal.code, added, removed)
		if s.OpenPath != nil && d.ws != "" {
			if smallButton(c, btnGhost, tx("打开")).Key("open").Clicked() {
				s.openPath(d.ws, absIn(d.dir, d.path))
			}
		}
	})
}

// diffLine draws one line of a diff: its two numbers, its sign, and its
// words.
func diffLine(c *ui.Context, pal *palette, col *diffColors, d diffDraw, i int, oldW, newW float32) {
	l := d.lines[i]
	ink, bg, sign, tone := col.same, ui.Transparent, " ", ui.Transparent
	switch l.Kind {
	case linediff.Add:
		ink, bg, sign, tone = col.addInk, col.addBg, "+", col.addTone
	case linediff.Del:
		ink, bg, sign, tone = col.delInk, col.delBg, "−", col.delTone
	}
	r := ui.Row(c).Key(fmt.Sprintf("dl:%d", i)).Height(diffRowH).AlignItems(ui.Center)
	switch {
	case d.ground != nil && d.ground(l).A > 0:
		diffGround(r, d.ground(l))
	case bg.A > 0:
		diffGround(r, bg)
	}
	if n := l.Number(); d.pick != nil && n > 0 {
		r.Cursor(ui.CursorPointer).Focusable()
		if d.label != nil {
			r.Label(d.label(l))
		}
		if r.Clicked() {
			d.pick(l)
		}
	}
	r.Children(func() {
		// The margin is three fixed columns, the old number, the new and
		// the sign, ruled off from the words: a removed line's number
		// stands in the first, an added one's in the second, and every
		// sign in the third, whatever the line.
		ui.Row(c).Height(diffRowH).Shrink(0).AlignItems(ui.Center).Padding(0, 8, 0, 0).
			BorderWidth(0, 1, 0, 0).BorderColor(pal.hairline).Children(func() {
			diffNum(c, pal, l.Old, oldW)
			diffNum(c, pal, l.New, newW)
		})
		ui.Text(c, sign).FontSize(diffFont).Font(pal.mono).TextColor(tone).Width(diffSignW + 4).
			TextAlign(ui.Center).Shrink(0)
		switch {
		case len(l.Spans) > 0:
			word := col.same
			switch l.Kind {
			case linediff.Add:
				word = col.addWord
			case linediff.Del:
				word = col.delWord
			}
			// The runs keep the line's own font and lead, so that a line
			// whose words changed reads as wide as one that did not.
			ui.RichText(c, diffSpans(l.Spans, ink, word, pal.mono)...).
				LineHeight(diffLead).NoWrap().Shrink(0)
		default:
			ui.Text(c, l.Text).FontSize(diffFont).Font(pal.mono).LineHeight(diffLead).
				TextColor(ink).NoWrap().Shrink(0)
		}
	})
}

// diffNum is a line number in a diff's margin: mono, of one width, faint.
func diffNum(c *ui.Context, pal *palette, n int, w float32) {
	s := ""
	if n > 0 {
		s = strconv.Itoa(n)
	}
	ui.Text(c, s).FontSize(diffFont - 0.5).Font(pal.mono).TextColor(pal.subtle).Width(w).
		TextAlign(ui.End).FontFeatures("tnum").Shrink(0)
}

// diffSpans is a line's words in the code font and its ink, the runs
// that changed on the deeper ground of its tone.
func diffSpans(spans []linediff.Span, ink, word ui.Color, mono string) []ui.Span {
	out := make([]ui.Span, 0, len(spans))
	for _, sp := range spans {
		span := ui.Span{Text: sp.Text, Font: mono, Size: diffFont, Color: ink}
		if sp.Changed {
			span.Background, span.Radius = word, 2
		}
		out = append(out, span)
	}
	return out
}

// diffGap is a run of lines two hunks leave out: said, and opened on a
// click when the diff has the lines to open.
func diffGap(c *ui.Context, pal *palette, d diffDraw, it diffItem) {
	r := ui.Row(c).Key("gap:"+it.key).Height(diffRowH).Padding(0, 4).AlignItems(ui.Center).Radius(radS)
	if it.key != "" && d.open != nil {
		r.Cursor(ui.CursorPointer).Focusable().Label(fmt.Sprintf(tx("省略 %d 行"), it.gap))
		if r.Hovered() {
			r.Background(pal.hover)
		}
		if r.Clicked() {
			d.open[it.key] = true
		}
	}
	r.Children(func() {
		ui.Text(c, fmt.Sprintf(tx("⋯ 省略 %d 行"), it.gap)).FontSize(diffFont).TextColor(pal.subtle)
	})
}

// diffMore is the note a folded diff ends on: how many changed lines it
// left, and a click to show them.
func diffMore(c *ui.Context, pal *palette, d diffDraw, rest int) {
	if d.open == nil {
		ui.Text(c, fmt.Sprintf(tx("⋯ 还有 %d 行改动"), rest)).FontSize(diffFont).TextColor(pal.subtle).Padding(4, 4)
		return
	}
	ui.Row(c).Height(diffRowH+6).Padding(0, 2).AlignItems(ui.Center).Children(func() {
		if smallButton(c, btnGhost, fmt.Sprintf(tx("展开剩下 %d 行"), rest)).Clicked() {
			d.open[d.key+":all"] = true
		}
	})
}

// diffGround paints a line's ground across the width the reader sees, so
// that a tint runs to the edge of the diff however far it scrolls.
func diffGround(r ui.Element, ground ui.Color) {
	if ground.A == 0 {
		return
	}
	r.Draw(func(p *ui.Painter, box ui.Rect) {
		v := p.Visible()
		if w := v.X + v.W - box.X; w > 0 {
			p.Fill(ui.Rect{X: box.X, Y: box.Y, W: w, H: box.H}, ground, 0)
		}
	})
}

// diffNums is how wide the two columns of a diff's numbers need to be.
func diffNums(lines []linediff.Line) (oldW, newW float32) {
	oldest, newest := 0, 0
	for _, l := range lines {
		oldest = max(oldest, l.Old)
		newest = max(newest, l.New)
	}
	return diffNumW(oldest), diffNumW(newest)
}

// diffNumW is a column wide enough for n, its digits and the room a reader
// needs between two columns.
func diffNumW(n int) float32 {
	digits := 1
	for n >= 10 {
		n /= 10
		digits++
	}
	return float32(digits)*6.6 + 8
}

// changeStat is lines added and removed: +N in the done tone and −M in
// danger, in figures of one width, on the ground they lie on.
func changeStat(c *ui.Context, pal *palette, ground ui.Color, added, removed int) {
	t := c.Theme()
	if added == 0 && removed == 0 {
		return
	}
	var spans []ui.Span
	if added > 0 {
		spans = append(spans, ui.Span{Text: "+" + strconv.Itoa(added), Size: 11.5, Features: "tnum",
			Color: inkOn(t, pal.done, ground)})
	}
	if removed > 0 {
		text := "−" + strconv.Itoa(removed)
		if added > 0 {
			text = " " + text
		}
		spans = append(spans, ui.Span{Text: text, Size: 11.5, Features: "tnum",
			Color: inkOn(t, t.Danger, ground)})
	}
	ui.RichText(c, spans...).Shrink(0)
}

// changeSummary is a task's files and the lines they gained and lost, as
// the title bar says them: 2 个文件 +6 −1.
func changeSummary(c *ui.Context, pal *palette, ground ui.Color, files, added, removed int) {
	t := c.Theme()
	spans := []ui.Span{{Text: txn("%d 个文件", files), Size: 12.5, Features: "tnum", Color: t.Text}}
	if added > 0 {
		spans = append(spans, ui.Span{Text: " +" + strconv.Itoa(added), Size: 12.5, Features: "tnum",
			Color: inkOn(t, pal.done, ground)})
	}
	if removed > 0 {
		spans = append(spans, ui.Span{Text: " −" + strconv.Itoa(removed), Size: 12.5, Features: "tnum",
			Color: inkOn(t, t.Danger, ground)})
	}
	ui.RichText(c, spans...).Shrink(0)
}

// inkOn is a tone's words on a ground: the tone, mixed toward the text
// until it reads at 4.5:1 there.
func inkOn(th *ui.Theme, tone, ground ui.Color) ui.Color {
	ink := tone
	for i := 0; i < 20 && contrast(ink, ground) < 4.5; i++ {
		ink = ink.Mix(th.Text, 0.1)
	}
	return ink
}

// diffOfText draws an edit: the lines its old and new text differ in, under
// a head naming the file, unless the row above already names it.
func (s *Shell) diffOfText(c *ui.Context, pal *palette, v *wsView, tk *taskView, dir, path, key, old, new string, noHead bool) {
	s.diffOf(c, pal, v, tk, diffDraw{
		lines:   linediff.Lines(old, new),
		path:    relTo(dir, path),
		noHead:  noHead,
		dir:     dir,
		ws:      v.ws.ID,
		key:     key,
		context: diffCtx,
		fold:    diffFold,
	})
}

// diffOfPatch draws a unified diff, as a step that applies a patch shows
// one: its hunks' lines, with the ones between them left out.
func (s *Shell) diffOfPatch(c *ui.Context, pal *palette, v *wsView, tk *taskView, dir, path, key, patch string, noHead bool) {
	if path == "" {
		path = patchPath(patch)
	}
	s.diffOf(c, pal, v, tk, diffDraw{
		lines:  linediff.Patch(patch),
		path:   relTo(dir, path),
		noHead: noHead,
		dir:    dir,
		ws:     v.ws.ID,
		key:    key,
		fold:   diffFold,
	})
}

// diffOf draws a diff whose state lives with the task's steps.
func (s *Shell) diffOf(c *ui.Context, pal *palette, v *wsView, tk *taskView, d diffDraw) {
	d.open = tk.open
	if d.path == "" {
		d.path = tx("改动")
	}
	s.drawDiff(c, pal, d)
}

// patchPath is the file a patch names, when the step's arguments do not.
func patchPath(patch string) string {
	for _, l := range strings.Split(patch, "\n") {
		switch {
		case strings.HasPrefix(l, "+++ b/"):
			return strings.TrimPrefix(l, "+++ b/")
		case strings.HasPrefix(l, "+++ "):
			return strings.TrimPrefix(l, "+++ ")
		case strings.HasPrefix(l, "*** Update File: "):
			return strings.TrimPrefix(l, "*** Update File: ")
		case strings.HasPrefix(l, "*** Add File: "):
			return strings.TrimPrefix(l, "*** Add File: ")
		}
	}
	return ""
}

// openTaskChanges opens the whole of a task's changes: the diff of its
// worktree, or of its session layer when it has one instead.
func (s *Shell) openTaskChanges(v *wsView, tk *taskView) {
	if tk.meta.Worktree != nil {
		s.openTaskDiff(v.ws.ID, tk.meta.ID)
		return
	}
	if s.App.LayerStatus(v.ws.ID, tk.meta.ID).Layer != nil {
		s.openLayerDiff(v.ws.ID, tk.meta.ID, taskTitle(tk))
	}
}

// openTaskChangesAt opens a task's changes at one of its files: a row of the
// rail's 改动 opens that file's diff, not the file. The path is the one the
// tool call named (Claude Code's is absolute); the diff names its files
// relative to the task's folder. A task with no diff to open (it edited the
// workspace in place) opens the file itself.
func (s *Shell) openTaskChangesAt(v *wsView, tk *taskView, path string) {
	dir := taskDir(v, tk)
	abs := absIn(dir, path)
	root := dir // a worktree's diff names its files from the repository's top
	if tk.meta.Worktree != nil {
		root = tk.meta.Worktree.Path
	}
	at := filepath.ToSlash(filepath.Clean(relTo(root, abs)))
	switch {
	case tk.meta.Worktree != nil:
		s.diff = &diffState{ws: v.ws.ID, taskID: tk.meta.ID, title: taskTitle(tk), info: *tk.meta.Worktree, at: at}
	case s.App != nil && s.App.LayerStatus(v.ws.ID, tk.meta.ID).Layer != nil:
		s.diff = &diffState{title: taskTitle(tk), layerWS: v.ws.ID, layerSession: tk.meta.ID, at: at}
	default:
		s.openPath(v.ws.ID, abs)
		return
	}
	s.reloadDiff()
}

// canShowChanges reports whether the task has a diff to open.
func (s *Shell) canShowChanges(v *wsView, tk *taskView) bool {
	return tk.meta.Worktree != nil || s.App.LayerStatus(v.ws.ID, tk.meta.ID).Layer != nil
}
