// Package stoneface draws a bot's picture: a flat little stone with eyes,
// in one of a few shapes and colours. bot.json's avatar names one as
// "stone:<shape>/<colour>"; a bot without one gets one picked by its id.
package stoneface

import (
	"hash/fnv"
	"image"
	"image/color"
	"math"
	"strings"

	"golang.org/x/image/draw"
	"golang.org/x/image/vector"
)

// Prefix starts an avatar that names a stone. The window draws it as a plush
// of the stone's colour.
const Prefix = "stone:"

// FlatPrefix starts an avatar whose owner asked for the flat drawing of the
// stone: "flat:<shape>/<colour>".
const FlatPrefix = "flat:"

// A Shape is one of the outlines a stone takes.
type Shape struct {
	ID, Name string
	body     func(p *pen)
	shine    func(p *pen)
	eyeY     float64 // where the eyes sit, 0 top to 1 bottom
}

// A Colour is one of the stones' colours.
type Colour struct {
	ID, Name string
	RGB      color.RGBA
}

// Shapes are the shapes in the order the menu lists them.
var Shapes = []Shape{
	{ID: "pebble", Name: "鹅卵石", body: pebble, shine: pebbleShine, eyeY: .56},
	{ID: "boulder", Name: "圆石", body: boulder, shine: boulderShine, eyeY: .55},
	{ID: "block", Name: "方石", body: block, shine: blockShine, eyeY: .56},
	{ID: "crystal", Name: "晶石", body: crystal, shine: crystalShine, eyeY: .52},
	{ID: "peak", Name: "尖石", body: peak, shine: peakShine, eyeY: .62},
	{ID: "drop", Name: "水滴石", body: drop, shine: dropShine, eyeY: .62},
}

// Colours are the colours in the order the menu lists them.
var Colours = []Colour{
	{"granite", "花岗灰", color.RGBA{0x9a, 0xa1, 0xab, 0xff}},
	{"obsidian", "黑曜", color.RGBA{0x45, 0x4a, 0x5a, 0xff}},
	{"jade", "翡翠", color.RGBA{0x3f, 0xb3, 0x82, 0xff}},
	{"aqua", "海蓝", color.RGBA{0x42, 0xb4, 0xdc, 0xff}},
	{"lapis", "青金", color.RGBA{0x45, 0x63, 0xd6, 0xff}},
	{"amethyst", "紫晶", color.RGBA{0x9a, 0x6c, 0xdb, 0xff}},
	{"rose", "粉晶", color.RGBA{0xf0, 0x8a, 0xa8, 0xff}},
	{"amber", "琥珀", color.RGBA{0xf2, 0xa6, 0x33, 0xff}},
	{"ochre", "赭石", color.RGBA{0xd4, 0x6a, 0x43, 0xff}},
}

// legacy are the pictures bots named before the stones, and the stone each
// is now.
var legacy = map[string]Face{
	"mason": {"block", "granite"}, "loom": {"crystal", "amethyst"},
	"sky": {"pebble", "aqua"}, "sage": {"boulder", "jade"},
	"ink": {"peak", "obsidian"}, "amber": {"drop", "amber"},
	"rose": {"pebble", "rose"}, "night": {"crystal", "lapis"},
}

// A Face is a shape and a colour, by id.
type Face struct{ Shape, Colour string }

// String is the face as bot.json's avatar names it.
func (f Face) String() string { return Prefix + f.Shape + "/" + f.Colour }

// Flat is the face as bot.json's avatar names its flat drawing.
func (f Face) Flat() string { return FlatPrefix + f.Shape + "/" + f.Colour }

// IsFlat says whether avatar asks for the flat drawing.
func IsFlat(avatar string) bool { return strings.HasPrefix(avatar, FlatPrefix) }

// Valid says whether both its shape and colour are known.
func (f Face) Valid() bool { return shapeOf(f.Shape) != nil && colourOf(f.Colour) != nil }

// Parse reads an avatar: "stone:<shape>/<colour>", the same with "flat:", or
// one of the pictures of before ("builtin:<name>"). ok is false for anything else.
func Parse(avatar string) (f Face, ok bool) {
	rest, cut := strings.CutPrefix(avatar, Prefix)
	if !cut {
		rest, cut = strings.CutPrefix(avatar, FlatPrefix)
	}
	if cut {
		s, c, _ := strings.Cut(rest, "/")
		f = Face{s, c}
		return f, f.Valid()
	}
	f, ok = legacy[strings.TrimPrefix(avatar, "builtin:")]
	return f, ok
}

