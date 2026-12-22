package mesh

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"math/big"
	"net"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/net/websocket"
)

// Talking to the signaling service: the desktop's resident registration
// and its answers to offers, and the dialer's one-shot punch request
// (services/signal/PROTOCOL.md §4–5).

const (
	signalPingEvery   = 25 * time.Second
	signalReadTimeout = 2*signalPingEvery + 10*time.Second
	signalBackoffMin  = 500 * time.Millisecond
	signalBackoffMax  = 15 * time.Second
	punchSIDMemory    = 10 * time.Minute
)

// PunchConsentText is what the switch explains before it is turned on:
// what the signaling service gets to see (PROTOCOL.md §9).
const PunchConsentText = `打开后，这台电脑会一直连着 Cloudflare 上的 Alcove 服务（默认 signal.precinct.cloud），并在需要时向 Cloudflare 的公共 STUN 服务（stun.cloudflare.com）查询自己的公网地址。其他电脑或手机从外网连接时，先通过它交换一次地址、打洞直连，内容不经过它；打洞打不通（比如两边都在对称 NAT 后面、都用手机流量），内容会经 Alcove 服务转发：转发的是端到端加密后的数据，服务和 Cloudflare 都解不开。

它能看到：
· 连接双方的公网 IP，以及在线、连接的时间；
· 一个由这台电脑公钥算出的固定标识（不是设备 ID，也推不出公钥），以及哪部设备在什么时候想连它、成没成功；
· 经它转发时：转发了多少字节、什么时候开始和结束。

它看不到：设备名、账号、局域网地址（交换的地址是加密的），以及你们之间传的任何内容。服务不保存日志，只记住「标识 → 登记用的公钥」，30 天不用就删除。Cloudflare 作为平台还能看到什么，以它的隐私政策为准。

转发只适合终端这类小流量：传得太快、一次传了 256 MB 或者连了 12 小时，服务会断开，重新连接即可。随时可以关掉；关掉后这台电脑就断开 Alcove 服务。`

// Punch failure kinds, told apart for the user (docs/mesh-nat-traversal.md §8.3).
const (
	PunchUnreachable = "unreachable" // the signaling service could not be reached
	PunchOffline     = "offline"     // the desktop is not registered there
	PunchSymmetric   = "symmetric"   // a symmetric NAT on either side
	PunchBlocked     = "blocked"     // UDP does not get out of this network
	PunchNoAnswer    = "noanswer"    // the other side's network never answered
)

// PunchError is why a punch did not produce a connection.
type PunchError struct {
	Kind string
	Err  error
}

func (e *PunchError) Error() string {
	switch e.Kind {
	case PunchUnreachable:
		return "打洞协调服务暂时连不上，只能试局域网和你填的地址"
	case PunchOffline:
		return "对方现在不在线，或者没有打开「通过 Alcove 服务从外网连接」"
	case PunchSymmetric:
		return "你们俩的网络不允许直接互连（对称 NAT）"
	case PunchBlocked:
		return "你这边的网络拦了直连需要的 UDP 流量"
	default:
		return "对方的网络没有回应"
	}
}

func (e *PunchError) Unwrap() error { return e.Err }

// classifyPunchFailure names why QUIC never got through, from the NAT
// kinds the two STUN probes found.
func classifyPunchFailure(local, remote string, err error) *PunchError {
	switch {
	case local == natBlocked:
		return &PunchError{Kind: PunchBlocked, Err: err}
	case local == natSymmetric || remote == natSymmetric:
		return &PunchError{Kind: PunchSymmetric, Err: err}
	default:
		return &PunchError{Kind: PunchNoAnswer, Err: err}
	}
}

// PunchStatus is the desktop's registration with the signaling service,
// for 设置 › 设备.
type PunchStatus struct {
	Enabled bool
	URL     string
	// State is "off", "connecting", "registered" or "failing".
	State  string
	Detail string // why it is failing, in the user's words
	Port   int    // the punch socket's UDP port, while on
	// Network notes a proxy's TUN mode in the way, and whether punching
	// gets around it, in the user's words ("" when there is none).
	Network string
	// Group says whether this desktop is listed in its account's group,
	// in the user's words ("" when there is nothing to say).
	Group string
}

// wsConn is a signaling WebSocket: JSON text frames, one writer at a time.
type wsConn struct {
	ws  *websocket.Conn
	ice sync.Map // SID -> *iceExchange, scoped to this registration
	mu  sync.Mutex
}

