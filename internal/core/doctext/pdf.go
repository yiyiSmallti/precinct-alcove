// Package doctext reads the words out of documents people send, so a model
// that only takes text can still be given them. It reads; it never runs
// anything a document holds.
package doctext

import (
	"bytes"
	"compress/zlib"
	"encoding/ascii85"
	"encoding/hex"
	"errors"
	"io"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf16"
	"unicode/utf8"

	"golang.org/x/text/encoding/charmap"
	"golang.org/x/text/unicode/norm"
)

var (
	ErrEncrypted = errors.New("PDF 有密码保护，读不了")
	ErrNotPDF    = errors.New("不是 PDF 文件")
	ErrBroken    = errors.New("PDF 损坏或太复杂，读不了")
)

const (
	maxObjects  = 200000
	maxInflated = 64 << 20 // of all streams together
	maxDepth    = 4        // forms inside forms
	maxLetters  = 1 << 20  // codes of all fonts together
	maxText     = 4 << 20  // bytes of text, before it is cut to size
	maxFilters  = 8        // of one stream

	// Strangers send these files: one made to take forever is given up.
	readingTime = 10 * time.Second
)

// IsPDF reports whether data starts as a PDF does.
func IsPDF(data []byte) bool {
	head := data[:min(len(data), 1024)]
	return bytes.Contains(head, []byte("%PDF-"))
}

// PDF returns the text of a PDF, page by page, at most limit runes. A PDF
// whose pages are pictures gives "".
func PDF(data []byte, limit int) (text string, err error) {
	if !IsPDF(data) {
		return "", ErrNotPDF
	}
	defer func() {
		if recover() != nil { // no file may take the app down
			text, err = "", ErrBroken
		}
	}()
	d := &doc{raw: data, objs: map[int]any{}, budget: maxInflated, letters: maxLetters, fonts: map[int]*font{}, until: time.Now().Add(readingTime)}
	d.scan()
	if d.encrypted {
		return "", ErrEncrypted
	}
	var out strings.Builder
	for i, page := range d.pages() {
		if out.Len() > 0 && i > 0 {
			out.WriteString("\n\n")
		}
		d.content(&out, d.contents(page), d.resources(page), 0)
		if utf8.RuneCountInString(out.String()) > limit || d.late() {
			break
		}
	}
	text = tidy(out.String())
	if text == "" && d.late() {
		return "", ErrBroken
	}
	if r := []rune(text); len(r) > limit {
		text = string(r[:limit])
	}
	return text, nil
}

// Fonts often name a Chinese character by its radical, and place it alone.
var (
	radicals = regexp.MustCompile(`[\x{2E80}-\x{2FDF}]`)
	hanGap   = regexp.MustCompile(`(\p{Han}) +(\p{Han})`)
)

func tidy(s string) string {
	s = radicals.ReplaceAllStringFunc(s, norm.NFKC.String)
	s = hanGap.ReplaceAllString(hanGap.ReplaceAllString(s, "$1$2"), "$1$2")
	var lines []string
	blank := 0
	for _, line := range strings.Split(s, "\n") {
		line = strings.TrimRight(strings.Join(strings.Fields(line), " "), " ")
		if line == "" {
			if blank++; blank > 1 {
				continue
			}
		} else {
			blank = 0
		}
		lines = append(lines, line)
	}
	return strings.TrimSpace(strings.Join(lines, "\n"))
}

type (
	name   string
	pdfStr []byte
	ref    struct{ num, gen int }
	op     string
	dict   map[string]any
	stream struct {
		dict dict
		data []byte // still encoded
	}
)

type doc struct {
	raw       []byte
	objs      map[int]any
	budget    int
	letters   int
	until     time.Time
	encrypted bool
	fonts     map[int]*font
}

func (d *doc) late() bool { return time.Now().After(d.until) }

var objHead = regexp.MustCompile(`(\d+)[\x00\t\n\f\r ]+(\d+)[\x00\t\n\f\r ]+obj\b`)

