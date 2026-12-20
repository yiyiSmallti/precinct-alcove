package editorx

import (
	"bytes"
	"compress/zlib"
	"context"
	"encoding/ascii85"
	"errors"
	"io"
	"strconv"
)

// The PDF reader reads what text search needs: objects wherever they are in
// the file (the cross-reference table is often damaged, and not needed to
// find them), object streams, and the usual text filters.

type (
	pdfName  string
	pdfRef   int
	pdfStr   []byte
	pdfOp    string
	pdfArray []any
	pdfDict  map[pdfName]any
	pdfObj   struct {
		v      any
		stream []byte
		gen    int
	}
)

const (
	maxPDFStream = 64 << 20
	maxPDFDepth  = 60
)

type pdfLexer struct {
	b []byte
	i int
	// content says the bytes are a page's instructions: no references.
	content bool
}

func pdfSpace(c byte) bool {
	return c == ' ' || c == '\n' || c == '\r' || c == '\t' || c == '\f' || c == 0
}

func pdfDelim(c byte) bool {
	return bytes.IndexByte([]byte("()<>[]{}/%"), c) >= 0
}

func (l *pdfLexer) space() {
	for l.i < len(l.b) {
		switch c := l.b[l.i]; {
		case pdfSpace(c):
			l.i++
		case c == '%':
			for l.i < len(l.b) && l.b[l.i] != '\n' && l.b[l.i] != '\r' {
				l.i++
			}
		default:
			return
		}
	}
}

// next is the next value, or a pdfOp for a bare word; ok is false at the end.
func (l *pdfLexer) next(depth int) (v any, ok bool) {
	l.space()
	if l.i >= len(l.b) || depth > maxPDFDepth {
		l.i = len(l.b)
		return nil, false
	}
	c := l.b[l.i]
	switch {
	case c == '/':
		l.i++
		var name []byte
		for l.i < len(l.b) && !pdfSpace(l.b[l.i]) && !pdfDelim(l.b[l.i]) {
			if l.b[l.i] == '#' && l.i+2 < len(l.b) {
				if n, err := strconv.ParseUint(string(l.b[l.i+1:l.i+3]), 16, 8); err == nil {
					name = append(name, byte(n))
					l.i += 3
					continue
				}
			}
			name = append(name, l.b[l.i])
			l.i++
		}
		return pdfName(name), true
	case c == '(':
		return l.literal(), true
	case c == '<' && l.i+1 < len(l.b) && l.b[l.i+1] == '<':
		l.i += 2
		d := pdfDict{}
		for {
			k, ok := l.next(depth + 1)
			if !ok || k == pdfOp(">>") {
				return d, true
			}
			name, isName := k.(pdfName)
			if !isName {
				continue
			}
			v, ok := l.next(depth + 1)
			if !ok || v == pdfOp(">>") {
				return d, true
			}
			d[name] = v
		}
	case c == '>' && l.i+1 < len(l.b) && l.b[l.i+1] == '>':
		l.i += 2
		return pdfOp(">>"), true
	case c == '<':
		return l.hex(), true
	case c == '[':
		l.i++
		a := pdfArray{}
		for {
			v, ok := l.next(depth + 1)
			if !ok || v == pdfOp("]") {
				return a, true
			}
			a = append(a, v)
		}
	case pdfDelim(c):
		l.i++
		return pdfOp(c), true
	}
	from := l.i
	for l.i < len(l.b) && !pdfSpace(l.b[l.i]) && !pdfDelim(l.b[l.i]) {
		l.i++
	}
	word := string(l.b[from:l.i])
	n, err := strconv.ParseFloat(word, 64)
	if err != nil || (word[0] >= 'A' && word[0] != '+' && word[0] != '-') {
		return pdfOp(word), true
	}
	if l.content || n != float64(int(n)) || n < 0 {
		return n, true
	}
	// "12 0 R" is a reference.
	save := l.i
	l.space()
	gen := l.i
	for l.i < len(l.b) && l.b[l.i] >= '0' && l.b[l.i] <= '9' {
		l.i++
	}
	if l.i > gen {
		l.space()
		if l.i < len(l.b) && l.b[l.i] == 'R' && (l.i+1 == len(l.b) || pdfSpace(l.b[l.i+1]) || pdfDelim(l.b[l.i+1])) {
			l.i++
			return pdfRef(int(n)), true
		}
	}
	l.i = save
	return n, true
}