func dialSignal(ctx context.Context, endpoint string) (*wsConn, error) {
	u, err := url.Parse(endpoint)
	if err != nil {
		return nil, err
	}
	origin := "https://" + u.Host
	if u.Scheme == "ws" {
		origin = "http://" + u.Host
	}
	cfg, err := websocket.NewConfig(endpoint, origin)
	if err != nil {
		return nil, err
	}
	cfg.Dialer = &net.Dialer{Timeout: 10 * time.Second}
	dctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	ws, err := cfg.DialContext(dctx)
	if err != nil {
		return nil, err
	}
	ws.MaxPayloadBytes = 64 << 10
	c := &wsConn{ws: ws}
	context.AfterFunc(ctx, c.close)
	return c, nil
}

func (c *wsConn) close() { _ = c.ws.Close() }

func (c *wsConn) sendText(s string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	_ = c.ws.SetWriteDeadline(time.Now().Add(10 * time.Second))
	return websocket.Message.Send(c.ws, s)
}

func (c *wsConn) send(m sigMsg) error {
	b, err := json.Marshal(m)
	if err != nil {
		return err
	}
	return c.sendText(string(b))
}

// recv reads the next JSON message, skipping "pong" and anything else that
// is not one.
func (c *wsConn) recv(timeout time.Duration) (sigMsg, error) {
	for {
		_ = c.ws.SetReadDeadline(time.Now().Add(timeout))
		var s string
		if err := websocket.Message.Receive(c.ws, &s); err != nil {
			return sigMsg{}, err
		}
		var head struct {
			T   string `json:"t"`
			SID string `json:"sid"`
		}
		if json.Unmarshal([]byte(s), &head) != nil || head.T == "" {
			continue
		}
		if head.T == "relay" {
			var m sigMsg
			if json.Unmarshal([]byte(s), &m) != nil {
				continue
			}
			m.RelaySID = head.SID
			return m, nil
		}
		var m sigMsg
		if json.Unmarshal([]byte(s), &m) == nil {
			return m, nil
		}
	}
}

// signalCodeError is an error message from the service.
type signalCodeError struct{ code string }

func (e *signalCodeError) Error() string { return "signal: " + e.code }

// describeSignalError words a registration failure for 设置 › 设备.
func describeSignalError(err error) string {
	var ce *signalCodeError
	if errors.As(err, &ce) {
		switch ce.code {
		case "conflict":
			return "协调服务上这台电脑的标识被另一把密钥占着（30 天不用会释放），暂时没法登记"
		case "rate_limited":
			return "登记太频繁，稍后自动重试"
		case "expired", "replaced", "stale":
			return "连接被协调服务关闭，正在重连"
		case "bad_signature", "bad_request":
			return "协调服务不接受登记（" + ce.code + "），可能是服务地址填错了"
		}
		return "协调服务返回错误：" + ce.code
	}
	return "协调服务暂时连不上，正在重试"
}

// jitter multiplies d by a random factor in [0.5, 1.5) (PROTOCOL.md §4.6).
func jitter(d time.Duration) time.Duration {
	n, _ := rand.Int(rand.Reader, big.NewInt(1000))
	return time.Duration(float64(d) * (0.5 + float64(n.Int64())/1000))
}

// runSignal keeps the desktop registered at the signaling service until
// ctx ends, reconnecting with jittered exponential backoff.
func (m *Manager) runSignal(ctx context.Context, run *punchRun) {
	defer close(run.done)
	keys := deriveDesktopSignalKeys(m.PrivateKey)
	backoff := signalBackoffMin
	for {
		started := time.Now()
		err := m.signalOnce(ctx, run, keys)
		if ctx.Err() != nil {
			return
		}
		m.setPunchState(run, "failing", describeSignalError(err))
		if time.Since(started) > time.Minute {
			backoff = signalBackoffMin
		}
		wait := jitter(backoff)
		backoff = min(backoff*2, signalBackoffMax)
		select {
		case <-time.After(wait):
		case <-ctx.Done():
			return
		}
		m.setPunchState(run, "connecting", "")
	}
}

