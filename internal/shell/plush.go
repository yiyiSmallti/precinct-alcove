package shell

import (
	"bytes"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"math"
	"strconv"
	"sync"

	"github.com/egoist/mygo/ui"
)

// The plush faces: Bloub's furry Nexo in its sampled frames, cropped to the
// creature and dyed the bot's colour, so that a column of nothing but faces
// still tells the bots apart.

// nexoFur is the colour of the fur the frames were rendered with.
var nexoFur = color.NRGBA{0xf0, 0x5a, 0x0a, 0xff}

var plushCache struct {
	sync.Mutex
	crop   image.Rectangle // the creature's place, the same in every frame
	frames map[string]*image.NRGBA
	items  map[string]*ui.Bitmap
}

// plushBitmap is a frame of the plush dyed ("#rrggbb"; "" keeps Nexo's own
// orange), nil when there is no such frame.
func plushBitmap(dye string, state bloubState, frame int) *ui.Bitmap {
	name := string(state) + "-" + strconv.Itoa(frame)
	plushCache.Lock()
	defer plushCache.Unlock()
	if plushCache.frames == nil {
		plushCache.frames, plushCache.crop = plushFrames()
		plushCache.items = map[string]*ui.Bitmap{}
	}
	key := dye + "|" + name
	if b := plushCache.items[key]; b != nil {
		return b
	}
	src := plushCache.frames[name]
	if src == nil {
		return nil
	}
	b := ui.NewBitmap(dyePlush(src, plushCache.crop, dye))
	plushCache.items[key] = b
	return b
}

// plushFrames reads the frames, and the square the creature stays in over
// all of them: cropped to one square, it moves within its picture as drawn.
func plushFrames() (map[string]*image.NRGBA, image.Rectangle) {
	frames := map[string]*image.NRGBA{}
	var body image.Rectangle
	for _, state := range []bloubState{bloubIdle, bloubThinking, bloubNotify} {
		for i := range 8 {
			name := string(state) + "-" + strconv.Itoa(i)
			raw, err := bloubAssets.ReadFile("bloub-assets/plush/" + name + ".png")
			if err != nil {
				continue
			}
			img, err := png.Decode(bytes.NewReader(raw))
			if err != nil {
				continue
			}
			n := image.NewNRGBA(img.Bounds())
			draw.Draw(n, n.Bounds(), img, img.Bounds().Min, draw.Src)
			frames[name] = n
			body = body.Union(opaqueBounds(n))
		}
	}
	side := max(body.Dx(), body.Dy())
	at := image.Pt(body.Min.X-(side-body.Dx())/2, body.Min.Y-(side-body.Dy())/2)
	return frames, image.Rectangle{Min: at, Max: at.Add(image.Pt(side, side))}
}

// opaqueBounds is the part of img that is more than its faint shadow.
func opaqueBounds(img *image.NRGBA) image.Rectangle {
	var r image.Rectangle
	b := img.Bounds()
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			if img.NRGBAAt(x, y).A > 96 {
				r = r.Union(image.Rect(x, y, x+1, y+1))
			}
		}
	}
	return r
}

// dyePlush is the crop of src with its fur dyed. A pixel takes the dye's hue
// and keeps its own light and shade; what has no colour of its own (the
// eyes, the shadow) stays as it is, and so does the blue dot of news.
func dyePlush(src *image.NRGBA, crop image.Rectangle, dye string) *image.NRGBA {
	out := image.NewNRGBA(image.Rect(0, 0, crop.Dx(), crop.Dy()))
	draw.Draw(out, out.Bounds(), src, crop.Min, draw.Src)
	to, ok := hexColor(dye)
	if !ok {
		return out
	}
	if to == (color.NRGBA{R: 0x0a, G: 0x0a, B: 0x0c, A: 0xff}) {
		to = color.NRGBA{R: 0x34, G: 0x36, B: 0x40, A: 0xff} // ink that dark shows no fur
	}
	base := luma(nexoFur)
	for i := 0; i < len(out.Pix); i += 4 {
		px := color.NRGBA{R: out.Pix[i], G: out.Pix[i+1], B: out.Pix[i+2], A: out.Pix[i+3]}
		hi, lo := max(px.R, px.G, px.B), min(px.R, px.G, px.B)
		if px.A == 0 || hi == 0 || px.B > px.R {
			continue
		}
		// How much of the pixel is fur, by how saturated it is: the edge of
		// an eye is part of each.
		fur := math.Min(1, float64(hi-lo)/float64(hi)/0.6)
		shade := luma(px) / base
		out.Pix[i] = mixByte(px.R, shaded(to.R, shade), fur)
		out.Pix[i+1] = mixByte(px.G, shaded(to.G, shade), fur)
		out.Pix[i+2] = mixByte(px.B, shaded(to.B, shade), fur)
	}
	return out
}

func luma(c color.NRGBA) float64 {
	return (0.299*float64(c.R) + 0.587*float64(c.G) + 0.114*float64(c.B)) / 255
}

// shaded is a channel of the dye in the fur's light: darker in its shade,
// towards white where a hair catches the light.
func shaded(v uint8, shade float64) float64 {
	if shade <= 1 {
		return float64(v) * shade
	}
	return float64(v) + (255-float64(v))*math.Min(1, (shade-1)*0.6)
}

func mixByte(from uint8, to, part float64) uint8 {
	return uint8(math.Round(float64(from)*(1-part) + to*part))
}

func hexColor(s string) (color.NRGBA, bool) {
	if len(s) != 7 || s[0] != '#' {
		return color.NRGBA{}, false
	}
	n, err := strconv.ParseUint(s[1:], 16, 32)
	if err != nil {
		return color.NRGBA{}, false
	}
	return color.NRGBA{R: uint8(n >> 16), G: uint8(n >> 8), B: uint8(n), A: 0xff}, true
}
