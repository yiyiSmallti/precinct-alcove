package termimage

import "bytes"

// sixelRegisters is how many color registers Sixel images have.
const sixelRegisters = 256

// sixelDecoder decodes Sixel data as it comes, into RGBA pixels that grow
// with what it draws, up to Limits; past them it only reads on, and the
// image is dropped.
type sixelDecoder struct {
	pal        [sixelRegisters][4]byte
	color      int
	x, y       int // the position of the next sixel, y the band's top
	w, h       int // the size drawn, or the raster attributes'
	stride     int // pixels a row of pix holds
	pix        []byte
	read       int
	over       bool
	opaque     bool // pixels not drawn take color 0
	cmd        byte // the command whose parameters are being read
	params     []int
	inParam    bool
	repeat     int
	background [4]byte
}

// vt340 is the VT340's palette, Sixel's default.
var vt340 = [16][3]byte{
	{0, 0, 0}, {51, 51, 204}, {204, 36, 36}, {51, 204, 51},
	{204, 51, 204}, {51, 204, 204}, {204, 204, 51}, {120, 120, 120},
	{69, 69, 69}, {87, 87, 153}, {153, 69, 69}, {87, 153, 87},
	{153, 87, 153}, {87, 153, 153}, {153, 153, 87}, {204, 204, 204},
}

// newSixel starts an image of DCS P1 ; P2 ; P3 q: P2 1 leaves pixels not
// drawn transparent.
func newSixel(params []byte) *sixelDecoder {
	d := &sixelDecoder{repeat: 1}
	for i, c := range vt340 {
		d.pal[i] = [4]byte{c[0], c[1], c[2], 255}
	}
	for i := 16; i < sixelRegisters; i++ {
		d.pal[i] = [4]byte{0, 0, 0, 255}
	}
	ps := bytes.Split(params, []byte(";"))
	d.opaque = len(ps) < 2 || string(ps[1]) != "1"
	return d
}

func (d *sixelDecoder) write(p []byte) {
	if d.read += len(p); d.read > MaxSixel {
		d.over = true
	}
	if d.over {
		return
	}
	for _, c := range p {
		if d.cmd != 0 {
			switch {
			case c >= '0' && c <= '9':
				if !d.inParam {
					d.params = append(d.params, 0)
					d.inParam = true
				}
				n := &d.params[len(d.params)-1]
				if *n < 1e7 {
					*n = *n*10 + int(c-'0')
				}
				continue
			case c == ';':
				if !d.inParam {
					d.params = append(d.params, 0)
				}
				d.inParam = false
				if len(d.params) > 16 {
					d.params = d.params[:16]
				}
				continue
			}
			d.command()
		}
		switch {
		case c >= '?' && c <= '~':
			d.sixel(c-'?', d.repeat)
			d.repeat = 1
		case c == '!' || c == '#' || c == '"':
			d.cmd, d.params, d.inParam = c, d.params[:0], false
		case c == '$':
			d.x = 0
		case c == '-':
			d.x, d.y = 0, d.y+6
		}
		if d.over {
			return
		}
	}
}

// command ends the parameters of the command being read.
func (d *sixelDecoder) command() {
	ps := d.params
	arg := func(i int) int {
		if i < len(ps) {
			return ps[i]
		}
		return 0
	}
	switch d.cmd {
	case '!':
		d.repeat = max(arg(0), 1)
	case '#':
		reg := arg(0) % sixelRegisters
		d.color = reg
		if len(ps) >= 5 {
			a, b, c := min(arg(2), 360), min(arg(3), 100), min(arg(4), 100)
			switch arg(1) {
			case 1:
				d.pal[reg] = hls(a, b, c)
			case 2:
				d.pal[reg] = [4]byte{byte(a * 255 / 100), byte(b * 255 / 100), byte(c * 255 / 100), 255}
			}
		}
	case '"':
		if w, h := arg(2), arg(3); w > 0 && h > 0 {
			if tooLarge(w, h) {
				d.over = true
			} else {
				d.grow(w, h)
				d.w, d.h = max(d.w, w), max(d.h, h)
			}
		}
	}
	d.cmd = 0
}

