package progstatus

import (
	"strings"
	"testing"
	"time"
)

// A program's Sixel image reaches the terminal as Kitty graphics, and the
// terminal's device attributes, on their way back, report Sixel.
func TestConnImages(t *testing.T) {
	if !Supported {
		t.Skip("no pseudo-terminal of Alcove's own here")
	}
	script := `stty -echo -icanon; printf '\033Pq~\033\\\033[c'; r=$(dd bs=1 count=11 2>/dev/null | tr '\033' E); printf 'got:%s;' "$r"`
	c, err := NewConn([]string{"/bin/sh", "-c", script}, t.TempDir(), nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if err := c.ResizePixels(80, 24, 8, 16); err != nil {
		t.Fatal(err)
	}
	got := make(chan string)
	go func() {
		var out strings.Builder
		b := make([]byte, 7) // smaller than what one read translates to
		replied := false
		for {
			n, err := c.Read(b)
			out.Write(b[:n])
			if !replied && strings.Contains(out.String(), "\x1b[c") {
				replied = true
				c.Write([]byte("\x1b[?62;22c"))
			}
			if err != nil || strings.Contains(out.String(), "got:") && strings.HasSuffix(out.String(), ";") {
				got <- out.String()
				return
			}
		}
	}()
	select {
	case out := <-got:
		if !strings.Contains(out, "\x1b_Ga=T,") || strings.Contains(out, "\x1bPq") {
			t.Errorf("the image did not become Kitty graphics: %q", out)
		}
		if !strings.Contains(out, "got:E[?62;4;22c;") {
			t.Errorf("the program read %q", out)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("timed out")
	}
}
