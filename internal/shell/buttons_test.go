package shell

import (
	"testing"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
)

// TestButtonColors holds the five levels to what they are for: the main
// action reads on its fill in both modes (4.5:1, as the appearance's
// derivation promises), and the levels differ from one another, so that a
// place tells at a glance what it is for and what cannot be undone.
func TestButtonColors(t *testing.T) {
	for _, in := range institutions {
		for _, dark := range []bool{false, true} {
			th := lookFor(app.Appearance{Accent: in.hex}, dark).theme
			if c := contrast(th.AccentText, th.Accent); c < 4.5 {
				t.Fatalf("%s dark=%v: primary reads %s on %s, contrast %.2f",
					in.name, dark, hexOf(th.AccentText), hexOf(th.Accent), c)
			}
		}
	}
	// The levels are told apart without color alone: 主要 fills, 次要 is an
	// edge, 幽灵 has neither, 危险 is 朱砂, and 禁用 is the muted one.
	th := lookFor(app.Appearance{}, false).theme
	if th.Accent == th.Surface || th.Danger == th.Accent {
		t.Fatal("levels share a fill")
	}
}
