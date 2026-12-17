package lsp

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
)

// maxFrame is the largest message read from a server.
const maxFrame = 64 << 20

// frameReader turns the Content-Length frames a language server writes into
// the lines jsonrpc reads. A line break in a JSON message only ever stands
// between its tokens, so it can become a space.
type frameReader struct {
	br   *bufio.Reader
	rest []byte
}

func newFrameReader(r io.Reader) *frameReader {
	return &frameReader{br: bufio.NewReaderSize(r, 64<<10)}
}

func (f *frameReader) Read(p []byte) (int, error) {
	if len(f.rest) == 0 {
		if err := f.next(); err != nil {
			return 0, err
		}
	}
	n := copy(p, f.rest)
	f.rest = f.rest[n:]
	return n, nil
}

func (f *frameReader) next() error {
	size := -1
	for {
		line, err := f.br.ReadSlice('\n')
		if err != nil {
			return err // a header that fills the buffer too: this is no server
		}
		name, value, ok := strings.Cut(strings.TrimSpace(string(line)), ":")
		if name == "" && !ok {
			if size >= 0 {
				break
			}
			continue // what a wrapper script printed before the first message
		}
		if strings.EqualFold(name, "Content-Length") {
			if size, err = strconv.Atoi(strings.TrimSpace(value)); err != nil || size < 0 {
				return errors.New("lsp: bad Content-Length")
			}
		}
	}
	if size > maxFrame {
		return fmt.Errorf("lsp: message of %d bytes", size)
	}
	body := make([]byte, size+1)
	if _, err := io.ReadFull(f.br, body[:size]); err != nil {
		return err
	}
	for i, b := range body[:size] {
		if b == '\n' || b == '\r' {
			body[i] = ' '
		}
	}
	body[size] = '\n'
	f.rest = body
	return nil
}

// frameWriter puts each line jsonrpc writes, always whole, in a frame.
type frameWriter struct{ w io.Writer }

func (f frameWriter) Write(p []byte) (int, error) {
	body := bytes.TrimSuffix(p, []byte("\n"))
	frame := append(fmt.Appendf(nil, "Content-Length: %d\r\n\r\n", len(body)), body...)
	if _, err := f.w.Write(frame); err != nil {
		return 0, err
	}
	return len(p), nil
}
