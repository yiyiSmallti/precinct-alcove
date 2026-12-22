package jsonrpc

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"runtime"
	"testing"
	"time"
)

type sequencedHandler struct {
	got     chan string
	blocked chan struct{}
}

func (h *sequencedHandler) InOrder(method string) bool { return method == "key" }

func (h *sequencedHandler) Request(_ context.Context, method string, params json.RawMessage) (any, error) {
	if method == "slow" {
		<-h.blocked
		return nil, nil
	}
	runtime.Gosched()
	h.got <- string(params)
	return nil, nil
}

func (h *sequencedHandler) Notify(string, json.RawMessage) {}

// Requests a handler wants in order are answered in the order they were
// sent, and do not wait for the ones it does not.
func TestInOrderRequests(t *testing.T) {
	const n = 2000
	near, far := net.Pipe()
	defer near.Close()
	h := &sequencedHandler{got: make(chan string, n), blocked: make(chan struct{})}
	defer close(h.blocked)
	go New(far, far, h).Serve(context.Background())
	go io.Copy(io.Discard, near)
	fmt.Fprintf(near, `{"jsonrpc":"2.0","id":0,"method":"slow"}`+"\n")
	for i := range n {
		fmt.Fprintf(near, `{"jsonrpc":"2.0","id":%d,"method":"key","params":%d}`+"\n", i+1, i)
	}
	for i := range n {
		select {
		case got := <-h.got:
			if got != fmt.Sprint(i) {
				t.Fatalf("got request %s, want %d", got, i)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("request %d was not answered", i)
		}
	}
}
