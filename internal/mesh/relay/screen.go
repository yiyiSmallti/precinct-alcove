package relay

import (
	"bufio"
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net"
	"sync/atomic"
	"time"
)

// A screen-only server pairs one outgoing socket from a configured desktop
// with a viewer. No presence directory, permanent device names or account
// lookup. The ticket travels to the viewer over an existing encrypted session.
// The resulting stream still needs the normal mutual Alcove handshake.
const (
	screenJoinWindow   = 15 * time.Second
	screenSessionLimit = 4 << 30
)

type screenGate struct {
	joinWindow time.Duration
	hostKey    string
	slots      chan struct{}
	waiting    map[string]chan net.Conn
	used       map[string]time.Time
	active     bool
}

func NewScreenServer(host ed25519.PublicKey) *Server {
	s := NewServer()
	s.screen = &screenGate{joinWindow: screenJoinWindow, hostKey: base64.StdEncoding.EncodeToString(host), slots: make(chan struct{}, 32), waiting: make(map[string]chan net.Conn), used: make(map[string]time.Time)}
	return s
}

// Separate screen reservations from ordinary presence registration proofs.
func screenProofValid(m ctrlMsg, now time.Time) bool {
	m.DeviceID = "screen/" + m.DeviceID
	return registrationProven(m, now)
}

func (s *Server) screenConn(c net.Conn, r *bufio.Reader, m ctrlMsg) {
	g := s.screen
	conn := &bufferedConn{Conn: c, r: r}
	if m.Type == "dial" {
		s.mu.Lock()
		join := g.waiting[m.TargetDeviceID]
		if join != nil && !g.active {
			delete(g.waiting, m.TargetDeviceID)
			g.active = true
			join <- conn
			s.mu.Unlock()
			return // registration goroutine now owns both sockets
		}
		s.mu.Unlock()
		_ = c.Close()
		return
	}
	defer c.Close()
	now := time.Now()
	if m.Type != "screen" || m.PublicKey != g.hostKey || len(m.DeviceID) != 32 || !screenProofValid(m, now) {
		return
	}
	if _, err := hex.DecodeString(m.DeviceID); err != nil {
		return
	}
	join := make(chan net.Conn, 1)
	s.mu.Lock()
	for id, expiry := range g.used {
		if now.After(expiry) {
			delete(g.used, id)
		}
	}
	if _, seen := g.used[m.DeviceID]; seen || len(g.waiting) >= 3 || g.active || len(g.used) >= 256 {
		s.mu.Unlock()
		return
	}
	g.used[m.DeviceID] = now.Add(2 * registerProofSkew)
	g.waiting[m.DeviceID] = join
	s.mu.Unlock()
	// Closing the channel and handing it a viewer are mutually exclusive.
	expire := func() {
		s.mu.Lock()
		if g.waiting[m.DeviceID] == join {
			delete(g.waiting, m.DeviceID)
			close(join)
		}
		s.mu.Unlock()
	}
	timer := time.AfterFunc(g.joinWindow, expire)
	defer timer.Stop()
	_ = c.SetWriteDeadline(time.Now().Add(3 * time.Second))
	if writeJSONLine(c, ctrlMsg{Type: "registered", OK: true}) != nil {
		expire()
	}
	viewer := <-join
	if viewer == nil {
		return
	}
	defer viewer.Close()
	defer func() { s.mu.Lock(); g.active = false; s.mu.Unlock() }()
	_ = c.SetWriteDeadline(time.Now().Add(3 * time.Second))
	_ = viewer.SetWriteDeadline(time.Now().Add(3 * time.Second))
	ready := ctrlMsg{Type: "ready", OK: true}
	if writeJSONLine(c, ready) != nil || writeJSONLine(viewer, ready) != nil {
		return
	}
	limit := time.AfterFunc(2*time.Hour, func() { _ = c.Close(); _ = viewer.Close() })
	defer limit.Stop()
	var remaining atomic.Int64
	remaining.Store(screenSessionLimit)
	s.splice(m.DeviceID, &screenConn{conn, &remaining}, &screenConn{viewer, &remaining})
}

type screenConn struct {
	net.Conn
	remaining *atomic.Int64
}

func (c *screenConn) Read(p []byte) (int, error) {
	_ = c.SetReadDeadline(time.Now().Add(90 * time.Second))
	return c.Conn.Read(p)
}

func (c *screenConn) Write(p []byte) (int, error) {
	if c.remaining.Add(-int64(len(p))) < 0 {
		return 0, io.ErrShortWrite
	}
	_ = c.SetWriteDeadline(time.Now().Add(15 * time.Second))
	return c.Conn.Write(p)
}

// PrepareScreen reserves a short-lived ticket. The caller sends the ticket
// in its screen list reply, then waits for the viewer on this same socket.
func PrepareScreen(ctx context.Context, addr string, priv ed25519.PrivateKey) (string, net.Conn, error) {
	if len(priv) != ed25519.PrivateKeySize {
		return "", nil, errors.New("missing desktop key")
	}
	c, err := (&net.Dialer{}).DialContext(ctx, "tcp", addr)
	if err != nil {
		return "", nil, err
	}
	stop := context.AfterFunc(ctx, func() { _ = c.Close() })
	defer stop()
	r := bufio.NewReaderSize(c, maxControlLine)
	reg := ctrlMsg{Type: "screen", DeviceID: randHex(16), PublicKey: base64.StdEncoding.EncodeToString(priv.Public().(ed25519.PublicKey))}
	ticket := reg.DeviceID
	reg.DeviceID = "screen/" + ticket
	signRegistration(&reg, priv, time.Now())
	reg.DeviceID = ticket
	if err = writeJSONLine(c, reg); err == nil {
		err = screenAck(r, "registered")
	}
	if err != nil {
		_ = c.Close()
		return "", nil, err
	}
	if !stop() {
		return "", nil, ctx.Err()
	}
	return reg.DeviceID, &bufferedConn{Conn: c, r: r}, nil
}

func screenAck(r *bufio.Reader, kind string) error {
	line, err := readLine(r, maxControlLine)
	if err != nil {
		return err
	}
	var ack ctrlMsg
	if json.Unmarshal(line, &ack) != nil || ack.Type != kind || !ack.OK {
		return errors.New("screen relay unavailable")
	}
	return nil
}

func AwaitScreen(c net.Conn) error {
	b, ok := c.(*bufferedConn)
	if !ok {
		return errors.New("invalid screen reservation")
	}
	_ = c.SetReadDeadline(time.Now().Add(screenJoinWindow + time.Second))
	err := screenAck(b.r, "ready")
	_ = c.SetReadDeadline(time.Time{})
	return err
}
