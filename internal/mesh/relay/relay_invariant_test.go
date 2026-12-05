package relay

// 隐式不变量测试（alcove-mesh-app 区域，见 invariants/alcove-mesh-app.md）。

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math/rand/v2"
	"net"
	"strings"
	"sync"
	"testing"
	"time"
)

func startRelay(t testing.TB) (*Server, string) {
	t.Helper()
	s := NewServer()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go s.Serve(ln)
	t.Cleanup(func() { _ = s.Close() })
	return s, ln.Addr().String()
}

// ctrl 是一条原始控制连接（测试里扮演设备或攻击者）。
type ctrl struct {
	c  net.Conn
	br *bufio.Reader
}

func dialCtrl(t testing.TB, addr string, m ctrlMsg) (*ctrl, ctrlMsg) {
	t.Helper()
	c, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close() })
	if err := writeJSONLine(c, m); err != nil {
		t.Fatal(err)
	}
	k := &ctrl{c: c, br: bufio.NewReader(c)}
	return k, k.read(t)
}

func (k *ctrl) read(t testing.TB) ctrlMsg {
	t.Helper()
	_ = k.c.SetReadDeadline(time.Now().Add(3 * time.Second))
	line, err := readLine(k.br, maxControlLine)
	if err != nil {
		return ctrlMsg{Type: "eof", Error: err.Error()}
	}
	var m ctrlMsg
	_ = json.Unmarshal(line, &m)
	return m
}

func waitConnected(t testing.TB, c *Client) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !c.Connected() {
		if time.Now().After(deadline) {
			t.Fatal("relay client never connected")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// ---------- INV-R1：中继转发不串线 ----------

// 多个设备并发被多次拨号，每条拼接流只连到被拨的那台设备，且字节双向原样到达。
func TestInv_RelayRoutesToTargetOnly(t *testing.T) {
	_, addr := startRelay(t)
	ids := []string{"dev-a", "dev-b", "dev-c", "dev-d"}
	for _, id := range ids {
		id := id
		c := &Client{
			RelayAddr: addr,
			Presence:  PeerPresence{DeviceID: id, PublicKey: "pk-" + id},
			OnStream: func(s net.Conn, from string) {
				go func() {
					defer s.Close()
					line, err := bufio.NewReader(s).ReadString('\n')
					if err != nil {
						return
					}
					fmt.Fprintf(s, "%s|%s|%s", id, from, line)
				}()
			},
		}
		c.Start(context.Background())
		t.Cleanup(c.Stop)
		waitConnected(t, c)
	}
	var wg sync.WaitGroup
	errs := make(chan error, 64)
	for i := 0; i < 48; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			target := ids[rand.IntN(len(ids))]
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			conn, err := Dial(ctx, addr, fmt.Sprintf("caller-%d", i), "", target)
			if err != nil {
				errs <- err
				return
			}
			defer conn.Close()
			payload := fmt.Sprintf("payload-%d-%s\n", i, strings.Repeat("x", rand.IntN(5000)))
			if _, err := io.WriteString(conn, payload); err != nil {
				errs <- err
				return
			}
			b, _ := io.ReadAll(conn)
			want := fmt.Sprintf("%s|caller-%d|%s", target, i, payload)
			if string(b) != want {
				errs <- fmt.Errorf("dial %s got %.40q", target, b)
			}
		}(i)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Error(err)
	}
}

// 拨号会话只能被目标设备 id 接走；错误的 DeviceID 带正确 sessionID 也被拒。
func TestInv_AcceptRequiresTargetDeviceID(t *testing.T) {
	_, addr := startRelay(t)
	target, ack := dialCtrl(t, addr, ctrlMsg{Type: "register", DeviceID: "T", PublicKey: "p"})
	if !ack.OK {
		t.Fatal(ack)
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_, _ = Dial(ctx, addr, "C", "", "T")
	}()
	inc := target.read(t)
	if inc.Type != "incoming" || inc.SessionID == "" {
		t.Fatal(inc)
	}
	_, rej := dialCtrl(t, addr, ctrlMsg{Type: "accept", SessionID: inc.SessionID, DeviceID: "X"})
	if rej.OK {
		t.Fatal("accept by wrong device id succeeded")
	}
	_, ok := dialCtrl(t, addr, ctrlMsg{Type: "accept", SessionID: inc.SessionID, DeviceID: "T"})
	if !ok.OK {
		t.Fatalf("legit accept refused: %+v", ok)
	}
}

// 已注册设备不能被“不同公钥”的同 id 注册顶替。
func TestInv_RegisterDifferentKeyRejected(t *testing.T) {
	_, addr := startRelay(t)
	_, ack := dialCtrl(t, addr, ctrlMsg{Type: "register", DeviceID: "V", PublicKey: "victim-key"})
	if !ack.OK {
		t.Fatal(ack)
	}
	_, ack2 := dialCtrl(t, addr, ctrlMsg{Type: "register", DeviceID: "V", PublicKey: "attacker-key"})
	if ack2.OK {
		t.Fatal("different key took over device id")
	}
}

// ---------- INV-R2：控制行读取的边界 ----------

func FuzzReadLine(f *testing.F) {
	f.Add([]byte("hello\n"), uint16(64))
	f.Add(bytes.Repeat([]byte("a"), 100), uint16(16))
	f.Add([]byte("\n\n"), uint16(1))
	f.Fuzz(func(t *testing.T, in []byte, max uint16) {
		m := int(max%2048) + 16 // bufio 最小缓冲 16
		br := bufio.NewReaderSize(bytes.NewReader(in), m)
		line, err := readLine(br, m)
		if err != nil {
			return
		}
		if len(line) > m {
			t.Fatalf("line %d > max %d", len(line), m)
		}
		if len(line) == 0 || line[len(line)-1] != '\n' || bytes.IndexByte(line, '\n') != len(line)-1 {
			t.Fatalf("not exactly one line: %q", line)
		}
		if !bytes.HasPrefix(in, line) {
			t.Fatal("line is not a prefix of input")
		}
	})
}

// 恰好 maxLen 字节（含 '\n'）的行被接受，多 1 字节被拒。
func TestInv_ReadLineBoundary(t *testing.T) {
	for _, n := range []int{16, 17, 100, 4096, maxControlLine} {
		ok := append(bytes.Repeat([]byte("a"), n-1), '\n')
		if _, err := readLine(bufio.NewReaderSize(bytes.NewReader(ok), n), n); err != nil {
			t.Fatalf("n=%d exact line refused: %v", n, err)
		}
		bad := append(bytes.Repeat([]byte("a"), n), '\n')
		if _, err := readLine(bufio.NewReaderSize(bytes.NewReader(bad), n), n); err == nil {
			t.Fatalf("n=%d oversize line accepted", n)
		}
	}
}
