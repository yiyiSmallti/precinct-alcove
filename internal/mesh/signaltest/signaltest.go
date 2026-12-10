// Package signaltest is a stand-in for the alcove-signal/1 service
// (services/signal) and for a STUN server, for tests of the hole punching
// clients. It checks what the real service checks (the register signature,
// the punch proof, sizes) with its own code, so a client that agrees with
// it agrees with the protocol, not with itself.
package signaltest

import (
	"crypto/ed25519"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"sync"
	"time"

	"golang.org/x/net/websocket"
)

func label(name string) []byte { return append([]byte("alcove-signal/1 "+name), 0) }

type msg struct {
	T       string `json:"t"`
	V       int    `json:"v,omitempty"`
	Nonce   []byte `json:"nonce,omitempty"`
	IP      string `json:"ip,omitempty"`
	SigKey  []byte `json:"sigKey,omitempty"`
	AuthKey []byte `json:"authKey,omitempty"`
	Sig     []byte `json:"sig,omitempty"`
	TTL     int    `json:"ttl,omitempty"`
	SID     []byte `json:"sid,omitempty"`
	Proof   []byte `json:"proof,omitempty"`
	Sealed  []byte `json:"sealed,omitempty"`
	Code    string `json:"code,omitempty"`
}

type desk struct {
	conn    *websocket.Conn
	authKey []byte
	ip      string
	wmu     sync.Mutex
}

func (d *desk) send(m msg) error {
	b, _ := json.Marshal(m)
	d.wmu.Lock()
	defer d.wmu.Unlock()
	return websocket.Message.Send(d.conn, string(b))
}

// Server is a running fake signaling service.
type Server struct {
	// URL is its ws:// address, the value of the signal URL setting.
	URL string

	srv *httptest.Server
	mu  sync.Mutex
	// bindings are rid → signing key, first come first served.
	bindings map[string]string
	desks    map[string]*desk
	waiting  map[string]chan msg // sid → the phone waiting for its answer
	offers   int
	answers  int
	// Drop, when set, swallows offers instead of passing them on (a desktop
	// that never answers).
	Drop bool
}

var ridRE = regexp.MustCompile(`^[0-9a-f]{64}$`)

// Start runs a fake signaling service on loopback.
func Start() *Server {
	s := &Server{bindings: map[string]string{}, desks: map[string]*desk{}, waiting: map[string]chan msg{}}
	mux := http.NewServeMux()
	mux.Handle("/v1/desktop", websocket.Server{Handler: s.desktop})
	mux.Handle("/v1/phone", websocket.Server{Handler: s.phone})
	s.srv = httptest.NewServer(mux)
	s.URL = "ws://" + strings.TrimPrefix(s.srv.URL, "http://")
	return s
}

// Close stops the service and drops every connection.
func (s *Server) Close() {
	s.srv.CloseClientConnections()
	s.srv.Close()
}

// Registered reports whether a desktop is registered under rid now.
func (s *Server) Registered(rid string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.desks[rid] != nil
}

// Counts reports how many offers were passed to desktops and answers
// passed back.
func (s *Server) Counts() (offers, answers int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.offers, s.answers
}

// Kick closes every registered desktop's connection.
func (s *Server) Kick() {
	s.mu.Lock()
	ds := s.desks
	s.desks = map[string]*desk{}
	s.mu.Unlock()
	for _, d := range ds {
		d.conn.Close()
	}
}

func recv(c *websocket.Conn, d time.Duration) (string, error) {
	_ = c.SetReadDeadline(time.Now().Add(d))
	var s string
	err := websocket.Message.Receive(c, &s)
	return s, err
}

func sendErr(c *websocket.Conn, code string) {
	b, _ := json.Marshal(msg{T: "error", Code: code})
	_ = websocket.Message.Send(c, string(b))
	c.Close()
}

func hostIP(r *http.Request) string {
	h, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return h
}

func nonce() []byte {
	n := make([]byte, 32)
	_, _ = rand.Read(n)
	return n
}

func (s *Server) desktop(c *websocket.Conn) {
	defer c.Close()
	rid := c.Request().URL.Query().Get("rid")
	if !ridRE.MatchString(rid) {
		sendErr(c, "bad_request")
		return
	}
	n := nonce()
	ip := hostIP(c.Request())
	b, _ := json.Marshal(msg{T: "hello", V: 1, Nonce: n, IP: ip})
	if websocket.Message.Send(c, string(b)) != nil {
		return
	}
	raw, err := recv(c, 10*time.Second)
	if err != nil {
		return
	}
	var reg msg
	if json.Unmarshal([]byte(raw), &reg) != nil || reg.T != "register" || len(reg.SigKey) != 32 || len(reg.AuthKey) != 32 || len(reg.Sig) != 64 {
		sendErr(c, "bad_request")
		return
	}
	in := append(append(append(label("register"), n...), rid...), reg.AuthKey...)
	if !ed25519.Verify(ed25519.PublicKey(reg.SigKey), in, reg.Sig) {
		sendErr(c, "bad_signature")
		return
	}
	d := &desk{conn: c, authKey: reg.AuthKey, ip: ip}
	s.mu.Lock()
	if k, ok := s.bindings[rid]; ok && k != string(reg.SigKey) {
		s.mu.Unlock()
		sendErr(c, "conflict")
		return
	}
	s.bindings[rid] = string(reg.SigKey)
	old := s.desks[rid]
	s.desks[rid] = d
	s.mu.Unlock()
	if old != nil {
		old.conn.Close()
	}
	if d.send(msg{T: "registered", TTL: 86400}) != nil {
		return
	}
	defer func() {
		s.mu.Lock()
		if s.desks[rid] == d {
			delete(s.desks, rid)
		}
		s.mu.Unlock()
	}()
	for {
		raw, err := recv(c, 3*time.Minute)
		if err != nil {
			return
		}
		if raw == "ping" {
			d.wmu.Lock()
			_ = websocket.Message.Send(c, "pong")
			d.wmu.Unlock()
			continue
		}
		var m msg
		if json.Unmarshal([]byte(raw), &m) != nil || m.T != "answer" || len(m.SID) != 16 || len(m.Sealed) == 0 || len(m.Sealed) > 1024 {
			continue
		}
		s.mu.Lock()
		ch := s.waiting[string(m.SID)]
		delete(s.waiting, string(m.SID))
		if ch != nil {
			s.answers++
		}
		s.mu.Unlock()
		if ch != nil {
			ch <- msg{T: "answer", SID: m.SID, Sealed: m.Sealed, IP: ip}
		}
	}
}

