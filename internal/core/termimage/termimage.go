// Package termimage lets programs show images in Alcove's terminals.
//
// The terminal (MyGo's, on libghostty-vt) speaks the Kitty graphics
// protocol itself: it keeps images by cells, scrolls them with the text,
// lets them go with the rows that hold them, and sends them to the windows
// that show a session. Filter sits between a program's pseudo-terminal and
// that terminal and turns the other two protocols programs use into Kitty
// graphics commands on the way:
//
//   - iTerm2's inline images, OSC 1337 ; File=…:<base64> (and the
//     MultipartFile, FilePart, FileEnd form);
//   - Sixel, DCS … q … ST.
//
// It also bounds what any image may take (Limits), whichever protocol
// brings it, dropping one that is too large, and answers what programs ask
// before they draw: the primary device attributes report Sixel (4), Sixel's
// XTSMGRAPHICS is answered, and iTerm2's ReportCellSize. The terminal
// answers Kitty's own queries (a=q).
package termimage

import (
	"bytes"
	"strconv"
	"sync"
)

// Limits on images, whichever protocol brings them. What goes over is
// dropped, never shown in part, so that a program's output, however large
// or crafted, takes bounded memory.
const (
	// MaxSide is the most pixels an image may be across or down.
	MaxSide = 10000
	// MaxPixels is the most pixels an image may have (64 MB as RGBA).
	MaxPixels = 4096 * 4096
	// MaxEncoded is the most bytes of base64 one image may come in.
	MaxEncoded = 48 << 20
	// MaxSixel is the most bytes one Sixel image may come in.
	MaxSixel = 64 << 20
	// StorageLimit is the most bytes the images of one terminal take; the
	// terminal lets the oldest go past it (Options.ImageLimit).
	StorageLimit = 160 << 20
)

// Filter turns a program's output, as it comes in pieces, into what the
// terminal reads (Translate), and the terminal's answers into what the
// program reads (Reply). Translate runs on one goroutine; Reply and
// SetSize may run on others.
type Filter struct {
	st    state
	hold  []byte // the sequence being read, not yet passed on
	osc   oscKind
	drop  bool // the sequence being read went over its limit
	sixel *sixelDecoder
	kitty kittyGuard
	multi *multipart
	// lastID counts the images the filter made, kept their ids, oldest
	// first.
	lastID uint32
	kept   []uint32

	mu                       sync.Mutex
	cols, rows, cellW, cellH int
	da1                      int // device attribute queries not yet answered
}

type state uint8

const (
	ground    state = iota
	esc             // after ESC
	csi             // ESC [, in hold
	oscIntro        // ESC ], deciding from hold whether it is ours
	oscBody         // an OSC of ours, in hold
	oscEsc          // ESC within one of ours
	dcsIntro        // ESC P, deciding from hold whether it is Sixel
	sixelBody       // Sixel data, decoding
	sixelEsc        // ESC within Sixel data
	apcIntro        // ESC _, deciding whether it is Kitty graphics
	apcBody         // Kitty graphics, in hold or passing (kitty.pass)
	apcEsc          // ESC within Kitty graphics
)

type oscKind uint8

const (
	oscFile oscKind = iota + 1
	oscMultiStart
	oscPart
	oscEnd
	oscCellSize
)

var oscIntros = []struct {
	s    string
	kind oscKind
}{
	{"1337;File=", oscFile},
	{"1337;MultipartFile=", oscMultiStart},
	{"1337;FilePart=", oscPart},
	{"1337;FileEnd", oscEnd},
	{"1337;ReportCellSize", oscCellSize},
}

// maxCSI caps a control sequence the filter reads for queries; longer ones
// pass as they are.
const maxCSI = 64

// SetSize is the screen's size, in cells and a cell's pixels, for sizing
// images; zero values keep what was set before.
func (f *Filter) SetSize(cols, rows, cellW, cellH int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if cols > 0 && rows > 0 {
		f.cols, f.rows = cols, rows
	}
	if cellW > 0 && cellH > 0 {
		f.cellW, f.cellH = cellW, cellH
	}
}