// scan reads every object it finds, later ones over earlier, which is what
// an updated file means.
func (d *doc) scan() {
	var streams []stream
	end := 0
	for _, at := range objHead.FindAllSubmatchIndex(d.raw, maxObjects) {
		if at[0] < end { // inside the object before it
			continue
		}
		if d.late() {
			return
		}
		num, _ := strconv.Atoi(string(d.raw[at[2]:at[3]]))
		lx := &lexer{b: d.raw, i: at[1]}
		v := lx.object()
		if dc, ok := v.(dict); ok {
			if s, ok := lx.stream(dc); ok {
				v = s
				if nm(get(dc, "Type")) == "ObjStm" {
					streams = append(streams, s)
				}
			}
			if _, ok := dc["Encrypt"]; ok && nm(get(dc, "Type")) == "XRef" {
				d.encrypted = true
			}
		}
		d.objs[num], end = v, lx.i
	}
	for _, s := range streams {
		d.unpack(s)
	}
	// The classic trailer.
	end = 0
	for _, at := range regexp.MustCompile(`trailer[\x00\t\n\f\r ]*<<`).FindAllIndex(d.raw, -1) {
		if at[0] < end {
			continue
		}
		lx := &lexer{b: d.raw, i: at[1] - 2}
		if dc, ok := lx.object().(dict); ok {
			if _, ok := dc["Encrypt"]; ok {
				d.encrypted = true
			}
		}
		end = lx.i
	}
}

// unpack reads the objects kept inside an object stream.
func (d *doc) unpack(s stream) {
	data := d.decode(s)
	n, first := int(num(get(s.dict, "N"))), int(num(get(s.dict, "First")))
	if data == nil || n <= 0 || first <= 0 || first > len(data) {
		return
	}
	lx := &lexer{b: data[:first]}
	for range min(n, maxObjects) {
		id, ok1 := lx.object().(float64)
		off, ok2 := lx.object().(float64)
		if !ok1 || !ok2 || !(off >= 0 && off < float64(len(data)-first)) || d.budget < 0 || d.late() {
			return
		}
		if _, there := d.objs[int(id)]; !there {
			in := &lexer{b: data, i: first + int(off)}
			d.objs[int(id)] = in.object()
			d.budget -= in.i - first - int(off) // many may point at one long object
		}
	}
}

// resolve follows a reference, a few times at most.
func (d *doc) resolve(v any) any {
	for range 8 {
		r, ok := v.(ref)
		if !ok {
			return v
		}
		v = d.objs[r.num]
	}
	return nil
}

func get(dc dict, key string) any { return dc[key] }

func nm(v any) name {
	n, _ := v.(name)
	return n
}

func (d *doc) dictOf(v any) dict {
	switch x := d.resolve(v).(type) {
	case dict:
		return x
	case stream:
		return x.dict
	}
	return nil
}

func num(v any) float64 {
	f, _ := v.(float64)
	return f
}

// decode undoes a stream's filters; nil when one is not known.
func (d *doc) decode(s stream) []byte {
	data := s.data
	var filters []any
	switch f := d.resolve(s.dict["Filter"]).(type) {
	case name:
		filters = []any{f}
	case []any:
		filters = f
	}
	if len(filters) > maxFilters || d.late() {
		return nil
	}
	for _, f := range filters {
		var err error
		switch d.resolve(f) {
		case name("FlateDecode"), name("Fl"):
			var r io.ReadCloser
			if r, err = zlib.NewReader(bytes.NewReader(data)); err == nil {
				data, err = io.ReadAll(io.LimitReader(r, int64(d.budget)+1))
				if err != nil && len(data) > 0 { // a damaged tail
					err = nil
				}
				r.Close()
			}
		case name("ASCIIHexDecode"), name("AHx"):
			clean := bytes.Map(func(r rune) rune {
				if strings.ContainsRune("0123456789abcdefABCDEF", r) {
					return r
				}
				return -1
			}, bytes.TrimSuffix(bytes.TrimSpace(data), []byte(">")))
			if len(clean)%2 == 1 {
				clean = append(clean, '0')
			}
			data, err = hex.DecodeString(string(clean))
		case name("ASCII85Decode"), name("A85"):
			src := bytes.TrimPrefix(bytes.TrimSpace(data), []byte("<~"))
			if i := bytes.Index(src, []byte("~>")); i >= 0 {
				src = src[:i]
			}
			out := make([]byte, len(src))
			var n int
			n, _, err = ascii85.Decode(out, src, true)
			data = out[:n]
		default:
			return nil
		}
		if err != nil {
			return nil
		}
	}
	if d.budget -= len(data); d.budget < 0 {
		return nil
	}
	return data
}

