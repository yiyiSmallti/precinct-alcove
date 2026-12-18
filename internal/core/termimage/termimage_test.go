package termimage

import (
	"bytes"
	"compress/zlib"
	"encoding/base64"
	"encoding/binary"
	"fmt"
	"hash/crc32"
	"image"
	"image/jpeg"
	"image/png"
	"io"
	"regexp"
	"strings"
	"testing"
)

// run translates p whole, and again a byte at a time, which must come out
// the same: output arrives in pieces cut anywhere.
func run(t *testing.T, p string) (out, answers string) {
	t.Helper()
	var whole Filter
	o, a := whole.Translate([]byte(p))
	var bytewise Filter
	var o2, a2 []byte
	for i := range len(p) {
		x, y := bytewise.Translate([]byte{p[i]})
		o2, a2 = append(o2, x...), append(a2, y...)
	}
	if !bytes.Equal(o, o2) || !bytes.Equal(a, a2) {
		t.Fatalf("pieces differ:\nwhole %q %q\nbytes %q %q", clip(o), a, clip(o2), a2)
	}
	return string(o), string(a)
}

func clip(b []byte) []byte {
	if len(b) > 300 {
		return b[:300]
	}
	return b
}

// command is a Kitty graphics command the filter wrote: its keys and the
// payload of all its chunks.
type command struct {
	keys    map[string]string
	payload string
}

var apc = regexp.MustCompile(`\x1b_G([^;\x1b]*)(?:;([^\x1b]*))?\x1b\\`)

// commands reads the Kitty graphics commands in out, chunks joined.
func commands(out string) []command {
	var cmds []command
	more := false
	for _, m := range apc.FindAllStringSubmatch(out, -1) {
		keys := map[string]string{}
		for _, kv := range strings.Split(m[1], ",") {
			k, v, _ := strings.Cut(kv, "=")
			keys[k] = v
		}
		if more {
			cmds[len(cmds)-1].payload += m[2]
		} else {
			cmds = append(cmds, command{keys, m[2]})
		}
		more = keys["m"] == "1"
	}
	return cmds
}

// pixels decodes a command's RGBA payload.
func pixels(t *testing.T, c command) []byte {
	t.Helper()
	raw, err := base64.StdEncoding.DecodeString(c.payload)
	if err != nil {
		t.Fatal(err)
	}
	if c.keys["o"] == "z" {
		r, err := zlib.NewReader(bytes.NewReader(raw))
		if err != nil {
			t.Fatal(err)
		}
		if raw, err = io.ReadAll(r); err != nil {
			t.Fatal(err)
		}
	}
	return raw
}

func pngOf(w, h int) []byte {
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for i := range img.Pix {
		img.Pix[i] = byte(i)
	}
	var b bytes.Buffer
	png.Encode(&b, img)
	return b.Bytes()
}

// pngHeader is the start of a PNG of w×h, as far as its size.
func pngHeader(w, h int) []byte {
	ihdr := binary.BigEndian.AppendUint32([]byte("IHDR"), uint32(w))
	ihdr = binary.BigEndian.AppendUint32(ihdr, uint32(h))
	ihdr = append(ihdr, 8, 6, 0, 0, 0)
	b := append([]byte("\x89PNG\r\n\x1a\n"), 0, 0, 0, 13)
	b = append(b, ihdr...)
	return binary.BigEndian.AppendUint32(b, crc32.ChecksumIEEE(ihdr))
}

func iterm(args string, data []byte) string {
	return "\x1b]1337;File=" + args + ":" + base64.StdEncoding.EncodeToString(data) + "\a"
}

func TestPassesOtherOutput(t *testing.T) {
	in := "plain \x1b[31mred\x1b[0m \x1b]0;title\a \x1b]8;;http://x\x1b\\link\x1b]8;;\x1b\\" +
		"\x1b]1337;SetUserVar=a=Yg==\a \x1bP$qm\x1b\\ \x1bP+q544e\x1b\\ \x1b_Xother\x1b\\ \x1b7\x1b8 \x1b[?2004h" +
		"\x1b]133;C\x1b\\ \x1b\x1b[A \x1b[1;\x1b[2J \x1b[c\x1b[>c \x1b]1337;FileX\a"
	out, ans := run(t, in)
	if out != in || ans != "" {
		t.Errorf("changed:\n%q\n%q\nanswers %q", in, out, ans)
	}
}

