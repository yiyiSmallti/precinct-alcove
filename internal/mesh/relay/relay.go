// Package relay implements a zero-knowledge blind-forwarding relay server and
// client for Alcove multi-device connections.
//
// The relay brokers control presence, optional same-account peer discovery, and
// raw TCP stream splicing between NATted devices. Once spliced, both devices
// run the full alcove-e2ee/1 handshake and AES-256-GCM encrypted session directly
// over the relayed byte stream; the relay never sees plaintext or session keys.
package relay

import (
	"bufio"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"sync"
	"time"
)

const (
	defaultAcceptTimeout = 15 * time.Second
	maxControlLine       = 64 * 1024

	// registerProofSkew bounds how far a registration proof's timestamp may be
	// from the relay's clock.
	registerProofSkew = 2 * time.Minute
)

// PeerPresence is the public metadata a device advertises on the relay.
type PeerPresence struct {
	DeviceID   string          `json:"deviceId"`
	DeviceName string          `json:"deviceName"`
	PublicKey  string          `json:"pubKey"`
	Addrs      []string        `json:"addrs,omitempty"`
	AccountKey string          `json:"accountKey,omitempty"`
	AuthClaim  json.RawMessage `json:"authClaim,omitempty"`
	Online     bool            `json:"online"`
}

type ctrlMsg struct {
	Type           string          `json:"type"`
	DeviceID       string          `json:"deviceId,omitempty"`
	DeviceName     string          `json:"deviceName,omitempty"`
	PublicKey      string          `json:"pubKey,omitempty"`
	Addrs          []string        `json:"addrs,omitempty"`
	AccountKey     string          `json:"accountKey,omitempty"`
	AuthClaim      json.RawMessage `json:"authClaim,omitempty"`
	TargetDeviceID string          `json:"targetDeviceId,omitempty"`
	FromDeviceID   string          `json:"fromDeviceId,omitempty"`
	FromDeviceName string          `json:"fromDeviceName,omitempty"`
	SessionID      string          `json:"sessionId,omitempty"`
	OK             bool            `json:"ok,omitempty"`
	Error          string          `json:"error,omitempty"`
	Peers          []PeerPresence  `json:"peers,omitempty"`
	// ProofTime / ProofSig prove possession of the Ed25519 private key for
	// PublicKey on "register" (see registerProofInput). Optional for
	// compatibility: an unproven registration can never displace a device
	// that is already online.
	ProofTime int64  `json:"proofTime,omitempty"`
	ProofSig  []byte `json:"proofSig,omitempty"`
}

// registerProofInput is the message a device signs to prove that it holds the
// private key for the public key it registers under deviceID.
func registerProofInput(deviceID, pubKey string, ts int64) []byte {
	return fmt.Appendf(nil, "alcove-relay-register-v1\x00%s\x00%s\x00%d", deviceID, pubKey, ts)
}

// signRegistration fills the registration proof fields of reg with priv.
func signRegistration(reg *ctrlMsg, priv ed25519.PrivateKey, now time.Time) {
	if len(priv) != ed25519.PrivateKeySize {
		return
	}
	reg.ProofTime = now.Unix()
	reg.ProofSig = ed25519.Sign(priv, registerProofInput(reg.DeviceID, reg.PublicKey, reg.ProofTime))
}

// registrationProven reports whether reg carries a fresh, valid proof of
// possession of the private key for reg.PublicKey.
func registrationProven(reg ctrlMsg, now time.Time) bool {
	if len(reg.ProofSig) != ed25519.SignatureSize || reg.ProofTime == 0 {
		return false
	}
	skew := now.Sub(time.Unix(reg.ProofTime, 0))
	if skew > registerProofSkew || skew < -registerProofSkew {
		return false
	}
	pub, err := base64.StdEncoding.DecodeString(reg.PublicKey)
	if err != nil || len(pub) != ed25519.PublicKeySize {
		return false
	}
	return ed25519.Verify(ed25519.PublicKey(pub), registerProofInput(reg.DeviceID, reg.PublicKey, reg.ProofTime), reg.ProofSig)
}

// Server is a blind-forwarding relay server.
type Server struct {
	screen *screenGate
	// Tap, if non-nil, observes raw bytes forwarded between peers.
	// Used in e2e tests to verify the relay never sees plaintext.
	Tap func(sessionID, dir string, chunk []byte)

	ln     net.Listener
	mu     sync.Mutex
	agents map[string]*agentConn
	wait   map[string]*pendingSession
	closed bool
}

