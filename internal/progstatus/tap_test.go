package progstatus

import (
	"bytes"
	"io"
	"strings"
	"testing"
)

// The tap sees what is typed, and the terminal still finds the Conn's size
// method, which starts the program.
func TestTapped(t *testing.T) {
	if !Supported {
		t.Skip("no pseudo-terminal of Alcove's own here")
	}
	c, err := NewConn([]string{"cat"}, t.TempDir(), nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	var in bytes.Buffer
	var conn io.ReadWriteCloser = Tapped{Conn: c, In: &in}
	defer conn.Close()
	sized, ok := conn.(interface {
		ResizePixels(int, int, int, int) error
	})
	if !ok {
		t.Fatal("the size does not get through")
	}
	if err := sized.ResizePixels(80, 24, 8, 16); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Write([]byte("hi\r")); err != nil {
		t.Fatal(err)
	}
	b := make([]byte, 64)
	n, err := conn.Read(b)
	if err != nil || !strings.Contains(string(b[:n]), "h") {
		t.Fatalf("%q %v", b[:n], err)
	}
	if in.String() != "hi\r" {
		t.Fatalf("saw %q", in.String())
	}
}