func TestITermPNG(t *testing.T) {
	data := pngOf(30, 20)
	out, _ := run(t, "before"+iterm("name=eC5wbmc=;size=9;inline=1", data)+"after")
	cmds := commands(out)
	if !strings.HasPrefix(out, "before\x1b_G") || !strings.HasSuffix(out, "\x1b\\after") || len(cmds) != 1 {
		t.Fatalf("%q", clip([]byte(out)))
	}
	c := cmds[0]
	if c.keys["a"] != "T" || c.keys["f"] != "100" || c.keys["q"] != "2" || c.keys["c"] != "" || c.keys["C"] != "" {
		t.Errorf("keys %v", c.keys)
	}
	if got, _ := base64.StdEncoding.DecodeString(c.payload); !bytes.Equal(got, data) {
		t.Error("the PNG changed on the way")
	}
}

func TestITermJPEGAndChunks(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, 200, 120))
	for i := range img.Pix {
		img.Pix[i] = byte(i * 7)
	}
	var b bytes.Buffer
	jpeg.Encode(&b, img, nil)
	out, _ := run(t, iterm("inline=1;doNotMoveCursor=1", b.Bytes()))
	cmds := commands(out)
	if len(cmds) != 1 {
		t.Fatalf("%d commands", len(cmds))
	}
	c := cmds[0]
	if c.keys["f"] != "32" || c.keys["s"] != "200" || c.keys["v"] != "120" || c.keys["C"] != "1" {
		t.Errorf("keys %v", c.keys)
	}
	if n := len(pixels(t, c)); n != 200*120*4 {
		t.Errorf("%d bytes of pixels", n)
	}
	if strings.Count(out, "\x1b_G") < 2 {
		t.Error("a large payload went in one command")
	}
	for _, m := range apc.FindAllStringSubmatch(out, -1) {
		if len(m[2]) > kittyChunk {
			t.Errorf("a chunk of %d", len(m[2]))
		}
	}
}

func TestITermMultipart(t *testing.T) {
	enc := base64.StdEncoding.EncodeToString(pngOf(10, 10))
	in := "\x1b]1337;MultipartFile=inline=1;width=4\a"
	for len(enc) > 0 {
		n := min(len(enc), 50)
		in += "\x1b]1337;FilePart=" + enc[:n] + "\x1b\\"
		enc = enc[n:]
	}
	in += "\x1b]1337;FileEnd\a"
	out, _ := run(t, in)
	cmds := commands(out)
	if len(cmds) != 1 || cmds[0].keys["c"] != "4" {
		t.Fatalf("%q", out)
	}
}

func TestITermSizes(t *testing.T) {
	f := &Filter{}
	f.SetSize(100, 40, 10, 20)
	for _, c := range []struct {
		args       string
		cols, rows int
	}{
		{"", 0, 0},                    // its own size, 300×200
		{"width=10", 10, 0},           // cells; rows follow the aspect ratio
		{"height=5", 0, 5},            // cells
		{"width=55px", 6, 0},          // pixels, rounded up to cells
		{"width=50%", 50, 0},          // of the screen
		{"height=50%", 0, 20},         //
		{"width=10;height=10", 10, 0}, // fits across: 10 cells are 100 px, 10 rows 200
		{"width=40;height=2", 0, 2},   // fits down
		{"width=10;height=3;preserveAspectRatio=0", 10, 3},
		{"width=bogus", 0, 0},
	} {
		pl := f.itermPlace(parseArgs([]byte(c.args)), 300, 200)
		if pl.cols != c.cols || pl.rows != c.rows {
			t.Errorf("%q: %d×%d cells, want %d×%d", c.args, pl.cols, pl.rows, c.cols, c.rows)
		}
	}
	// Wider than the screen, it shrinks to fit.
	if pl := f.itermPlace(nil, 2000, 100); pl.cols != 100 {
		t.Errorf("a wide image takes %d columns", pl.cols)
	}
}

func TestITermRefused(t *testing.T) {
	for name, in := range map[string]string{
		"download":   iterm("name=YQ==;size=3", pngOf(2, 2)),
		"not image":  iterm("inline=1", []byte("hello, world")),
		"bad base64": "\x1b]1337;File=inline=1:!!!!\a",
		"too wide":   iterm("inline=1", pngHeader(MaxSide+1, 1)),
		"too many":   iterm("inline=1", pngHeader(5000, 5000)),
		"cancelled":  "\x1b]1337;File=inline=1:" + base64.StdEncoding.EncodeToString(pngOf(2, 2)) + "\x1b[m",
	} {
		out, _ := run(t, in+"x")
		if strings.Contains(out, "\x1b_G") || !strings.HasSuffix(out, "x") {
			t.Errorf("%s: %q", name, clip([]byte(out)))
		}
	}
}

