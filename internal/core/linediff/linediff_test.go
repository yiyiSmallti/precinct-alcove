package linediff

import (
	"fmt"
	"math/rand"
	"strings"
	"testing"
)

// show is a diff as a test reads it: a number per side, the sign, the text.
func show(lines []Line) []string {
	var out []string
	for _, l := range lines {
		sign := " "
		switch l.Kind {
		case Del:
			sign = "-"
		case Add:
			sign = "+"
		case Gap:
			sign = "~"
		}
		num := func(n int) string {
			if n == 0 {
				return "  "
			}
			return fmt.Sprintf("%2d", n)
		}
		if l.Kind == Gap {
			out = append(out, fmt.Sprintf("··· %d 行", l.Omitted))
			continue
		}
		out = append(out, fmt.Sprintf("%s %s %s %s", num(l.Old), num(l.New), sign, l.Text))
	}
	return out
}

func want(t *testing.T, lines []Line, want []string) {
	t.Helper()
	got := show(lines)
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("the diff reads\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

// TestDiffTwoCharacters: a line with two of its characters changed is one
// line out and one line in, and the words that changed are marked on both.
func TestDiffTwoCharacters(t *testing.T) {
	lines := Lines("hello world\nsecond line\n", "hello there\nsecond line\n")
	want(t, lines, []string{
		" 1    - hello world",
		"    1 + hello there",
		" 2  2   second line",
	})
	if added, removed := Count(lines); added != 1 || removed != 1 {
		t.Fatalf("+%d −%d, want +1 −1", added, removed)
	}
	// The pair carries its runs: "hello " both keep, the rest changed.
	if got := fmt.Sprint(lines[0].Spans); got != "[{hello  false} {world true}]" {
		t.Errorf("the removed line's runs are %s", got)
	}
	if got := fmt.Sprint(lines[1].Spans); got != "[{hello  false} {there true}]" {
		t.Errorf("the added line's runs are %s", got)
	}
	// A word-level diff keeps the spaces and words both lines have, and
	// marks only the words that differ.
	if got := fmt.Sprint(Lines("a b c", "a x c")[0].Spans); got != "[{a  false} {b true} { c false}]" {
		t.Errorf("the runs of a replaced word are %s", got)
	}
}

// TestDiffInsertThreeLines: three lines put in the middle of a text are
// three lines added, with the lines they went between as their context.
func TestDiffInsertThreeLines(t *testing.T) {
	lines := Lines("a\nz\n", "a\nb\nc\nd\nz\n")
	want(t, lines, []string{
		" 1  1   a",
		"    2 + b",
		"    3 + c",
		"    4 + d",
		" 2  5   z",
	})
	if added, removed := Count(lines); added != 3 || removed != 0 {
		t.Fatalf("+%d −%d, want +3 −0", added, removed)
	}
	hunks := Hunks(lines, 3)
	if len(hunks) != 1 || hunks[0].From != 0 || hunks[0].To != 5 || hunks[0].Skip != 0 {
		t.Fatalf("the hunks are %+v, want the whole diff as one", hunks)
	}
}

// TestDiffDeleteFirstLine: a line taken off the top is one line removed,
// numbered in the old text only.
func TestDiffDeleteFirstLine(t *testing.T) {
	lines := Lines("first\nsecond\nthird\n", "second\nthird\n")
	want(t, lines, []string{
		" 1    - first",
		" 2  1   second",
		" 3  2   third",
	})
	if added, removed := Count(lines); added != 0 || removed != 1 {
		t.Fatalf("+%d −%d, want +0 −1", added, removed)
	}
}

// TestDiffEmptyToContent: an empty text to one with lines is all added.
func TestDiffEmptyToContent(t *testing.T) {
	lines := Lines("", "one\ntwo\n")
	want(t, lines, []string{
		"    1 + one",
		"    2 + two",
	})
	if added, removed := Count(lines); added != 2 || removed != 0 {
		t.Fatalf("+%d −%d, want +2 −0", added, removed)
	}
	if hunks := Hunks(lines, 3); len(hunks) != 1 || hunks[0].Skip != 0 {
		t.Fatalf("the hunks are %+v, want one with nothing left out", hunks)
	}
}

// TestDiffContentToEmpty: a text to an empty one is all removed.
func TestDiffContentToEmpty(t *testing.T) {
	lines := Lines("one\ntwo\nthree\n", "")
	want(t, lines, []string{
		" 1    - one",
		" 2    - two",
		" 3    - three",
	})
	if added, removed := Count(lines); added != 0 || removed != 3 {
		t.Fatalf("+%d −%d, want +0 −3", added, removed)
	}
}

// TestHunksLeaveOutTheMiddle: a change at either end of a long text shows
// with three lines of context each, and the lines between them left out.
func TestHunksLeaveOutTheMiddle(t *testing.T) {
	var old, next []string
	for i := 1; i <= 40; i++ {
		old = append(old, fmt.Sprintf("line %d", i))
		next = append(next, fmt.Sprintf("line %d", i))
	}
	next[0] = "new first"
	next[39] = "new last"
	lines := Lines(strings.Join(old, "\n"), strings.Join(next, "\n"))
	hunks := Hunks(lines, 3)
	if len(hunks) != 2 {
		t.Fatalf("the hunks are %+v, want two", hunks)
	}
	first, second := hunks[0], hunks[1]
	if first.Skip != 0 || first.From != 0 || first.To-first.From != 5 {
		t.Errorf("the first hunk is %+v, want the change and 3 lines after it", first)
	}
	if second.Skip == 0 {
		t.Errorf("the second hunk skips nothing")
	}
	// Opening the gap shows the lines the second hunk left out, which are
	// as many as it says it skips.
	if gap := second.From - first.To; gap != second.Skip {
		t.Errorf("the gap between the hunks is %d lines, the hunk skips %d", gap, second.Skip)
	}
}

// TestDiffIsALineDiffOfBothTexts checks every diff it makes of random
// texts: its unchanged and removed lines read the old text, its unchanged
// and added lines read the new one, one number to a line, no line twice.
func TestDiffIsALineDiffOfBothTexts(t *testing.T) {
	rnd := rand.New(rand.NewSource(1))
	words := []string{"alpha", "beta", "gamma", "delta", "", "x"}
	for range 300 {
		text := func() []string {
			var out []string
			for range rnd.Intn(9) {
				out = append(out, words[rnd.Intn(len(words))])
			}
			// A text neither begins nor ends with an empty line, so that
			// its lines read the same once joined.
			for len(out) > 0 && out[len(out)-1] == "" {
				out = out[:len(out)-1]
			}
			return out
		}
		a, b := text(), text()
		lines := Lines(strings.Join(a, "\n"), strings.Join(b, "\n"))
		var old, next []string
		oldN, newN := 0, 0
		for _, l := range lines {
			if l.Kind != Add {
				oldN++
				if l.Old != oldN {
					t.Fatalf("the old line %d is numbered %d in %v", oldN, l.Old, show(lines))
				}
				old = append(old, l.Text)
			}
			if l.Kind != Del {
				newN++
				if l.New != newN {
					t.Fatalf("the new line %d is numbered %d in %v", newN, l.New, show(lines))
				}
				next = append(next, l.Text)
			}
		}
		if read(old) != read(a) {
			t.Fatalf("the diff reads the old text %q, its diff has %q\n%s", a, old, strings.Join(show(lines), "\n"))
		}
		if read(next) != read(b) {
			t.Fatalf("the diff reads the new text %q, its diff has %q\n%s", b, next, strings.Join(show(lines), "\n"))
		}
		// A diff of two texts keeps as many lines as a longest run of the
		// lines they share: no more removed and added than that.
		added, removed := Count(lines)
		if shared := lcs(a, b); added+removed != len(a)+len(b)-2*shared {
			t.Fatalf("the diff takes %d out and %d in of %q and %q, whose longest shared run is %d", removed, added, a, b, shared)
		}
	}
}

// read is a text's lines as one string, a trailing empty line kept: two
// texts a diff cannot tell apart read the same.
func read(lines []string) string { return strings.Join(lines, "\n") + "\n·" }

// lcs is the length of the longest run of lines a and b share.
func lcs(a, b []string) int {
	keep := make([]int, len(b)+1)
	for i := len(a) - 1; i >= 0; i-- {
		next := make([]int, len(b)+1)
		for j := len(b) - 1; j >= 0; j-- {
			if a[i] == b[j] {
				next[j] = keep[j+1] + 1
			} else if keep[j] >= next[j+1] {
				next[j] = keep[j]
			} else {
				next[j] = next[j+1]
			}
		}
		keep = next
	}
	return keep[0]
}

// TestPatchReadsUnifiedDiff: a patch's hunks carry the numbers their
// headers give, the lines between two hunks are a gap, and the words that
// changed within a replaced line are marked.
func TestPatchReadsUnifiedDiff(t *testing.T) {
	patch := `diff --git a/greet.go b/greet.go
index 1234567..89abcde 100644
--- a/greet.go
+++ b/greet.go
@@ -1,3 +1,4 @@
 package main
 
-func hello() string { return "hi" }
+func hello() string { return "hello" }
+func bye() string   { return "bye" }
@@ -20,3 +21,3 @@ func other() {
 	one
-	two
+	TWO
 	three
`
	lines := Patch(patch)
	want(t, lines, []string{
		" 1  1   package main",
		" 2  2   ",
		" 3    - func hello() string { return \"hi\" }",
		"    3 + func hello() string { return \"hello\" }",
		"    4 + func bye() string   { return \"bye\" }",
		"··· 16 行",
		"20 21   \tone",
		"21    - \ttwo",
		"   22 + \tTWO",
		"22 23   \tthree",
	})
	if added, removed := Count(lines); added != 3 || removed != 2 {
		t.Fatalf("+%d −%d, want +3 −2", added, removed)
	}
	// The pair of the second hunk, "two" replaced by "TWO", carries the
	// runs that differ.
	del, add := lines[7], lines[8]
	if len(del.Spans) == 0 || len(add.Spans) == 0 {
		t.Fatalf("the pair carries no runs: %+v, %+v", del, add)
	}
	var changed []string
	for _, sp := range add.Spans {
		if sp.Changed {
			changed = append(changed, sp.Text)
		}
	}
	if strings.Join(changed, "") != "TWO" {
		t.Errorf("the added line changed %q, want \"TWO\"", strings.Join(changed, ""))
	}
}

// TestPatchNumbersFromHunks reads a patch of a new file and one of a
// deleted one: no line of the other side, and no gap before the first hunk.
func TestPatchNumbersFromHunks(t *testing.T) {
	added := Patch("@@ -0,0 +1,2 @@\n+one\n+two\n")
	want(t, added, []string{
		"    1 + one",
		"    2 + two",
	})
	removed := Patch("@@ -1,2 +0,0 @@\n-one\n-two\n")
	want(t, removed, []string{
		" 1    - one",
		" 2    - two",
	})
}