// pages are the pages in order, from the catalog; every page object when
// there is no usable tree.
func (d *doc) pages() []dict {
	var out []dict
	var walk func(v any, depth int)
	seen := map[int]bool{}
	walk = func(v any, depth int) {
		if r, ok := v.(ref); ok {
			if seen[r.num] { // a tree that leads back into itself
				return
			}
			seen[r.num] = true
		}
		dc := d.dictOf(v)
		if dc == nil || depth > 32 || len(out) > 5000 {
			return
		}
		switch nm(get(dc, "Type")) {
		case "Pages":
			kids, _ := d.resolve(dc["Kids"]).([]any)
			for _, k := range kids {
				walk(k, depth+1)
			}
		case "Page":
			out = append(out, dc)
		}
	}
	for _, v := range d.objs {
		if dc, ok := v.(dict); ok && nm(get(dc, "Type")) == "Catalog" {
			walk(dc["Pages"], 0)
			if len(out) > 0 {
				return out
			}
		}
	}
	// No catalog that leads anywhere: pages in the order they stand.
	nums := make([]int, 0, len(d.objs))
	for k := range d.objs {
		nums = append(nums, k)
	}
	slices.Sort(nums)
	for _, k := range nums {
		if dc, ok := d.objs[k].(dict); ok && nm(get(dc, "Type")) == "Page" {
			out = append(out, dc)
		}
	}
	return out
}

// resources are a page's own, or those it inherits.
func (d *doc) resources(page dict) dict {
	for dc, i := page, 0; dc != nil && i < 32; dc, i = d.dictOf(dc["Parent"]), i+1 {
		if r := d.dictOf(dc["Resources"]); r != nil {
			return r
		}
	}
	return nil
}

func (d *doc) contents(page dict) []byte {
	var parts []any
	switch c := d.resolve(page["Contents"]).(type) {
	case []any:
		parts = c
	case stream:
		parts = []any{c}
	}
	var out []byte
	for _, p := range parts {
		if s, ok := d.resolve(p).(stream); ok {
			out = append(out, d.decode(s)...)
			out = append(out, '\n')
		}
	}
	return out
}

// font is how the codes of a string become letters.
type font struct {
	width int // bytes of a code, from its CMap
	cmap  map[string]string
	wide  bool // a composite font: no letters without a CMap
}

func (d *doc) font(v any) *font {
	r, isRef := v.(ref)
	if isRef {
		if f := d.fonts[r.num]; f != nil {
			return f
		}
	}
	f := &font{width: 1}
	dc := d.dictOf(v)
	if dc != nil {
		f.wide = nm(get(dc, "Subtype")) == "Type0"
		if f.wide {
			f.width = 2
		}
		if s, ok := d.resolve(dc["ToUnicode"]).(stream); ok {
			if data := d.decode(s); data != nil {
				f.cmap, f.width = parseCMap(data, f.width, &d.letters)
			}
		}
	}
	if isRef {
		d.fonts[r.num] = f
	}
	return f
}

var win = charmap.Windows1252

func (f *font) text(s []byte) string {
	if f == nil {
		f = &font{width: 1}
	}
	var b strings.Builder
	if f.cmap == nil {
		if f.wide {
			return ""
		}
		for _, c := range s {
			if r := win.DecodeByte(c); r >= ' ' || r == '\t' {
				b.WriteRune(r)
			}
		}
		return b.String()
	}
	for i := 0; i+f.width <= len(s) && b.Len() < maxText; i += f.width {
		if t, ok := f.cmap[string(s[i:i+f.width])]; ok {
			b.WriteString(t)
		} else if f.width == 1 && !f.wide {
			b.WriteRune(win.DecodeByte(s[i]))
		}
	}
	return b.String()
}