func TestITermTooMuchData(t *testing.T) {
	var f Filter
	f.Translate([]byte("\x1b]1337;File=inline=1:"))
	chunk := bytes.Repeat([]byte("A"), 1<<20)
	for range MaxEncoded>>20 + 2 {
		if out, _ := f.Translate(chunk); len(out) != 0 {
			t.Fatal("data passed")
		}
	}
	if cap(f.hold) > MaxEncoded+(2<<20) {
		t.Errorf("holds %d bytes", cap(f.hold))
	}
	out, _ := f.Translate([]byte("\ax"))
	if string(out) != "x" {
		t.Errorf("%q", clip(out))
	}
}

func TestSixel(t *testing.T) {
	// Two red columns over a band, then a green one under: 3×12.
	in := "\x1bPq\"1;1;3;12#1;2;100;0;0#2;2;0;100;0#1!2~-#2~\x1b\\"
	out, _ := run(t, "a"+in+"b")
	cmds := commands(out)
	if len(cmds) != 1 || !strings.HasPrefix(out, "a\x1b_G") || !strings.HasSuffix(out, "\x1b\\\r\nb") {
		t.Fatalf("%q", out)
	}
	c := cmds[0]
	if c.keys["s"] != "3" || c.keys["v"] != "12" || c.keys["f"] != "32" || c.keys["a"] != "T" {
		t.Fatalf("keys %v", c.keys)
	}
	px := pixels(t, c)
	at := func(x, y int) []byte { return px[(y*3+x)*4 : (y*3+x)*4+4] }
	for _, p := range []struct {
		x, y int
		want []byte
	}{
		{0, 0, []byte{255, 0, 0, 255}},
		{1, 5, []byte{255, 0, 0, 255}},
		{2, 0, []byte{0, 0, 0, 255}}, // not drawn: color 0, the background
		{0, 6, []byte{0, 255, 0, 255}},
		{1, 6, []byte{0, 0, 0, 255}},
	} {
		if got := at(p.x, p.y); !bytes.Equal(got, p.want) {
			t.Errorf("(%d,%d) is %v, want %v", p.x, p.y, got, p.want)
		}
	}
	// P2 = 1 leaves what is not drawn transparent; HLS colors.
	out, _ = run(t, "\x1bP0;1q#5;1;120;50;100#5~$!2?~\x1b\\")
	px = pixels(t, commands(out)[0])
	if !bytes.Equal(px[:4], []byte{255, 0, 0, 255}) || px[7] != 0 || !bytes.Equal(px[8:12], []byte{255, 0, 0, 255}) {
		t.Errorf("%v", px[:16])
	}
}

func TestSixelRefused(t *testing.T) {
	for name, in := range map[string]string{
		"raster too large": "\x1bPq\"1;1;20000;10#0~\x1b\\",
		"repeat too far":   "\x1bPq!99999999~\x1b\\",
		"too far down":     "\x1bPq" + strings.Repeat("-", MaxSide/6+1) + "~\x1b\\",
		"too many pixels":  "\x1bPq!5000~" + strings.Repeat("-!5000~", 5000/6) + "\x1b\\",
		"empty":            "\x1bPq#0;2;0;0;0\x1b\\",
		"cancelled":        "\x1bPq~~\x18",
	} {
		out, _ := run(t, in+"x")
		if out != "x" {
			t.Errorf("%s: %q", name, clip([]byte(out)))
		}
	}
}

func TestKittyPasses(t *testing.T) {
	for _, in := range []string{
		"\x1b_Ga=T,f=100,i=3;" + base64.StdEncoding.EncodeToString(pngOf(4, 4)) + "\x1b\\",
		"\x1b_Ga=q,i=31,s=1,v=1,f=24;AAAA\x1b\\",
		"\x1b_Gf=32,s=2,v=1,m=1;AAAA\x1b\\\x1b_Gm=1;AAAA\x1b\\\x1b_Gm=0;\x1b\\",
		"\x1b_Ga=p,i=3,c=10\x1b\\\x1b_Ga=d,d=I,i=3\x1b\\",
		"\x1b_Ga=t,t=f,i=4;L3RtcC94\x1b\\",
	} {
		if out, ans := run(t, in); out != in || ans != "" {
			t.Errorf("%q became %q, %q", in, out, ans)
		}
	}
}

