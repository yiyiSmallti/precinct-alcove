package termimage

import (
	"encoding/base64"
	"io"
	"strings"
	"sync"
	"testing"
	"time"

	vterm "github.com/egoist/mygo/plugins/terminal"
)

// conn is a program's side of a terminal: what the terminal answers
// gathers in answers.
type conn struct {
	r       *io.PipeReader
	mu      sync.Mutex
	answers strings.Builder
}

func (c *conn) Read(b []byte) (int, error) { return c.r.Read(b) }
func (c *conn) Write(b []byte) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.answers.Write(b)
}
func (c *conn) Close() error { return nil }

func (c *conn) answered() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.answers.String()
}

// The images the filter makes show in the terminal, which sends them to
// the windows that show a session (Mirror), and lets them go as the screen
// clears; its answers say what it takes.
func TestTerminalShowsImages(t *testing.T) {
	r, _ := io.Pipe()
	c := &conn{r: r}
	term, err := vterm.New(vterm.Options{Conn: c, ImageLimit: StorageLimit})
	if err != nil {
		t.Fatal(err)
	}
	defer term.Close()
	term.ResizePixels(40, 10, 8, 16)
	m, err := term.NewMirror()
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	m.Frame()
	var f Filter
	f.SetSize(40, 10, 8, 16)
	feed := func(s string) string {
		out, _ := f.Translate([]byte(s))
		term.Feed(out)
		frame, _ := m.Frame()
		return string(frame)
	}
	frame := feed("one\r\n\x1bPq#1;2;100;0;0#1!16~-!16~\x1b\\two")
	if !strings.Contains(frame, "a=t,f=32,o=z,s=16,v=12") || !strings.Contains(frame, "a=p") {
		t.Fatalf("the Sixel image was not placed: %q", frame)
	}
	if !strings.Contains(term.Text(), "\ntwo") {
		t.Errorf("text after the image is not on the line under it: %q", term.Text())
	}
	frame = feed(iterm("inline=1;width=3", pngOf(30, 20)))
	if !strings.Contains(frame, "s=30,v=20") || !strings.Contains(frame, "c=3") {
		t.Fatalf("the iTerm2 image was not placed: %q", frame)
	}
	frame = feed("\x1b[H\x1b[2J")
	if strings.Count(frame, "a=d,d=I") != 2 {
		t.Errorf("clearing kept images: %q", frame)
	}
	data := base64.StdEncoding.EncodeToString([]byte{1, 2, 3})
	feed("\x1b_Ga=q,i=31,s=1,v=1,f=24,t=d;" + data + "\x1b\\\x1b[c")
	deadline := time.Now().Add(5 * time.Second)
	for !strings.Contains(c.answered(), "\x1b[?") && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if got := string(f.Reply([]byte(c.answered()))); got != "\x1b_Gi=31;OK\x1b\\\x1b[?62;4;22c" {
		t.Errorf("answered %q", got)
	}
}
