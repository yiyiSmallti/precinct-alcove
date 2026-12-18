package mesh

import (
	"context"
	"crypto/ed25519"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net"
	"net/netip"
	"os"
	"regexp"
	"sync"
	"time"

	"golang.org/x/net/websocket"
)

// The fallback when a punch does not get through: the signaling service
// relays the alcove-e2ee/1 byte stream between the two ends over two
// WebSockets (services/signal/PROTOCOL.md §7). It sees only ciphertext,
// like a relay the user runs; the WebSockets go through the system's proxy
// like signaling does. Behind the same opt-in switch as punching.

// TransportAlcoveRelay is a connection relayed by the signaling service.
const TransportAlcoveRelay = "alcove-relay"

const (
	relayJoinTimeout = 15 * time.Second
	relayPingEvery   = 30 * time.Second
	// Writes are batched (§7.3): a frame goes out once 16 KiB are waiting
	// or the first byte has waited relayFlushAfter, at most relayMaxFrame.
	relayBatch      = 16 << 10
	relayMaxFrame   = 64 << 10
	relayFlushAfter = 15 * time.Millisecond
	// relayMaxPending is how much Write takes before it blocks.
	relayMaxPending = 256 << 10
	// The service closes a session that sends faster than 64 KiB/s (burst
	// 1 MiB) or 50 frames/s (burst 500) (§7.4); the sender keeps a little
	// under.
	relayByteRate  = 60 << 10
	relayByteBurst = 960 << 10
	relayFrameRate = 45
	relayFrameBurs = 450
)

// punchDialer is the punch half of outsideDial; tests make it fail.
var punchDialer = (*Manager).punchDial

// relayAfter is how long a dial lets the punch try alone, once the desktop
// answered with its addresses, before it asks for a relay too (PROTOCOL.md
// §7.2); relayLimit is the longest it goes without asking for one, however
// slow the signaling and STUN before that answer are. Vars for tests.
var (
	relayAfter = 3 * time.Second
	relayLimit = 7 * time.Second
)

// relayProof proves to the service that the phone knows the desktop's key:
// HMAC(authKey, L("relay") ‖ nonce).
func (k signalKeys) relayProof(nonce []byte) []byte {
	mac := hmac.New(sha256.New, k.authKey)
	mac.Write(signalLabel("relay"))
	mac.Write(nonce)
	return mac.Sum(nil)
}

var (
	relaySIDRE   = regexp.MustCompile(`^[0-9a-f]{32}$`)
	relayTokenRE = regexp.MustCompile(`^[0-9a-f]{64}$`)
)

// relayEndpoint is where one end joins session sid with its token.
func relayEndpoint(base, rid, sid, token string) string {
	return signalEndpoint(base, "relay", rid) + "&sid=" + sid + "&token=" + token
}

// RelayClosedError is why the service ended a relayed connection.
type RelayClosedError struct{ Code string }

func (e *RelayClosedError) Error() string {
	switch e.Code {
	case "rate_limited", "too_large":
		return "经 Alcove 中继的连接传得太快，被服务断开了（中继只适合终端这类小流量）"
	case "quota":
		return "经 Alcove 中继的连接已经传了 256 MB，到了单次上限，被服务断开了；重新连接即可"
	case "idle":
		return "经 Alcove 中继的连接 15 分钟没有动静，被服务断开了"
	case "expired":
		return "经 Alcove 中继的连接已经连了 12 小时，到了上限；重新连接即可"
	case "stale":
		return "经 Alcove 中继的连接有一边失联了"
	case "peer_closed":
		return "对方断开了经 Alcove 中继的连接"
	case "timeout":
		return "对方没有及时加入 Alcove 中继"
	case "busy":
		return "这台电脑同时经 Alcove 中继的连接已经满了（最多 2 个）"
	case "no_relay":
		return "对方的 Alcove 还不支持中继，请把它更新到最新版"
	}
	return "经 Alcove 中继的连接断了（" + e.Code + "）"
}

// relayCodec reads a frame and tells text from binary.
type relayFrame struct {
	data   []byte
	binary bool
}

var relayFrames = websocket.Codec{
	Marshal: func(v interface{}) ([]byte, byte, error) {
		f := v.(relayFrame)
		if f.binary {
			return f.data, websocket.BinaryFrame, nil
		}
		return f.data, websocket.TextFrame, nil
	},
	Unmarshal: func(data []byte, payloadType byte, v interface{}) error {
		f := v.(*relayFrame)
		f.data = append([]byte(nil), data...)
		f.binary = payloadType == websocket.BinaryFrame
		return nil
	},
}

// relayPeerAddr is a relayed connection's far end: the public IP the
// service saw it come from.
type relayPeerAddr struct{ ip netip.Addr }

