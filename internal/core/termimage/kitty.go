package termimage

import (
	"bytes"
	"compress/zlib"
	"encoding/base64"
	"encoding/binary"
	"slices"
	"strconv"
)

// kittyGuard passes the Kitty graphics commands programs write on to the
// terminal, but for images over Limits, whose commands it drops, chunks
// and all, answering as the terminal would have refused them.
type kittyGuard struct {
	// Of the command being read: decided once its keys and the start of
	// its payload are in, then passed or dropped; cut when it passed but
	// its transmission went over MaxEncoded midway.
	decided, pass, cut, more bool
	// Across commands: chunking while a transmission passing has chunks
	// to come, dropping while one dropped has; sent is the base64 of the
	// transmission so far.
	chunking, dropping bool
	sent               int
}

// kittyPeek is how much of a payload decides a PNG's size: the signature
// and the IHDR chunk's width and height, in base64.
const kittyPeek = 32

func (g *kittyGuard) begin() { g.decided, g.pass, g.cut, g.more = false, false, false, false }

// write takes more of the command, which hold has from its ESC _ G.
func (g *kittyGuard) write(p []byte, hold *[]byte, out, answers []byte) ([]byte, []byte) {
	if !g.decided {
		*hold = append(*hold, p...)
		ctrl, payload, ok := bytes.Cut((*hold)[3:], []byte(";"))
		switch {
		case ok && len(payload) >= kittyPeek:
			answers = g.decide(ctrl, payload, answers)
		case !ok && len(ctrl) > 1024:
			g.decided, g.pass = true, true // not a command it reads
		default:
			return out, answers
		}
		if g.pass {
			out = append(out, *hold...)
			g.sent += len(payload)
		}
		*hold = (*hold)[:0]
		return out, answers
	}
	if !g.pass || g.cut {
		return out, answers
	}
	if g.sent += len(p); g.sent > MaxEncoded {
		g.cut = true
		return out, answers
	}
	return append(out, p...), answers
}

// end ends the command at its ST.
func (g *kittyGuard) end(hold *[]byte, out, answers []byte) ([]byte, []byte) {
	if !g.decided {
		ctrl, payload, _ := bytes.Cut((*hold)[3:], []byte(";"))
		answers = g.decide(ctrl, payload, answers)
		if g.pass {
			out = append(out, *hold...)
			g.sent += len(payload)
		}
	}
	*hold = (*hold)[:0]
	if !g.pass {
		return out, answers
	}
	out = append(out, "\x1b\\"...)
	if g.cut || g.sent > MaxEncoded {
		// What went is cut short, which the terminal refuses as it
		// completes; the program's next chunks go nowhere.
		if g.more {
			out = append(out, "\x1b_Gm=0;\x1b\\"...)
			g.dropping = true
		}
		g.chunking = false
	}
	return out, answers
}

// decide reads the command's keys and the start of its payload.
func (g *kittyGuard) decide(ctrl, payload, answers []byte) []byte {
	g.decided = true
	keys := map[string]string{}
	for _, kv := range bytes.Split(ctrl, []byte(",")) {
		if k, v, ok := bytes.Cut(kv, []byte("=")); ok {
			keys[string(k)] = string(v)
		}
	}
	g.more = keys["m"] == "1"
	switch {
	case g.dropping:
		// A chunk of a transmission dropped.
		g.dropping = g.more
		return answers
	case g.chunking:
		g.pass, g.chunking = true, g.more
		return answers
	}
	g.sent = 0
	a := keys["a"]
	if a != "" && a != "t" && a != "T" && a != "q" {
		g.pass = true
		return answers
	}
	w, _ := strconv.Atoi(keys["s"])
	h, _ := strconv.Atoi(keys["v"])
	if keys["f"] == "100" && keys["o"] == "" && (keys["t"] == "" || keys["t"] == "d") {
		w, h = pngSize(payload)
	}
	if tooLarge(w, h) {
		g.dropping = g.more
		if (keys["i"] != "" || keys["I"] != "") && keys["q"] != "2" {
			ans := "\x1b_G"
			if keys["i"] != "" {
				ans += "i=" + keys["i"]
			}
			if keys["I"] != "" {
				if keys["i"] != "" {
					ans += ","
				}
				ans += "I=" + keys["I"]
			}
			answers = append(answers, ans+";EFBIG:image is too large\x1b\\"...)
		}
		return answers
	}
	g.pass, g.chunking = true, g.more
	return answers
}

