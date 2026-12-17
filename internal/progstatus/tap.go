package progstatus

import "io"

// Tapped is a Conn whose input In sees too, as it is written: all that is
// typed or pasted, and what the terminal answers the program.
type Tapped struct {
	*Conn
	In io.Writer
}

func (t Tapped) Write(b []byte) (int, error) {
	t.In.Write(b)
	return t.Conn.Write(b)
}