type agentConn struct {
	presence PeerPresence
	conn     net.Conn
	wmu      sync.Mutex
}

func (a *agentConn) send(m ctrlMsg) error {
	b, err := json.Marshal(m)
	if err != nil {
		return err
	}
	b = append(b, '\n')
	a.wmu.Lock()
	defer a.wmu.Unlock()
	_ = a.conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
	_, err = a.conn.Write(b)
	_ = a.conn.SetWriteDeadline(time.Time{})
	return err
}

type pendingSession struct {
	targetID string
	ch       chan net.Conn
}

// NewServer creates a blind relay server.
func NewServer() *Server {
	return &Server{
		agents: map[string]*agentConn{},
		wait:   map[string]*pendingSession{},
	}
}

// ListenAndServe starts accepting relay connections on addr.
func (s *Server) ListenAndServe(addr string) error {
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return err
	}
	return s.Serve(ln)
}

// Serve accepts connections on ln until Close is called.
func (s *Server) Serve(ln net.Listener) error {
	s.mu.Lock()
	s.ln = ln
	s.mu.Unlock()
	for {
		c, err := ln.Accept()
		if err != nil {
			s.mu.Lock()
			closed := s.closed
			s.mu.Unlock()
			if closed {
				return nil
			}
			return err
		}
		if s.screen != nil {
			select {
			case s.screen.slots <- struct{}{}:
				go func() { defer func() { <-s.screen.slots }(); s.handleConn(c) }()
			default:
				_ = c.Close()
			}
			continue
		}
		go s.handleConn(c)
	}
}

// Close shuts down the relay listener and active control connections.
func (s *Server) Close() error {
	s.mu.Lock()
	s.closed = true
	ln := s.ln
	for _, a := range s.agents {
		_ = a.conn.Close()
	}
	s.agents = map[string]*agentConn{}
	s.mu.Unlock()
	if ln != nil {
		return ln.Close()
	}
	return nil
}

func (s *Server) handleConn(c net.Conn) {
	br := bufio.NewReaderSize(c, maxControlLine)
	_ = c.SetReadDeadline(time.Now().Add(15 * time.Second))
	line, err := readLine(br, maxControlLine)
	_ = c.SetReadDeadline(time.Time{})
	if err != nil {
		_ = c.Close()
		return
	}
	var m ctrlMsg
	if err := json.Unmarshal(line, &m); err != nil {
		_ = c.Close()
		return
	}
	if s.screen != nil {
		s.screenConn(c, br, m)
		return
	}
	switch m.Type {
	case "register":
		s.serveControl(c, br, m)
	case "dial":
		s.serveDial(c, br, m)
	case "accept":
		s.serveAccept(c, br, m)
	default:
		_ = writeJSONLine(c, ctrlMsg{Type: "error", Error: "unknown command"})
		_ = c.Close()
	}
}

func (s *Server) serveControl(c net.Conn, br *bufio.Reader, reg ctrlMsg) {
	if reg.DeviceID == "" {
		_ = writeJSONLine(c, ctrlMsg{Type: "registered", OK: false, Error: "missing deviceId"})
		_ = c.Close()
		return
	}
	ag := &agentConn{
		presence: PeerPresence{
			DeviceID:   reg.DeviceID,
			DeviceName: reg.DeviceName,
			PublicKey:  reg.PublicKey,
			Addrs:      reg.Addrs,
			AccountKey: reg.AccountKey,
			AuthClaim:  reg.AuthClaim,
			Online:     true,
		},
		conn: c,
	}
	proven := registrationProven(reg, time.Now())
	s.mu.Lock()
	if old, ok := s.agents[reg.DeviceID]; ok && old.conn != c {
		// Public keys are public (pairing codes, account_peers lists), so
		// presenting the same key proves nothing. Only a registration that
		// proves possession of the private key for the key the device is
		// already registered under may take over its presence.
		var reason string
		switch {
		case old.presence.PublicKey == "" || reg.PublicKey != old.presence.PublicKey:
			reason = "deviceId already registered with a different public key"
		case !proven:
			reason = "deviceId already online; registration lacks proof of key possession"
		}
		if reason != "" {
			s.mu.Unlock()
			_ = writeJSONLine(c, ctrlMsg{Type: "registered", OK: false, Error: reason})
			_ = c.Close()
			return
		}
		_ = old.conn.Close()
	}
	s.agents[reg.DeviceID] = ag
	s.mu.Unlock()

	defer func() {
		s.mu.Lock()
		if cur, ok := s.agents[reg.DeviceID]; ok && cur == ag {
			delete(s.agents, reg.DeviceID)
		}
		s.mu.Unlock()
		_ = c.Close()
	}()

	if err := ag.send(ctrlMsg{Type: "registered", OK: true}); err != nil {
		return
	}

	for {
		_ = c.SetReadDeadline(time.Now().Add(90 * time.Second))
		line, err := readLine(br, maxControlLine)
		if err != nil {
			return
		}
		var m ctrlMsg
		if err := json.Unmarshal(line, &m); err != nil {
			continue
		}
		switch m.Type {
		case "ping":
			if err := ag.send(ctrlMsg{Type: "pong", OK: true}); err != nil {
				return
			}
		case "list_account":
			// Only the account this connection registered under may be
			// listed; the key in the request is ignored unless it matches.
			var peers []PeerPresence
			if m.AccountKey == "" || m.AccountKey == reg.AccountKey {
				peers = s.listByAccount(reg.AccountKey, reg.DeviceID)
			}
			if err := ag.send(ctrlMsg{Type: "account_peers", OK: true, Peers: peers}); err != nil {
				return
			}
		}
	}
}

