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
	"encoding/hex"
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
	T        string `json:"t"`
	V        int    `json:"v,omitempty"`
	Nonce    []byte `json:"nonce,omitempty"`
	IP       string `json:"ip,omitempty"`
	SigKey   []byte `json:"sigKey,omitempty"`
	AuthKey  []byte `json:"authKey,omitempty"`
	Sig      []byte `json:"sig,omitempty"`
	TTL      int    `json:"ttl,omitempty"`
	SID      []byte `json:"sid,omitempty"`
	Proof    []byte `json:"proof,omitempty"`
	Sealed   []byte `json:"sealed,omitempty"`
	Code     string `json:"code,omitempty"`
	Relay    bool   `json:"relay,omitempty"`
	GID      string `json:"gid,omitempty"`
	GroupKey []byte `json:"groupKey,omitempty"`
	Card     []byte `json:"card,omitempty"`
}

// group is an account group (PROTOCOL.md §8): its key and its members'
// cards by rid.
type group struct {
	key     []byte
	members map[string][]byte
}

// relayMsg is a relay message: sid and token are hex.
type relayMsg struct {
	T     string `json:"t"`
	SID   string `json:"sid,omitempty"`
	Token string `json:"token,omitempty"`
	IP    string `json:"ip,omitempty"`
	Code  string `json:"code,omitempty"`
}

type desk struct {
	conn    *websocket.Conn
	authKey []byte
	ip      string
	relay   bool
	wmu     sync.Mutex
}

func (d *desk) send(m any) error {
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
	sessions map[string]*session // relay sessions by sid
	groups   map[string]*group   // account groups by gid
	lists    int                 // group listings answered
	relays   int                 // sessions that became ready
	frames   int                 // binary frames relayed
	maxFrame int
	// Drop, when set, swallows offers instead of passing them on (a desktop
	// that never answers).
	Drop bool
}

var ridRE = regexp.MustCompile(`^[0-9a-f]{64}$`)