func (a relayPeerAddr) Network() string { return TransportAlcoveRelay }
func (a relayPeerAddr) String() string  { return a.ip.String() }

// relayConn is a joined relay session as a net.Conn: binary frames in both
// directions make one byte stream.
type relayConn struct {
	ws     *websocket.Conn
	remote relayPeerAddr

	mu       sync.Mutex
	cond     *sync.Cond
	in       []byte
	pending  []byte
	firstAt  time.Time
	closed   bool
	err      error // why reading ends
	deadline time.Time
	dlTimer  *time.Timer

	wmu  sync.Mutex // one frame at a time on the WebSocket
	done chan struct{}
	once sync.Once
}

// joinRelay connects to session sid with token and waits until the other
// end is there too ({"t":"ready"}).
func joinRelay(ctx context.Context, base, rid, sid, token string, remote netip.Addr) (*relayConn, error) {
	ctx, cancel := context.WithTimeout(ctx, relayJoinTimeout)
	defer cancel()
	// The session outlives this call: dialSignal must not tie the
	// WebSocket to ctx (the dial itself still times out).
	w, err := dialSignal(context.WithoutCancel(ctx), relayEndpoint(base, rid, sid, token))
	if err != nil {
		return nil, err
	}
	ws := w.ws
	stop := context.AfterFunc(ctx, func() { ws.Close() })
	for {
		var f relayFrame
		if err := relayFrames.Receive(ws, &f); err != nil {
			stop()
			ws.Close()
			if ctx.Err() != nil {
				return nil, &RelayClosedError{Code: "timeout"}
			}
			return nil, err
		}
		if f.binary {
			continue
		}
		var m sigMsg
		if json.Unmarshal(f.data, &m) != nil {
			continue
		}
		switch m.T {
		case "ready":
			if !stop() {
				ws.Close()
				return nil, &RelayClosedError{Code: "timeout"}
			}
			_ = ws.SetReadDeadline(time.Time{})
			return newRelayConn(ws, remote), nil
		case "error":
			stop()
			ws.Close()
			return nil, &RelayClosedError{Code: m.Code}
		}
	}
}

func newRelayConn(ws *websocket.Conn, remote netip.Addr) *relayConn {
	c := &relayConn{ws: ws, remote: relayPeerAddr{remote}, done: make(chan struct{})}
	c.cond = sync.NewCond(&c.mu)
	go c.readLoop()
	go c.writeLoop()
	return c
}

func (c *relayConn) readLoop() {
	for {
		var f relayFrame
		if err := relayFrames.Receive(c.ws, &f); err != nil {
			c.fail(io.EOF)
			return
		}
		if !f.binary {
			var m sigMsg
			if json.Unmarshal(f.data, &m) == nil && m.T == "error" {
				c.fail(&RelayClosedError{Code: m.Code})
				return
			}
			continue // "pong", and messages this version does not know
		}
		c.mu.Lock()
		// Backpressure: the service does not buffer, so a slow reader
		// slows the sender through the WebSocket.
		for len(c.in) > relayMaxPending && !c.closed {
			c.cond.Wait()
		}
		c.in = append(c.in, f.data...)
		c.cond.Broadcast()
		c.mu.Unlock()
	}
}

// fail ends the connection for reading with err (the first reason wins)
// and closes the WebSocket.
func (c *relayConn) fail(err error) {
	c.mu.Lock()
	if c.err == nil {
		c.err = err
	}
	c.closed = true
	c.cond.Broadcast()
	c.mu.Unlock()
	c.once.Do(func() {
		close(c.done)
		c.ws.Close()
	})
}

func (c *relayConn) Read(b []byte) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for len(c.in) == 0 {
		if c.closed {
			return 0, c.err
		}
		if !c.deadline.IsZero() && !time.Now().Before(c.deadline) {
			return 0, os.ErrDeadlineExceeded
		}
		c.cond.Wait()
	}
	n := copy(b, c.in)
	c.in = c.in[n:]
	if len(c.in) == 0 {
		c.in = nil
	}
	c.cond.Broadcast()
	return n, nil
}

func (c *relayConn) Write(b []byte) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	n := 0
	for len(b) > 0 {
		for len(c.pending) >= relayMaxPending && !c.closed {
			c.cond.Wait()
		}
		if c.closed {
			return n, net.ErrClosed
		}
		k := min(len(b), relayMaxPending-len(c.pending))
		if len(c.pending) == 0 {
			c.firstAt = time.Now()
		}
		c.pending = append(c.pending, b[:k]...)
		b, n = b[k:], n+k
		c.cond.Broadcast()
	}
	return n, nil
}