func TestKittyRefused(t *testing.T) {
	big := pngHeader(4097, 4097)
	for _, c := range []struct{ name, in, answer string }{
		{"pixels", "\x1b_Ga=T,f=32,s=5000,v=5000,i=7;AAAA\x1b\\", "\x1b_Gi=7;EFBIG:image is too large\x1b\\"},
		{"quiet", "\x1b_Ga=T,f=24,s=20000,v=1,i=7,q=2;AAAA\x1b\\", ""},
		{"png", "\x1b_Gf=100,I=4;" + base64.StdEncoding.EncodeToString(big) + "\x1b\\", "\x1b_GI=4;EFBIG:image is too large\x1b\\"},
		{"chunks", "\x1b_Gf=32,s=9000,v=9000,m=1;AAAA\x1b\\\x1b_Gm=1;AAAA\x1b\\\x1b_Gm=0;AAAA\x1b\\", ""},
	} {
		out, ans := run(t, c.in+"\x1b_Ga=d\x1b\\x")
		if out != "\x1b_Ga=d\x1b\\x" || ans != c.answer {
			t.Errorf("%s: %q, %q", c.name, clip([]byte(out)), ans)
		}
	}
}

// A transmission that goes over MaxEncoded in chunks is cut short, and
// ended, so that the terminal refuses it rather than waiting on it.
func TestKittyTooMuchData(t *testing.T) {
	var f Filter
	chunk := "\x1b_Gm=1;" + strings.Repeat("A", 4096) + "\x1b\\"
	out, _ := f.Translate([]byte("\x1b_Gf=32,s=4000,v=4000,m=1;" + strings.Repeat("A", 4096) + "\x1b\\"))
	passed := len(out)
	for range MaxEncoded/4096 + 10 {
		o, _ := f.Translate([]byte(chunk))
		passed += len(o)
	}
	if passed > MaxEncoded+MaxEncoded/4096*16+64<<10 { // with the chunks' keys
		t.Errorf("%d bytes passed", passed)
	}
	o, _ := f.Translate([]byte("\x1b_Gm=0;AAAA\x1b\\\x1b_Ga=d\x1b\\"))
	if string(o) != "\x1b_Ga=d\x1b\\" {
		t.Errorf("after the cut: %q", o)
	}
}

func TestAnswers(t *testing.T) {
	f := &Filter{}
	f.SetSize(80, 24, 9, 18)
	out, ans := f.Translate([]byte("\x1b[?1;1S\x1b[?2;1S\x1b[?2;4S\x1b[?3;1S\x1b]1337;ReportCellSize\a\x1b[c"))
	if string(out) != "\x1b[c" {
		t.Errorf("passed %q", out)
	}
	want := "\x1b[?1;0;256S\x1b[?2;0;720;432S\x1b[?2;0;10000;10000S\x1b[?3;1;0S\x1b]1337;ReportCellSize=18.0;9.0;1.0\x1b\\"
	if string(ans) != want {
		t.Errorf("answered %q, want %q", ans, want)
	}
	// The terminal's own answer reports Sixel, once per query.
	if got := f.Reply([]byte("\x1b[?62;22c")); string(got) != "\x1b[?62;4;22c" {
		t.Errorf("%q", got)
	}
	if got := f.Reply([]byte("\x1b[?62;22c")); string(got) != "\x1b[?62;22c" {
		t.Errorf("unasked: %q", got)
	}
	f.Translate([]byte("\x1b[0c"))
	if got := f.Reply([]byte("typed\x1b[?1;2$y\x1b[?62;22cmore")); string(got) != "typed\x1b[?1;2$y\x1b[?62;4;22cmore" {
		t.Errorf("%q", got)
	}
}

func TestOwnImagesKept(t *testing.T) {
	var f Filter
	sixel := []byte("\x1bPq~\x1b\\")
	var out []byte
	for range maxKept {
		out, _ = f.Translate(sixel)
	}
	if strings.Contains(string(out), "a=d") {
		t.Fatal("deleted too soon")
	}
	out, _ = f.Translate(sixel)
	cmds := commands(string(out))
	if len(cmds) != 2 || cmds[0].keys["a"] != "d" || cmds[0].keys["i"] != fmt.Sprint(firstID-1) || cmds[1].keys["i"] != fmt.Sprint(firstID-maxKept-1) {
		t.Errorf("%q", out)
	}
	if len(f.kept) != maxKept {
		t.Errorf("keeps %d", len(f.kept))
	}
}

func TestStripKitty(t *testing.T) {
	for in, want := range map[string]string{
		"no images": "no images",
		"a\x1b_Ga=t;AAAA\x1b\\b\x1b_Gm=0;\x1b\\c": "abc",
		"a\x1b]0;t\x1b\\\x1b_Xk\x1b\\":            "a\x1b]0;t\x1b\\\x1b_Xk\x1b\\",
		"a\x1b_Ga=t;AAA":                          "a",
	} {
		if got := string(StripKitty([]byte(in))); got != want {
			t.Errorf("%q: %q", in, got)
		}
	}
}