func (s *Server) listByAccount(accountKey, excludeDeviceID string) []PeerPresence {
	if accountKey == "" {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []PeerPresence
	for id, ag := range s.agents {
		if id == excludeDeviceID {
			continue
		}
		if ag.presence.AccountKey == accountKey {
			out = append(out, ag.presence)
		}
	}
	return out
}

func (s *Server) serveDial(caller net.Conn, callerBuf *bufio.Reader, req ctrlMsg) {
	s.mu.Lock()
	target, ok := s.agents[req.TargetDeviceID]
	s.mu.Unlock()
	if !ok {
		_ = writeJSONLine(caller, ctrlMsg{Type: "ready", OK: false, Error: "target device offline"})
		_ = caller.Close()
		return
	}

	sid := randHex(16)
	ps := &pendingSession{targetID: req.TargetDeviceID, ch: make(chan net.Conn, 1)}
	s.mu.Lock()
	s.wait[sid] = ps
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		delete(s.wait, sid)
		s.mu.Unlock()
	}()

	if err := target.send(ctrlMsg{
		Type:           "incoming",
		SessionID:      sid,
		FromDeviceID:   req.FromDeviceID,
		FromDeviceName: req.FromDeviceName,
	}); err != nil {
		_ = writeJSONLine(caller, ctrlMsg{Type: "ready", OK: false, Error: "target unreachable"})
		_ = caller.Close()
		return
	}

	select {
	case callee := <-ps.ch:
		if err := writeJSONLine(caller, ctrlMsg{Type: "ready", OK: true, SessionID: sid}); err != nil {
			_ = caller.Close()
			_ = callee.Close()
			return
		}
		if err := writeJSONLine(callee, ctrlMsg{Type: "ready", OK: true, SessionID: sid}); err != nil {
			_ = caller.Close()
			_ = callee.Close()
			return
		}
		s.splice(sid, &bufferedConn{Conn: caller, r: callerBuf}, callee)
	case <-time.After(defaultAcceptTimeout):
		_ = writeJSONLine(caller, ctrlMsg{Type: "ready", OK: false, Error: "target did not accept in time"})
		_ = caller.Close()
	}
}

func (s *Server) serveAccept(callee net.Conn, calleeBuf *bufio.Reader, req ctrlMsg) {
	s.mu.Lock()
	ps, ok := s.wait[req.SessionID]
	if ok && ps.targetID == req.DeviceID {
		delete(s.wait, req.SessionID)
	} else {
		ok = false
	}
	s.mu.Unlock()
	if !ok {
		_ = writeJSONLine(callee, ctrlMsg{Type: "ready", OK: false, Error: "session expired or unknown"})
		_ = callee.Close()
		return
	}
	select {
	case ps.ch <- &bufferedConn{Conn: callee, r: calleeBuf}:
	default:
		_ = callee.Close()
	}
}

