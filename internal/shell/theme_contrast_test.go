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
