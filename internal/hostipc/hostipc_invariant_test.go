//go:build !windows

package hostipc

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

type countHandler struct {
	mu       sync.Mutex
	attached map[*Attachment]bool
	attaches int
	detaches int
	notes    int
}

func (h *countHandler) OnAttach(a *Attachment) {
	h.mu.Lock()
	h.attached[a] = true
	h.attaches++
	h.mu.Unlock()
}
func (h *countHandler) OnDetach(a *Attachment) {
	h.mu.Lock()
	delete(h.attached, a)
	h.detaches++
	h.mu.Unlock()
}
func (h *countHandler) Request(context.Context, *Attachment, string, json.RawMessage) (any, error) {
	return map[string]any{}, nil
}
func (h *countHandler) Notify(*Attachment, string, json.RawMessage) {
	h.mu.Lock()
	h.notes++
	h.mu.Unlock()
}

func invServer(t *testing.T, reusable bool) (*Server, *countHandler) {
	t.Helper()
	h := &countHandler{attached: map[*Attachment]bool{}}
	s := &Server{Protocol: "p", Majors: []string{"1", "2"}, Handler: h, Reusable: reusable}
	dir, err := os.MkdirTemp("", "hinv")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	if err := s.Listen(filepath.Join(dir, "s.sock")); err != nil {
		t.Fatal(err)
	}
	go s.Serve(context.Background())
	t.Cleanup(func() { s.Close() })
	return s, h
}

type client struct {
	c net.Conn
	r *bufio.Reader
}

func dial(t *testing.T, s *Server) *client {
	t.Helper()
	c, err := net.Dial("unix", s.Endpoint())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	return &client{c: c, r: bufio.NewReader(c)}
}

func (c *client) call(id int, method string, params any) (code int, data json.RawMessage) {
	b, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": id, "method": method, "params": params})
	c.c.Write(append(b, '\n'))
	c.c.SetReadDeadline(time.Now().Add(2 * time.Second))
	line, err := c.r.ReadBytes('\n')
	if err != nil {
		return -1, nil
	}
	var m struct {
		Error *struct {
			Code int             `json:"code"`
			Data json.RawMessage `json:"data"`
		} `json:"error"`
	}
	json.Unmarshal(line, &m)
	if m.Error != nil {
		return m.Error.Code, m.Error.Data
	}
	return 0, nil
}

func hello(proto, tok string) map[string]any { return map[string]any{"protocol": proto, "token": tok} }

// INV-HI-1：一次性令牌只能握手一次；错令牌回 -32012 且连接随后被断开。
func TestInvOneTimeToken(t *testing.T) {
	s, _ := invServer(t, false)
	tok := s.Issue("rt")
	if code, _ := dial(t, s).call(1, "host.hello", hello("p/1", tok)); code != 0 {
		t.Fatalf("first hello: %d", code)
	}
	c2 := dial(t, s)
	if code, _ := c2.call(1, "host.hello", hello("p/1", tok)); code != CodeUnauthorized {
		t.Fatalf("reused token: code %d", code)
	}
	c2.c.SetReadDeadline(time.Now().Add(2 * time.Second))
	if _, err := c2.r.ReadByte(); err == nil {
		t.Fatal("connection still open after an unauthorized hello")
	}
}

// INV-HI-2：握手前的请求一律 -32012，通知不会送到 Handler。
func TestInvNothingBeforeHello(t *testing.T) {
	s, h := invServer(t, false)
	c := dial(t, s)
	b, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "method": "note", "params": map[string]any{}})
	c.c.Write(append(b, '\n'))
	if code, _ := c.call(1, "approval.ask", map[string]any{}); code != CodeUnauthorized {
		t.Fatalf("request before hello: code %d", code)
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.notes != 0 {
		t.Fatal("notification delivered before hello")
	}
}

// INV-HI-3：协议白名单精确匹配 "<Protocol>/<Major>"，任何变形都回 -32011 并列出支持版本。
// （一般性证明见 invariants/proofs/alcove-core/hostipc_protocol_z3.py）
func TestInvProtocolWhitelistExact(t *testing.T) {
	s, _ := invServer(t, true)
	tok := s.Issue("rt")
	bad := []string{"", "p", "p/", "/1", "P/1", "p/01", "p/1 ", " p/1", "p/1/1", "p/3", "pp/1", "p/１", "q/1", "p\\1"}
	for i, proto := range bad {
		code, data := dial(t, s).call(i+1, "host.hello", hello(proto, tok))
		if code != CodeProtocolMismatch {
			t.Errorf("protocol %q accepted (code %d)", proto, code)
			continue
		}
		var d struct{ Supported []string }
		json.Unmarshal(data, &d)
		if fmt.Sprint(d.Supported) != "[p/1 p/2]" {
			t.Errorf("supported = %v", d.Supported)
		}
	}
	for i, proto := range []string{"p/1", "p/2"} {
		if code, _ := dial(t, s).call(100+i, "host.hello", hello(proto, tok)); code != 0 {
			t.Errorf("protocol %q refused: %d", proto, code)
		}
	}
}

// INV-HI-4：顺序使用时 OnAttach / OnDetach 成对；可复用令牌被 Revoke 后连接被关、
// Shared 变空、再握手被拒。
func TestInvAttachDetachPairedAndRevoke(t *testing.T) {
	s, h := invServer(t, true)
	tok := s.Issue("plug")
	var cs []*client
	for i := 0; i < 5; i++ {
		c := dial(t, s)
		if code, _ := c.call(1, "host.hello", hello("p/1", tok)); code != 0 {
			t.Fatalf("hello %d: %d", i, code)
		}
		cs = append(cs, c)
	}
	if n := len(s.Shared("plug")); n != 5 {
		t.Fatalf("shared = %d", n)
	}
	s.Revoke("plug")
	deadline := time.Now().Add(2 * time.Second)
	for len(s.Shared("plug")) != 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if n := len(s.Shared("plug")); n != 0 {
		t.Fatalf("shared after revoke = %d", n)
	}
	if code, _ := dial(t, s).call(1, "host.hello", hello("p/1", tok)); code != CodeUnauthorized {
		t.Fatalf("hello after revoke: %d", code)
	}
	time.Sleep(100 * time.Millisecond)
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.attaches != 5 || h.detaches != 5 || len(h.attached) != 0 {
		t.Fatalf("attach %d detach %d live %d", h.attaches, h.detaches, len(h.attached))
	}
}

// INV-HI-5：同一连接已握手后再发 host.hello（顺序发送）回 -32010。
func TestInvSecondHelloSequentialRefused(t *testing.T) {
	s, _ := invServer(t, false)
	t1, t2 := s.Issue("a"), s.Issue("b")
	c := dial(t, s)
	if code, _ := c.call(1, "host.hello", hello("p/1", t1)); code != 0 {
		t.Fatal(code)
	}
	if code, _ := c.call(2, "host.hello", hello("p/1", t2)); code != CodeAlreadyAttached {
		t.Fatalf("second hello: %d", code)
	}
}
