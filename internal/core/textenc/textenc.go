// Package textenc reads text saved in an encoding other than UTF-8.
package textenc

import (
	"bytes"
	"unicode/utf8"

	"golang.org/x/text/encoding"
	"golang.org/x/text/encoding/charmap"
	"golang.org/x/text/encoding/japanese"
	"golang.org/x/text/encoding/korean"
	"golang.org/x/text/encoding/simplifiedchinese"
	"golang.org/x/text/encoding/traditionalchinese"
	"golang.org/x/text/encoding/unicode"
)

// The names of the encodings. Auto tells which one a text is in.
const (
	Auto     = "auto"
	GB18030  = "gb18030"
	Big5     = "big5"
	ShiftJIS = "shiftjis"
	EUCKR    = "euckr"
	Western  = "windows1252"
)

var encodings = map[string]encoding.Encoding{
	GB18030:  simplifiedchinese.GB18030,
	Big5:     traditionalchinese.Big5,
	ShiftJIS: japanese.ShiftJIS,
	EUCKR:    korean.EUCKR,
	Western:  charmap.Windows1252,
}

// IsUTF8 reports whether b is UTF-8 text.
func IsUTF8(b []byte) bool { return bytes.IndexByte(b, 0) < 0 && utf8.Valid(b) }

// DecodePair gives two versions of a file as UTF-8. Text that is UTF-8 stays
// as it is and text that starts with a UTF-16 mark is read as that; anything
// else is in enc. It reports false for what is not text, or when enc is "".
func DecodePair(a, b []byte, enc string) (x, y []byte, ok bool) {
	if enc == "" {
		return a, b, false
	}
	if enc == Auto {
		var sample []byte
		for _, d := range [][]byte{a, b} {
			if !IsUTF8(d) && !utf16Mark(d) {
				sample = append(append(sample, d...), '\n')
			}
		}
		enc = detect(sample)
	}
	if x, ok = decode(a, enc); !ok {
		return a, b, false
	}
	if y, ok = decode(b, enc); !ok {
		return a, b, false
	}
	return x, y, true
}

func utf16Mark(b []byte) bool {
	return bytes.HasPrefix(b, []byte{0xff, 0xfe}) || bytes.HasPrefix(b, []byte{0xfe, 0xff})
}

func decode(b []byte, enc string) ([]byte, bool) {
	if IsUTF8(b) {
		return b, true
	}
	e := encodings[enc]
	if utf16Mark(b) {
		e = unicode.UTF16(unicode.LittleEndian, unicode.UseBOM)
	} else if bytes.IndexByte(b, 0) >= 0 {
		return nil, false
	}
	if e == nil {
		return nil, false
	}
	out, err := e.NewDecoder().Bytes(b)
	return out, err == nil && bytes.IndexByte(out, 0) < 0
}

// maxSample is how much of a text is looked at to tell its encoding.
const maxSample = 256 << 10

// detect names the encoding of text that is not UTF-8, "" for what is no text.
func detect(b []byte) string {
	for _, c := range b {
		if c < ' ' && c != '\t' && c != '\n' && c != '\r' && c != '\f' && c != 0x1b {
			return ""
		}
	}
	if len(b) > maxSample {
		b = b[:maxSample]
		if i := bytes.LastIndexByte(b, '\n'); i > 0 {
			b = b[:i] // not in the middle of a character
		}
	}
	best, top := "", 0.5
	for _, c := range []struct {
		name  string
		score func([]byte) (float64, int)
	}{
		{GB18030, scoreGB},
		{EUCKR, scoreKR},
		{Big5, scoreBig5},
		{ShiftJIS, scoreJIS},
	} {
		out, err := encodings[c.name].NewDecoder().Bytes(b)
		if err != nil || bytes.ContainsRune(out, utf8.RuneError) {
			continue
		}
		v, n := c.score(b)
		// Hangul sits where Chinese has its commonest characters, so a few
		// of them prove nothing; many and nothing else do.
		if v > top || c.name == EUCKR && n >= 8 && v >= top {
			best, top = c.name, v
		}
	}
	if best != "" || len(b) == 0 {
		return best
	}
	for _, c := range b {
		switch c {
		case 0x81, 0x8d, 0x8f, 0x90, 0x9d: // no characters of it
			return ""
		}
	}
	return Western
}

// pairs averages how usual each two-byte character is, and counts them.
func pairs(b []byte, single func(c byte) bool, usual func(hi, lo byte) float64) (float64, int) {
	sum, n := 0.0, 0
	for i := 0; i < len(b); i++ {
		if b[i] < 0x80 {
			continue
		}
		n++
		if single != nil && single(b[i]) || i+1 == len(b) {
			continue
		}
		sum += usual(b[i], b[i+1])
		i++
	}
	if n == 0 {
		return 0, 0
	}
	return sum / float64(n), n
}

const rare = 0.2

func scoreGB(b []byte) (float64, int) {
	return pairs(b, nil, func(hi, lo byte) float64 {
		switch {
		case lo < 0xa1:
			return rare
		case hi >= 0xb0 && hi <= 0xd7:
			return 1
		case hi == 0xa1 || hi == 0xa3:
			return 0.9
		}
		return rare
	})
}

func scoreKR(b []byte) (float64, int) {
	return pairs(b, nil, func(hi, lo byte) float64 {
		if lo >= 0xa1 && hi >= 0xb0 && hi <= 0xc8 {
			return 1
		}
		return rare
	})
}

func scoreBig5(b []byte) (float64, int) {
	return pairs(b, nil, func(hi, _ byte) float64 {
		switch {
		case hi >= 0xa4 && hi <= 0xc6:
			return 1
		case hi == 0xa1:
			return 0.9
		}
		return rare
	})
}

func scoreJIS(b []byte) (float64, int) {
	half := func(c byte) bool { return c >= 0xa1 && c <= 0xdf }
	return pairs(b, half, func(hi, lo byte) float64 {
		switch {
		case hi == 0x82 && lo >= 0x9f, hi == 0x83 && lo <= 0x96:
			return 1
		case hi == 0x81, hi >= 0x88 && hi <= 0x97:
			return 0.9
		}
		return rare
	})
}
