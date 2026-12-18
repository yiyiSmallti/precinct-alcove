package shell

import (
	"encoding/json"
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
)

func TestAppearanceLooks(t *testing.T) {
	if !isDark(app.Appearance{}, true) || isDark(app.Appearance{Mode: "light"}, true) || !isDark(app.Appearance{Mode: "dark"}, false) {
		t.Fatal("mode")
	}
	// 石青 keeps its documented pair; a preset name older versions kept is 石青.
	if d := derive(institutionHex(app.Appearance{Accent: "violet"})); hexOf(d.light) != "#1f5785" || hexOf(d.dark) != "#7aaee4" || d.ink {
		t.Fatalf("default: %s %s %v", hexOf(d.light), hexOf(d.dark), d.ink)
	}
	// Every preset reads on its paper in both modes, and so does its text.
	for _, in := range institutions {
		d := derive(in.hex)
		if contrast(d.light, ui.Hex(lightNeutrals.paper)) < 4.5 || contrast(d.dark, ui.Hex(darkNeutrals.paper)) < 4.5 ||
			contrast(d.onLight, d.light) < 4.5 || contrast(d.onDark, d.dark) < 4.5 {
			t.Fatalf("%s does not read: %s %s", in.name, hexOf(d.light), hexOf(d.dark))
		}
	}
	// A light color of the user's own is darkened until it reads on paper.
	if d := derive("#f5c84c"); contrast(d.light, ui.Hex(lightNeutrals.paper)) < 4.5 {
		t.Fatalf("custom: %s", hexOf(d.light))
	}
	// 松烟 is ink: links and running tasks take 石青.
	l := lookFor(app.Appearance{Accent: "#172027", CodeFont: "Menlo"}, true)
	if !l.pal.inkAccent || hexOf(l.pal.link) != "#7aaee4" || l.pal.mono != "Menlo" || hexOf(l.pal.content) != "#161b1f" {
		t.Fatal("look")
	}
	if lookFor(app.Appearance{}, false).pal.mono != "monospace" {
		t.Fatal("default mono")
	}
}

func TestAppearanceSaved(t *testing.T) {
	s, tt := newShell(t)
	until(t, tt, s, func() bool { return s.page == PageSettings })
	tt.Click("外观")
	tt.Frame()
	tt.Click("深色")
	tt.Frame()
	reveal(t, tt, "黛紫")
	if err := tt.Click("黛紫"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	until(t, tt, s, func() bool {
		st, err := s.App.Settings()
		return err == nil && st.Appearance.Mode == "dark" && st.Appearance.Accent == "#5A3F8E"
	})
}

// flipSwitch turns the switch of the settings row named label, and fails when
// no setting changes by it. The switch is at the row's right end; how wide it
// is, and how many lines the name takes, depends on the system's fonts.
func flipSwitch(t *testing.T, s *Shell, tt *ui.Tester, label string) {
	t.Helper()
	read := func() string {
		s.mu.Lock()
		defer s.mu.Unlock()
		b, err := json.Marshal(s.settings)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	was := read()
	var r ui.Rect
	for range 5 {
		var ok bool
		if r, ok = tt.Find(label); !ok {
			t.Fatalf("no row %q: %v", label, tt.Texts())
		}
		// The switch ends the row, unless a line under it holds it further in.
		for x := colW - 20; x >= formLabelW; x -= 24 {
			for y := float32(4); y <= 28; y += 8 {
				tt.ClickAt(r.X+x, r.Y+y)
				tt.Frame()
				if read() != was {
					return
				}
			}
		}
		// The row is below the page's end, or only its top is in view.
		tt.Scroll(700, 400, 0, 80)
		tt.Frame()
	}
	t.Fatalf("no switch beside %q at %+v", label, r)
}

// reveal scrolls the page under the pointer until the element showing s is
// whole in the window (1100 by 760, as newShell makes it).
func reveal(t *testing.T, tt *ui.Tester, s string) {
	t.Helper()
	for range 30 {
		if r, ok := tt.Find(s); ok && r.H > 0 && r.Y+r.H <= 760 {
			return
		}
		tt.Scroll(700, 400, 0, 80)
		tt.Frame()
	}
	t.Fatalf("%q does not come into view", s)
}