// Index is Index's own face: she is not a bot, but she goes by a stone too.
var Index = Face{"pebble", "amber"}

// ForID is the face a bot without one gets: Mason's and Loom's for the
// first-party bots, else one picked by its id, the same on every device.
func ForID(id string) Face {
	switch strings.TrimPrefix(id, "org:") {
	case "code":
		return legacy["mason"]
	case "maker":
		return legacy["loom"]
	}
	h := fnv.New32a()
	h.Write([]byte(id))
	n := h.Sum32()
	return Face{Shapes[n%uint32(len(Shapes))].ID, Colours[(n/7)%uint32(len(Colours))].ID}
}

func shapeOf(id string) *Shape {
	for i := range Shapes {
		if Shapes[i].ID == id {
			return &Shapes[i]
		}
	}
	return nil
}

func colourOf(id string) *Colour {
	for i := range Colours {
		if Colours[i].ID == id {
			return &Colours[i]
		}
	}
	return nil
}

// Draw paints the face size pixels square, on a pale ground of its colour
// (the window crops it to a circle).
func Draw(f Face, size int) *image.RGBA { return DrawPose(f, size, false, Rest) }

// DrawDark is Draw for a dark window: the stone on a deep tint of its colour
// rather than a pale one, so the picture is not a light disc on the page.
func DrawDark(f Face, size int) *image.RGBA { return DrawPose(f, size, true, Rest) }

// A Pose is how the face looks at a moment: how open its eyes are, where
// they look, and what it feels. The window moves a stone through poses (a
// blink, a glance, a bob) and keeps each it drew, so a Pose is a value that
// keys a cache: keep its numbers to a few steps.
type Pose struct {
	// Open is how open the eyes are, 1 wide open to 0 shut: below 1 the
	// upper lids come down over them.
	Open float64
	// LookX and LookY are where the pupils sit from the middle of the eyes,
	// in units of the side; at rest they look a little up and right.
	LookX, LookY float64
	// Wide draws the eyes a little larger, as when it is listening.
	Wide bool
	// Lift raises the stone off its shadow, in units of the side.
	Lift float64
	// Worry draws brows raised in the middle, a little worried.
	Worry bool
	// Asleep shuts its eyes to curves and dims the stone into its ground.
	Asleep bool
}

// Rest is the face at rest: eyes open, looking a little up and right.
var Rest = Pose{Open: 1, LookX: .012, LookY: -.008}

// DrawPose paints the face in a pose, size pixels square, on the ground
// Draw (or, dark, DrawDark) paints it on.
func DrawPose(f Face, size int, dark bool, ps Pose) *image.RGBA {
	sh, co := shapeOf(f.Shape), colourOf(f.Colour)
	if sh == nil {
		sh = &Shapes[0]
	}
	if co == nil {
		co = &Colours[0]
	}
	base := co.RGB
	dst := image.NewRGBA(image.Rect(0, 0, size, size))
	ground, under := mix(base, white, .84), mix(base, white, .66)
	if dark {
		ground, under = mix(base, deep, .78), mix(base, deep, .6)
	}
	draw.Draw(dst, dst.Bounds(), image.NewUniform(ground), image.Point{}, draw.Src)
	s := float64(size)
	lift := -ps.Lift
	fill := func(c color.RGBA, dx, dy float64, build func(p *pen)) {
		p := &pen{r: vector.NewRasterizer(size, size), s: s, dx: dx, dy: dy}
		build(p)
		p.r.Draw(dst, dst.Bounds(), image.NewUniform(c), image.Point{})
	}
	// The shadow it sits on (smaller as it rises), its underside, its
	// face, a shine.
	fill(under, 0, 0, func(p *pen) { p.ellipse(.5, .84, .31-ps.Lift*1.5, .045-ps.Lift*.4) })
	fill(mix(base, black, .28), 0, .035+lift, sh.body)
	fill(base, 0, lift, sh.body)
	fill(mix(base, white, .42), 0, lift, sh.shine)
	// The eyes: white, a dark pupil, a glint; the lids come down over them
	// as they close, and shut they are a line.
	ink := mix(base, black, .78)
	rx, ry := .062, .075
	if ps.Wide {
		rx, ry = .068, .083
	}
	for i, x := range []float64{.415, .585} {
		y := sh.eyeY
		if ps.Worry {
			// Brows lifted toward the middle.
			in := float64(1 - 2*i) // toward the middle: + for the left eye
			fill(ink, 0, lift, func(p *pen) {
				p.stroke(x-in*.05, y-ry-.026, x+in*.032, y-ry-.05, .022)
			})
		}
		switch {
		case ps.Asleep:
			fill(ink, 0, lift, func(p *pen) { p.arc(x, y-.012, .048, .03, 20, 160, .022) })
			continue
		case ps.Open < .15:
			fill(ink, 0, lift, func(p *pen) { p.arc(x, y-.018, .058, .022, 15, 165, .02) })
			continue
		}
		fill(white, 0, lift, func(p *pen) { p.ellipse(x, y, rx, ry) })
		fill(ink, 0, lift, func(p *pen) { p.ellipse(x+ps.LookX, y+ps.LookY, .036, .046) })
		fill(white, 0, lift, func(p *pen) { p.ellipse(x+ps.LookX+.012, y+ps.LookY-.018, .012, .012) })
		if ps.Open < 1 {
			// The lid, the stone's own colour, down to its edge, and the
			// edge a line of ink across the eye.
			edge := y - ry + 2*ry*(1-ps.Open)
			fill(base, 0, lift, func(p *pen) { p.rect(x-rx-.01, y-ry-.012, x+rx+.01, edge) })
			half := rx * math.Sqrt(max(0, 1-math.Pow((edge-y)/ry, 2)))
			fill(mix(base, black, .5), 0, lift, func(p *pen) { p.stroke(x-half, edge, x+half, edge, .012) })
		}
	}
	if ps.Asleep {
		// Dimmed: half the way into its ground.
		draw.Draw(dst, dst.Bounds(), image.NewUniform(color.NRGBA{ground.R, ground.G, ground.B, 0x80}), image.Point{}, draw.Over)
	}
	return dst
}

