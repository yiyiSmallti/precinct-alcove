// Package jsonrpc is a newline-delimited JSON-RPC 2.0 connection over a pair
// of byte streams, the framing dsh's SDK server and Alcove sidecars use: one
// message per line; a frame with id and method is a request, id alone a
// response, method alone a notification. Malformed lines are ignored.
package jsonrpc

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"sync"
	"sync/atomic"
)

// Error is a JSON-RPC error response.
type Error struct {
	Code    int             `json:"code"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data,omitempty"`
}

func (e *Error) Error() string { return fmt.Sprintf("jsonrpc %d: %s", e.Code, e.Message) }

// Standard error codes.
const (
	CodeMethodNotFound = -32601
	CodeInvalidParams  = -32602
	CodeInternal       = -32603
)

// ErrClosed is returned for calls on a closed connection and for calls still
// pending when it closes.
var ErrClosed = errors.New("jsonrpc: connection closed")

// Handler answers requests and receives notifications from the peer. A nil
// Handler answers every request with method-not-found.
type Handler interface {
	// Request returns the result (marshalled to JSON) or an error; an *Error
	// is sent as is, any other error as CodeInternal.
	Request(ctx context.Context, method string, params json.RawMessage) (any, error)
	Notify(method string, params json.RawMessage)
}

// Sequencer selects requests and notifications to handle in wire order
// on one queue, such as pointer moves and button presses. Keep them quick.
type Sequencer interface {
	InOrder(method string) bool
}

type message struct {
	JSONRPC string           `json:"jsonrpc"`
	ID      *json.RawMessage `json:"id,omitempty"`
	Method  string           `json:"method,omitempty"`
	Params  json.RawMessage  `json:"params,omitempty"`
	Result  json.RawMessage  `json:"result,omitempty"`
	Error   *Error           `json:"error,omitempty"`
}

// Conn is one connection. Create it with New and start reading with Serve.
type Conn struct {
	id      uint64 // in the order connections are made, from 1
	w       io.Writer
	r       io.Reader
	handler Handler

	wq      chan writeReq // to the single writer goroutine
	mu      sync.Mutex
	nextID  int64
	pending map[int64]chan message
	closed  bool
	done    chan struct{}
	err     error
}

type writeReq struct {
	b   []byte
	res chan error
}

// A sequenced notification can carry input too. Preserve its connection
// and position for handlers that distinguish an old path from a new one.
type orderedNotifier interface {
	NotifyOrdered(ctx context.Context, method string, params json.RawMessage)
}

// Order is where a request came on its connection. Requests are answered
// concurrently, each on its own goroutine, but read in the order the peer
// sent them; a handler that must apply them in that order compares Orders.
type Order struct {
	c *Conn
	n uint64
}

type orderKey struct{}

// RequestOrder is the Order of the request ctx answers; the zero Order
// outside a request.
func RequestOrder(ctx context.Context) Order {
	o, _ := ctx.Value(orderKey{}).(Order)
	return o
}

// Before reports whether o came before p: earlier on the same connection,
// or on a connection made before p's (a peer that connected again means
// what it asks on the newer one). Zero Orders are not before or after any.
func (o Order) Before(p Order) bool {
	if o.c == nil || p.c == nil {
		return false
	}
	if o.c != p.c {
		return o.c.id < p.c.id
	}
	return o.n < p.n
}

// Conn is the number of the connection o came on (Conn.ID), 0 for the
// zero Order.
func (o Order) Conn() uint64 {
	if o.c == nil {
		return 0
	}
	return o.c.id
}

// Ended reports whether o's connection stopped reading: a request still
// being answered after that is its connection's last word, and a newer
// connection of the peer may already have taken its place.
func (o Order) Ended() bool {
	if o.c == nil {
		return false
	}
	select {
	case <-o.c.done:
		return true
	default:
		return false
	}
}

var connIDs atomic.Uint64

// New wraps r and w. Nothing is read until Serve runs. Writes go through one
// goroutine so a peer that stops reading cannot block callers past their
// context; closing the transport ends a stuck write.
func New(r io.Reader, w io.Writer, h Handler) *Conn {
	c := &Conn{id: connIDs.Add(1), r: r, w: w, handler: h, pending: map[int64]chan message{}, done: make(chan struct{}), wq: make(chan writeReq)}
	go c.writer()
	return c
}