// parseCMap reads a ToUnicode CMap: codes to UTF-16 text.
func parseCMap(data []byte, width int, room *int) (map[string]string, int) {
	out := map[string]string{}
	lx := &lexer{b: data}
	var stack []any
	mode := ""
	for n := 0; n < 1<<20; n++ {
		v := lx.object()
		if v == nil && lx.i >= len(lx.b) {
			break
		}
		o, isOp := v.(op)
		if !isOp {
			stack = append(stack, v)
			continue
		}
		switch o {
		case "begincodespacerange", "beginbfchar", "beginbfrange":
			mode, stack = string(o), nil
		case "endcodespacerange":
			if len(stack) >= 1 {
				if s, ok := stack[0].(pdfStr); ok && len(s) > 0 {
					width = len(s)
				}
			}
			mode, stack = "", nil
		case "endbfchar":
			for i := 0; i+1 < len(stack); i += 2 {
				src, ok1 := stack[i].(pdfStr)
				dst, ok2 := stack[i+1].(pdfStr)
				if ok1 && ok2 && *room > 0 {
					*room--
					out[string(src)] = utf16Text(dst)
				}
			}
			mode, stack = "", nil
		case "endbfrange":
			for i := 0; i+2 < len(stack); i += 3 {
				lo, ok1 := stack[i].(pdfStr)
				hi, ok2 := stack[i+1].(pdfStr)
				if !ok1 || !ok2 || len(lo) != len(hi) || len(lo) == 0 || len(lo) > 4 {
					continue
				}
				a, z := code(lo), code(hi)
				if z < a || z-a > 65535 {
					continue
				}
				for c := a; c <= z && *room > 0; c++ {
					*room--
					key := codeBytes(c, len(lo))
					switch dst := stack[i+2].(type) {
					case pdfStr:
						next := append([]byte{}, dst...)
						if len(next) > 0 {
							// The last unit counts up with the code.
							add := c - a
							for j := len(next) - 1; j >= 0 && add > 0; j-- {
								sum := int(next[j]) + add
								next[j], add = byte(sum), sum>>8
							}
						}
						out[key] = utf16Text(next)
					case []any:
						if int(c-a) < len(dst) {
							if s, ok := dst[c-a].(pdfStr); ok {
								out[key] = utf16Text(s)
							}
						}
					}
				}
			}
			mode, stack = "", nil
		default:
			if mode == "" {
				stack = nil
			}
		}
	}
	return out, width
}

func code(b []byte) int {
	n := 0
	for _, c := range b {
		n = n<<8 | int(c)
	}
	return n
}

func codeBytes(n, width int) string {
	b := make([]byte, width)
	for i := width - 1; i >= 0; i-- {
		b[i], n = byte(n), n>>8
	}
	return string(b)
}

func utf16Text(b []byte) string {
	b = b[:min(len(b), 32)] // a code stands for a few letters at most
	if len(b)%2 == 1 {
		return string(b)
	}
	u := make([]uint16, len(b)/2)
	for i := range u {
		u[i] = uint16(b[2*i])<<8 | uint16(b[2*i+1])
	}
	return string(utf16.Decode(u))
}

// matrix is a PDF transformation, a b c d e f.
type matrix [6]float64

var unit = matrix{1, 0, 0, 1, 0, 0}

func (m matrix) times(n matrix) matrix {
	return matrix{
		m[0]*n[0] + m[1]*n[2], m[0]*n[1] + m[1]*n[3],
		m[2]*n[0] + m[3]*n[2], m[2]*n[1] + m[3]*n[3],
		m[4]*n[0] + m[5]*n[2] + n[4], m[4]*n[1] + m[5]*n[3] + n[5],
	}
}