// writeLoop sends what Write gathered as frames, batched and within the
// service's rates, and keeps the session alive with pings.
func (c *relayConn) writeLoop() {
	bytes := newBucket(relayByteRate, relayByteBurst)
	frames := newBucket(relayFrameRate, relayFrameBurs)
	lastSent := time.Now()
	tick := time.NewTicker(relayFlushAfter / 3)
	defer tick.Stop()
	for {
		select {
		case <-c.done:
			return
		case <-tick.C:
		}
		c.mu.Lock()
		ready := len(c.pending) >= relayBatch || (len(c.pending) > 0 && time.Since(c.firstAt) >= relayFlushAfter)
		var frame []byte
		if ready {
			k := min(len(c.pending), relayMaxFrame)
			frame = append([]byte(nil), c.pending[:k]...)
		}
		c.mu.Unlock()
		if frame == nil {
			if time.Since(lastSent) >= relayPingEvery {
				c.wmu.Lock()
				_ = c.ws.SetWriteDeadline(time.Now().Add(10 * time.Second))
				err := relayFrames.Send(c.ws, relayFrame{data: []byte("ping")})
				c.wmu.Unlock()
				if err != nil {
					c.fail(io.EOF)
					return
				}
				lastSent = time.Now()
			}
			continue
		}
		if !frames.wait(c.done, 1) || !bytes.wait(c.done, len(frame)) {
			return
		}
		c.wmu.Lock()
		_ = c.ws.SetWriteDeadline(time.Now().Add(10 * time.Second))
		err := relayFrames.Send(c.ws, relayFrame{data: frame, binary: true})
		c.wmu.Unlock()
		if err != nil {
			c.fail(io.EOF)
			return
		}
		lastSent = time.Now()
		c.mu.Lock()
		c.pending = c.pending[len(frame):]
		if len(c.pending) == 0 {
			c.pending = nil
		} else {
			c.firstAt = time.Now().Add(-relayFlushAfter) // the rest goes at once
		}
		c.cond.Broadcast()
		c.mu.Unlock()
	}
}

// Close sends what is still waiting (briefly) and closes the session.
func (c *relayConn) Close() error {
	deadline := time.Now().Add(500 * time.Millisecond)
	c.mu.Lock()
	for len(c.pending) > 0 && !c.closed && time.Now().Before(deadline) {
		c.mu.Unlock()
		time.Sleep(5 * time.Millisecond)
		c.mu.Lock()
	}
	c.mu.Unlock()
	c.fail(net.ErrClosed)
	return nil
}

func (c *relayConn) LocalAddr() net.Addr  { return relayPeerAddr{} }
func (c *relayConn) RemoteAddr() net.Addr { return c.remote }

func (c *relayConn) SetDeadline(t time.Time) error {
	_ = c.SetWriteDeadline(t)
	return c.SetReadDeadline(t)
}

func (c *relayConn) SetReadDeadline(t time.Time) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.deadline = t
	if c.dlTimer != nil {
		c.dlTimer.Stop()
		c.dlTimer = nil
	}
	if !t.IsZero() {
		c.dlTimer = time.AfterFunc(time.Until(t), func() {
			c.mu.Lock()
			c.cond.Broadcast()
			c.mu.Unlock()
		})
	}
	c.cond.Broadcast()
	return nil
}

// SetWriteDeadline is not supported: writes only block while 256 KiB wait.
func (c *relayConn) SetWriteDeadline(time.Time) error { return nil }

// bucket is a token bucket.
type bucket struct {
	rate, burst float64
	tokens      float64
	at          time.Time
}

func newBucket(rate, burst float64) *bucket {
	return &bucket{rate: rate, burst: burst, tokens: burst, at: time.Now()}
}

// wait takes n tokens, sleeping until there are enough; false if done
// closed first.
func (b *bucket) wait(done <-chan struct{}, n int) bool {
	need := float64(n)
	for {
		now := time.Now()
		b.tokens = min(b.burst, b.tokens+now.Sub(b.at).Seconds()*b.rate)
		b.at = now
		if b.tokens >= need {
			b.tokens -= need
			return true
		}
		wait := time.Duration((need - b.tokens) / b.rate * float64(time.Second))
		select {
		case <-done:
			return false
		case <-time.After(wait):
		}
	}
}

