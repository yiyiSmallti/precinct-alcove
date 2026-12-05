package jsonrpc

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"math/rand"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"
)

// peer 是测试用的对端：读 c 写出的行，可回写。
type peer struct {
	toConn   *io.PipeWriter // 写给 Conn 读
	fromConn *bufio.Scanner // 读 Conn 写出的
}

func newPair(h Handler) (*Conn, *peer) {
	r1, w1 := io.Pipe() // peer → conn
	r2, w2 := io.Pipe() // conn → peer
	c := New(r1, w2, h)
	sc := bufio.NewScanner(r2)
	sc.Buffer(make([]byte, 64<<10), 256<<20)
	return c, &peer{toConn: w1, fromConn: sc}
}

// INV-JR-1：并发 Call 的请求 id 唯一；乱序、带延迟回应时每个 Call 拿到的正是自己那次的结果。
func TestInvCallIDsUniqueAndPaired(t *testing.T) {
	c, p := newPair(nil)
	go c.Serve(context.Background())
	const n = 300
	seen := map[string]bool{}
	var smu sync.Mutex
	go func() {
		var wmu sync.Mutex
		for p.fromConn.Scan() {
			var m struct {
				ID     json.RawMessage `json:"id"`
				Params json.RawMessage `json:"params"`
			}
			json.Unmarshal(p.fromConn.Bytes(), &m)
			smu.Lock()
			if seen[string(m.ID)] {
				t.Errorf("duplicate request id %s", m.ID)
			}
			seen[string(m.ID)] = true
			smu.Unlock()
			go func(id, params json.RawMessage) {
				time.Sleep(time.Duration(rand.Intn(3000)) * time.Microsecond)
				b, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": id, "result": params})
				wmu.Lock()
				p.toConn.Write(append(b, '\n'))
				wmu.Unlock()
			}(m.ID, m.Params)
		}
	}()
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			var out struct{ I int }
			if err := c.Call(context.Background(), "echo", map[string]int{"I": i}, &out); err != nil {
				t.Errorf("call %d: %v", i, err)
				return
			}
			if out.I != i {
				t.Errorf("call %d got the answer of call %d", i, out.I)
			}
		}(i)
	}
	wg.Wait()
	c.mu.Lock()
	left := len(c.pending)
	c.mu.Unlock()
	if left != 0 {
		t.Fatalf("%d pending entries left after every call returned", left)
	}
}

// INV-JR-2：连接结束（对端 EOF）时，所有挂起的 Call 都被唤醒并得到 ErrClosed；
// 之后的 Call 立即得到 ErrClosed。
func TestInvCloseWakesPendingCalls(t *testing.T) {
	c, p := newPair(nil)
	go c.Serve(context.Background())
	go func() {
		for p.fromConn.Scan() {
		}
	}()
	const n = 50
	errs := make(chan error, n)
	for i := 0; i < n; i++ {
		go func() { errs <- c.Call(context.Background(), "never", nil, nil) }()
	}
	time.Sleep(100 * time.Millisecond)
	p.toConn.Close()
	for i := 0; i < n; i++ {
		select {
		case err := <-errs:
			if !errors.Is(err, ErrClosed) {
				t.Fatalf("pending call ended with %v", err)
			}
		case <-time.After(2 * time.Second):
			t.Fatalf("pending call %d not woken by close", i)
		}
	}
	if err := c.Call(context.Background(), "after", nil, nil); !errors.Is(err, ErrClosed) {
		t.Fatalf("call after close: %v", err)
	}
}

// INV-JR-3：并发写不交错：每行都是完整的一条 JSON，条数等于发送数。
func TestInvConcurrentWritesDoNotInterleave(t *testing.T) {
	c, p := newPair(nil)
	go c.Serve(context.Background())
	const g, per = 16, 20
	payload := strings.Repeat("é\n\"\\", 25000) // 100 KB，带换行、引号、反斜杠与多字节字符
	done := make(chan int)
	go func() {
		k := 0
		for p.fromConn.Scan() {
			var m struct {
				Method string `json:"method"`
				Params struct{ S string }
			}
			if err := json.Unmarshal(p.fromConn.Bytes(), &m); err != nil || m.Params.S != payload {
				t.Errorf("line %d is not one intact frame: %v", k, err)
			}
			k++
			if k == g*per {
				break
			}
		}
		done <- k
	}()
	var wg sync.WaitGroup
	for i := 0; i < g; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < per; j++ {
				if err := c.Notify(context.Background(), "n", map[string]string{"S": payload}); err != nil {
					t.Error(err)
				}
			}
		}()
	}
	wg.Wait()
	if k := <-done; k != g*per {
		t.Fatalf("got %d frames, sent %d", k, g*per)
	}
}

