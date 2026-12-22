package spell

import (
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf16"
)

// listed is a system whose dictionary is known.
type listed struct {
	wrong  map[string]bool
	asked  []string
	ignore map[string]bool
}

func (l *listed) Check(text string, done func([]Unit, error)) {
	l.asked = append(l.asked, text)
	var out []Unit
	rs := []rune(text)
	for i := 0; i < len(rs); {
		j := i
		for j < len(rs) && inWord(rs[j]) {
			j++
		}
		if w := string(rs[i:j]); l.wrong[w] && !l.ignore[w] {
			out = append(out, Unit{len(utf16.Encode(rs[:i])), j - i})
		}
		i = j + 1
	}
	done(out, nil)
}
func (l *listed) Suggest(string) []string { return []string{"the"} }
func (l *listed) Learn(w string) error    { return l.Ignore(w) }
func (l *listed) Ignore(w string) error   { l.ignore[w] = true; return nil }

func found(t *testing.T, c *Checker, text string) []string {
	t.Helper()
	var out []string
	called := false
	c.Check(text, func(fn func()) { fn() }, func(rs []Range, err error) {
		called = true
		if err != nil {
			t.Fatal(err)
		}
		for _, r := range rs {
			out = append(out, text[r.Start:r.End])
		}
	})
	if !called {
		t.Fatal("no answer")
	}
	return out
}

func TestSpellSkipsCodeAndLinks(t *testing.T) {
	sys := &listed{wrong: map[string]bool{"teh": true}, ignore: map[string]bool{}}
	c := NewChecker(sys)
	for text, want := range map[string]int{
		"teh cat":                         1,
		"使用teh工具，teh。":                    2,
		"(teh) \"teh\" teh's teh.":        3, // the fake does not know "teh's"
		"`teh` and ``a ` teh``":           0,
		"```\nteh\n```\nteh":              1,
		"~~~go\nteh\n```\nteh\n~~~":       0,
		"para\n\n    teh\n\nteh":          1,
		"- item\n\n    teh":               1,
		"[teh](https://x.y/teh)":          1,
		"[teh]: https://x.y":              0,
		"<https://a.b/teh> <b>teh</b>":    1,
		"https://a.b/teh a/teh teh.go":    0,
		"teh_name tehName TEH @teh #teh":  0,
		"---\ntitle: teh\n---\nteh":       1,
		"@「文件 teh b.md」 teh":              1,
		"一`teh`二":                         0,
		"**teh** _teh_":                   1,
		"1. teh\n   teh\n\n\tteh":         3,
		"emoji 😀 teh":                     1,
		"unclosed ` teh":                  1,
		"[a][teh] ![teh](teh.png) x teh)": 2,
	} {
		if got := found(t, c, text); len(got) != want {
			t.Errorf("%q: %q, want %d", text, got, want)
		}
		if m := Mask(text); len(m) != len(text) || strings.Count(m, "\n") != strings.Count(text, "\n") {
			t.Errorf("%q: the mask moved: %q", text, m)
		}
	}
}

func TestSpellChecksOnlyNewLines(t *testing.T) {
	sys := &listed{wrong: map[string]bool{"teh": true}, ignore: map[string]bool{}}
	c := NewChecker(sys)
	found(t, c, "teh one\nline two\n")
	sys.asked = nil
	if got := found(t, c, "teh one\nline two\nteh three\n"); len(got) != 2 {
		t.Fatalf("%q", got)
	}
	if !slices.Equal(sys.asked, []string{"teh three\n"}) {
		t.Errorf("asked again: %q", sys.asked)
	}
	if err := c.Ignore("teh"); err != nil || c.Generation() != 1 {
		t.Fatal(err, c.Generation())
	}
	if got := found(t, c, "teh one"); len(got) != 0 {
		t.Errorf("ignored, still %q", got)
	}
}

func FuzzMask(f *testing.F) {
	f.Add("[a](b) `c` <d> @「e」")
	f.Fuzz(func(t *testing.T, s string) {
		if m := Mask(s); len(m) != len(s) {
			t.Fatalf("%q → %q", s, m)
		}
	})
}

// The system's own checker, without touching the user's dictionary.
func TestSpellSystem(t *testing.T) {
	if runtime.GOOS != "darwin" && runtime.GOOS != "windows" {
		t.Skip("no system checker")
	}
	sys, err := Open()
	if err != nil {
		t.Skip(err)
	}
	c := NewChecker(sys)
	check := func(text string) []string {
		got := make(chan []string, 1)
		c.Check(text, func(fn func()) { fn() }, func(rs []Range, err error) {
			var out []string
			for _, r := range rs {
				out = append(out, text[r.Start:r.End])
			}
			if err != nil {
				out = []string{"error: " + err.Error()}
			}
			got <- out
		})
		select {
		case out := <-got:
			return out
		case <-time.After(20 * time.Second):
			t.Skip("the spell service did not answer")
			return nil
		}
	}
	text := "先写一句 This sentense is definately wrong 😀 and `sentense` is code.\nThis one is right."
	if got := check(text); !slices.Equal(got, []string{"sentense", "definately"}) {
		t.Errorf("found %q", got)
	}
	if got := c.Suggest("definately"); !slices.Contains(got, "definitely") {
		t.Errorf("suggests %q", got)
	}
	if err := c.Ignore("sentense"); err != nil {
		t.Fatal(err)
	}
	if got := check(text); !slices.Equal(got, []string{"definately"}) {
		t.Errorf("after ignoring: %q", got)
	}
}