// sixel draws six pixels down from bits, n times across.
func (d *sixelDecoder) sixel(bits byte, n int) {
	if d.x+n > MaxSide {
		d.over = true
		return
	}
	if bits != 0 {
		right, bottom := d.x+n, d.y+6
		for bottom > d.y && bits&(1<<(bottom-d.y-1)) == 0 {
			bottom--
		}
		if tooLarge(right, bottom) || tooLarge(max(right, d.w), max(bottom, d.h)) {
			d.over = true
			return
		}
		d.grow(right, bottom)
		col := d.pal[d.color]
		for i := range 6 {
			if bits&(1<<i) == 0 {
				continue
			}
			row := (d.y + i) * d.stride * 4
			for x := d.x; x < right; x++ {
				copy(d.pix[row+x*4:], col[:])
			}
		}
		d.w, d.h = max(d.w, right), max(d.h, bottom)
	}
	d.x += n
}

// grow makes pix hold w×h pixels at least, doubling within Limits.
func (d *sixelDecoder) grow(w, h int) {
	rows := 0
	if d.stride > 0 {
		rows = len(d.pix) / 4 / d.stride
	}
	if w <= d.stride && h <= rows {
		return
	}
	stride, height := max(d.stride, 64), max(rows, 64)
	for stride < w {
		stride *= 2
	}
	for height < h {
		height *= 2
	}
	stride, height = min(stride, MaxSide), min(height, MaxSide)
	if int64(stride)*int64(height) > MaxPixels {
		// Doubling overshoots: take what is drawn and asked for, which
		// fits.
		stride, height = max(w, d.w), max(h, d.h)
	}
	pix := make([]byte, stride*height*4)
	n := min(stride, d.stride) * 4
	for y := range min(rows, height) {
		copy(pix[y*stride*4:y*stride*4+n], d.pix[y*d.stride*4:])
	}
	d.pix, d.stride = pix, stride
}

// image is the pixels drawn, w×h RGBA, or nil for none or too many.
func (d *sixelDecoder) image() (pix []byte, w, h int) {
	if d.cmd != 0 {
		d.command()
	}
	if d.over || d.w == 0 || d.h == 0 {
		return nil, 0, 0
	}
	d.grow(d.w, d.h)
	pix = make([]byte, d.w*d.h*4)
	bg := d.pal[0]
	for y := range d.h {
		row := d.pix[y*d.stride*4 : y*d.stride*4+d.w*4]
		dst := pix[y*d.w*4 : (y+1)*d.w*4]
		copy(dst, row)
		if d.opaque {
			for x := 0; x < len(dst); x += 4 {
				if dst[x+3] == 0 {
					copy(dst[x:], bg[:])
				}
			}
		}
	}
	return pix, d.w, d.h
}

// hls is a color of Sixel's HLS: hue in degrees, from blue at 0,
// lightness and saturation in percent.
func hls(h, l, s int) [4]byte {
	hue := float64((h+240)%360) / 360 // Sixel's 0 is blue, HLS's red
	lf, sf := float64(l)/100, float64(s)/100
	if sf == 0 {
		v := byte(lf * 255)
		return [4]byte{v, v, v, 255}
	}
	var q float64
	if lf < 0.5 {
		q = lf * (1 + sf)
	} else {
		q = lf + sf - lf*sf
	}
	p := 2*lf - q
	conv := func(t float64) byte {
		if t < 0 {
			t++
		}
		if t > 1 {
			t--
		}
		var v float64
		switch {
		case t < 1.0/6:
			v = p + (q-p)*6*t
		case t < 0.5:
			v = q
		case t < 2.0/3:
			v = p + (q-p)*(2.0/3-t)*6
		default:
			v = p
		}
		return byte(v*255 + 0.5)
	}
	return [4]byte{conv(hue + 1.0/3), conv(hue), conv(hue - 1.0/3), 255}
}