// signalOnce is one registered connection: hello, register, then offers
// until the connection ends.
func (m *Manager) signalOnce(ctx context.Context, run *punchRun, keys signalKeys) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	ws, err := dialSignal(ctx, signalEndpoint(run.url, "desktop", keys.rid))
	if err != nil {
		return err
	}
	defer ws.close()
	hello, err := ws.recv(10 * time.Second)
	if err != nil {
		return err
	}
	if hello.T != "hello" || len(hello.Nonce) != 32 {
		return &signalCodeError{code: "bad_hello"}
	}
	if err := ws.send(sigMsg{
		T:       "register",
		SigKey:  keys.sign.Public().(ed25519.PublicKey),
		AuthKey: keys.authKey,
		Sig:     keys.registerSig(hello.Nonce),
		Relay:   true, Trickle: true,
	}); err != nil {
		return err
	}
	reg, err := ws.recv(10 * time.Second)
	if err != nil {
		return err
	}
	if reg.T == "error" {
		return &signalCodeError{code: reg.Code}
	}
	if reg.T != "registered" {
		return &signalCodeError{code: "unexpected_" + reg.T}
	}
	m.setPunchState(run, "registered", "")
	// The account group is joined anew on every registration (§8.3).
	m.sendGroup(ws, keys)
	go func() {
		t := time.NewTicker(signalPingEvery)
		defer t.Stop()
		for {
			select {
			case <-t.C:
				if ws.sendText("ping") != nil {
					ws.close()
					return
				}
			case <-ctx.Done():
				return
			}
		}
	}()
	for {
		msg, err := ws.recv(signalReadTimeout)
		if err != nil {
			return err
		}
		switch msg.T {
		case "ice":
			if len(msg.SID) == signalSIDSize && len(msg.Sealed) <= 2048 {
				if raw, ok := ws.ice.Load(string(msg.SID)); ok {
					select {
					case raw.(*iceExchange).incoming <- msg.Sealed:
					default:
					}
				}
			}
		case "offer":
			go m.answerOffer(ctx, ws, keys, run, msg)
		case "relay":
			go m.acceptRelay(ctx, run, keys, msg)
		case "grouped":
			m.groupReply(msg)
		case "error":
			return &signalCodeError{code: msg.Code}
		}
	}
}

// punchAdmit reserves one of punchMaxActive slots for an offer whose sid
// was not seen lately; the caller calls the returned release when done.
func (m *Manager) punchAdmit(sid []byte) (release func(), ok bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := time.Now()
	if m.punch.seen == nil {
		m.punch.seen = map[string]time.Time{}
	}
	for k, t := range m.punch.seen {
		if now.Sub(t) > punchSIDMemory {
			delete(m.punch.seen, k)
		}
	}
	if _, dup := m.punch.seen[string(sid)]; dup || m.punch.active >= punchMaxActive || len(m.punch.seen) >= 4096 {
		return nil, false
	}
	m.punch.active++
	return func() {
		m.mu.Lock()
		m.punch.active--
		m.mu.Unlock()
	}, true
}

func (m *Manager) markSIDSeen(sid []byte) {
	m.mu.Lock()
	m.punch.seen[string(sid)] = time.Now()
	m.mu.Unlock()
}

// Stop sending probes to a confirmed QUIC peer instead of retaining one
// of the four answer slots for the full five seconds on quick reconnects.
func (m *Manager) trackAnswer(ctx context.Context, t *punchTargets) (context.Context, func()) {
	ctx, cancel := context.WithCancel(ctx)
	m.mu.Lock()
	if m.punch.answering == nil {
		m.punch.answering = make(map[*punchTargets]context.CancelFunc)
	}
	m.punch.answering[t] = cancel
	m.mu.Unlock()
	return ctx, func() {
		cancel()
		m.mu.Lock()
		delete(m.punch.answering, t)
		m.mu.Unlock()
	}
}

func (m *Manager) finishPunchTo(remote netip.AddrPort) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for targets, cancel := range m.punch.answering {
		for _, addr := range targets.list() {
			if addr == remote {
				cancel()
				break
			}
		}
	}
}