func (l *pdfLexer) literal() pdfStr {
	out := pdfStr{}
	depth := 1
	for l.i++; l.i < len(l.b); l.i++ {
		c := l.b[l.i]
		switch c {
		case '(':
			depth++
		case ')':
			if depth--; depth == 0 {
				l.i++
				return out
			}
		case '\\':
			l.i++
			if l.i >= len(l.b) {
				return out
			}
			switch c = l.b[l.i]; c {
			case 'n':
				c = '\n'
			case 'r':
				c = '\r'
			case 't':
				c = '\t'
			case 'b':
				c = '\b'
			case 'f':
				c = '\f'
			case '\n':
				continue
			case '\r':
				if l.i+1 < len(l.b) && l.b[l.i+1] == '\n' {
					l.i++
				}
				continue
			default:
				if c >= '0' && c <= '7' {
					n := 0
					k := 0
					for ; k < 3 && l.i+k < len(l.b) && l.b[l.i+k] >= '0' && l.b[l.i+k] <= '7'; k++ {
						n = n*8 + int(l.b[l.i+k]-'0')
					}
					l.i += k - 1
					c = byte(n)
				}
			}
		}
		out = append(out, c)
	}
	return out
}

func (l *pdfLexer) hex() pdfStr {
	l.i++
	out := pdfStr{}
	n, half := byte(0), false
	for ; l.i < len(l.b); l.i++ {
		var d byte
		switch c := l.b[l.i]; {
		case c == '>':
			l.i++
			if half {
				out = append(out, n<<4)
			}
			return out
		case c >= '0' && c <= '9':
			d = c - '0'
		case c >= 'a' && c <= 'f':
			d = c - 'a' + 10
		case c >= 'A' && c <= 'F':
			d = c - 'A' + 10
		default:
			continue
		}
		if half {
			out = append(out, n<<4|d)
		}
		n, half = d, !half
	}
	return out
}

type pdfFile struct {
	ctx       context.Context
	objs      map[int]pdfObj
	root      any
	encrypted bool
}

// readPDF finds the objects of a file, the last of a number winning. It
// stops where it is when ctx ends. Each byte is looked at a few times at
// most, however many objects there are: files come with a hundred thousand.
func readPDF(ctx context.Context, data []byte) *pdfFile {
	f := &pdfFile{ctx: ctx, objs: map[int]pdfObj{}}
	// Where word is from at on, the end of the file when it is nowhere.
	find := func(word string, at int) int {
		if i := bytes.Index(data[at:], []byte(word)); i >= 0 {
			return at + i
		}
		return len(data)
	}
	at, pos, trailer := 0, -1, -1
	for ctx.Err() == nil {
		// Searched for again only once passed.
		if pos < at {
			pos = find("obj", at)
		}
		if trailer < at {
			trailer = find("trailer", at)
		}
		if trailer < pos {
			at = trailer + len("trailer")
			l := &pdfLexer{b: data, i: at}
			if l.space(); bytes.HasPrefix(data[l.i:], []byte("<<")) {
				d, _ := l.next(0)
				f.trailer(d)
				at = l.i
			}
			continue
		}
		if pos == len(data) {
			break
		}
		at = pos + 3
		num, gen, ok := pdfObjNumber(data, pos)
		if !ok {
			continue
		}
		l := &pdfLexer{b: data, i: at}
		v, ok := l.next(0)
		if !ok {
			break // the end of the file
		}
		o := pdfObj{v: v, gen: gen}
		l.space()
		if d, isDict := v.(pdfDict); isDict && bytes.HasPrefix(data[min(l.i, len(data)):], []byte("stream")) {
			from := l.i + len("stream")
			if from < len(data) && data[from] == '\r' {
				from++
			}
			if from < len(data) && data[from] == '\n' {
				from++
			}
			end := -1
			if n, ok := d["Length"].(float64); ok && n >= 0 && from+int(n) <= len(data) {
				rest := bytes.TrimLeft(data[from+int(n):min(len(data), from+int(n)+32)], "\r\n ")
				if bytes.HasPrefix(rest, []byte("endstream")) {
					end = from + int(n)
				}
			}
			if end < 0 {
				k := bytes.Index(data[min(from, len(data)):], []byte("endstream"))
				if k < 0 {
					break
				}
				end = from + k
			}
			o.stream = data[from:end]
			l.i = end
			if d["Type"] == pdfName("XRef") {
				f.trailer(d)
			}
		}
		f.objs[num] = o
		at = max(at, l.i)
		if d, isDict := v.(pdfDict); isDict && d["Type"] == pdfName("ObjStm") && !f.encrypted {
			f.objectStream(o)
		}
	}
	return f
}