// pngSize reads a PNG's width and height from the start of its base64.
func pngSize(b64 []byte) (w, h int) {
	if len(b64) < kittyPeek {
		return 0, 0
	}
	head, err := base64.StdEncoding.DecodeString(string(b64[:kittyPeek]))
	if err != nil || len(head) < 24 || string(head[:8]) != "\x89PNG\r\n\x1a\n" || string(head[12:16]) != "IHDR" {
		return 0, 0
	}
	return int(binary.BigEndian.Uint32(head[16:20])), int(binary.BigEndian.Uint32(head[20:24]))
}

func tooLarge(w, h int) bool {
	return w < 0 || h < 0 || w > MaxSide || h > MaxSide || int64(w)*int64(h) > MaxPixels
}

// kittyPlace is how an image the filter made is placed: cols and rows
// scale it to that many cells (zero for its own size, or to keep its
// aspect ratio from the other), and stay leaves the cursor where it is.
type kittyPlace struct {
	cols, rows int
	stay       bool
}

// kittyChunk is the most base64 one command carries, as the protocol asks.
const kittyChunk = 4096

// Images the filter makes have ids of their own, counting down from
// firstID, under those the terminal gives images that come without one.
// It keeps maxKept of them: the terminal lets an image go with the rows
// that hold it as the screen clears, but keeps those that scroll out of
// the scrollback, up to StorageLimit; the filter deletes the oldest of its
// own past maxKept, which have scrolled far off.
const (
	firstID = 0x7f000000
	maxKept = 128
)

// kittyRGBA is the commands that transmit and place an image of RGBA
// pixels, compressed.
func (f *Filter) kittyRGBA(pix []byte, w, h int, pl kittyPlace) []byte {
	var z bytes.Buffer
	zw, _ := zlib.NewWriterLevel(&z, zlib.BestSpeed)
	zw.Write(pix)
	zw.Close()
	return f.kittyCommands("f=32,s="+strconv.Itoa(w)+",v="+strconv.Itoa(h)+",o=z", z.Bytes(), pl)
}

// kittyPNG is the commands that transmit and place a PNG.
func (f *Filter) kittyPNG(png []byte, pl kittyPlace) []byte {
	return f.kittyCommands("f=100", png, pl)
}

func (f *Filter) kittyCommands(format string, data []byte, pl kittyPlace) []byte {
	var out []byte
	if len(f.kept) >= maxKept {
		out = append(out, "\x1b_Ga=d,d=I,q=2,i="+strconv.FormatUint(uint64(f.kept[0]), 10)+"\x1b\\"...)
		f.kept = f.kept[1:]
	}
	f.lastID++
	id := firstID - f.lastID%firstID
	f.kept = append(f.kept, id)
	ctrl := "a=T,q=2,i=" + strconv.FormatUint(uint64(id), 10) + "," + format
	if pl.cols > 0 {
		ctrl += ",c=" + strconv.Itoa(pl.cols)
	}
	if pl.rows > 0 {
		ctrl += ",r=" + strconv.Itoa(pl.rows)
	}
	if pl.stay {
		ctrl += ",C=1"
	}
	enc := base64.StdEncoding.EncodeToString(data)
	out = slices.Grow(out, len(enc)+len(enc)/kittyChunk*12+len(ctrl)+16)
	for first := true; first || len(enc) > 0; first = false {
		n := min(len(enc), kittyChunk)
		out = append(out, "\x1b_G"...)
		if first {
			out = append(out, ctrl...)
			if n < len(enc) {
				out = append(out, ",m=1"...)
			}
		} else if n < len(enc) {
			out = append(out, "m=1"...)
		} else {
			out = append(out, "m=0"...)
		}
		out = append(out, ';')
		out = append(out, enc[:n]...)
		out = append(out, "\x1b\\"...)
		enc = enc[n:]
	}
	return out
}