// answerOffer handles one punch request: if it opens (sealed by someone who
// knows this desktop's public key, fresh, not replayed) the desktop answers
// with its own candidates and probes the dialer's; otherwise it does
// nothing at all (INV-R5).
func (m *Manager) answerOffer(ctx context.Context, ws *wsConn, keys signalKeys, run *punchRun, offer sigMsg) {
	release, ok := m.punchAdmit(offer.SID)
	if !ok {
		return
	}
	defer release()
	remote, targets, err := keys.open(sealOffer, offer.SID, offer.Sealed, time.Now())
	if err != nil {
		return
	}
	m.markSIDSeen(offer.SID)
	if !m.AllowControl() {
		return
	}
	if remote.SDP != "" {
		var ice *iceExchange
		if offer.Trickle {
			ice = newICEExchange()
		}
		answerSDP, err := m.webRTCAnswer(ctx, remote.SDP, offer.IP, ice)
		if err != nil {
			log.Print("mesh webrtc: failed to answer offer")
			return
		}
		sealed, err := keys.seal(sealAnswer, offer.SID, candidateList{
			V: signalVersion, TS: time.Now().Unix(), Addrs: []string{}, SDP: answerSDP,
		}, nil)
		if err != nil {
			log.Printf("mesh webrtc: failed to seal answer: %v", err)
			return
		}
		if ice != nil {
			ws.ice.Store(string(offer.SID), ice)
			defer ws.ice.Delete(string(offer.SID))
		}
		if err := ws.send(sigMsg{T: "answer", SID: offer.SID, Sealed: sealed}); err != nil {
			log.Print("mesh webrtc: failed to send answer")
			if ice != nil {
				_ = ice.pc.Close()
			}
			return
		}
		if ice != nil {
			ice.exchange(ctx, ws, keys, offer.SID)
		}
		return
	}
	mapped, nat := run.sock.natProbe(ctx, m.stunServer(), m.privateSTUN())
	addrs := run.sock.candidates(mapped)
	if ext := m.portmap.externalAddr(); ext.IsValid() {
		s := ext.String()
		has := false
		for _, a := range addrs {
			if a == s {
				has = true
				break
			}
		}
		if !has && len(addrs) < signalMaxAddrs {
			addrs = append([]string{s}, addrs...)
		}
	}
	log.Printf("mesh punch: answering a punch request: NAT %s, peer NAT %s, STUN %s, %d addresses", natOrUnknown(nat), natOrUnknown(remote.NAT), map[bool]string{true: "answered", false: "no answer"}[mapped.IsValid()], len(addrs))
	sealed, err := keys.seal(sealAnswer, offer.SID, candidateList{
		V: signalVersion, TS: time.Now().Unix(), Addrs: addrs, NAT: nat,
	}, nil)
	if err != nil {
		return
	}
	t := newPunchTargets(targets)
	ctx, stopAnswer := m.trackAnswer(ctx, t)
	defer stopAnswer()
	stop := run.sock.watchProbes(offer.SID, t)
	defer stop()
	// Open this side's NAT pinhole before the answer reaches the dialer,
	// so its first QUIC Initial is not dropped by a restricted-cone NAT.
	run.sock.sendProbeOnce(offer.SID, t)
	if err := ws.send(sigMsg{T: "answer", SID: offer.SID, Sealed: sealed}); err != nil {
		return
	}
	if remote.NAT == natSymmetric || remote.NAT == natUnknown {
		sprayCtx, sprayCancel := context.WithCancel(ctx)
		defer sprayCancel()
		go run.sock.spraySymmetric(sprayCtx, offer.SID, targets)
	}
	run.sock.sendProbes(ctx, offer.SID, t)
}

