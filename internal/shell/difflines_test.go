package shell

import (
	"fmt"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/linediff"
)

// TestDiffContrast holds a diff's lines to what words on a tint need: the
// ink of an added or removed line, and of the words that changed within it,
// reads at 4.5:1 on the ground it lies on, in either mode.
func TestDiffContrast(t *testing.T) {
	for _, in := range institutions {
		for _, dark := range []bool{false, true} {
			l := lookFor(app.Appearance{Accent: in.hex}, dark)
			th, pal := l.theme, &l.pal
			col := diffColorsOf(th, pal)
			mode := map[bool]string{false: "light", true: "dark"}[dark]
			check := func(what string, ink, ground ui.Color) {
				t.Helper()
				if c := contrast(ink, ground); c < 4.5 {
					t.Fatalf("%s %s: %s on %s reads %s, contrast %.2f", in.name, mode, what,
						hexOf(ink), hexOf(ground), c)
				}
			}
			// The line's own ground, and the deeper one of a changed word.
			check("an added line", col.addInk, col.addBg.Over(pal.code))
			check("a removed line", col.delInk, col.delBg.Over(pal.code))
			check("a changed word added", col.addInk, col.addWord.Over(pal.code))
			check("a changed word removed", col.delInk, col.delWord.Over(pal.code))
			check("a step's count", inkOn(th, pal.done, pal.content), pal.content)
			check("a step's loss", inkOn(th, th.Danger, pal.content), pal.content)
		}
	}
}

// TestDiffItemsFoldAndOpen: a change longer than diffFold folds, its note
// counting the changed lines it leaves; the gap between two hunks stands
// for the lines it leaves out until a click opens it.
func TestDiffItemsFoldAndOpen(t *testing.T) {
	var old, next []string
	for i := 0; i < 60; i++ {
		old = append(old, fmt.Sprintf("line %d", i))
		next = append(next, fmt.Sprintf("changed %d", i))
	}
	lines := linediff.Lines(strings.Join(old, "\n"), strings.Join(next, "\n"))
	d := diffDraw{lines: lines, key: "k", open: map[string]bool{}, context: diffCtx, fold: diffFold}
	items := diffItems(d)
	last := items[len(items)-1]
	if last.line != -2 {
		t.Fatalf("the diff does not fold, it ends on %+v", last)
	}
	if added, removed := linediff.Count(lines); last.rest != added+removed-diffFold {
		t.Errorf("the fold leaves %d lines, want %d", last.rest, added+removed-diffFold)
	}
	d.open["k:all"] = true
	if got := diffItems(d); got[len(got)-1].line == -2 {
		t.Errorf("the diff still folds once opened")
	}

	// Two changes far apart leave the lines between them out.
	var a, b []string
	for i := 0; i < 30; i++ {
		a = append(a, fmt.Sprintf("line %d", i))
		b = append(b, fmt.Sprintf("line %d", i))
	}
	b[0], b[29] = "first", "last"
	gapped := diffDraw{lines: linediff.Lines(strings.Join(a, "\n"), strings.Join(b, "\n")),
		key: "g", open: map[string]bool{}, context: diffCtx}
	var gap *diffItem
	for i, it := range diffItems(gapped) {
		if it.line == -1 {
			gap = &diffItems(gapped)[i]
		}
	}
	if gap == nil || gap.key == "" {
		t.Fatalf("the lines between the hunks are not left out, or cannot open")
	}
	// Two changes of one line each at either end, three lines of context
	// around them: the 22 lines between are left out.
	if gap.gap != 22 {
		t.Errorf("the gap stands for %d lines, want 22", gap.gap)
	}
	gapped.open[gap.key] = true
	shown := 0
	for _, it := range diffItems(gapped) {
		if it.line == -1 {
			t.Errorf("the gap is still left out once opened")
		}
		shown++
	}
	if shown != len(gapped.lines) {
		t.Errorf("the opened diff shows %d of its %d lines", shown, len(gapped.lines))
	}
}

// TestDiffLinesKeepTheCodeFont: a line whose words changed is drawn in the
// code font, the same as every other line of a diff, so that it starts at
// the same x and is as wide as an unchanged line of as many characters. No
// line of a diff is laid out in the text face.
func TestDiffLinesKeepTheCodeFont(t *testing.T) {
	s, tt := newShell(t)
	tt.SetSize(1100, 760)
	v := taskPage(t, s, t.TempDir())
	r := &ev{sid: "chat-font"}
	r.status(s, "running")
	r.user(s, "把问候改成全称")
	openPage(s, v, "chat-font")
	old := "package greet\nreturn \"hi\"\n// hello there\n"
	next := "package greet\nreturn \"hello\"\n// hello there\n"
	r.tool(s, "e1", "edit",
		fmt.Sprintf(`{"file_path":"greet.go","old_string":%q,"new_string":%q}`, old, next), "ok", true)
	// The turn is over, so its work is one line; the step under it opens the
	// diff.
	r.status(s, "idle")
	s.mu.Lock()
	tk := v.tasks["chat-font"]
	for _, e := range tk.session.Entries {
		// The turn's work is one folded line over its steps, and a step
		// opens its own card.
		tk.open["log:"+e.Key] = true
		tk.open["fold:"+e.Key] = true
		tk.open["step:"+e.Key] = true
	}
	s.mu.Unlock()
	tt.Frame()

	rect := func(text string) ui.Rect {
		t.Helper()
		box, ok := tt.Find(text)
		if !ok {
			t.Fatalf("the diff shows no %q; texts: %v", text, tt.Texts())
		}
		return box
	}
	added := rect(`return "hello"`) // 14 characters, its words changed
	removed := rect(`return "hi"`)  // 11 characters, its words changed
	same := rect(`// hello there`)  // 14 characters, unchanged
	near := func(a, b float32) bool { return a-b < 0.5 && b-a < 0.5 }
	if !near(added.X, same.X) || !near(removed.X, same.X) {
		t.Errorf("the changed lines start at %v and %v, the unchanged one at %v", added.X, removed.X, same.X)
	}
	if !near(added.W, same.W) {
		t.Errorf("the changed line is %v wide, the unchanged one of as many characters %v", added.W, same.W)
	}
}