// content writes the text a content stream shows.
func (d *doc) content(out *strings.Builder, data []byte, res dict, depth int) {
	if depth > maxDepth {
		return
	}
	fonts := d.dictOf(res["Font"])
	var cur *font
	lx := &lexer{b: data}
	var stack []any
	newline := func() {
		if s := out.String(); s != "" && !strings.HasSuffix(s, "\n") {
			out.WriteByte('\n')
		}
	}
	// Where text goes: the drawing matrix, its saved ones, and the matrix of
	// the text line. Words of one line are often each placed on their own,
	// so only a change of height starts a new line.
	ctm, line, saved := unit, unit, []matrix(nil)
	var height float64
	moved, placed := false, false
	show := func(v any) {
		if moved {
			at := line.times(ctm)
			size := math.Abs(at[3]) + math.Abs(at[1])
			switch {
			case placed && math.Abs(at[5]-height) > max(size, 1):
				newline()
			case placed && !strings.HasSuffix(out.String(), " ") && !strings.HasSuffix(out.String(), "\n"):
				out.WriteByte(' ')
			}
			height, moved, placed = at[5], false, true
		}
		switch x := v.(type) {
		case pdfStr:
			out.WriteString(cur.text(x))
		case []any:
			for _, part := range x {
				if out.Len() >= maxText {
					return
				}
				switch p := part.(type) {
				case pdfStr:
					out.WriteString(cur.text(p))
				case float64:
					if p < -200 {
						out.WriteByte(' ')
					}
				}
			}
		}
	}
	for n := 0; n < 1<<22 && out.Len() < maxText; n++ {
		if n%1024 == 0 && d.late() {
			return
		}
		v := lx.object()
		if v == nil && lx.i >= len(lx.b) {
			break
		}
		o, isOp := v.(op)
		if !isOp {
			if len(stack) < 64 {
				stack = append(stack, v)
			}
			continue
		}
		last := func(i int) any {
			if len(stack) > i {
				return stack[len(stack)-1-i]
			}
			return nil
		}
		nums := func(n int) (v matrix) {
			for i := range n {
				v[i] = num(last(n - 1 - i))
			}
			return v
		}
		switch o {
		case "q":
			if len(saved) < 64 {
				saved = append(saved, ctm)
			}
		case "Q":
			if n := len(saved); n > 0 {
				ctm, saved = saved[n-1], saved[:n-1]
			}
		case "cm":
			ctm = nums(6).times(ctm)
		case "BT":
			line, moved = unit, true
		case "Tf":
			if fonts != nil {
				if n, ok := last(1).(name); ok {
					cur = d.font(fonts[string(n)])
				}
			}
		case "Tj":
			show(last(0))
		case "TJ":
			show(last(0))
		case "'", "\"":
			newline()
			show(last(0))
		case "T*":
			newline()
		case "Td", "TD":
			d := nums(2)
			line, moved = matrix{1, 0, 0, 1, d[0], d[1]}.times(line), true
		case "Tm":
			line, moved = nums(6), true
		case "BI":
			lx.skipInlineImage()
		case "Do":
			if n, ok := last(0).(name); ok {
				if s, ok := d.resolve(d.dictOf(res["XObject"])[string(n)]).(stream); ok && nm(get(s.dict, "Subtype")) == "Form" {
					inner := d.dictOf(s.dict["Resources"])
					if inner == nil {
						inner = res
					}
					d.content(out, d.decode(s), inner, depth+1)
				}
			}
		}
		stack = stack[:0]
	}
}

// lexer reads PDF objects from b, from i on.
type lexer struct {
	b []byte
	i int
}

func space(c byte) bool {
	return c == 0 || c == '\t' || c == '\n' || c == '\f' || c == '\r' || c == ' '
}
func delim(c byte) bool { return strings.IndexByte("()<>[]{}/%", c) >= 0 }