// ID numbers the connection among those made in this process, in the order
// they were made.
func (c *Conn) ID() uint64 { return c.id }

// writer serves writes until the connection stops reading. A write stuck in
// the transport keeps it until the transport is closed.
func (c *Conn) writer() {
	var failed error
	for {
		select {
		case req := <-c.wq:
			if failed == nil {
				_, failed = c.w.Write(req.b)
			}
			req.res <- failed
		case <-c.done:
			return
		}
	}
}

// MaxLine is the longest line Serve reads; a longer one is skipped whole,
// like any other malformed line.
const MaxLine = 64 * 1024 * 1024

// Serve reads until r ends or fails, then fails every pending call. It
// returns nil on a clean EOF.
func (c *Conn) Serve(ctx context.Context) error {
	br := bufio.NewReaderSize(c.r, 64*1024)
	var line []byte
	var err error
	var read uint64
	sequencer, _ := c.handler.(Sequencer)
	var inOrder chan func()
	enqueue := func(handle func()) {
		if inOrder == nil {
			inOrder = make(chan func(), 256)
			go func(queue <-chan func()) {
				for run := range queue {
					run()
				}
			}(inOrder)
		}
		inOrder <- handle
	}
	defer func() {
		if inOrder != nil {
			close(inOrder)
		}
	}()
	for {
		line, err = readLine(br, line[:0])
		if err != nil {
			break
		}
		var m message
		if err := json.Unmarshal(line, &m); err != nil {
			continue
		}
		switch {
		case m.ID != nil && m.Method != "":
			read++
			ctx := context.WithValue(ctx, orderKey{}, Order{c, read})
			if sequencer == nil || !sequencer.InOrder(m.Method) {
				go c.answer(ctx, m)
				continue
			}
			enqueue(func() { c.answer(ctx, m) })
		case m.ID != nil:
			var id int64
			if json.Unmarshal(*m.ID, &id) != nil {
				continue
			}
			c.mu.Lock()
			ch := c.pending[id]
			delete(c.pending, id)
			c.mu.Unlock()
			if ch != nil {
				ch <- m
			}
		case m.Method != "":
			if sequencer != nil && sequencer.InOrder(m.Method) {
				if h, ok := c.handler.(orderedNotifier); ok {
					read++
					ctx := context.WithValue(ctx, orderKey{}, Order{c, read})
					enqueue(func() { h.NotifyOrdered(ctx, m.Method, m.Params) })
				} else {
					enqueue(func() { c.handler.Notify(m.Method, m.Params) })
				}
			} else if c.handler != nil {
				c.handler.Notify(m.Method, m.Params)
			}
		}
	}
	if errors.Is(err, io.EOF) {
		err = nil
	}
	c.close(err)
	return err
}

// readLine reads the next line into buf, without its "\n" (or "\r\n").
// A line longer than MaxLine is read to its end and returned as nil, so
// the caller skips it. A last line without a newline still counts; err is
// io.EOF only once nothing is left.
func readLine(br *bufio.Reader, buf []byte) ([]byte, error) {
	tooLong := false
	for {
		chunk, err := br.ReadSlice('\n')
		if !tooLong {
			if len(buf)+len(chunk) > MaxLine+2 {
				tooLong, buf = true, buf[:0]
			} else {
				buf = append(buf, chunk...)
			}
		}
		switch {
		case errors.Is(err, bufio.ErrBufferFull):
			continue
		case err != nil && (len(buf) == 0 && !tooLong || !errors.Is(err, io.EOF)):
			return nil, err
		}
		if tooLong {
			return nil, nil
		}
		buf = bytes.TrimSuffix(buf, []byte("\n"))
		buf = bytes.TrimSuffix(buf, []byte("\r"))
		if len(buf) > MaxLine {
			return nil, nil
		}
		return buf, nil
	}
}

// Done is closed when the connection stops reading.
func (c *Conn) Done() <-chan struct{} { return c.done }

func (c *Conn) close(err error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return
	}
	c.closed = true
	c.err = err
	for id, ch := range c.pending {
		close(ch)
		delete(c.pending, id)
	}
	close(c.done)
}