// punchDial asks the signaling service at signalURL to reach the desktop
// whose identity key is pub, punches, and returns the QUIC stream to run
// the handshake on. onAnswer runs when the desktop's addresses are in and
// the probing starts. Errors are *PunchError.
func (m *Manager) punchDial(ctx context.Context, signalURL string, pub ed25519.PublicKey, onAnswer func()) (net.Conn, error) {
	ctx, cancel := context.WithTimeout(ctx, punchDialTimeout)
	defer cancel()
	keys := deriveSignalKeys(pub)

	sock, own, err := m.dialSocket()
	if err != nil {
		return nil, &PunchError{Kind: PunchBlocked, Err: err}
	}
	fail := func(err error) (net.Conn, error) {
		if own {
			sock.close()
		}
		return nil, err
	}

	type natResult struct {
		mapped netip.AddrPort
		kind   string
	}
	natCh := make(chan natResult, 1)
	go func() {
		mp, k := sock.natProbe(ctx, m.stunServer(), m.privateSTUN())
		natCh <- natResult{mp, k}
	}()

	ws, err := dialSignal(ctx, signalEndpoint(signalURL, "phone", keys.rid))
	if err != nil {
		return fail(&PunchError{Kind: PunchUnreachable, Err: err})
	}
	defer ws.close()
	hello, err := ws.recv(8 * time.Second)
	if err != nil || hello.T != "hello" || len(hello.Nonce) != 32 {
		return fail(&PunchError{Kind: PunchUnreachable, Err: err})
	}
	local := <-natCh
	sid := make([]byte, signalSIDSize)
	_, _ = rand.Read(sid)
	sealed, err := keys.seal(sealOffer, sid, candidateList{
		V: signalVersion, TS: time.Now().Unix(), Addrs: sock.candidates(local.mapped), NAT: local.kind,
	}, nil)
	if err != nil {
		return fail(&PunchError{Kind: PunchUnreachable, Err: err})
	}
	if err := ws.send(sigMsg{T: "punch", SID: sid, Proof: keys.punchProof(hello.Nonce, sid), Sealed: sealed}); err != nil {
		return fail(&PunchError{Kind: PunchUnreachable, Err: err})
	}
	reply, err := ws.recv(signalPhoneTimeout)
	if err != nil {
		if ctx.Err() != nil {
			return fail(&PunchError{Kind: PunchOffline, Err: ctx.Err()})
		}
		return fail(&PunchError{Kind: PunchUnreachable, Err: err})
	}
	ws.close()
	switch reply.T {
	case "answer":
	case "error":
		switch reply.Code {
		case "unavailable", "timeout":
			return fail(&PunchError{Kind: PunchOffline, Err: &signalCodeError{code: reply.Code}})
		}
		return fail(&PunchError{Kind: PunchUnreachable, Err: &signalCodeError{code: reply.Code}})
	default:
		return fail(&PunchError{Kind: PunchUnreachable, Err: fmt.Errorf("unexpected %q", reply.T)})
	}
	if string(reply.SID) != string(sid) {
		return fail(&PunchError{Kind: PunchUnreachable, Err: errors.New("answer for another sid")})
	}
	remote, targets, err := keys.open(sealAnswer, sid, reply.Sealed, time.Now())
	if err != nil {
		// Only someone who knows the desktop's public key can seal an
		// answer: this one is forged, or the clocks are far apart.
		return fail(&PunchError{Kind: PunchNoAnswer, Err: err})
	}
	onAnswer()

	t := newPunchTargets(targets)
	stop := sock.watchProbes(sid, t)
	defer stop()
	pctx, pcancel := context.WithCancel(ctx)
	defer pcancel()
	go sock.sendProbes(pctx, sid, t)
	c, err := sock.dialQUIC(ctx, t)
	if err != nil {
		log.Printf("mesh punch: no way through to %d addresses (NAT here %s, there %s): %v", len(t.list()), natOrUnknown(local.kind), natOrUnknown(remote.NAT), err)
		return fail(classifyPunchFailure(local.kind, remote.NAT, err))
	}
	if own {
		c.onClose = sock.close
	}
	return c, nil
}

// dialSocket returns the desktop's running punch socket to dial from, or a
// new one of its own (own is then true and the caller closes it).
func (m *Manager) dialSocket() (*punchSocket, bool, error) {
	m.mu.Lock()
	run := m.punch.running
	m.mu.Unlock()
	if run != nil {
		return run.sock, false, nil
	}
	s, err := openPunchSocket(":0", false)
	return s, true, err
}

// punchState is the manager's opt-in hole punching (m.mu guards it, except
// sync, which serializes starts and stops).
type punchState struct {
	sync       sync.Mutex
	enabled    bool
	explicit   bool
	localOnly  bool
	url        string
	stun       string
	running    *punchRun
	status     PunchStatus
	seen       map[string]time.Time
	active     int
	answering  map[*punchTargets]context.CancelFunc
	listenPort int
	// listenLoopback: the mesh listens on loopback only (tests, a desktop
	// kept to itself), and so does the punch socket.
	listenLoopback bool
	// group is the account group state of the running registration:
	// "", "listing", "listed", "conflict", "full" or "failed".
	group string
}

// punchRun is one period of being on: the socket, the registration loop,
// the QUIC accept loop.
type punchRun struct {
	url    string
	sock   *punchSocket
	cancel context.CancelFunc
	done   chan struct{}
}

// ConfigurePunch turns hole punching through the signaling service at url
// ("" is DefaultSignalURL) on or off. It runs only while remote control is
// allowed and the manager is started.
func (m *Manager) ConfigurePunch(enabled bool, signalURL string) {
	m.ConfigureNetwork(enabled, !enabled, signalURL)
}