func (l *lexer) skip() {
	for l.i < len(l.b) {
		switch c := l.b[l.i]; {
		case space(c):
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

// object reads the next value: a number, string, name, array, dictionary,
// reference, or an operator as op. nil at the end.
func (l *lexer) object() any {
	return l.value(0)
}

func (l *lexer) value(depth int) any {
	l.skip()
	if l.i >= len(l.b) || depth > 64 {
		l.i = len(l.b)
		return nil
	}
	c := l.b[l.i]
	switch {
	case c == '(':
		return l.literal()
	case c == '<' && l.i+1 < len(l.b) && l.b[l.i+1] == '<':
		l.i += 2
		dc := dict{}
		for {
			l.skip()
			if l.i+1 < len(l.b) && l.b[l.i] == '>' && l.b[l.i+1] == '>' {
				l.i += 2
				return dc
			}
			k, ok := l.value(depth + 1).(name)
			if !ok {
				return dc
			}
			dc[string(k)] = l.value(depth + 1)
		}
	case c == '<':
		end := bytes.IndexByte(l.b[l.i:], '>')
		if end < 0 {
			l.i = len(l.b)
			return nil
		}
		raw := bytes.Map(func(r rune) rune {
			if space(byte(r)) {
				return -1
			}
			return r
		}, l.b[l.i+1:l.i+end])
		l.i += end + 1
		if len(raw)%2 == 1 {
			raw = append(raw, '0')
		}
		s, _ := hex.DecodeString(string(raw))
		return pdfStr(s)
	case c == '[':
		l.i++
		var arr []any
		for len(arr) < 1<<16 {
			l.skip()
			if l.i >= len(l.b) {
				return arr
			}
			if l.b[l.i] == ']' {
				l.i++
				return arr
			}
			arr = append(arr, l.value(depth+1))
		}
		return arr
	case c == '/':
		l.i++
		start := l.i
		for l.i < len(l.b) && !space(l.b[l.i]) && !delim(l.b[l.i]) {
			l.i++
		}
		return name(unescapeName(l.b[start:l.i]))
	case c == ']' || c == '>' || c == ')' || c == '{' || c == '}':
		l.i++
		return op(string(c))
	}
	start := l.i
	for l.i < len(l.b) && !space(l.b[l.i]) && !delim(l.b[l.i]) {
		l.i++
	}
	word := string(l.b[start:l.i])
	if f, err := strconv.ParseFloat(word, 64); err == nil {
		// "n g R" is a reference.
		save := l.i
		if g, ok := l.peekInt(); ok {
			l.skip()
			if l.i < len(l.b) && l.b[l.i] == 'R' && (l.i+1 == len(l.b) || space(l.b[l.i+1]) || delim(l.b[l.i+1])) {
				l.i++
				return ref{int(f), g}
			}
		}
		l.i = save
		return f
	}
	switch word {
	case "true":
		return true
	case "false":
		return false
	case "null":
		return nil
	case "":
		l.i++
		return op("")
	}
	return op(word)
}

func (l *lexer) peekInt() (int, bool) {
	l.skip()
	start := l.i
	for l.i < len(l.b) && l.b[l.i] >= '0' && l.b[l.i] <= '9' {
		l.i++
	}
	if start == l.i || l.i < len(l.b) && !space(l.b[l.i]) {
		return 0, false
	}
	n, err := strconv.Atoi(string(l.b[start:l.i]))
	return n, err == nil
}

func unescapeName(b []byte) string {
	if bytes.IndexByte(b, '#') < 0 {
		return string(b)
	}
	var out []byte
	for i := 0; i < len(b); i++ {
		if b[i] == '#' && i+2 < len(b) {
			if v, err := strconv.ParseUint(string(b[i+1:i+3]), 16, 8); err == nil {
				out = append(out, byte(v))
				i += 2
				continue
			}
		}
		out = append(out, b[i])
	}
	return string(out)
}

func (l *lexer) literal() pdfStr {
	l.i++ // (
	var out []byte
	depth := 1
	for l.i < len(l.b) {
		c := l.b[l.i]
		l.i++
		switch c {
		case '(':
			depth++
		case ')':
			if depth--; depth == 0 {
				return out
			}
		case '\\':
			if l.i >= len(l.b) {
				return out
			}
			e := l.b[l.i]
			l.i++
			switch e {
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
			case '\r':
				if l.i < len(l.b) && l.b[l.i] == '\n' {
					l.i++
				}
				continue
			case '\n':
				continue
			default:
				if e >= '0' && e <= '7' {
					v := int(e - '0')
					for k := 0; k < 2 && l.i < len(l.b) && l.b[l.i] >= '0' && l.b[l.i] <= '7'; k++ {
						v = v*8 + int(l.b[l.i]-'0')
						l.i++
					}
					c = byte(v)
				} else {
					c = e
				}
			}
		}
		out = append(out, c)
	}
	return out
}

// stream reads the data after a stream's dictionary, when there is some.
func (l *lexer) stream(dc dict) (stream, bool) {
	l.skip()
	if !bytes.HasPrefix(l.b[l.i:], []byte("stream")) {
		return stream{}, false
	}
	l.i += len("stream")
	if l.i < len(l.b) && l.b[l.i] == '\r' {
		l.i++
	}
	if l.i < len(l.b) && l.b[l.i] == '\n' {
		l.i++
	}
	start := l.i
	if n, ok := dc["Length"].(float64); ok && n >= 0 && n <= float64(len(l.b)-start) {
		rest := l.b[start+int(n):]
		trimmed := bytes.TrimLeft(rest, "\r\n\t ")
		if bytes.HasPrefix(trimmed, []byte("endstream")) {
			l.i = start + int(n)
			return stream{dc, l.b[start:l.i]}, true
		}
	}
	end := bytes.Index(l.b[start:], []byte("endstream"))
	if end < 0 { // cut off: nothing whole comes after
		l.i = len(l.b)
		return stream{}, false
	}
	data := bytes.TrimRight(l.b[start:start+end], "\r\n")
	l.i = start + end
	return stream{dc, data}, true
}

// skipInlineImage passes over the data of an inline image, BI … ID … EI.
func (l *lexer) skipInlineImage() {
	id := bytes.Index(l.b[l.i:], []byte("ID"))
	if id < 0 {
		l.i = len(l.b)
		return
	}
	from := l.i + id + 2
	for k := from; k+2 <= len(l.b); k++ {
		if l.b[k] == 'E' && l.b[k+1] == 'I' && (k == 0 || space(l.b[k-1])) && (k+2 == len(l.b) || space(l.b[k+2])) {
			l.i = k + 2
			return
		}
	}
	l.i = len(l.b)
}
