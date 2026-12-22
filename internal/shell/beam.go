package shell

import (
	"time"

	"github.com/egoist/mygo/ui"
)

// A beam is the light that runs round a card while its work is under way,
// after border-beam (libraries.dev, MIT): a bright head with a fading tail
// sweeping the card's edge, in the dark a faint halo under it. Where less
// motion is asked for, the edge is lit evenly instead and stays.

const (
	beamTurn  = 3 * time.Second // once round the card
	beamWidth = float32(1.5)    // design-value: the lit edge, a hair over the card's 1 DIP border
	beamHalo  = float32(6)      // design-value: the halo's width across the edge
	beamFPS   = float32(60)
)

// beam lights e's edge, its corners rounded to rad, in col.
func beam(c *ui.Context, pal *palette, e ui.Element, rad float32, col ui.Color) ui.Element {
	still := c.Preferences().ReduceMotion || pal.reduceMotion
	dark := c.Theme().Dark
	return e.Draw(func(p *ui.Painter, r ui.Rect) {
		edge := edgePath(r, rad, beamWidth/2)
		if still {
			p.StrokePath(edge, beamWidth, col.Alpha(0.6))
			return
		}
		at := float32(p.Now().UnixNano()%int64(beamTurn)) / float32(beamTurn) * 360
		// The head leads clockwise at the turn's end; the tail fades back
		// behind it, and the rest of the edge is left as it is. A halo
		// glows on a dark ground; on a light one it would read as a
		// shadow.
		if dark {
			p.StrokePathConicGradient(edgePath(r, rad, 0), beamHalo, ui.ConicGradient{Angle: at, Oklab: true, Stops: []ui.GradientStop{
				{Color: col.Alpha(0), At: 0.7},
				{Color: col.Alpha(0.22), At: 0.95},
				{Color: col.Alpha(0), At: 1},
			}})
		}
		p.StrokePathConicGradient(edge, beamWidth, ui.ConicGradient{Angle: at, Oklab: true, Stops: []ui.GradientStop{
			{Color: col.Alpha(0), At: 0.55},
			{Color: col.Alpha(0.35), At: 0.8},
			{Color: col, At: 0.96},
			{Color: col.Alpha(0), At: 1},
		}})
		p.AnimationFrameRate(beamFPS)
	})
}

// edgePath is r's outline inset by in, its corners rounded to rad less in.
func edgePath(r ui.Rect, rad, in float32) *ui.Path {
	x0, y0, x1, y1 := r.X+in, r.Y+in, r.X+r.W-in, r.Y+r.H-in
	q := max(min(rad-in, (x1-x0)/2, (y1-y0)/2), 0)
	k := q * (1 - 0.5523) // a quarter circle's control points, by cubic Béziers
	return new(ui.Path).MoveTo(x0+q, y0).
		LineTo(x1-q, y0).CubeTo(x1-k, y0, x1, y0+k, x1, y0+q).
		LineTo(x1, y1-q).CubeTo(x1, y1-k, x1-k, y1, x1-q, y1).
		LineTo(x0+q, y1).CubeTo(x0+k, y1, x0, y1-k, x0, y1-q).
		LineTo(x0, y0+q).CubeTo(x0, y0+k, x0+k, y0, x0+q, y0).
		Close()
}