// geometry is the screen's size, with the terminal's own defaults where
// none was set.
func (f *Filter) geometry() (cols, rows, cellW, cellH int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	cols, rows, cellW, cellH = f.cols, f.rows, f.cellW, f.cellH
	if cols <= 0 || rows <= 0 {
		cols, rows = 80, 24
	}
	if cellW <= 0 || cellH <= 0 {
		cellW, cellH = 8, 16
	}
	return
}

// Translate takes the next piece of output: out is what the terminal is to
// read in its place, answers what to write back to the program at once.
// A sequence cut by the end of p is held for the next piece.
func (f *Filter) Translate(p []byte) (out, answers []byte) {
	out = make([]byte, 0, len(p)+16)
	for i := 0; i < len(p); i++ {
		b := p[i]
		switch f.st {
		case ground:
			j := bytes.IndexByte(p[i:], 0x1b)
			if j < 0 {
				return append(out, p[i:]...), answers
			}
			out = append(out, p[i:i+j]...)
			i += j
			f.st = esc
		case esc:
			switch b {
			case '[':
				f.st, f.hold = csi, append(f.hold[:0], 0x1b, b)
			case ']':
				f.st, f.hold = oscIntro, append(f.hold[:0], 0x1b, b)
			case 'P':
				f.st, f.hold = dcsIntro, append(f.hold[:0], 0x1b, b)
			case '_':
				f.st, f.hold = apcIntro, append(f.hold[:0], 0x1b, b)
			case 0x1b:
				out = append(out, 0x1b)
			default:
				out = append(out, 0x1b, b)
				f.st = ground
			}
		case csi:
			f.hold = append(f.hold, b)
			if b >= 0x40 && b <= 0x7e {
				pass, ans := f.query(f.hold[2:len(f.hold)-1], b)
				if pass {
					out = append(out, f.hold...)
				}
				answers = append(answers, ans...)
				f.st = ground
			} else if b == 0x1b {
				// Cut by another escape, which starts over.
				out = append(out, f.hold[:len(f.hold)-1]...)
				f.st = esc
			} else if len(f.hold) > maxCSI || b < 0x20 {
				out = append(out, f.hold...)
				f.st = ground
			}
		case oscIntro:
			if b == 7 || b == 0x1b {
				// Ended (or cut) within the intro: only FileEnd and
				// ReportCellSize are whole without a body.
				body := string(f.hold[2:])
				if body == "1337;FileEnd" || body == "1337;ReportCellSize" {
					f.osc = oscEnd
					if body == "1337;ReportCellSize" {
						f.osc = oscCellSize
					}
					f.hold = f.hold[:0]
					if b == 7 {
						answers = append(answers, f.endOSC(&out)...)
						f.st = ground
					} else {
						f.st = oscEsc
					}
					continue
				}
				out = append(out, f.hold...)
				f.st = ground
				i-- // the terminator goes as it is
				continue
			}
			f.hold = append(f.hold, b)
			body := f.hold[2:]
			matched, whole := false, false
			for _, o := range oscIntros {
				if len(body) <= len(o.s) && o.s[:len(body)] == string(body) {
					matched = true
					if len(body) == len(o.s) && o.kind != oscEnd && o.kind != oscCellSize {
						whole, f.osc = true, o.kind
					}
				}
			}
			switch {
			case whole:
				f.st, f.drop = oscBody, false
				f.hold = f.hold[:0]
			case !matched:
				out = append(out, f.hold...)
				f.st = ground
			}
		case oscBody:
			if b == 7 {
				answers = append(answers, f.endOSC(&out)...)
				f.st = ground
				continue
			}
			if b == 0x1b {
				f.st = oscEsc
				continue
			}
			// Take the run up to the next terminator at once.
			j := i
			for j < len(p) && p[j] != 7 && p[j] != 0x1b {
				j++
			}
			if !f.drop {
				f.hold = append(f.hold, p[i:j]...)
				if len(f.hold) > MaxEncoded+4096 {
					f.drop, f.hold = true, nil
				}
			}
			i = j - 1
		case oscEsc:
			// ESC \ ends it; ESC and anything else cancels it, and that
			// goes on as an escape of its own.
			if b == '\\' {
				answers = append(answers, f.endOSC(&out)...)
				f.st = ground
				continue
			}
			f.abortOSC()
			f.st = esc
			i--
		case dcsIntro:
			if b >= '0' && b <= '9' || b == ';' {
				f.hold = append(f.hold, b)
				if len(f.hold) > 32 {
					out = append(out, f.hold...)
					f.st = ground
				}
				continue
			}
			if b == 'q' {
				f.sixel = newSixel(f.hold[2:])
				f.st = sixelBody
				continue
			}
			out = append(out, f.hold...)
			f.st = ground
			i--
		case sixelBody:
			j := i
			for j < len(p) && p[j] != 0x1b && p[j] != 0x18 && p[j] != 0x1a {
				j++
			}
			f.sixel.write(p[i:j])
			i = j
			if j < len(p) {
				if p[j] == 0x1b {
					f.st = sixelEsc
				} else {
					f.sixel, f.st = nil, ground // CAN, SUB: cancelled
				}
			}
		case sixelEsc:
			img := f.sixel
			f.sixel, f.st = nil, ground
			out = append(out, f.sixelImage(img)...)
			if b != '\\' {
				f.st = esc
				i--
			}
		case apcIntro:
			if b != 'G' {
				out = append(out, f.hold...)
				f.st = ground
				i--
				continue
			}
			f.hold = append(f.hold, b)
			f.kitty.begin()
			f.st = apcBody
		case apcBody:
			j := i
			for j < len(p) && p[j] != 0x1b {
				j++
			}
			out, answers = f.kitty.write(p[i:j], &f.hold, out, answers)
			i = j
			if j < len(p) {
				f.st = apcEsc
			}
		case apcEsc:
			if b == '\\' {
				out, answers = f.kitty.end(&f.hold, out, answers)
				f.st = ground
				continue
			}
			// An APC that an escape cuts is ended there, as terminals do.
			out, answers = f.kitty.end(&f.hold, out, answers)
			f.st = esc
			i--
		}
	}
	return out, answers
}