func (s *Server) splice(sid string, a, b net.Conn) {
	defer a.Close()
	defer b.Close()
	var wg sync.WaitGroup
	wg.Add(2)
	pipe := func(dir string, dst, src net.Conn) {
		defer wg.Done()
		defer dst.Close()
		buf := make([]byte, 32*1024)
		for {
			n, err := src.Read(buf)
			if n > 0 {
				if s.Tap != nil {
					cp := make([]byte, n)
					copy(cp, buf[:n])
					s.Tap(sid, dir, cp)
				}
				if _, werr := dst.Write(buf[:n]); werr != nil {
					return
				}
			}
			if err != nil {
				return
			}
		}
	}
	go pipe("a->b", b, a)
	go pipe("b->a", a, b)
	wg.Wait()
}

// Client maintains a device's control registration with a relay server and
// dials/accepts relayed streams.
type Client struct {
	RelayAddr string
	Presence  PeerPresence
	OnStream  func(stream net.Conn, fromDeviceID string)
	// PrivateKey, when set, is used to prove possession of Presence.PublicKey
	// on registration so this device can reclaim its presence after a
	// reconnect while a stale control connection is still registered.
	PrivateKey ed25519.PrivateKey

	mu        sync.Mutex
	conn      net.Conn
	connected bool
	listMu    sync.Mutex // list replies have no request ID
	listCh    chan []PeerPresence
	cancel    context.CancelFunc
}

// Start connects to the relay and keeps the control channel alive until Stop.
func (c *Client) Start(ctx context.Context) {
	ctx, cancel := context.WithCancel(ctx)
	c.mu.Lock()
	c.cancel = cancel
	c.mu.Unlock()
	go c.loop(ctx)
}

// Stop disconnects from the relay.
func (c *Client) Stop() {
	c.mu.Lock()
	cancel := c.cancel
	conn := c.conn
	c.connected = false
	c.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	if conn != nil {
		_ = conn.Close()
	}
}

// Connected reports whether the control channel to the relay is currently up.
func (c *Client) Connected() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.connected
}

func (c *Client) loop(ctx context.Context) {
	backoff := 500 * time.Millisecond
	for {
		if ctx.Err() != nil {
			return
		}
		err := c.runOnce(ctx)
		if ctx.Err() != nil {
			return
		}
		if err != nil {
			select {
			case <-ctx.Done():
				return
			case <-time.After(backoff):
				if backoff < 10*time.Second {
					backoff *= 2
				}
			}
		} else {
			backoff = 500 * time.Millisecond
		}
	}
}

func (c *Client) runOnce(ctx context.Context) error {
	dialer := &net.Dialer{Timeout: 8 * time.Second}
	conn, err := dialer.DialContext(ctx, "tcp", normalizeAddr(c.RelayAddr))
	if err != nil {
		return err
	}
	c.mu.Lock()
	c.conn = conn
	c.mu.Unlock()
	defer func() {
		c.mu.Lock()
		c.connected = false
		if c.conn == conn {
			c.conn = nil
		}
		c.mu.Unlock()
		_ = conn.Close()
	}()

	reg := ctrlMsg{
		Type:       "register",
		DeviceID:   c.Presence.DeviceID,
		DeviceName: c.Presence.DeviceName,
		PublicKey:  c.Presence.PublicKey,
		Addrs:      c.Presence.Addrs,
		AccountKey: c.Presence.AccountKey,
		AuthClaim:  c.Presence.AuthClaim,
	}
	signRegistration(&reg, c.PrivateKey, time.Now())
	if err := writeJSONLine(conn, reg); err != nil {
		return err
	}
	br := bufio.NewReaderSize(conn, maxControlLine)
	line, err := readLine(br, maxControlLine)
	if err != nil {
		return err
	}
	var ack ctrlMsg
	if err := json.Unmarshal(line, &ack); err != nil || !ack.OK {
		return fmt.Errorf("relay register failed: %s", ack.Error)
	}

	c.mu.Lock()
	c.connected = true
	c.mu.Unlock()

	pingDone := make(chan struct{})
	defer close(pingDone)
	go func() {
		tk := time.NewTicker(25 * time.Second)
		defer tk.Stop()
		for {
			select {
			case <-ctx.Done():
				_ = conn.Close()
				return
			case <-pingDone:
				return
			case <-tk.C:
				_ = writeJSONLine(conn, ctrlMsg{Type: "ping"})
			}
		}
	}()

	for {
		line, err := readLine(br, maxControlLine)
		if err != nil {
			return err
		}
		var m ctrlMsg
		if err := json.Unmarshal(line, &m); err != nil {
			continue
		}
		switch m.Type {
		case "incoming":
			go c.acceptIncoming(ctx, m.SessionID, m.FromDeviceID)
		case "account_peers":
			c.mu.Lock()
			ch := c.listCh
			c.listCh = nil
			c.mu.Unlock()
			if ch != nil {
				select {
				case ch <- m.Peers:
				default:
				}
			}
		}
	}
}