var (
	white = color.RGBA{0xff, 0xff, 0xff, 0xff}
	black = color.RGBA{0x10, 0x12, 0x18, 0xff}
	// deep is the dark window's paper the dark ground leans to.
	deep = color.RGBA{0x16, 0x1b, 0x1f, 0xff}
)

// mix is a moved t of the way to b.
func mix(a, b color.RGBA, t float64) color.RGBA {
	l := func(x, y uint8) uint8 { return uint8(math.Round(float64(x) + (float64(y)-float64(x))*t)) }
	return color.RGBA{l(a.R, b.R), l(a.G, b.G), l(a.B, b.B), 0xff}
}

// pen draws paths in units of the picture's side.
type pen struct {
	r      *vector.Rasterizer
	s      float64
	dx, dy float64
}

// zoom draws the stone larger than its outlines are written, about the
// middle and a little up, so it fills the circle the window crops it to.
const zoom, lift = 1.14, .035

func (p *pen) pt(x, y float64) (float32, float32) {
	x, y = (x+p.dx-.5)*zoom+.5, (y+p.dy-.5)*zoom+.5-lift
	return float32(x * p.s), float32(y * p.s)
}

func (p *pen) move(x, y float64) { p.r.MoveTo(p.pt(x, y)) }
func (p *pen) line(x, y float64) { p.r.LineTo(p.pt(x, y)) }
func (p *pen) cube(x1, y1, x2, y2, x, y float64) {
	ax, ay := p.pt(x1, y1)
	bx, by := p.pt(x2, y2)
	cx, cy := p.pt(x, y)
	p.r.CubeTo(ax, ay, bx, by, cx, cy)
}

// poly is a closed outline of straight sides.
func (p *pen) poly(pts ...float64) {
	p.move(pts[0], pts[1])
	for i := 2; i < len(pts); i += 2 {
		p.line(pts[i], pts[i+1])
	}
	p.r.ClosePath()
}

// smooth is a closed curve through the points (Catmull-Rom).
func (p *pen) smooth(pts ...float64) {
	n := len(pts) / 2
	at := func(i int) (float64, float64) { i = (i%n + n) % n; return pts[2*i], pts[2*i+1] }
	x0, y0 := at(0)
	p.move(x0, y0)
	for i := range n {
		ax, ay := at(i - 1)
		bx, by := at(i)
		cx, cy := at(i + 1)
		dx, dy := at(i + 2)
		p.cube(bx+(cx-ax)/6, by+(cy-ay)/6, cx-(dx-bx)/6, cy-(dy-by)/6, cx, cy)
	}
	p.r.ClosePath()
}

const k = 0.5523 // a quarter circle as a cubic