func (f *Filter) abortOSC() {
	f.hold, f.drop = f.hold[:0], false
	if f.osc == oscMultiStart || f.osc == oscPart {
		f.multi = nil
	}
}

// endOSC handles an OSC 1337 of ours that ended, writing the image it
// brings to out, and returns what to answer.
func (f *Filter) endOSC(out *[]byte) []byte {
	body, drop := f.hold, f.drop
	f.hold, f.drop = f.hold[:0], false
	if cap(f.hold) > 64<<10 {
		f.hold = nil // body stays good until this returns
	}
	switch f.osc {
	case oscCellSize:
		_, _, w, h := f.geometry()
		return []byte("\x1b]1337;ReportCellSize=" + strconv.Itoa(h) + ".0;" + strconv.Itoa(w) + ".0;1.0\x1b\\")
	case oscFile:
		if !drop {
			args, data, ok := bytes.Cut(body, []byte(":"))
			if ok {
				*out = append(*out, f.itermImage(parseArgs(args), data)...)
			}
		}
	case oscMultiStart:
		f.multi = nil
		if !drop {
			f.multi = &multipart{args: parseArgs(body)}
		}
	case oscPart:
		if m := f.multi; m != nil {
			if drop || len(m.data)+len(body) > MaxEncoded {
				f.multi = nil
			} else {
				m.data = append(m.data, body...)
			}
		}
	case oscEnd:
		if m := f.multi; m != nil {
			f.multi = nil
			*out = append(*out, f.itermImage(m.args, m.data)...)
		}
	}
	return nil
}

