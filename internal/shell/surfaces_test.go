package shell

import (
	"fmt"
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
)

// TestTagContrast holds every tag to what a word on a capsule needs: its text
// reads on the ground it lies on at 4.5:1, in either mode, so that a state is
// never told by a color the words can be lost in.
func TestTagContrast(t *testing.T) {
	tones := []string{"running", "waiting", "done", "danger", "accent", ""}
	marks := []mark{markRun, markWait, markDone, markFail, markRest, markStop}
	for _, in := range institutions {
		for _, dark := range []bool{false, true} {
			l := lookFor(app.Appearance{Accent: in.hex}, dark)
			th, pal := l.theme, &l.pal
			name := func(what string) string {
				mode := map[bool]string{false: "light", true: "dark"}[dark]
				return in.name + " " + mode + " " + what
			}
			check := func(what string, ink, ground ui.Color) {
				t.Helper()
				if c := contrast(ink, ground); c < 4.5 {
					t.Fatalf("%s reads %s on %s, contrast %.2f", name(what), hexOf(ink), hexOf(ground), c)
				}
			}

			// A quiet tag: the muted words on the faintest ground.
			check("tag", th.TextMuted, pal.selected.Over(pal.content))

			// A tag with a tone, and a word of a color that is not a tone.
			for _, tone := range tones {
				if tone == "" {
					continue
				}
				col := toneColorOf(th, pal, tone)
				check("tone "+tone, tagInk(th, pal, col), tagGround(pal, col))
			}
			for _, col := range []ui.Color{th.Danger, th.Accent, pal.done, pal.waiting} {
				check("mark tag", tagInk(th, pal, col), col.Alpha(0.12).Over(pal.content))
			}

			// A state on its mark's color.
			for _, m := range marks {
				col := markColorOf(th, pal, m)
				check("state "+fmt.Sprint(int(m)), tagInk(th, pal, col), tagGround(pal, col))
			}

			// A count on a capsule of its color.
			for _, col := range []ui.Color{pal.running, pal.waiting, pal.done, th.Danger, th.Accent} {
				check("count", countInk(th, col), col)
			}
		}
	}
}
