package shell

import (
	"testing"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
)

// TestPrimaryButtonContrast keeps the main button readable in both themes:
// its words are AccentText on Accent, at rest, under the pointer and pressed,
// for every institution color, at 4.5:1 (WCAG AA for body text).
func TestPrimaryButtonContrast(t *testing.T) {
	for _, inst := range institutions {
		for _, dark := range []bool{false, true} {
			th := lookFor(app.Appearance{Accent: inst.hex}, dark).theme
			states := []struct {
				name string
				bg   string
			}{
				{"rest", hexOf(th.Accent)},
				{"under the pointer", hexOf(th.AccentHover)},
				{"pressed", hexOf(th.AccentPressed)},
			}
			for _, st := range states {
				bg, ok := parseHex(st.bg)
				if !ok {
					t.Fatalf("%s: bad hex %q", inst.name, st.bg)
				}
				if got := contrast(th.AccentText, bg); got < 4.5 {
					t.Errorf("%s %s, %s: %s on %s is %.2f:1, under 4.5:1",
						inst.name, themeName(dark), st.name, hexOf(th.AccentText), st.bg, got)
				}
			}
		}
	}
}

func themeName(dark bool) string {
	if dark {
		return "dark"
	}
	return "light"
}

// TestDangerButtonContrast keeps 危险's words readable on its own wash: 朱砂
// on a 朱砂 wash at rest, under the pointer and pressed, over every ground a
// button of the sheet lies on (paper, 石 and the well), at 4.5:1.
func TestDangerButtonContrast(t *testing.T) {
	for _, dark := range []bool{false, true} {
		l := lookFor(app.Appearance{}, dark)
		th := l.theme
		ink := dangerInk(th)
		grounds := map[string]string{
			"the sheet": hexOf(l.pal.content),
			"a card":    hexOf(l.pal.card),
			"石":         hexOf(l.pal.canvas),
			"a well":    hexOf(l.pal.code),
		}
		for name, hx := range grounds {
			g, ok := parseHex(hx)
			if !ok {
				t.Fatalf("%s: bad hex %q", name, hx)
			}
			for _, st := range []struct {
				name  string
				alpha float32
			}{{"rest", dangerRest}, {"under the pointer", dangerHover}, {"pressed", dangerPress}} {
				bg := th.Danger.Alpha(st.alpha).Over(g)
				if got := contrast(ink, bg); got < 4.5 {
					t.Errorf("%s, %s on %s: %s is %.2f:1, under 4.5:1",
						themeName(dark), st.name, name, hexOf(ink), got)
				}
			}
		}
	}
}