// query looks at a control sequence the program wrote, with its
// parameters and final byte: pass tells whether the terminal gets it, and
// answers is what to write back for it.
func (f *Filter) query(params []byte, final byte) (pass bool, answers []byte) {
	switch {
	case final == 'c' && (len(params) == 0 || string(params) == "0"):
		// Primary device attributes: the terminal answers, and Reply
		// adds Sixel to its answer.
		f.mu.Lock()
		f.da1++
		f.mu.Unlock()
		return true, nil
	case final == 'S' && len(params) > 0 && params[0] == '?':
		return false, f.graphicsAttributes(string(params[1:]))
	}
	return true, nil
}

// graphicsAttributes answers XTSMGRAPHICS (CSI ? Pi ; Pa ; Pv S): the
// color registers Sixel images have and the most pixels one may take.
// Setting them is acknowledged with what they stay.
func (f *Filter) graphicsAttributes(params string) []byte {
	ps := bytes.Split([]byte(params), []byte(";"))
	item, _ := strconv.Atoi(string(ps[0]))
	action := 0
	if len(ps) > 1 {
		action, _ = strconv.Atoi(string(ps[1]))
	}
	reply := func(s string) []byte { return []byte("\x1b[?" + strconv.Itoa(item) + ";" + s + "S") }
	if action < 1 || action > 4 {
		return reply("2;0")
	}
	switch item {
	case 1:
		return reply("0;" + strconv.Itoa(sixelRegisters))
	case 2:
		cols, rows, cw, ch := f.geometry()
		w, h := cols*cw, rows*ch
		if action == 4 {
			w, h = MaxSide, MaxSide
		}
		return reply("0;" + strconv.Itoa(min(w, MaxSide)) + ";" + strconv.Itoa(min(h, MaxSide)))
	}
	return reply("1;0")
}

// Reply takes what the terminal writes to the program, as answers to its
// queries, and returns it as the program is to read it: the primary
// device attributes report Sixel graphics (4).
func (f *Filter) Reply(p []byte) []byte {
	f.mu.Lock()
	pending := f.da1
	f.mu.Unlock()
	if pending == 0 {
		return p
	}
	var out []byte
	rest := p
	for pending > 0 {
		i := bytes.Index(rest, []byte("\x1b[?"))
		if i < 0 {
			break
		}
		j := i + 3
		for j < len(rest) && (rest[j] >= '0' && rest[j] <= '9' || rest[j] == ';') {
			j++
		}
		if j == len(rest) || rest[j] != 'c' || j == i+3 {
			out = append(out, rest[:i+3]...)
			rest = rest[i+3:]
			continue
		}
		pending--
		attrs := bytes.Split(rest[i+3:j], []byte(";"))
		has := false
		for _, a := range attrs[1:] {
			has = has || string(a) == "4"
		}
		out = append(out, rest[:i+3]...)
		out = append(out, attrs[0]...)
		if !has {
			out = append(out, ";4"...)
		}
		for _, a := range attrs[1:] {
			out = append(append(out, ';'), a...)
		}
		out = append(out, 'c')
		rest = rest[j+1:]
	}
	f.mu.Lock()
	f.da1 = pending
	f.mu.Unlock()
	if out == nil {
		return p
	}
	return append(out, rest...)
}

// StripKitty returns frames of a terminal without their Kitty graphics
// commands, for a viewer that shows no images, as one far away whose link
// carries frames of a bounded size: the cells stay, the pictures do not.
func StripKitty(p []byte) []byte {
	i := bytes.Index(p, []byte("\x1b_G"))
	if i < 0 {
		return p
	}
	out := make([]byte, 0, len(p))
	for i >= 0 {
		out = append(out, p[:i]...)
		end := bytes.Index(p[i:], []byte("\x1b\\"))
		if end < 0 {
			return out
		}
		p = p[i+end+2:]
		i = bytes.Index(p, []byte("\x1b_G"))
	}
	return append(out, p...)
}