// ConfigureNetwork distinguishes an untouched switch from an explicit
// opt-out. A signed-in desktop can register without a separate toggle.
func (m *Manager) ConfigureNetwork(explicit, localOnly bool, signalURL string) {
	signalURL = strings.TrimSpace(signalURL)
	if signalURL == "" {
		signalURL = DefaultSignalURL
	}
	m.mu.Lock()
	changed := m.punch.explicit != explicit || m.punch.localOnly != localOnly || m.punch.url != signalURL
	m.punch.explicit, m.punch.localOnly = explicit, localOnly
	m.punch.url = signalURL
	m.mu.Unlock()
	m.syncPunch()
	if changed {
		m.syncDiscovery()
	}
	m.notifyPeersChanged()
}

// PunchEnabled reports whether the user turned hole punching on.
func (m *Manager) PunchEnabled() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.punch.enabled
}

// SignalURL is the signaling service hole punching uses.
func (m *Manager) SignalURL() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.punch.url == "" {
		return DefaultSignalURL
	}
	return m.punch.url
}

// OutsideReachable reports whether a device paired now can reach this one
// from outside its network without help from the user: hole punching is on
// or a relay is set. Otherwise pairing is for the local network (and IPv6
// direct, where the router lets it in).
func (m *Manager) OutsideReachable() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.punch.enabled || m.relayAddr != ""
}

// PunchStatus reports the registration for the settings page.
func (m *Manager) PunchStatus() PunchStatus {
	m.mu.Lock()
	defer m.mu.Unlock()
	st := m.punch.status
	st.Enabled = m.punch.enabled
	st.URL = m.punch.url
	if st.URL == "" {
		st.URL = DefaultSignalURL
	}
	if m.punch.running == nil {
		st.State, st.Detail, st.Port = "off", "", 0
		if m.punch.enabled && !m.allowControl {
			st.Detail = "允许远程控制本机关着，不登记"
		}
	} else {
		sock := m.punch.running.sock
		st.Port = int(sock.port())
		st.Network = sock.path.note(sock.bound)
		st.Group = groupNote(m.punch.group)
	}
	return st
}

func (m *Manager) setPunchState(run *punchRun, state, detail string) {
	m.mu.Lock()
	if m.punch.running != run {
		m.mu.Unlock()
		return
	}
	changed := m.punch.status.State != state || m.punch.status.Detail != detail
	m.punch.status.State, m.punch.status.Detail = state, detail
	m.mu.Unlock()
	if changed {
		m.notifyPeersChanged()
	}
}

// SetSTUNServer points hole punching's STUN queries at addr (host:port)
// instead of DefaultSTUNServer; "" restores the default. For tests and
// self-hosted setups.
func (m *Manager) SetSTUNServer(addr string) {
	m.mu.Lock()
	m.punch.stun = addr
	m.mu.Unlock()
}

func (m *Manager) stunServer() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.punch.stun != "" {
		return m.punch.stun
	}
	return DefaultSTUNServer
}