// pdfObjNumber reads "12 0" before the "obj" at pos.
func pdfObjNumber(data []byte, pos int) (num, gen int, ok bool) {
	i := pos
	field := func() (string, bool) {
		end := i
		for end > 0 && pdfSpace(data[end-1]) {
			end--
		}
		from := end
		for from > 0 && data[from-1] >= '0' && data[from-1] <= '9' && end-from < 10 {
			from--
		}
		i = from
		return string(data[from:end]), from < end
	}
	g, ok := field()
	if !ok {
		return 0, 0, false
	}
	s, ok := field()
	if !ok {
		return 0, 0, false
	}
	n, err := strconv.Atoi(s)
	gen, _ = strconv.Atoi(g)
	return n, gen, err == nil
}

func (f *pdfFile) trailer(v any) {
	d, _ := v.(pdfDict)
	if _, ok := d["Encrypt"]; ok {
		f.encrypted = true
	}
	if r, ok := d["Root"]; ok {
		f.root = r
	}
}

func (f *pdfFile) objectStream(o pdfObj) {
	body, err := f.decode(o)
	if err != nil {
		return
	}
	d := o.v.(pdfDict)
	n, _ := f.get(d["N"]).(float64)
	first, _ := f.get(d["First"]).(float64)
	if first < 0 || int(first) > len(body) {
		return
	}
	head := &pdfLexer{b: body[:int(first)], content: true}
	for range int(min(n, 1e6)) {
		if f.ctx.Err() != nil {
			return
		}
		num, ok1 := head.next(0)
		off, ok2 := head.next(0)
		a, isNum := num.(float64)
		b, isOff := off.(float64)
		if !ok1 || !ok2 || !isNum || !isOff || b < 0 || int(first)+int(b) >= len(body) {
			return
		}
		l := &pdfLexer{b: body, i: int(first) + int(b)}
		if v, ok := l.next(0); ok {
			f.objs[int(a)] = pdfObj{v: v}
		}
	}
}

// get follows a reference.
func (f *pdfFile) get(v any) any {
	for range 8 {
		r, ok := v.(pdfRef)
		if !ok {
			return v
		}
		v = f.objs[int(r)].v
	}
	return nil
}

func (f *pdfFile) dict(v any) pdfDict {
	d, _ := f.get(v).(pdfDict)
	return d
}

func (f *pdfFile) array(v any) pdfArray {
	a, _ := f.get(v).(pdfArray)
	return a
}

func (f *pdfFile) num(v any, def float64) float64 {
	if n, ok := f.get(v).(float64); ok {
		return n
	}
	return def
}

