package termimage

import (
	"bytes"
	"encoding/base64"
	"image"
	"image/draw"
	_ "image/gif"  // GIF, its first frame
	_ "image/jpeg" // JPEG
	_ "image/png"  // PNG
	"strconv"
	"strings"

	_ "golang.org/x/image/bmp"  // BMP
	_ "golang.org/x/image/tiff" // TIFF
	_ "golang.org/x/image/webp" // WebP
)

// multipart is an iTerm2 image coming in parts (MultipartFile, FilePart…,
// FileEnd).
type multipart struct {
	args map[string]string
	data []byte
}

// parseArgs reads iTerm2's key=value;key=value arguments.
func parseArgs(b []byte) map[string]string {
	args := map[string]string{}
	for _, kv := range bytes.Split(b, []byte(";")) {
		if k, v, ok := bytes.Cut(kv, []byte("=")); ok {
			args[string(k)] = string(v)
		}
	}
	return args
}

// itermImage is the Kitty graphics commands that show an iTerm2 image:
// args as File= gives them, data its base64. A file not to be shown
// inline, which iTerm2 would download, or one that is not an image Go
// reads, or is over Limits, shows nothing.
func (f *Filter) itermImage(args map[string]string, data []byte) []byte {
	if args["inline"] != "1" || len(data) > MaxEncoded {
		return nil
	}
	raw, err := decodeBase64(data)
	if err != nil {
		return nil
	}
	cfg, format, err := image.DecodeConfig(bytes.NewReader(raw))
	if err != nil || cfg.Width <= 0 || cfg.Height <= 0 || tooLarge(cfg.Width, cfg.Height) {
		return nil
	}
	pl := f.itermPlace(args, cfg.Width, cfg.Height)
	if format == "png" {
		// The terminal reads PNG itself; one Go cannot decode whole would
		// not show there either.
		return f.kittyPNG(raw, pl)
	}
	img, _, err := image.Decode(bytes.NewReader(raw))
	if err != nil {
		return nil
	}
	return f.kittyImage(img, pl)
}

// sixelImage is the Kitty graphics commands that show a Sixel image, and
// move the cursor to the start of the line under it, as Sixel scrolling
// does.
func (f *Filter) sixelImage(d *sixelDecoder) []byte {
	pix, w, h := d.image()
	if pix == nil {
		return nil
	}
	return append(f.kittyRGBA(pix, w, h, kittyPlace{}), "\r\n"...)
}

func (f *Filter) kittyImage(img image.Image, pl kittyPlace) []byte {
	b := img.Bounds()
	rgba, ok := img.(*image.NRGBA)
	if !ok || rgba.Rect.Min != (image.Point{}) || rgba.Stride != b.Dx()*4 {
		rgba = image.NewNRGBA(image.Rect(0, 0, b.Dx(), b.Dy()))
		draw.Draw(rgba, rgba.Rect, img, b.Min, draw.Src)
	}
	return f.kittyRGBA(rgba.Pix, b.Dx(), b.Dy(), pl)
}

// decodeBase64 reads base64 with or without padding, and with the line
// breaks some programs put in.
func decodeBase64(b []byte) ([]byte, error) {
	clean := b
	if bytes.ContainsAny(b, " \r\n\t") {
		clean = make([]byte, 0, len(b))
		for _, c := range b {
			if c != ' ' && c != '\r' && c != '\n' && c != '\t' {
				clean = append(clean, c)
			}
		}
	}
	clean = bytes.TrimRight(clean, "=")
	return base64.RawStdEncoding.DecodeString(string(clean))
}

// itermPlace sizes an image as iTerm2 does: width and height are N cells,
// Npx pixels, N% of the screen, or auto, its own size; keeping its aspect
// ratio unless preserveAspectRatio=0. An image of its own size wider than
// the screen is shrunk to fit across.
func (f *Filter) itermPlace(args map[string]string, imgW, imgH int) kittyPlace {
	cols, rows, cw, ch := f.geometry()
	w, wAuto := dimension(args["width"], cw, cols*cw)
	h, hAuto := dimension(args["height"], ch, rows*ch)
	pl := kittyPlace{stay: args["doNotMoveCursor"] == "1"}
	keep := args["preserveAspectRatio"] != "0"
	switch {
	case wAuto && hAuto:
		if imgW <= cols*cw {
			return pl // its own size
		}
		pl.cols = cols
	case !keep:
		if wAuto {
			w = imgW
		}
		if hAuto {
			h = imgH
		}
		pl.cols, pl.rows = cells(w, cw), cells(h, ch)
	case hAuto:
		pl.cols = cells(w, cw)
	case wAuto:
		pl.rows = cells(h, ch)
	default:
		// Within the box, at the image's aspect ratio.
		if int64(w)*int64(imgH) <= int64(h)*int64(imgW) {
			pl.cols = cells(w, cw)
		} else {
			pl.rows = cells(h, ch)
		}
	}
	return pl
}

// dimension reads a width or height of iTerm2's in pixels: unit is a
// cell's, of the screen's whole.
func dimension(s string, unit, whole int) (px int, auto bool) {
	s = strings.TrimSpace(s)
	var n int
	var err error
	switch {
	case s == "" || s == "auto":
		return 0, true
	case strings.HasSuffix(s, "px"):
		n, err = strconv.Atoi(s[:len(s)-2])
	case strings.HasSuffix(s, "%"):
		n, err = strconv.Atoi(s[:len(s)-1])
		n = whole * min(n, 1000) / 100
	default:
		n, err = strconv.Atoi(s)
		n = min(n, 1000) * unit
	}
	if err != nil || n <= 0 {
		return 0, true
	}
	return min(n, MaxSide), false
}

// cells is how many cells of size unit px pixels take.
func cells(px, unit int) int { return max(1, (px+unit-1)/unit) }