// syncPunch starts or stops the punch machinery to match the settings:
// on while started, open, remote control allowed and the switch on.
func (m *Manager) syncPunch() {
	m.punch.sync.Lock()
	defer m.punch.sync.Unlock()
	m.mu.Lock()
	base := m.baseCtx
	b := m.binding
	signedIn := b != nil && b.AutoTrustSameAccount && b.Claim.Attestation != nil &&
		m.emailGroup.AccountKey == b.AccountKey && len(m.emailGroup.Secrets) > 0
	m.punch.enabled = !m.punch.localOnly && (m.punch.explicit || signedIn)
	want := base != nil && !m.closed && m.allowControl && m.punch.enabled
	url := m.punch.url
	cur := m.punch.running
	port := m.punch.listenPort
	host := ""
	if m.punch.listenLoopback {
		host = "127.0.0.1"
	}
	if cur != nil && (!want || cur.url != url) {
		m.punch.group = ""
		m.punch.running = nil
		m.punch.status = PunchStatus{}
	}
	m.mu.Unlock()
	if cur != nil && (!want || cur.url != url) {
		cur.cancel()
		cur.sock.close()
		<-cur.done
		cur = nil
	}
	if !want || cur != nil {
		if !want {
			m.portmap.stop()
		}
		return
	}

	// The punch socket takes the TCP listener's port number when it is
	// free (a NAT that keeps ports then maps both alike), else any.
	var sock *punchSocket
	var err error
	if port > 0 {
		sock, err = openPunchSocket(net.JoinHostPort(host, strconv.Itoa(port)), true)
	}
	if sock == nil {
		sock, err = openPunchSocket(net.JoinHostPort(host, "0"), true)
	}
	if err != nil {
		log.Printf("mesh punch: %v", err)
		m.mu.Lock()
		m.punch.status = PunchStatus{State: "failing", Detail: "打不开 UDP 端口：" + err.Error()}
		m.mu.Unlock()
		return
	}
	if host == "" && port > 0 && sock.port() == uint16(port) {
		m.portmap.start(base, uint16(port))
	} else {
		m.portmap.stop()
	}
	ctx, cancel := context.WithCancel(base)
	run := &punchRun{url: url, sock: sock, cancel: cancel, done: make(chan struct{})}
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		cancel()
		sock.close()
		return
	}
	m.punch.running = run
	m.punch.status = PunchStatus{State: "connecting"}
	m.punch.group = ""
	m.mu.Unlock()
	switch {
	case sock.path.Tunnel != "" && sock.bound:
		log.Printf("mesh punch: UDP %d; proxy tunnel %s carries the default route, punch socket bound to %s", sock.port(), sock.path.Tunnel, sock.path.Phys)
	case sock.path.Tunnel != "":
		log.Printf("mesh punch: UDP %d; proxy tunnel %s carries the default route and no physical interface was found to bind to: punching will likely fail", sock.port(), sock.path.Tunnel)
	default:
		log.Printf("mesh punch: UDP %d", sock.port())
	}
	go m.acceptPunched(ctx, sock)
	go m.runSignal(ctx, run)
	go m.watchNetPath(ctx, run)
}

// netPathEvery is how often a running punch checks whether a proxy's TUN
// mode came or went, or the physical interface changed.
var netPathEvery = 20 * time.Second

// watchNetPath reopens the punch socket when the way out changes: a socket
// bound to the physical interface (or not) stays so until reopened.
func (m *Manager) watchNetPath(ctx context.Context, run *punchRun) {
	t := time.NewTicker(netPathEvery)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		if now := detectNetPath(); !now.same(run.sock.path) {
			log.Printf("mesh punch: the way out changed (tunnel %q → %q, interface %q → %q); reopening", run.sock.path.Tunnel, now.Tunnel, run.sock.path.Phys, now.Phys)
			go m.restartPunch(run)
			return
		}
	}
}

// restartPunch stops run, if it is still the running one, and starts anew.
func (m *Manager) restartPunch(run *punchRun) {
	m.punch.sync.Lock()
	m.mu.Lock()
	if m.punch.running != run {
		m.mu.Unlock()
		m.punch.sync.Unlock()
		return
	}
	m.punch.running = nil
	m.punch.status = PunchStatus{}
	m.mu.Unlock()
	run.cancel()
	run.sock.close()
	<-run.done
	m.punch.sync.Unlock()
	m.syncPunch()
	m.notifyPeersChanged()
}

// stopPunch stops the punch machinery for good (Manager.Close).
func (m *Manager) stopPunch() {
	m.punch.sync.Lock()
	defer m.punch.sync.Unlock()
	m.mu.Lock()
	cur := m.punch.running
	m.punch.running = nil
	m.mu.Unlock()
	if cur != nil {
		cur.cancel()
		cur.sock.close()
		<-cur.done
	}
}

// acceptPunched serves QUIC connections on the punch socket: the first
// stream of each goes through handleInbound like a TCP connection, with the
// knock required.
func (m *Manager) acceptPunched(ctx context.Context, sock *punchSocket) {
	for {
		c, err := sock.ln.Accept(ctx)
		if err != nil {
			return
		}
		go func() {
			sctx, cancel := context.WithTimeout(ctx, 10*time.Second)
			s, err := c.AcceptStream(sctx)
			cancel()
			if err != nil {
				_ = c.CloseWithError(0, "")
				return
			}
			m.handleInbound(ctx, &quicStreamConn{Stream: s, conn: c}, TransportPunched)
		}()
	}
}

func natOrUnknown(kind string) string {
	if kind == natUnknown {
		return "unknown"
	}
	return kind
}