func (p *pen) ellipse(cx, cy, rx, ry float64) {
	p.move(cx+rx, cy)
	p.cube(cx+rx, cy+ry*k, cx+rx*k, cy+ry, cx, cy+ry)
	p.cube(cx-rx*k, cy+ry, cx-rx, cy+ry*k, cx-rx, cy)
	p.cube(cx-rx, cy-ry*k, cx-rx*k, cy-ry, cx, cy-ry)
	p.cube(cx+rx*k, cy-ry, cx+rx, cy-ry*k, cx+rx, cy)
	p.r.ClosePath()
}

// arc is a band width wide along an ellipse from a0 to a1 degrees, with
// round ends.
func (p *pen) arc(cx, cy, rx, ry, a0, a1, width float64) {
	const n = 24
	at := func(a, grow float64) (float64, float64) {
		r := a * math.Pi / 180
		return cx + (rx+grow)*math.Cos(r), cy + (ry+grow)*math.Sin(r)
	}
	h := width / 2
	x, y := at(a0, h)
	p.move(x, y)
	for i := 1; i <= n; i++ {
		p.line(at(a0+(a1-a0)*float64(i)/n, h))
	}
	for i := n; i >= 0; i-- {
		p.line(at(a0+(a1-a0)*float64(i)/n, -h))
	}
	p.r.ClosePath()
	for _, a := range []float64{a0, a1} {
		x, y := at(a, 0)
		p.ellipse(x, y, h, h)
	}
}

func (p *pen) rect(x0, y0, x1, y1 float64) { p.poly(x0, y0, x1, y0, x1, y1, x0, y1) }

// stroke is a line width wide from one point to another, with round ends.
func (p *pen) stroke(x0, y0, x1, y1, width float64) {
	dx, dy := x1-x0, y1-y0
	l := math.Hypot(dx, dy)
	if l == 0 {
		p.ellipse(x0, y0, width/2, width/2)
		return
	}
	nx, ny := -dy/l*width/2, dx/l*width/2
	p.poly(x0+nx, y0+ny, x1+nx, y1+ny, x1-nx, y1-ny, x0-nx, y0-ny)
	p.ellipse(x0, y0, width/2, width/2)
	p.ellipse(x1, y1, width/2, width/2)
}

func (p *pen) roundRect(x0, y0, x1, y1, r float64) {
	p.move(x0+r, y0)
	p.line(x1-r, y0)
	p.cube(x1-r+r*k, y0, x1, y0+r-r*k, x1, y0+r)
	p.line(x1, y1-r)
	p.cube(x1, y1-r+r*k, x1-r+r*k, y1, x1-r, y1)
	p.line(x0+r, y1)
	p.cube(x0+r-r*k, y1, x0, y1-r+r*k, x0, y1-r)
	p.line(x0, y0+r)
	p.cube(x0, y0+r-r*k, x0+r-r*k, y0, x0+r, y0)
	p.r.ClosePath()
}

func pebble(p *pen)      { p.ellipse(.5, .58, .34, .25) }
func pebbleShine(p *pen) { p.arc(.5, .6, .27, .2, 200, 245, .028) }

func boulder(p *pen) {
	p.smooth(.2, .7, .17, .52, .26, .35, .42, .26, .6, .27, .76, .36, .83, .55, .79, .72, .6, .8, .38, .8)
}
func boulderShine(p *pen) { p.arc(.5, .56, .26, .23, 195, 245, .028) }

func block(p *pen) { p.roundRect(.2, .33, .8, .8, .11) }
func blockShine(p *pen) {
	p.roundRect(.27, .39, .5, .435, .022)
}

func crystal(p *pen) { p.poly(.5, .14, .72, .34, .7, .72, .5, .86, .3, .72, .28, .34) }
func crystalShine(p *pen) {
	p.poly(.5, .19, .5, .36, .33, .37)
}

func peak(p *pen) {
	p.smooth(.16, .8, .22, .6, .34, .42, .46, .2, .54, .2, .66, .4, .8, .58, .84, .8)
}
func peakShine(p *pen) {
	p.smooth(.33, .5, .42, .32, .47, .26, .46, .33, .39, .46)
}

func drop(p *pen) {
	p.move(.5, .16)
	p.cube(.58, .3, .79, .47, .79, .64)
	p.cube(.79, .8, .66, .86, .5, .86)
	p.cube(.34, .86, .21, .8, .21, .64)
	p.cube(.21, .47, .42, .3, .5, .16)
	p.r.ClosePath()
}
func dropShine(p *pen) {
	p.smooth(.3, .6, .33, .5, .41, .4, .43, .44, .37, .52, .33, .62)
}
