package relay

import (
	"bufio"
	"bytes"
	"io"
	"strings"
	"testing"

	"pgregory.net/rapid"
)

// countingReader counts what the relay pulled from the connection.
type countingReader struct {
	r io.Reader
	n int
}

func (c *countingReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.n += n
	return n, err
}

// TestProp_ControlLineBounded: control lines up to the limit (newline
// included) come back whole, in order; a longer one is refused after
// reading at most the limit plus one buffer, never the whole line, however
// the line and the buffer sizes fall. Covers the relay fix in a77aa00 (#73:
// "中继 readLine 改为 ReadSlice 增量限长", a line with no newline could
// exhaust memory).
func TestProp_ControlLineBounded(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		maxLen := rapid.IntRange(16, 300).Draw(t, "max")
		bufSize := rapid.IntRange(16, 128).Draw(t, "buf")
		lens := rapid.SliceOfN(rapid.IntRange(0, 400), 1, 5).Draw(t, "lens")
		huge := rapid.Bool().Draw(t, "hugeLast") // a last line far over the limit, no newline
		var stream bytes.Buffer
		var lines []string
		for i, n := range lens {
			l := strings.Repeat(string(rune('a'+i)), n) + "\n"
			lines = append(lines, l)
			stream.WriteString(l)
		}
		if huge {
			stream.WriteString(strings.Repeat("z", 1<<20))
		}
		cr := &countingReader{r: &stream}
		br := bufio.NewReaderSize(cr, bufSize)
		for i, l := range lines {
			before := cr.n
			got, err := readLine(br, maxLen)
			if len(l) <= maxLen {
				if err != nil || string(got) != l {
					t.Fatalf("line %d (%d bytes, max %d): %q, %v", i, len(l), maxLen, got, err)
				}
				continue
			}
			if err == nil {
				t.Fatalf("line %d (%d bytes) accepted over max %d", i, len(l), maxLen)
			}
			if read := cr.n - before; read > maxLen+2*bufSize {
				t.Fatalf("refusing a %d-byte line read %d bytes (max %d, buffer %d)", len(l), read, maxLen, bufSize)
			}
			return // the connection is dropped after a refused line
		}
		if huge {
			before := cr.n
			if _, err := readLine(br, maxLen); err == nil {
				t.Fatal("unterminated megabyte accepted")
			}
			if read := cr.n - before; read > maxLen+2*bufSize {
				t.Fatalf("refusing an unterminated line read %d bytes (max %d, buffer %d)", read, maxLen, bufSize)
			}
		}
	})
}