func (s *Server) phone(c *websocket.Conn) {
	defer c.Close()
	rid := c.Request().URL.Query().Get("rid")
	if !ridRE.MatchString(rid) {
		sendErr(c, "bad_request")
		return
	}
	n := nonce()
	ip := hostIP(c.Request())
	b, _ := json.Marshal(msg{T: "hello", V: 1, Nonce: n, IP: ip})
	if websocket.Message.Send(c, string(b)) != nil {
		return
	}
	raw, err := recv(c, 15*time.Second)
	if err != nil {
		return
	}
	var p msg
	if json.Unmarshal([]byte(raw), &p) != nil || p.T != "punch" || len(p.SID) != 16 || len(p.Proof) != 32 || len(p.Sealed) == 0 || len(p.Sealed) > 1024 {
		sendErr(c, "bad_request")
		return
	}
	s.mu.Lock()
	d := s.desks[rid]
	s.mu.Unlock()
	if d == nil {
		sendErr(c, "unavailable")
		return
	}
	mac := hmac.New(sha256.New, d.authKey)
	mac.Write(label("punch"))
	mac.Write(n)
	mac.Write(p.SID)
	if !hmac.Equal(mac.Sum(nil), p.Proof) {
		sendErr(c, "unavailable")
		return
	}
	ch := make(chan msg, 1)
	s.mu.Lock()
	s.waiting[string(p.SID)] = ch
	drop := s.Drop
	if !drop {
		s.offers++
	}
	s.mu.Unlock()
	if !drop {
		_ = d.send(msg{T: "offer", SID: p.SID, Sealed: p.Sealed, IP: ip})
	}
	select {
	case a := <-ch:
		b, _ := json.Marshal(a)
		_ = websocket.Message.Send(c, string(b))
	case <-time.After(15 * time.Second):
		s.mu.Lock()
		delete(s.waiting, string(p.SID))
		s.mu.Unlock()
		sendErr(c, "timeout")
	}
}

// Offer sends an offer straight to the desktop registered under rid, as
// the service would on a phone's behalf (tests of what the desktop does
// with forged or replayed offers). It reports whether one was registered.
func (s *Server) Offer(rid string, sid, sealed []byte) bool {
	s.mu.Lock()
	d := s.desks[rid]
	s.mu.Unlock()
	if d == nil {
		return false
	}
	return d.send(msg{T: "offer", SID: sid, Sealed: sealed, IP: "127.0.0.1"}) == nil
}

// STUN is a fake STUN server on loopback that answers every Binding
// request with the address it came from.
type STUN struct {
	Addr string
	conn *net.UDPConn
}

// StartSTUN runs a fake STUN server on 127.0.0.1.
func StartSTUN() (*STUN, error) {
	c, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		return nil, err
	}
	s := &STUN{Addr: c.LocalAddr().String(), conn: c}
	go func() {
		buf := make([]byte, 1500)
		for {
			n, from, err := c.ReadFromUDP(buf)
			if err != nil {
				return
			}
			if n < 20 || binary.BigEndian.Uint16(buf[0:]) != 0x0001 || binary.BigEndian.Uint32(buf[4:]) != 0x2112A442 {
				continue
			}
			var txid [12]byte
			copy(txid[:], buf[8:20])
			_, _ = c.WriteToUDP(bindingSuccess(txid, from), from)
		}
	}()
	return s, nil
}

func (s *STUN) Close() { s.conn.Close() }

func bindingSuccess(txid [12]byte, from *net.UDPAddr) []byte {
	ip := from.IP.To4()
	family := byte(1)
	if ip == nil {
		ip = from.IP.To16()
		family = 2
	}
	key := make([]byte, 16)
	binary.BigEndian.PutUint32(key, 0x2112A442)
	copy(key[4:], txid[:])
	val := make([]byte, 4+len(ip))
	val[1] = family
	binary.BigEndian.PutUint16(val[2:], uint16(from.Port)^0x2112)
	for i := range ip {
		val[4+i] = ip[i] ^ key[i]
	}
	b := make([]byte, 20)
	binary.BigEndian.PutUint16(b[0:], 0x0101)
	binary.BigEndian.PutUint16(b[2:], uint16(4+len(val)))
	binary.BigEndian.PutUint32(b[4:], 0x2112A442)
	copy(b[8:], txid[:])
	attr := []byte{0x00, 0x20, 0, 0}
	binary.BigEndian.PutUint16(attr[2:], uint16(len(val)))
	return append(append(b, attr...), val...)
}