// INV-JR-4：对端请求的响应原样回送 id（数字、字符串、大整数、负数、小数），每个请求恰一条响应。
type echoHandler struct{}

func (echoHandler) Request(ctx context.Context, method string, params json.RawMessage) (any, error) {
	return params, nil
}
func (echoHandler) Notify(string, json.RawMessage) {}

func TestInvResponseEchoesRequestID(t *testing.T) {
	c, p := newPair(echoHandler{})
	go c.Serve(context.Background())
	ids := []string{`1`, `"abc"`, `9007199254740993`, `-7`, `1.5`, `"中文"`, `0`}
	for _, id := range ids {
		go p.toConn.Write([]byte(`{"jsonrpc":"2.0","id":` + id + `,"method":"m","params":{"x":1}}` + "\n"))
	}
	got := map[string]int{}
	for range ids {
		if !p.fromConn.Scan() {
			t.Fatal("no response")
		}
		var m message
		json.Unmarshal(p.fromConn.Bytes(), &m)
		got[string(*m.ID)]++
	}
	for _, id := range ids {
		if got[id] != 1 {
			t.Fatalf("id %s answered %d times (all: %v)", id, got[id], got)
		}
	}
}

// INV-JR-5（模糊测试）：Notify 的分帧往返：任意字符串参数都编码成恰好一行，
// 行内不含裸换行，能解回原值（合法 UTF-8 时逐字节相等）。
// go test -fuzz=FuzzInvFrameRoundTrip -fuzztime=60s ./internal/jsonrpc/
func FuzzInvFrameRoundTrip(f *testing.F) {
	for _, s := range []string{"", "a\nb", "  ", "\x00\xff", `"\`, strings.Repeat("x", 70000)} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		var buf bytes.Buffer
		c := New(strings.NewReader(""), &buf, nil)
		if err := c.Notify(context.Background(), "m", map[string]string{"s": s}); err != nil {
			t.Fatal(err)
		}
		out := buf.Bytes()
		if bytes.Count(out, []byte{'\n'}) != 1 || out[len(out)-1] != '\n' {
			t.Fatalf("frame is not exactly one line: %q", out)
		}
		var m struct {
			Params struct{ S string } `json:"params"`
		}
		if err := json.Unmarshal(out[:len(out)-1], &m); err != nil {
			t.Fatal(err)
		}
		if utf8.ValidString(s) && m.Params.S != s {
			t.Fatalf("round trip changed %q to %q", s, m.Params.S)
		}
	})
}

// INV-JR-6：超时的 Call 返回 ctx 错误并删掉自己的 pending；之后到达的迟到响应被丢弃，
// 不会错配给后来的 Call（id 不复用），连接继续可用。
func TestInvTimedOutCallCleansUp(t *testing.T) {
	c, p := newPair(nil)
	go c.Serve(context.Background())
	ids := make(chan json.RawMessage, 16)
	go func() {
		for p.fromConn.Scan() {
			var m struct {
				ID json.RawMessage `json:"id"`
			}
			json.Unmarshal(p.fromConn.Bytes(), &m)
			ids <- m.ID
		}
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if err := c.Call(ctx, "slow", nil, nil); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("timed-out call: %v", err)
	}
	late := <-ids
	c.mu.Lock()
	left := len(c.pending)
	c.mu.Unlock()
	if left != 0 {
		t.Fatalf("%d pending after timeout", left)
	}
	res := make(chan int, 1)
	go func() {
		var out int
		if err := c.Call(context.Background(), "next", nil, &out); err != nil {
			t.Error(err)
		}
		res <- out
	}()
	next := <-ids
	if string(next) == string(late) {
		t.Fatalf("request id %s reused", next)
	}
	p.toConn.Write([]byte(`{"jsonrpc":"2.0","id":` + string(late) + `,"result":1}` + "\n"))
	p.toConn.Write([]byte(`{"jsonrpc":"2.0","id":` + string(next) + `,"result":2}` + "\n"))
	if got := <-res; got != 2 {
		t.Fatalf("next call got %d (the late answer?)", got)
	}
}
