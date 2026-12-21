package orb

import "math"

// sin and cos are fdlibm's, which V8 runs for JavaScript's Math.sin and
// Math.cos, the ones the upstream engine and its golden vectors were made
// with. Some dots sit exactly on a rubik band's edge, where cos(π/2) against
// sin(π) decides which side they fall, and Go's math.Sin and math.Cos round
// those last bits differently, so the frames would not match upstream. Every product that
// feeds a sum is converted to float64, so the compiler cannot fuse it into a
// multiply-add that rounds once where fdlibm rounds twice.
//
// Arguments past 2^19·π/2 need fdlibm's long reduction; there they go to
// math.Sin and math.Cos, since only time-driven motion reaches them, and
// the last bit of that does not show.

var (
	invpio2 = math.Float64frombits(0x3FE45F306DC9C883) // 53 bits of 2/π
	pio2_1  = math.Float64frombits(0x3FF921FB54400000) // first 33 bits of π/2
	pio2_1t = math.Float64frombits(0x3DD0B4611A626331) // π/2 - pio2_1
	pio2_2  = math.Float64frombits(0x3DD0B4611A600000) // second 33 bits of π/2
	pio2_2t = math.Float64frombits(0x3BA3198A2E037073) // π/2 - (pio2_1 + pio2_2)
	pio2_3  = math.Float64frombits(0x3BA3198A2E000000) // third 33 bits of π/2
	pio2_3t = math.Float64frombits(0x397B839A252049C1) // π/2 - (pio2_1 + pio2_2 + pio2_3)

	s1 = math.Float64frombits(0xBFC5555555555549)
	s2 = math.Float64frombits(0x3F8111111110F8A6)
	s3 = math.Float64frombits(0xBF2A01A019C161D5)
	s4 = math.Float64frombits(0x3EC71DE357B1FE7D)
	s5 = math.Float64frombits(0xBE5AE5E68A2B9CEB)
	s6 = math.Float64frombits(0x3DE5D93A5ACFD57C)

	c1 = math.Float64frombits(0x3FA555555555554C)
	c2 = math.Float64frombits(0xBF56C16C16C15177)
	c3 = math.Float64frombits(0x3EFA01A019CB1590)
	c4 = math.Float64frombits(0xBE927E4F809C52AD)
	c5 = math.Float64frombits(0x3E21EE9EBDB4B1C4)
	c6 = math.Float64frombits(0xBDA8FAE9BE8838D4)
)

// npio2hw are the high words of n·π/2 for n from 1 to 32, where reducing
// by n·π/2 cancels the most bits.
var npio2hw = [32]uint32{
	0x3FF921FB, 0x400921FB, 0x4012D97C, 0x401921FB, 0x401F6A7A, 0x4022D97C,
	0x4025FDBB, 0x402921FB, 0x402C463A, 0x402F6A7A, 0x4031475C, 0x4032D97C,
	0x40346B9C, 0x4035FDBB, 0x40378FDB, 0x403921FB, 0x403AB41B, 0x403C463A,
	0x403DD85A, 0x403F6A7A, 0x40407E4C, 0x4041475C, 0x4042106C, 0x4042D97C,
	0x4043A28C, 0x40446B9C, 0x404534AC, 0x4045FDBB, 0x4046C6CB, 0x40478FDB,
	0x404858EB, 0x404921FB,
}

// highWord is the sign, exponent and top 20 mantissa bits of x.
func highWord(x float64) uint32 { return uint32(math.Float64bits(x) >> 32) }

func sin(x float64) float64 {
	ix := highWord(x) & 0x7FFFFFFF
	switch {
	case ix <= 0x3FE921FB:
		return kernelSin(x, 0, false)
	case ix >= 0x7FF00000:
		return x - x
	case ix > 0x413921FB:
		return math.Sin(x)
	}
	n, y0, y1 := remPio2(x)
	switch n & 3 {
	case 0:
		return kernelSin(y0, y1, true)
	case 1:
		return kernelCos(y0, y1)
	case 2:
		return -kernelSin(y0, y1, true)
	default:
		return -kernelCos(y0, y1)
	}
}

