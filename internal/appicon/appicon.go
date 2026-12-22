// Package appicon draws Alcove's app icon in the colors the user can choose
// for the Dock or the taskbar while Alcove runs.
package appicon

import (
	"bytes"
	_ "embed"
	"image"
	"image/color"
	"image/png"
	"sync"
)

// icon.png is resources/icon.png, the icon the installed app carries; a test
// keeps the two the same.
//
//go:embed icon.png
var original []byte

// The styles: "" is the icon as installed.
const (
	Default = ""
	Light   = "light"
	Blue    = "blue"
)

type rgb [3]float64

// look is the icon's three colors: its ground, its lines and its light.
type look struct{ ground, line, light rgb }

var (
	drawn = look{rgb{24, 32, 39}, rgb{253, 254, 253}, rgb{122, 174, 228}}
	looks = map[string]look{
		Light: {rgb{244, 242, 236}, rgb{24, 32, 39}, rgb{29, 92, 153}},
		Blue:  {rgb{29, 92, 153}, rgb{253, 254, 253}, rgb{190, 220, 248}},
	}
)

// Known reports whether style is one the icon can be drawn in.
func Known(style string) bool {
	_, ok := looks[style]
	return ok || style == Default
}

var base = sync.OnceValue(func() image.Image {
	img, err := png.Decode(bytes.NewReader(original))
	if err != nil {
		panic(err) // embedded, and read by a test
	}
	return img
})

// PNG is the icon in style, full size. An unknown style is the default.
func PNG(style string) []byte {
	to, ok := looks[style]
	if !ok {
		return original
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, recolor(base(), to)); err != nil {
		return original
	}
	return buf.Bytes()
}

// Preview is the icon in style, small, for a picker.
func Preview(style string) image.Image {
	img := shrink(base(), 8)
	if to, ok := looks[style]; ok {
		return recolor(img, to)
	}
	return img
}

// shrink averages n×n blocks of pixels, weighted by their opacity.
func shrink(img image.Image, n int) *image.NRGBA {
	b := img.Bounds()
	out := image.NewNRGBA(image.Rect(0, 0, b.Dx()/n, b.Dy()/n))
	for y := range out.Rect.Dy() {
		for x := range out.Rect.Dx() {
			var r, g, bl, a uint32
			for j := range n {
				for i := range n {
					pr, pg, pb, pa := img.At(b.Min.X+x*n+i, b.Min.Y+y*n+j).RGBA()
					r, g, bl, a = r+pr, g+pg, bl+pb, a+pa
				}
			}
			k := uint32(n * n)
			out.Set(x, y, color.RGBA64{uint16(r / k), uint16(g / k), uint16(bl / k), uint16(a / k)})
		}
	}
	return out
}

// recolor reads how much of the line and of the light each pixel has over the
// ground, and mixes the new colors in the same shares, so edges stay smooth.
func recolor(img image.Image, to look) *image.NRGBA {
	b := img.Bounds()
	out := image.NewNRGBA(image.Rect(0, 0, b.Dx(), b.Dy()))
	u, v := sub(drawn.line, drawn.ground), sub(drawn.light, drawn.ground)
	uu, uv, vv := dot(u, u), dot(u, v), dot(v, v)
	det := uu*vv - uv*uv
	mixed := map[color.NRGBA]color.NRGBA{}
	for y := range b.Dy() {
		for x := range b.Dx() {
			p := color.NRGBAModel.Convert(img.At(b.Min.X+x, b.Min.Y+y)).(color.NRGBA)
			if p.A == 0 {
				continue
			}
			q, ok := mixed[p]
			if !ok {
				d := sub(rgb{float64(p.R), float64(p.G), float64(p.B)}, drawn.ground)
				du, dv := dot(d, u), dot(d, v)
				line := min(max((du*vv-dv*uv)/det, 0), 1)
				light := min(max((dv*uu-du*uv)/det, 0), 1-line)
				at := func(i int) uint8 {
					return uint8(to.ground[i]*(1-line-light) + to.line[i]*line + to.light[i]*light + 0.5)
				}
				q = color.NRGBA{at(0), at(1), at(2), p.A}
				mixed[p] = q
			}
			out.SetNRGBA(x, y, q)
		}
	}
	return out
}

func sub(a, b rgb) rgb         { return rgb{a[0] - b[0], a[1] - b[1], a[2] - b[2]} }
func dot(a, b rgb) (n float64) { return a[0]*b[0] + a[1]*b[1] + a[2]*b[2] }
