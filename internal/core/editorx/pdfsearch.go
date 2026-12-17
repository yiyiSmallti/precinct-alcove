package editorx

import (
	"bytes"
	"context"
	"errors"
	"math"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf16"
)

const (
	maxPDFBytes   = 256 << 20
	maxPDFPages   = 20000
	maxPDFText    = 64 << 20
	maxPDFMatches = 1000
)

// PDFText is the text of a PDF's pages, read once and searched as the query
// changes.
type PDFText struct {
	pages [][]rune
	// Blank is how many pages gave no text: scans, or fonts that do not say
	// which characters they draw.
	Blank int
}

// PDFMatch is one place a query was found.
type PDFMatch struct {
	Page    int // from 1
	Snippet string
}

// Pages is how many pages there are.
func (t *PDFText) Pages() int { return len(t.pages) }

// ReadPDFText reads the text of a PDF. It gives up when ctx ends.
func ReadPDFText(ctx context.Context, path string) (t *PDFText, err error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if info.Size() > maxPDFBytes {
		return nil, errors.New("PDF 超过 256 MiB，没法查找")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return parsePDFText(ctx, data)
}

func parsePDFText(ctx context.Context, data []byte) (t *PDFText, err error) {
	// The file is anyone's: one that breaks the reader is a file that cannot
	// be searched, not the end of Alcove.
	defer func() {
		if recover() != nil {
			t, err = nil, errors.New("PDF 的内容读不出来")
		}
	}()
	f := readPDF(ctx, data)
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if f.encrypted {
		return nil, errors.New("PDF 加了密，没法查找文字")
	}
	pages := f.pages()
	if len(pages) == 0 {
		return nil, errors.New("PDF 的内容读不出来")
	}
	t = &PDFText{}
	fonts := map[pdfRef]*pdfFont{}
	total := 0
	for _, p := range pages {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		w := &pdfPage{f: f, fonts: fonts}
		if total < maxPDFText {
			var body []byte
			if a := f.array(p.contents); a != nil {
				for _, c := range a {
					body = append(append(body, f.streamOf(c)...), '\n')
				}
			} else {
				body = f.streamOf(p.contents)
			}
			w.run(ctx, body, p.resources, pdfMatrix{1, 0, 0, 1, 0, 0}, 0)
		}
		text := foldPDFText(w.out)
		total += len(text)
		if len(text) == 0 {
			t.Blank++
		}
		t.pages = append(t.pages, text)
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return t, nil
}

var ligatures = map[rune][]rune{'ﬀ': []rune("ff"), 'ﬁ': []rune("fi"), 'ﬂ': []rune("fl"), 'ﬃ': []rune("ffi"), 'ﬄ': []rune("ffl")}

// foldPDFText makes one line of a page's text: line ends are spaces, except
// within Chinese, Japanese and Korean, whose lines break anywhere.
func foldPDFText(in []rune) []rune {
	out := make([]rune, 0, len(in))
	for i := 0; i < len(in); i++ {
		if !unicode.IsSpace(in[i]) {
			if l, ok := ligatures[in[i]]; ok {
				out = append(out, l...)
			} else {
				out = append(out, in[i])
			}
			continue
		}
		line := false
		for ; i < len(in) && unicode.IsSpace(in[i]); i++ {
			line = line || in[i] == '\n'
		}
		if len(out) > 0 && i < len(in) && !(line && wideRune(out[len(out)-1]) && wideRune(in[i])) {
			out = append(out, ' ')
		}
		i--
	}
	return out
}

func wideRune(r rune) bool {
	return r >= 0x2E80 && r <= 0x9FFF || r >= 0xAC00 && r <= 0xD7AF || r >= 0xF900 && r <= 0xFAFF || r >= 0xFF00 && r <= 0xFFEF || r >= 0x20000
}

// Search finds query in the pages, in order.
func (t *PDFText) Search(query string, matchCase bool) []PDFMatch {
	q := []rune(strings.Join(strings.Fields(query), " "))
	if t == nil || len(q) == 0 {
		return nil
	}
	same := func(a, b rune) bool { return a == b }
	if !matchCase {
		for i := range q {
			q[i] = unicode.ToLower(q[i])
		}
		same = func(a, b rune) bool { return unicode.ToLower(a) == b }
	}
	var out []PDFMatch
	for n, page := range t.pages {
		for i := 0; i+len(q) <= len(page); {
			if !slices.EqualFunc(page[i:i+len(q)], q, same) {
				i++
				continue
			}
			from, to := max(0, i-28), min(len(page), i+len(q)+44)
			s := strings.TrimSpace(string(page[from:to]))
			if from > 0 {
				s = "…" + s
			}
			if to < len(page) {
				s += "…"
			}
			if out = append(out, PDFMatch{Page: n + 1, Snippet: s}); len(out) >= maxPDFMatches {
				return out
			}
			i += len(q)
		}
	}
	return out
}

type pdfPageRef struct {
	contents  any
	resources pdfDict
}

// pages walks the page tree, and takes the page objects as they come when
// the tree is broken.
func (f *pdfFile) pages() []pdfPageRef {
	var out []pdfPageRef
	seen := map[pdfRef]bool{}
	var walk func(v any, res pdfDict, depth int)
	walk = func(v any, res pdfDict, depth int) {
		if r, ok := v.(pdfRef); ok {
			if seen[r] {
				return
			}
			seen[r] = true
		}
		d := f.dict(v)
		if d == nil || depth > maxPDFDepth || len(out) >= maxPDFPages {
			return
		}
		if r := f.dict(d["Resources"]); r != nil {
			res = r
		}
		if kids := f.array(d["Kids"]); kids != nil {
			for _, k := range kids {
				walk(k, res, depth+1)
			}
			return
		}
		out = append(out, pdfPageRef{d["Contents"], res})
	}
	if cat := f.dict(f.root); cat != nil {
		walk(cat["Pages"], nil, 0)
	}
	if len(out) > 0 {
		return out
	}
	var nums []int
	for n, o := range f.objs {
		if d, ok := o.v.(pdfDict); ok && f.get(d["Type"]) == pdfName("Page") {
			nums = append(nums, n)
		}
	}
	slices.Sort(nums)
	for _, n := range nums {
		d := f.objs[n].v.(pdfDict)
		out = append(out, pdfPageRef{d["Contents"], f.dict(d["Resources"])})
	}
	return out
}

type pdfMatrix [6]float64

// mul is m applied before n.
func (m pdfMatrix) mul(n pdfMatrix) pdfMatrix {
	return pdfMatrix{
		m[0]*n[0] + m[1]*n[2], m[0]*n[1] + m[1]*n[3],
		m[2]*n[0] + m[3]*n[2], m[2]*n[1] + m[3]*n[3],
		m[4]*n[0] + m[5]*n[2] + n[4], m[4]*n[1] + m[5]*n[3] + n[5],
	}
}

// pdfPage writes a page's text as its instructions draw it, telling words
// and lines apart by where the glyphs go.
type pdfPage struct {
	f     *pdfFile
	fonts map[pdfRef]*pdfFont
	out   []rune

	placed     bool
	endX, endY float64 // where the last glyph ended
	height     float64
	ops        int
}

type pdfTextState struct {
	ctm                               pdfMatrix
	font                              *pdfFont
	size, charSp, wordSp, scale, lead float64
}

func (p *pdfPage) run(ctx context.Context, body []byte, res pdfDict, ctm pdfMatrix, depth int) {
	if depth > 8 || len(body) == 0 {
		return
	}
	l := &pdfLexer{b: body, content: true}
	st := pdfTextState{ctm: ctm, scale: 1}
	var stack []pdfTextState
	var args []any
	var tm, line pdfMatrix
	num := func(i int) float64 {
		if i < len(args) {
			n, _ := args[i].(float64)
			return n
		}
		return 0
	}
	move := func(x, y float64) {
		line = pdfMatrix{1, 0, 0, 1, x, y}.mul(line)
		tm = line
	}
	show := func(v any) {
		s, _ := v.(pdfStr)
		if st.font == nil || len(s) == 0 {
			return
		}
		for _, g := range st.font.glyphs(s) {
			at := tm.mul(st.ctm)
			size := math.Hypot(at[2], at[3]) * st.size
			p.place(at[4], at[5], size)
			for _, r := range g.text {
				if r != 0 && r != unicode.ReplacementChar {
					p.out = append(p.out, r)
				}
			}
			w := g.width/1000*st.size + st.charSp
			if g.space {
				w += st.wordSp
			}
			tm = pdfMatrix{1, 0, 0, 1, w * st.scale, 0}.mul(tm)
			end := tm.mul(st.ctm)
			p.endX, p.endY, p.height, p.placed = end[4], end[5], size, true
		}
	}
	for {
		v, ok := l.next(0)
		if !ok {
			return
		}
		op, isOp := v.(pdfOp)
		if !isOp {
			if len(args) < 64 {
				args = append(args, v)
			}
			continue
		}
		if p.ops++; p.ops%4096 == 0 && ctx.Err() != nil || len(p.out) > 4<<20 {
			return
		}
		switch op {
		case "q":
			if len(stack) < 256 {
				stack = append(stack, st)
			}
		case "Q":
			if n := len(stack); n > 0 {
				st, stack = stack[n-1], stack[:n-1]
			}
		case "cm":
			st.ctm = pdfMatrix{num(0), num(1), num(2), num(3), num(4), num(5)}.mul(st.ctm)
		case "BT":
			tm, line = pdfMatrix{1, 0, 0, 1, 0, 0}, pdfMatrix{1, 0, 0, 1, 0, 0}
		case "Tf":
			if len(args) > 1 {
				name, _ := args[0].(pdfName)
				st.font, st.size = p.font(p.f.dict(res["Font"])[name]), num(1)
			}
		case "Tc":
			st.charSp = num(0)
		case "Tw":
			st.wordSp = num(0)
		case "Tz":
			st.scale = num(0) / 100
		case "TL":
			st.lead = num(0)
		case "Td":
			move(num(0), num(1))
		case "TD":
			st.lead = -num(1)
			move(num(0), num(1))
		case "T*":
			move(0, -st.lead)
		case "Tm":
			line = pdfMatrix{num(0), num(1), num(2), num(3), num(4), num(5)}
			tm = line
		case "Tj":
			if len(args) > 0 {
				show(args[0])
			}
		case "'":
			move(0, -st.lead)
			if len(args) > 0 {
				show(args[0])
			}
		case "\"":
			st.wordSp, st.charSp = num(0), num(1)
			move(0, -st.lead)
			if len(args) > 2 {
				show(args[2])
			}
		case "TJ":
			if len(args) > 0 {
				a, _ := args[0].(pdfArray)
				for _, e := range a {
					if n, ok := e.(float64); ok {
						tm = pdfMatrix{1, 0, 0, 1, -n / 1000 * st.size * st.scale, 0}.mul(tm)
						continue
					}
					show(e)
				}
			}
		case "Do":
			if len(args) > 0 {
				name, _ := args[0].(pdfName)
				ref := p.f.dict(res["XObject"])[name]
				d := p.f.dict(ref)
				if p.f.get(d["Subtype"]) != pdfName("Form") {
					break
				}
				m := pdfMatrix{1, 0, 0, 1, 0, 0}
				if a := p.f.array(d["Matrix"]); len(a) == 6 {
					for i := range m {
						m[i] = p.f.num(a[i], m[i])
					}
				}
				inner := p.f.dict(d["Resources"])
				if inner == nil {
					inner = res
				}
				p.run(ctx, p.f.streamOf(ref), inner, m.mul(st.ctm), depth+1)
			}
		case "BI":
			// An inline image: its bytes are not instructions.
			for l.i < len(l.b) {
				i := bytes.Index(l.b[l.i:], []byte("EI"))
				if i < 0 {
					return
				}
				l.i += i + 2
				if l.i == len(l.b) || pdfSpace(l.b[l.i]) {
					break
				}
			}
		}
		args = args[:0]
	}
}

// place puts a space or a line end before a glyph at x, y when it does not
// follow the one before.
func (p *pdfPage) place(x, y, size float64) {
	if !p.placed || len(p.out) == 0 {
		return
	}
	h := max(size, p.height, 0.01)
	dx, dy := x-p.endX, y-p.endY
	if math.Abs(dy) > h*0.5 || dx < -h*2 {
		p.out = append(p.out, '\n')
	} else if dx > h*0.18 {
		p.out = append(p.out, ' ')
	}
}

// pdfFont turns a font's codes into text and widths.
type pdfFont struct {
	two      bool // codes are two bytes
	uni      map[uint32]string
	simple   *[256]rune
	ucs2     bool
	widths   map[uint32]float64
	fallback float64
}

type pdfGlyph struct {
	text  string
	width float64
	space bool
}

func (f *pdfFont) glyphs(s []byte) []pdfGlyph {
	out := make([]pdfGlyph, 0, len(s))
	step := 1
	if f.two {
		step = 2
	}
	for i := 0; i+step <= len(s); i += step {
		code := uint32(s[i])
		if f.two {
			code = code<<8 | uint32(s[i+1])
		}
		g := pdfGlyph{width: f.fallback, space: !f.two && code == ' '}
		if w, ok := f.widths[code]; ok {
			g.width = w
		}
		if t, ok := f.uni[code]; ok {
			g.text = t
		} else if f.ucs2 {
			g.text = string(rune(code))
		} else if f.simple != nil && code < 256 && f.simple[code] != 0 {
			g.text = string(f.simple[code])
		}
		out = append(out, g)
	}
	return out
}

func (p *pdfPage) font(v any) *pdfFont {
	ref, isRef := v.(pdfRef)
	if isRef {
		if f, ok := p.fonts[ref]; ok {
			return f
		}
	}
	f := p.f.font(p.f.dict(v))
	if isRef {
		p.fonts[ref] = f
	}
	return f
}

var type1Code = regexp.MustCompile(`dup\s+(\d{1,3})\s*/([A-Za-z0-9._]+)\s+put`)

func (f *pdfFile) font(d pdfDict) *pdfFont {
	// A font the page does not have draws as plain Latin, as viewers do.
	out := &pdfFont{widths: map[uint32]float64{}, fallback: 500, uni: pdfToUnicode(f.streamOf(d["ToUnicode"]))}
	if f.get(d["Subtype"]) == pdfName("Type0") {
		out.two, out.fallback = true, 1000
		enc, _ := f.get(d["Encoding"]).(pdfName)
		out.ucs2 = strings.Contains(string(enc), "UCS2") || strings.Contains(string(enc), "UTF16")
		if a := f.array(d["DescendantFonts"]); len(a) > 0 {
			desc := f.dict(a[0])
			out.fallback = f.num(desc["DW"], 1000)
			f.cidWidths(out.widths, f.array(desc["W"]))
		}
		return out
	}
	table := pdfEncoding(f, d["Encoding"])
	// A Type 1 font in the file says in its own program which characters its
	// codes are.
	if program := f.streamOf(f.dict(d["FontDescriptor"])["FontFile"]); d["Encoding"] == nil && program != nil {
		for _, m := range type1Code.FindAllSubmatch(program[:min(len(program), 64<<10)], 256) {
			if code, err := strconv.Atoi(string(m[1])); err == nil && code < 256 {
				table[code] = pdfGlyphRune(string(m[2]))
			}
		}
	}
	out.simple = &table
	first := f.num(d["FirstChar"], 0)
	scale := 1.0
	if f.get(d["Subtype"]) == pdfName("Type3") {
		if m := f.array(d["FontMatrix"]); len(m) == 6 {
			scale = f.num(m[0], 0.001) * 1000
		}
	}
	for i, w := range f.array(d["Widths"]) {
		out.widths[uint32(first)+uint32(i)] = f.num(w, 500) * scale
	}
	return out
}

func (f *pdfFile) cidWidths(out map[uint32]float64, a pdfArray) {
	for i := 0; i+1 < len(a); {
		c := f.num(a[i], 0)
		if list := f.array(a[i+1]); list != nil {
			for k, w := range list {
				out[uint32(c)+uint32(k)] = f.num(w, 1000)
			}
			i += 2
			continue
		}
		if i+2 >= len(a) {
			return
		}
		last, w := f.num(a[i+1], 0), f.num(a[i+2], 1000)
		for k := c; k <= last && k <= 0xFFFF; k++ {
			out[uint32(k)] = w
		}
		i += 3
	}
}

// pdfToUnicode reads the bfchar and bfrange lines of a font's ToUnicode map.
func pdfToUnicode(body []byte) map[uint32]string {
	if len(body) == 0 {
		return nil
	}
	out := map[uint32]string{}
	code := func(v any) (uint32, bool) {
		s, ok := v.(pdfStr)
		n := uint32(0)
		for _, b := range s {
			n = n<<8 | uint32(b)
		}
		return n, ok && len(s) <= 4
	}
	text := func(v any) []uint16 {
		s, _ := v.(pdfStr)
		u := make([]uint16, 0, len(s)/2)
		for i := 0; i+1 < len(s); i += 2 {
			u = append(u, uint16(s[i])<<8|uint16(s[i+1]))
		}
		return u
	}
	l := &pdfLexer{b: body, content: true}
	var args []any
	for len(out) < 1<<17 {
		v, ok := l.next(0)
		if !ok {
			break
		}
		op, isOp := v.(pdfOp)
		if !isOp {
			args = append(args, v)
			continue
		}
		switch op {
		case "endbfchar":
			for i := 0; i+1 < len(args); i += 2 {
				if c, ok := code(args[i]); ok {
					out[c] = string(utf16.Decode(text(args[i+1])))
				}
			}
		case "endbfrange":
			for i := 0; i+2 < len(args); i += 3 {
				lo, ok1 := code(args[i])
				hi, ok2 := code(args[i+1])
				if !ok1 || !ok2 || hi < lo || hi-lo > 0xFFFF {
					continue
				}
				if a, ok := args[i+2].(pdfArray); ok {
					for k, e := range a {
						out[lo+uint32(k)] = string(utf16.Decode(text(e)))
					}
					continue
				}
				u := text(args[i+2])
				if len(u) == 0 {
					continue
				}
				for c := lo; c <= hi; c++ {
					out[c] = string(utf16.Decode(u))
					u[len(u)-1]++
				}
			}
		}
		args = args[:0]
	}
	return out
}

// pdfEncoding is a simple font's table from codes to characters: Windows'
// Latin, or the Mac's, with the differences the font lists.
func pdfEncoding(f *pdfFile, v any) [256]rune {
	var t [256]rune
	for i := 32; i < 256; i++ {
		t[i] = rune(i)
	}
	win := []rune("€\u0000‚ƒ„…†‡ˆ‰Š‹Œ\u0000Ž\u0000\u0000‘’“”•–—˜™š›œ\u0000žŸ")
	mac := []rune("ÄÅÇÉÑÖÜáàâäãåçéèêëíìîïñóòôöõúùûü†°¢£§•¶ß®©™´¨≠ÆØ∞±≤≥¥µ∂∑∏π∫ªºΩæø¿¡¬√ƒ≈∆«»… ÀÃÕŒœ–—“”‘’÷◊ÿŸ⁄€‹›ﬁﬂ‡·‚„‰ÂÊÁËÈÍÎÏÌÓÔ\u0000ÒÚÛÙıˆ˜¯˘˙˚¸˝˛ˇ")
	copy(t[128:], win)
	base := f.get(v)
	d, _ := base.(pdfDict)
	if d != nil {
		base = f.get(d["BaseEncoding"])
	}
	if base == pdfName("MacRomanEncoding") {
		copy(t[128:], mac)
	}
	code := 0
	for _, e := range f.array(d["Differences"]) {
		switch e := f.get(e).(type) {
		case float64:
			code = int(e)
		case pdfName:
			if code >= 0 && code < 256 {
				t[code] = pdfGlyphRune(string(e))
			}
			code++
		}
	}
	return t
}

var pdfGlyphNames = map[string]rune{
	"space": ' ', "exclam": '!', "quotedbl": '"', "numbersign": '#', "dollar": '$', "percent": '%', "ampersand": '&',
	"quotesingle": '\'', "quoteright": '’', "quoteleft": '‘', "parenleft": '(', "parenright": ')', "asterisk": '*',
	"plus": '+', "comma": ',', "hyphen": '-', "minus": '−', "period": '.', "slash": '/', "zero": '0', "one": '1',
	"two": '2', "three": '3', "four": '4', "five": '5', "six": '6', "seven": '7', "eight": '8', "nine": '9',
	"colon": ':', "semicolon": ';', "less": '<', "equal": '=', "greater": '>', "question": '?', "at": '@',
	"bracketleft": '[', "backslash": '\\', "bracketright": ']', "asciicircum": '^', "underscore": '_', "grave": '`',
	"braceleft": '{', "bar": '|', "braceright": '}', "asciitilde": '~', "quotedblleft": '“', "quotedblright": '”',
	"endash": '–', "emdash": '—', "bullet": '•', "ellipsis": '…', "fi": 'ﬁ', "fl": 'ﬂ', "ff": 'ﬀ', "ffi": 'ﬃ', "ffl": 'ﬄ',
	"degree": '°', "copyright": '©', "registered": '®', "trademark": '™', "section": '§', "dotlessi": 'ı',
	"eacute": 'é', "egrave": 'è', "ecircumflex": 'ê', "edieresis": 'ë', "aacute": 'á', "agrave": 'à', "acircumflex": 'â',
	"adieresis": 'ä', "aring": 'å', "atilde": 'ã', "ccedilla": 'ç', "iacute": 'í', "idieresis": 'ï', "icircumflex": 'î',
	"ntilde": 'ñ', "oacute": 'ó', "ograve": 'ò', "ocircumflex": 'ô', "odieresis": 'ö', "otilde": 'õ', "oslash": 'ø',
	"uacute": 'ú', "ugrave": 'ù', "ucircumflex": 'û', "udieresis": 'ü', "germandbls": 'ß', "ae": 'æ', "oe": 'œ',
	"Eacute": 'É', "Egrave": 'È', "Adieresis": 'Ä', "Odieresis": 'Ö', "Udieresis": 'Ü', "Aring": 'Å', "Oslash": 'Ø',
	"AE": 'Æ', "OE": 'Œ', "Ccedilla": 'Ç', "Ntilde": 'Ñ',
}

func pdfGlyphRune(name string) rune {
	name, _, _ = strings.Cut(name, ".")
	if len(name) == 1 {
		return rune(name[0])
	}
	if r, ok := pdfGlyphNames[name]; ok {
		return r
	}
	hex := strings.TrimPrefix(name, "uni")
	if hex == name && len(name) > 4 && name[0] == 'u' {
		hex = name[1:]
	}
	if hex != name && len(hex) >= 4 {
		if n, err := strconv.ParseUint(hex[:min(len(hex), 6)], 16, 32); err == nil && n < 0x110000 {
			return rune(n)
		}
	}
	return 0
}
