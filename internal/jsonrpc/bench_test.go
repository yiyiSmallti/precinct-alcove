package jsonrpc

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"strings"
	"sync/atomic"
	"testing"
)

type benchEchoHandler struct{ notes atomic.Int64 }

func (h *benchEchoHandler) Request(ctx context.Context, method string, params json.RawMessage) (any, error) {
	return params, nil
}

func (h *benchEchoHandler) Notify(method string, params json.RawMessage) { h.notes.Add(1) }

// pair connects two Conns over in-memory pipes, as a host and a sidecar.
func pair(b *testing.B, h Handler) (client *Conn, stop func()) {
	b.Helper()
	cr, sw := io.Pipe()
	sr, cw := io.Pipe()
	client = New(cr, cw, nil)
	server := New(sr, sw, h)
	ctx := context.Background()
	go client.Serve(ctx)
	go server.Serve(ctx)
	return client, func() { cw.Close(); sw.Close() }
}

// BenchmarkCall is one request and its response through both ends' framing:
// the per-message overhead of every host↔runtime and host↔sidecar call.
func BenchmarkCall(b *testing.B) {
	c, stop := pair(b, &benchEchoHandler{})
	defer stop()
	params := map[string]any{"sessionId": "s1", "contentBlocks": []any{map[string]string{"type": "text", "text": strings.Repeat("hello ", 40)}}}
	ctx := context.Background()
	var out json.RawMessage
	b.ReportAllocs()
	for b.Loop() {
		if err := c.Call(ctx, "session/prompt", params, &out); err != nil {
			b.Fatal(err)
		}
	}
}

// BenchmarkServeNotifications is the read side of a runtime's event stream:
// framing and dispatch of notifications as dsh sends them.
func BenchmarkServeNotifications(b *testing.B) {
	line := []byte(`{"jsonrpc":"2.0","method":"session.event","params":{"sessionId":"s1","event":{"type":"assistant/live-chunk","seq":4.5,"data":{"turn":1,"step":1,"chunk":{"type":"text-delta","index":1,"text":"hello world "}}}}}` + "\n")
	const n = 1000
	stream := bytes.Repeat(line, n)
	b.SetBytes(int64(len(stream)))
	b.ReportAllocs()
	for b.Loop() {
		h := &benchEchoHandler{}
		c := New(bytes.NewReader(stream), io.Discard, h)
		c.Serve(context.Background())
		if h.notes.Load() != n {
			b.Fatalf("got %d notifications", h.notes.Load())
		}
	}
}

// BenchmarkNotify is the write side of a notification (host → sidecar).
func BenchmarkNotify(b *testing.B) {
	r, w := io.Pipe()
	c := New(r, io.Discard, nil)
	go c.Serve(context.Background())
	defer w.Close()
	params := map[string]any{"workspaceId": "w1", "sessionId": "s1", "text": strings.Repeat("x", 200)}
	ctx := context.Background()
	b.ReportAllocs()
	for b.Loop() {
		if err := c.Notify(ctx, "onSessionIdle", params); err != nil {
			b.Fatal(err)
		}
	}
}
