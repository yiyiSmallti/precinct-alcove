package termsess

import (
	"bytes"
	"io"
	"os"
)

// Tail reads a transcript as it grows: each Read returns the complete lines
// written since the last one. A file that does not exist yet reads as
// empty; one that shrank (rewritten) starts over, with reset set.
type Tail struct {
	Path string
	// Final is set once the program that writes the file ended: a last
	// line it left without a newline is a line too.
	Final bool
	off   int64
	part  []byte
	// chunks is where the read of a chunk series is, when Path is one.
	chunks *chunkTail
}

// maxRead bounds one Read, so a long transcript is taken in a few steps
// rather than all in memory at once.
const maxRead = 8 << 20

// Offset is where the next complete line starts: the bytes of the lines
// returned so far, each with its newline.
func (t *Tail) Offset() int64 {
	if t.chunks != nil {
		return t.chunks.offset()
	}
	return t.off - int64(len(t.part))
}

// Consumed is how many bytes of the file were read so far, a line not yet
// complete included: it grows with each Read that took anything.
func (t *Tail) Consumed() int64 {
	if t.chunks != nil {
		return t.chunks.consumed()
	}
	return t.off
}

// Read returns the new complete lines. reset reports that the file was
// rewritten: the lines are then from its start.
func (t *Tail) Read() (lines [][]byte, reset bool, err error) {
	f, err := os.Open(t.Path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, false, nil
		}
		return nil, false, err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return nil, false, err
	}
	if fi.IsDir() {
		if t.chunks == nil {
			t.chunks = &chunkTail{}
		}
		return t.chunks.read(t.Path, t.Final)
	}
	if fi.Size() < t.off {
		t.off, t.part, reset = 0, nil, true
	}
	if fi.Size() == t.off {
		if t.Final && len(t.part) > 0 {
			lines, t.part = [][]byte{t.part}, nil
		}
		return lines, reset, nil
	}
	if _, err := f.Seek(t.off, io.SeekStart); err != nil {
		return nil, reset, err
	}
	buf, err := io.ReadAll(io.LimitReader(f, maxRead))
	if err != nil {
		return nil, reset, err
	}
	t.off += int64(len(buf))
	data := append(t.part, buf...)
	t.part = nil
	for {
		i := bytes.IndexByte(data, '\n')
		if i < 0 {
			break
		}
		lines = append(lines, data[:i])
		data = data[i+1:]
	}
	if len(data) > 0 {
		if t.Final && t.off >= fi.Size() {
			lines = append(lines, append([]byte(nil), data...))
		} else {
			t.part = append([]byte(nil), data...)
		}
	}
	return lines, reset, nil
}