// Start runs a fake signaling service on loopback.
func Start() *Server {
	s := &Server{bindings: map[string]string{}, desks: map[string]*desk{}, waiting: map[string]chan msg{}, sessions: map[string]*session{}, groups: map[string]*group{}}
	mux := http.NewServeMux()
	mux.Handle("/v1/desktop", websocket.Server{Handler: s.desktop})
	mux.Handle("/v1/phone", websocket.Server{Handler: s.phone})
	mux.HandleFunc("/v1/relay", s.relayJoin)
	mux.Handle("/v1/group", websocket.Server{Handler: s.groupList})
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
	d := &desk{conn: c, authKey: reg.AuthKey, ip: ip, relay: reg.Relay}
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
			s.leaveGroupsLocked(rid)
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
		if json.Unmarshal([]byte(raw), &m) == nil && m.T == "group" {
			if !ridRE.MatchString(m.GID) || len(m.GroupKey) != 32 || len(m.Card) == 0 || len(m.Card) > 512 {
				sendErr(c, "bad_request")
				return
			}
			_ = d.send(s.joinGroup(rid, m))
			continue
		}
		if json.Unmarshal([]byte(raw), &m) != nil || m.T != "answer" || len(m.SID) != 16 || len(m.Sealed) == 0 || len(m.Sealed) > 8192 {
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
	if json.Unmarshal([]byte(raw), &p) != nil {
		sendErr(c, "bad_request")
		return
	}
	if p.T == "relay" {
		s.relayRequest(c, rid, n, ip, p)
		return
	}
	if p.T != "punch" || len(p.SID) != 16 || len(p.Proof) != 32 || len(p.Sealed) == 0 || len(p.Sealed) > 8192 {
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

// session is one relay session (PROTOCOL.md §7).
type session struct {
	rid     string
	tokens  [2]string // hex; "" once used
	ends    [2]*websocket.Conn
	ready   chan struct{}
	created time.Time
	once    sync.Once
}

func randHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func (s *Server) relayRequest(c *websocket.Conn, rid string, nonce []byte, ip string, p msg) {
	if len(p.Proof) != 32 {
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
	mac.Write(label("relay"))
	mac.Write(nonce)
	if !hmac.Equal(mac.Sum(nil), p.Proof) {
		sendErr(c, "unavailable")
		return
	}
	if !d.relay {
		sendErr(c, "no_relay")
		return
	}
	sid := randHex(16)
	sess := &session{rid: rid, tokens: [2]string{randHex(32), randHex(32)}, ready: make(chan struct{}), created: time.Now()}
	s.mu.Lock()
	n := 0
	for _, x := range s.sessions {
		if x.rid == rid {
			n++
		}
	}
	if n >= 2 {
		s.mu.Unlock()
		sendErr(c, "busy")
		return
	}
	s.sessions[sid] = sess
	drop := s.Drop
	s.mu.Unlock()
	b, _ := json.Marshal(relayMsg{T: "relay", SID: sid, Token: sess.tokens[0]})
	_ = websocket.Message.Send(c, string(b))
	if !drop {
		_ = d.send(relayMsg{T: "relay", SID: sid, Token: sess.tokens[1], IP: ip})
	}
	time.AfterFunc(15*time.Second, func() {
		select {
		case <-sess.ready:
		default:
			s.endSession(sid, "timeout")
		}
	})
}

// relayJoin is GET /v1/relay?rid&sid&token.
func (s *Server) relayJoin(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	sid, token := q.Get("sid"), q.Get("token")
	s.mu.Lock()
	sess := s.sessions[sid]
	side := -1
	if sess != nil && sess.rid == q.Get("rid") {
		for i, t := range sess.tokens {
			if t != "" && t == token {
				side = i
				sess.tokens[i] = ""
			}
		}
	}
	s.mu.Unlock()
	if side < 0 {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	websocket.Server{Handler: func(c *websocket.Conn) { s.relayEnd(sid, sess, side, c) }}.ServeHTTP(w, r)
}

type frame struct {
	data   []byte
	binary bool
}

var frames = websocket.Codec{
	Marshal: func(v interface{}) ([]byte, byte, error) {
		f := v.(frame)
		if f.binary {
			return f.data, websocket.BinaryFrame, nil
		}
		return f.data, websocket.TextFrame, nil
	},
	Unmarshal: func(data []byte, t byte, v interface{}) error {
		*(v.(*frame)) = frame{append([]byte(nil), data...), t == websocket.BinaryFrame}
		return nil
	},
}

func (s *Server) relayEnd(sid string, sess *session, side int, c *websocket.Conn) {
	s.mu.Lock()
	sess.ends[side] = c
	both := sess.ends[0] != nil && sess.ends[1] != nil
	s.mu.Unlock()
	if both {
		// Counted before either end hears of it: a test reads the count as
		// soon as its dial returns.
		s.mu.Lock()
		s.relays++
		s.mu.Unlock()
		for _, e := range sess.ends {
			_ = frames.Send(e, frame{data: []byte(`{"t":"ready"}`)})
		}
		close(sess.ready)
	}
	select {
	case <-sess.ready:
	case <-time.After(16 * time.Second):
		return
	}
	other := sess.ends[1-side]
	for {
		var f frame
		if err := frames.Receive(c, &f); err != nil {
			s.endSession(sid, "peer_closed")
			return
		}
		if !f.binary {
			if string(f.data) == "ping" {
				_ = frames.Send(c, frame{data: []byte("pong")})
				continue
			}
			s.endSession(sid, "bad_request")
			return
		}
		s.mu.Lock()
		s.frames++
		s.maxFrame = max(s.maxFrame, len(f.data))
		s.mu.Unlock()
		if len(f.data) > 64<<10 {
			s.endSession(sid, "too_large")
			return
		}
		if frames.Send(other, f) != nil {
			s.endSession(sid, "peer_closed")
			return
		}
	}
}

// endSession closes both ends of a relay session with code.
func (s *Server) endSession(sid, code string) {
	s.mu.Lock()
	sess := s.sessions[sid]
	delete(s.sessions, sid)
	s.mu.Unlock()
	if sess == nil {
		return
	}
	sess.once.Do(func() {
		b, _ := json.Marshal(relayMsg{T: "error", Code: code})
		for _, e := range sess.ends {
			if e != nil {
				_ = frames.Send(e, frame{data: b})
				e.Close()
			}
		}
	})
}

// EndRelays closes every relay session with code, as the service does
// when one hits a limit ("rate_limited", "quota", "idle", …).
func (s *Server) EndRelays(code string) {
	s.mu.Lock()
	var sids []string
	for sid := range s.sessions {
		sids = append(sids, sid)
	}
	s.mu.Unlock()
	for _, sid := range sids {
		s.endSession(sid, code)
	}
}

// RelayCounts reports relay sessions that became ready, binary frames
// relayed and the largest one.
func (s *Server) RelayCounts() (sessions, frames, maxFrame int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.relays, s.frames, s.maxFrame
}

// NoRelay makes the desktop registered under rid look like one that did
// not ask for relay sessions.
func (s *Server) NoRelay(rid string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if d := s.desks[rid]; d != nil {
		d.relay = false
	}
}

type groupedMsg struct {
	T    string `json:"t"`
	OK   bool   `json:"ok"`
	Code string `json:"code,omitempty"`
}

// joinGroup lists desktop rid in group m.GID, or says why not.
func (s *Server) joinGroup(rid string, m msg) groupedMsg {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.leaveGroupsLocked(rid) // a new group message moves the desktop
	g := s.groups[m.GID]
	if g == nil {
		g = &group{key: m.GroupKey, members: map[string][]byte{}}
		s.groups[m.GID] = g
	}
	if !hmac.Equal(g.key, m.GroupKey) {
		return groupedMsg{T: "grouped", Code: "conflict"}
	}
	if len(g.members) >= 16 {
		return groupedMsg{T: "grouped", Code: "full"}
	}
	g.members[rid] = m.Card
	return groupedMsg{T: "grouped", OK: true}
}

func (s *Server) leaveGroupsLocked(rid string) {
	for gid, g := range s.groups {
		delete(g.members, rid)
		if len(g.members) == 0 {
			delete(s.groups, gid)
		}
	}
}

type memberMsg struct {
	RID  string `json:"rid"`
	Card []byte `json:"card"`
}

// groupList is GET /v1/group?gid=: hello, list with its proof, members.
func (s *Server) groupList(c *websocket.Conn) {
	defer c.Close()
	gid := c.Request().URL.Query().Get("gid")
	if !ridRE.MatchString(gid) {
		sendErr(c, "bad_request")
		return
	}
	n := nonce()
	b, _ := json.Marshal(msg{T: "hello", V: 1, Nonce: n, IP: hostIP(c.Request())})
	if websocket.Message.Send(c, string(b)) != nil {
		return
	}
	raw, err := recv(c, 10*time.Second)
	if err != nil {
		return
	}
	var p msg
	if json.Unmarshal([]byte(raw), &p) != nil || p.T != "list" || len(p.Proof) != 32 {
		sendErr(c, "bad_request")
		return
	}
	s.mu.Lock()
	g := s.groups[gid]
	var members []memberMsg
	ok := false
	if g != nil {
		mac := hmac.New(sha256.New, g.key)
		mac.Write(label("list"))
		mac.Write(n)
		ok = hmac.Equal(mac.Sum(nil), p.Proof) && len(g.members) > 0
		for rid, card := range g.members {
			members = append(members, memberMsg{rid, card})
		}
	}
	if ok {
		s.lists++
	}
	s.mu.Unlock()
	if !ok {
		sendErr(c, "unavailable")
		return
	}
	b, _ = json.Marshal(struct {
		T       string      `json:"t"`
		Members []memberMsg `json:"members"`
	}{"members", members})
	_ = websocket.Message.Send(c, string(b))
}

// GroupMembers reports the rids listed in group gid.
func (s *Server) GroupMembers(gid string) []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []string
	if g := s.groups[gid]; g != nil {
		for rid := range g.members {
			out = append(out, rid)
		}
	}
	return out
}

// PutMember lists rid in group gid with card, as a lying service would
// (tests of forged cards). The group must exist.
func (s *Server) PutMember(gid, rid string, card []byte) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if g := s.groups[gid]; g != nil {
		g.members[rid] = card
	}
}