// relayDial asks the signaling service at signalURL for a relay session to
// the desktop whose key is pub and joins it. Errors are *PunchError or
// *RelayClosedError.
func (m *Manager) relayDial(ctx context.Context, signalURL string, pub ed25519.PublicKey) (net.Conn, error) {
	keys := deriveSignalKeys(pub)
	ws, err := dialSignal(ctx, signalEndpoint(signalURL, "phone", keys.rid))
	if err != nil {
		return nil, &PunchError{Kind: PunchUnreachable, Err: err}
	}
	defer ws.close()
	hello, err := ws.recv(8 * time.Second)
	if err != nil || hello.T != "hello" || len(hello.Nonce) != 32 {
		return nil, &PunchError{Kind: PunchUnreachable, Err: err}
	}
	if err := ws.send(sigMsg{T: "relay", Proof: keys.relayProof(hello.Nonce)}); err != nil {
		return nil, &PunchError{Kind: PunchUnreachable, Err: err}
	}
	reply, err := ws.recv(signalPhoneTimeout)
	if err != nil {
		return nil, &PunchError{Kind: PunchUnreachable, Err: err}
	}
	ws.close()
	switch {
	case reply.T == "relay" && relaySIDRE.MatchString(reply.RelaySID) && relayTokenRE.MatchString(reply.Token):
	case reply.T == "error" && (reply.Code == "unavailable" || reply.Code == "timeout"):
		return nil, &PunchError{Kind: PunchOffline, Err: &signalCodeError{code: reply.Code}}
	case reply.T == "error":
		return nil, &RelayClosedError{Code: reply.Code}
	default:
		return nil, &PunchError{Kind: PunchUnreachable, Err: errors.New("unexpected reply " + reply.T)}
	}
	c, err := joinRelay(ctx, signalURL, keys.rid, reply.RelaySID, reply.Token, netip.Addr{})
	if err != nil {
		var rc *RelayClosedError
		if errors.As(err, &rc) {
			return nil, err
		}
		return nil, &PunchError{Kind: PunchUnreachable, Err: err}
	}
	return c, nil
}

// acceptRelay joins the relay session the service offered on the
// signaling connection and serves it like any inbound connection from the
// internet (the knock is required).
func (m *Manager) acceptRelay(ctx context.Context, run *punchRun, keys signalKeys, msg sigMsg) {
	if !relaySIDRE.MatchString(msg.RelaySID) || !relayTokenRE.MatchString(msg.Token) || !m.AllowControl() {
		return
	}
	ip, _ := netip.ParseAddr(msg.IP)
	c, err := joinRelay(ctx, run.url, keys.rid, msg.RelaySID, msg.Token, ip.Unmap())
	if err != nil {
		log.Printf("mesh relay: joining a session failed: %v", err)
		return
	}
	log.Printf("mesh relay: session joined")
	m.handleInbound(ctx, c, TransportAlcoveRelay)
}

// outsideResult is a connection made through the signaling service.
type outsideResult struct {
	conn      net.Conn
	transport string
	err       error
}

// outsideDial reaches the desktop whose key is pub through the signaling
// service: a punch first; relayAfter after the desktop's answer (relayLimit
// after the start at the latest), or as soon as the punch fails, a relay
// session in parallel. The first connection wins.
func (m *Manager) outsideDial(ctx context.Context, signalURL string, pub ed25519.PublicKey) outsideResult {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	results := make(chan outsideResult, 2)
	answered := make(chan struct{})
	onAnswer := sync.OnceFunc(func() { close(answered) })
	punch := punchDialer
	go func() {
		c, err := punch(m, ctx, signalURL, pub, onAnswer)
		results <- outsideResult{c, TransportPunched, err}
	}()
	var punchErr, relayErr error
	relayStarted := false
	startRelay := func() {
		relayStarted = true
		go func() {
			c, err := m.relayDial(ctx, signalURL, pub)
			results <- outsideResult{c, TransportAlcoveRelay, err}
		}()
	}
	start := time.Now()
	timer := time.NewTimer(relayLimit)
	defer timer.Stop()
	pendingN := 1
	for pendingN > 0 {
		select {
		case <-answered:
			answered = nil
			timer.Reset(min(relayAfter, relayLimit-time.Since(start)))
		case <-timer.C:
			if !relayStarted {
				startRelay()
				pendingN++
			}
		case r := <-results:
			pendingN--
			if r.err == nil {
				// Close the loser when it arrives.
				if pendingN > 0 {
					go func(n int) {
						for range n {
							if o := <-results; o.conn != nil {
								o.conn.Close()
							}
						}
					}(pendingN)
				}
				return r
			}
			if r.transport == TransportPunched {
				punchErr = r.err
				var pe *PunchError
				// An offline desktop or an unreachable service: a relay
				// would meet the same.
				if errors.As(r.err, &pe) && (pe.Kind == PunchOffline || pe.Kind == PunchUnreachable) {
					continue
				}
				if !relayStarted {
					startRelay()
					pendingN++
				}
			} else {
				relayErr = r.err
			}
		case <-ctx.Done():
			return outsideResult{err: ctx.Err()}
		}
	}
	// Both failed: the relay's reason when it has its own (a limit, an old
	// desktop), else the punch's.
	var rc *RelayClosedError
	if relayErr != nil && errors.As(relayErr, &rc) {
		return outsideResult{err: relayErr}
	}
	if punchErr != nil {
		return outsideResult{err: punchErr}
	}
	return outsideResult{err: relayErr}
}