// streamOf is the decoded stream of a reference, nil when it has none.
func (f *pdfFile) streamOf(v any) []byte {
	r, ok := v.(pdfRef)
	if !ok {
		return nil
	}
	b, _ := f.decode(f.objs[int(r)])
	return b
}

var errPDFFilter = errors.New("unsupported filter")

func (f *pdfFile) decode(o pdfObj) ([]byte, error) {
	if err := f.ctx.Err(); err != nil {
		return nil, err
	}
	d, ok := o.v.(pdfDict)
	if !ok || o.stream == nil {
		return nil, errPDFFilter
	}
	filters := pdfArray{}
	switch v := f.get(d["Filter"]).(type) {
	case pdfName:
		filters = pdfArray{v}
	case pdfArray:
		filters = v
	}
	b := o.stream
	for i, v := range filters {
		var r io.Reader
		switch f.get(v) {
		case pdfName("FlateDecode"), pdfName("Fl"):
			z, err := zlib.NewReader(bytes.NewReader(b))
			if err != nil {
				return nil, err
			}
			r = z
		case pdfName("LZWDecode"), pdfName("LZW"):
			// PDF's codes grow one early, which Go's reader does not read.
			return nil, errPDFFilter
		case pdfName("ASCII85Decode"), pdfName("A85"):
			if k := bytes.Index(b, []byte("~>")); k >= 0 {
				b = b[:k]
			}
			r = ascii85.NewDecoder(bytes.NewReader(bytes.TrimPrefix(bytes.TrimSpace(b), []byte("<~"))))
		case pdfName("ASCIIHexDecode"), pdfName("AHx"):
			l := &pdfLexer{b: append([]byte("<"), b...)}
			b = l.hex()
			continue
		default:
			return nil, errPDFFilter
		}
		out, err := io.ReadAll(io.LimitReader(r, maxPDFStream))
		if err != nil && len(out) == 0 {
			return nil, err
		}
		b = f.unpredict(out, d, i)
	}
	return b, nil
}

// unpredict undoes the PNG predictors a filter's parameters ask for.
func (f *pdfFile) unpredict(b []byte, d pdfDict, filter int) []byte {
	p := f.get(d["DecodeParms"])
	if a, ok := p.(pdfArray); ok {
		if filter >= len(a) {
			return b
		}
		p = f.get(a[filter])
	}
	parms, _ := p.(pdfDict)
	if f.num(parms["Predictor"], 1) < 10 {
		return b
	}
	bits := f.num(parms["Colors"], 1) * f.num(parms["BitsPerComponent"], 8)
	bpp := max(1, int(bits/8))
	width := int((bits*f.num(parms["Columns"], 1) + 7) / 8)
	if width <= 0 || width > 1<<20 {
		return b
	}
	out := make([]byte, 0, len(b))
	prev := make([]byte, width)
	for len(b) > 1 {
		kind := b[0]
		row := make([]byte, width)
		n := copy(row, b[1:])
		b = b[1+n:]
		for i := range row {
			var left, upLeft byte
			if i >= bpp {
				left, upLeft = row[i-bpp], prev[i-bpp]
			}
			switch kind {
			case 1:
				row[i] += left
			case 2:
				row[i] += prev[i]
			case 3:
				row[i] += byte((int(left) + int(prev[i])) / 2)
			case 4:
				row[i] += paeth(left, prev[i], upLeft)
			}
		}
		out = append(out, row...)
		prev = row
	}
	return out
}

func paeth(a, b, c byte) byte {
	p := int(a) + int(b) - int(c)
	pa, pb, pc := abs(p-int(a)), abs(p-int(b)), abs(p-int(c))
	if pa <= pb && pa <= pc {
		return a
	}
	if pb <= pc {
		return b
	}
	return c
}

func abs(n int) int {
	if n < 0 {
		return -n
	}
	return n
}