func (c *Client) acceptIncoming(ctx context.Context, sessionID, fromDeviceID string) {
	dialer := &net.Dialer{Timeout: 8 * time.Second}
	conn, err := dialer.DialContext(ctx, "tcp", normalizeAddr(c.RelayAddr))
	if err != nil {
		return
	}
	if err := writeJSONLine(conn, ctrlMsg{Type: "accept", SessionID: sessionID, DeviceID: c.Presence.DeviceID}); err != nil {
		_ = conn.Close()
		return
	}
	br := bufio.NewReaderSize(conn, maxControlLine)
	line, err := readLine(br, maxControlLine)
	if err != nil {
		_ = conn.Close()
		return
	}
	var ack ctrlMsg
	if err := json.Unmarshal(line, &ack); err != nil || !ack.OK {
		_ = conn.Close()
		return
	}
	if c.OnStream != nil {
		c.OnStream(&bufferedConn{Conn: conn, r: br}, fromDeviceID)
	} else {
		_ = conn.Close()
	}
}

// ListAccountPeers queries the relay for other online devices under the same accountKey.
func (c *Client) ListAccountPeers(ctx context.Context, accountKey string) ([]PeerPresence, error) {
	if accountKey == "" {
		return nil, nil
	}
	c.listMu.Lock()
	defer c.listMu.Unlock()
	c.mu.Lock()
	conn := c.conn
	connected := c.connected
	if !connected || conn == nil {
		c.mu.Unlock()
		return nil, errors.New("relay not connected")
	}
	ch := make(chan []PeerPresence, 1)
	c.listCh = ch
	c.mu.Unlock()

	if err := writeJSONLine(conn, ctrlMsg{Type: "list_account", AccountKey: accountKey}); err != nil {
		return nil, err
	}
	select {
	case peers := <-ch:
		return peers, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-time.After(8 * time.Second):
		return nil, errors.New("relay peer list timed out")
	}
}

// Dial opens a blind-relayed raw stream to targetDeviceID via relayAddr.
func Dial(ctx context.Context, relayAddr, fromDeviceID, fromDeviceName, targetDeviceID string) (net.Conn, error) {
	dialer := &net.Dialer{Timeout: 8 * time.Second}
	conn, err := dialer.DialContext(ctx, "tcp", normalizeAddr(relayAddr))
	if err != nil {
		return nil, err
	}
	stopCancel := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stopCancel()
	if err := writeJSONLine(conn, ctrlMsg{
		Type:           "dial",
		FromDeviceID:   fromDeviceID,
		FromDeviceName: fromDeviceName,
		TargetDeviceID: targetDeviceID,
	}); err != nil {
		_ = conn.Close()
		return nil, err
	}
	br := bufio.NewReaderSize(conn, maxControlLine)
	line, err := readLine(br, maxControlLine)
	if err != nil {
		_ = conn.Close()
		return nil, err
	}
	var ack ctrlMsg
	if err := json.Unmarshal(line, &ack); err != nil || !ack.OK {
		_ = conn.Close()
		if ack.Error != "" {
			return nil, fmt.Errorf("relay dial: %s", ack.Error)
		}
		return nil, errors.New("relay dial rejected")
	}
	return &bufferedConn{Conn: conn, r: br}, nil
}

type bufferedConn struct {
	net.Conn
	r *bufio.Reader
}

func (b *bufferedConn) Read(p []byte) (int, error) { return b.r.Read(p) }

func writeJSONLine(w io.Writer, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	b = append(b, '\n')
	_, err = w.Write(b)
	return err
}

func readLine(br *bufio.Reader, maxLen int) ([]byte, error) {
	var out []byte
	for {
		frag, err := br.ReadSlice('\n')
		if len(out)+len(frag) > maxLen {
			return nil, errors.New("control line too large")
		}
		out = append(out, frag...)
		if err == nil {
			return out, nil
		}
		if errors.Is(err, bufio.ErrBufferFull) {
			continue
		}
		return nil, err
	}
}

func randHex(nBytes int) string {
	b := make([]byte, nBytes)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func normalizeAddr(addr string) string {
	addr = strings.TrimSpace(addr)
	addr = strings.TrimPrefix(addr, "tcp://")
	return addr
}
