package browserctl

import (
	"context"
	"encoding/json"
	"errors"
	"image"
	"image/color"
	"image/draw"
	"strconv"

	"golang.org/x/image/font"
	"golang.org/x/image/font/basicfont"
	"golang.org/x/image/math/fixed"
)

type Annotation struct {
	Ref    string `json:"ref"`
	Number int    `json:"number"`
	Role   string `json:"role"`
	Name   string `json:"name"`
	Box    struct {
		X      float64 `json:"x"`
		Y      float64 `json:"y"`
		Width  float64 `json:"width"`
		Height float64 `json:"height"`
	} `json:"box"`
}

// Annotations uses the same ref table as snapshot. Draw the overlay on the
// returned pixels only: inserting DOM nodes could affect page layout.
func Annotations(ctx context.Context, p Page) ([]Annotation, error) {
	v, err := Run(ctx, p, Command{Op: "annotate", Interactive: true}, "")
	if err != nil {
		return nil, err
	}
	data, err := json.Marshal(v)
	var out []Annotation
	if err != nil || json.Unmarshal(data, &out) != nil || len(out) > 100 {
		return nil, errors.New("无法读取截图标记")
	}
	return out, nil
}

func LabelImage(src image.Image, labels []Annotation) image.Image {
	if len(labels) == 0 {
		return src
	}
	bounds := src.Bounds()
	dst := image.NewRGBA(bounds)
	draw.Draw(dst, bounds, src, bounds.Min, draw.Src)
	ink := image.NewUniform(color.RGBA{R: 181, G: 33, B: 66, A: 255})
	for i, a := range labels {
		box := a.Box
		x, y := int(box.X), int(box.Y)
		r := image.Rect(x, y, int(box.X+box.Width), int(box.Y+box.Height)).Intersect(bounds)
		if r.Empty() {
			continue
		}
		draw.Draw(dst, image.Rect(r.Min.X, r.Min.Y, r.Max.X, r.Min.Y+2), ink, image.Point{}, draw.Src)
		draw.Draw(dst, image.Rect(r.Min.X, r.Max.Y-2, r.Max.X, r.Max.Y), ink, image.Point{}, draw.Src)
		draw.Draw(dst, image.Rect(r.Min.X, r.Min.Y, r.Min.X+2, r.Max.Y), ink, image.Point{}, draw.Src)
		draw.Draw(dst, image.Rect(r.Max.X-2, r.Min.Y, r.Max.X, r.Max.Y), ink, image.Point{}, draw.Src)
		label := strconv.Itoa(i + 1)
		w := 7*len(label) + 6
		x = max(0, min(r.Min.X, bounds.Max.X-w))
		y = max(0, min(r.Min.Y, bounds.Max.Y-16))
		draw.Draw(dst, image.Rect(x, y, x+w, y+16), ink, image.Point{}, draw.Src)
		d := font.Drawer{Dst: dst, Src: image.White, Face: basicfont.Face7x13, Dot: fixed.P(x+3, y+12)}
		d.DrawString(label)
	}
	return dst
}