func cos(x float64) float64 {
	ix := highWord(x) & 0x7FFFFFFF
	switch {
	case ix <= 0x3FE921FB:
		return kernelCos(x, 0)
	case ix >= 0x7FF00000:
		return x - x
	case ix > 0x413921FB:
		return math.Cos(x)
	}
	n, y0, y1 := remPio2(x)
	switch n & 3 {
	case 0:
		return kernelCos(y0, y1)
	case 1:
		return -kernelSin(y0, y1, true)
	case 2:
		return -kernelCos(y0, y1)
	default:
		return kernelSin(y0, y1, true)
	}
}

// remPio2 reduces x, at most 2^19·π/2 in size, to y0 + y1 in [-π/4, π/4]
// plus n quarter turns.
func remPio2(x float64) (n int32, y0, y1 float64) {
	hx := int32(highWord(x))
	ix := uint32(hx) & 0x7FFFFFFF
	if ix <= 0x3FE921FB {
		return 0, x, 0
	}
	if ix < 0x4002D97C {
		// Under 3π/4 one quarter turn is taken off. 33+53 bits of π are
		// enough, except right by π/2, which takes 33+33+53.
		if hx > 0 {
			z := x - pio2_1
			if ix != 0x3FF921FB {
				y0 = z - pio2_1t
				y1 = (z - y0) - pio2_1t
			} else {
				z -= pio2_2
				y0 = z - pio2_2t
				y1 = (z - y0) - pio2_2t
			}
			return 1, y0, y1
		}
		z := x + pio2_1
		if ix != 0x3FF921FB {
			y0 = z + pio2_1t
			y1 = (z - y0) + pio2_1t
		} else {
			z += pio2_2
			y0 = z + pio2_2t
			y1 = (z - y0) + pio2_2t
		}
		return -1, y0, y1
	}

	t := math.Abs(x)
	n = int32(float64(t*invpio2) + 0.5)
	fn := float64(n)
	r := t - float64(fn*pio2_1)
	w := float64(fn * pio2_1t)
	if n < 32 && ix != npio2hw[n-1] {
		y0 = r - w
	} else {
		// Near a multiple of π/2 bits cancel; go on with the next 33 bits
		// of π/2, and the next, while they do.
		j := int32(ix >> 20)
		y0 = r - w
		i := j - int32((highWord(y0)>>20)&0x7FF)
		if i > 16 {
			t = r
			w = float64(fn * pio2_2)
			r = t - w
			w = float64(fn*pio2_2t) - ((t - r) - w)
			y0 = r - w
			i = j - int32((highWord(y0)>>20)&0x7FF)
			if i > 49 {
				t = r
				w = float64(fn * pio2_3)
				r = t - w
				w = float64(fn*pio2_3t) - ((t - r) - w)
				y0 = r - w
			}
		}
	}
	y1 = (r - y0) - w
	if hx < 0 {
		return -n, -y0, -y1
	}
	return n, y0, y1
}

// kernelSin is sin(x + y) for |x| ≤ π/4, y the tail of x when tail is set.
func kernelSin(x, y float64, tail bool) float64 {
	if highWord(x)&0x7FFFFFFF < 0x3E400000 {
		return x
	}
	z := x * x
	v := z * x
	r := s2 + float64(z*(s3+float64(z*(s4+float64(z*(s5+float64(z*s6)))))))
	if !tail {
		return x + float64(v*(s1+float64(z*r)))
	}
	return x - ((float64(z*(float64(0.5*y)-float64(v*r))) - y) - float64(v*s1))
}

// kernelCos is cos(x + y) for |x| ≤ π/4, y the tail of x.
func kernelCos(x, y float64) float64 {
	ix := highWord(x) & 0x7FFFFFFF
	if ix < 0x3E400000 {
		return 1
	}
	z := x * x
	r := z * (c1 + float64(z*(c2+float64(z*(c3+float64(z*(c4+float64(z*(c5+float64(z*c6))))))))))
	if ix < 0x3FD33333 {
		return 1 - (float64(0.5*z) - (float64(z*r) - float64(x*y)))
	}
	qx := 0.28125
	if ix <= 0x3FE90000 {
		qx = math.Float64frombits(uint64(ix-0x00200000) << 32) // x/4
	}
	hz := float64(0.5*z) - qx
	a := 1 - qx
	return a - (hz - (float64(z*r) - float64(x*y)))
}