func (c *Conn) answer(ctx context.Context, m message) {
	resp := message{JSONRPC: "2.0", ID: m.ID}
	if c.handler == nil {
		resp.Error = &Error{Code: CodeMethodNotFound, Message: "method not found: " + m.Method}
	} else if res, err := c.handler.Request(ctx, m.Method, m.Params); err != nil {
		var je *Error
		if !errors.As(err, &je) {
			je = &Error{Code: CodeInternal, Message: err.Error()}
		}
		resp.Error = je
	} else {
		b, err := json.Marshal(res)
		if err != nil {
			resp.Error = &Error{Code: CodeInternal, Message: err.Error()}
		} else {
			resp.Result = b
		}
	}
	c.write(ctx, resp)
}

func (c *Conn) write(ctx context.Context, m message) error {
	m.JSONRPC = "2.0"
	b, err := json.Marshal(m)
	if err != nil {
		return err
	}
	return c.send(ctx, append(b, '\n'))
}

// send hands one framed line to the writer.
func (c *Conn) send(ctx context.Context, b []byte) error {
	req := writeReq{b: b, res: make(chan error, 1)}
	select {
	case c.wq <- req:
	case <-ctx.Done():
		return ctx.Err()
	case <-c.done:
		return ErrClosed
	}
	select {
	case err := <-req.res:
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}

// Call sends a request and decodes the result into out (which may be nil).
func (c *Conn) Call(ctx context.Context, method string, params, out any) error {
	// Encode before registering, so a failure leaves nothing pending.
	var pb json.RawMessage
	if params != nil {
		b, err := json.Marshal(params)
		if err != nil {
			return err
		}
		pb = b
	}
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return ErrClosed
	}
	c.nextID++
	id := c.nextID
	ch := make(chan message, 1)
	c.pending[id] = ch
	c.mu.Unlock()

	if err := c.send(ctx, frame(id, method, pb)); err != nil {
		c.mu.Lock()
		delete(c.pending, id)
		c.mu.Unlock()
		return err
	}
	select {
	case m, ok := <-ch:
		if !ok {
			return ErrClosed
		}
		if m.Error != nil {
			return m.Error
		}
		if out != nil && len(m.Result) > 0 {
			return json.Unmarshal(m.Result, out)
		}
		return nil
	case <-ctx.Done():
		c.mu.Lock()
		delete(c.pending, id)
		c.mu.Unlock()
		return ctx.Err()
	}
}

// Notify sends a notification; ctx bounds the write.
func (c *Conn) Notify(ctx context.Context, method string, params any) error {
	frame, err := request(-1, method, params)
	if err != nil {
		return err
	}
	return c.send(ctx, frame)
}

// request frames a request (id >= 0) or a notification (id < 0): the bytes
// json.Marshal gives the message, written directly, so params, already
// compact JSON from json.Marshal, are not scanned and copied a second time.
func request(id int64, method string, params any) ([]byte, error) {
	var p []byte
	if params != nil {
		var err error
		if p, err = json.Marshal(params); err != nil {
			return nil, err
		}
	}
	return frame(id, method, p), nil
}

// frame is request for params already encoded by json.Marshal (nil: none).
func frame(id int64, method string, p []byte) []byte {
	if !plainName(method) {
		// Rare: let json.Marshal quote and escape it.
		m := message{JSONRPC: "2.0", Method: method, Params: p}
		if id >= 0 {
			raw := json.RawMessage(strconv.FormatInt(id, 10))
			m.ID = &raw
		}
		// p is json.Marshal output and method a string: this cannot fail.
		b, _ := json.Marshal(m)
		return append(b, '\n')
	}
	b := make([]byte, 0, len(`{"jsonrpc":"2.0","id":,"method":"","params":}`)+20+len(method)+len(p)+1)
	b = append(b, `{"jsonrpc":"2.0"`...)
	if id >= 0 {
		b = append(b, `,"id":`...)
		b = strconv.AppendInt(b, id, 10)
	}
	if method != "" {
		b = append(b, `,"method":"`...)
		b = append(b, method...)
		b = append(b, '"')
	}
	if len(p) > 0 {
		b = append(b, `,"params":`...)
		b = append(b, p...)
	}
	return append(b, '}', '\n')
}

// plainName reports whether json.Marshal writes method as is in quotes.
func plainName(method string) bool {
	for i := 0; i < len(method); i++ {
		c := method[i]
		if !('a' <= c && c <= 'z' || 'A' <= c && c <= 'Z' || '0' <= c && c <= '9' || c == '/' || c == '.' || c == '_' || c == '-' || c == ':' || c == '$') {
			return false
		}
	}
	return true
}
