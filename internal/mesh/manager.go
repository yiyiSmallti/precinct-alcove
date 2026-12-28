package mesh

import (
	"context"
	"crypto/ed25519"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/netip"
	"strings"
	"sync"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/identity"
	"github.com/yiyiSmallti/precinct-alcove/internal/jsonrpc"
	"github.com/yiyiSmallti/precinct-alcove/internal/mesh/auth"
	meshcrypto "github.com/yiyiSmallti/precinct-alcove/internal/mesh/crypto"
	"github.com/yiyiSmallti/precinct-alcove/internal/mesh/relay"
)

// TransportKind describes how an active encrypted session is carried.
const (
	TransportDirect = "direct"
	TransportRelay  = "relay"
)

const accountSecretName = "alcove/mesh-account-secret"

// accountProofName stores the identity provider access token returned when
// the account was bound. It is kept only in the OS secret store and presented
// inside the encrypted handshake when explicitly pairing with a same-account
// device, so the responder can verify account ownership with the provider
// (auth.VerifyClaimOwnership) instead of trusting a self-signed claim.
const accountProofName = "alcove/mesh-account-proof"

type accountProof struct {
	Token    string `json:"token"`
	ClientID string `json:"clientId,omitempty"`
}

// Config configures the local device's mesh manager.
type Config struct {
	Identity     *identity.Identity
	PrivateKey   ed25519.PrivateKey
	Secrets      identity.SecretStore
	PeersPath    string
	AuthPath     string
	ListenAddr   string // e.g. ":0" or ":29443"; empty disables direct listener
	RelayAddr    string // optional blind relay address
	AllowControl bool   // whether inbound remote control is accepted
}

// HostHandler handles inbound RPC requests from authorized remote controllers.
type HostHandler interface {
	HandleRemoteRequest(ctx context.Context, peer TrustedPeer, method string, params json.RawMessage) (any, error)
}

// RemoteNotification is delivered to the UI/controller when a connected remote
// Alcove pushes a live event or state update.
type RemoteNotification struct {
	DeviceID string
	Method   string
	Params   json.RawMessage
}

// PeerStatus summarizes a trusted peer's live connectivity for the UI.
type PeerStatus struct {
	Peer      TrustedPeer
	Connected bool
	Transport string // TransportDirect, TransportRelay, TransportPunched, TransportAlcoveRelay, or ""
	LastError string
	// Inbound is set while the peer controls this device over at least one
	// session it opened (a phone has no other kind).
	Inbound bool
}

// errControllerOnly is returned when asked to dial a controller-only peer.
var errControllerOnly = errors.New("这是一部只做控制端的设备（手机），只能由它连接本机")

type pendingPair struct {
	token     string
	expiresAt time.Time
}

// Manager coordinates this device's E2EE listener, optional blind relay client,
// pairing invites, identity binding, inbound host sessions, and outbound
// controller connections.
type Manager struct {
	Identity   *identity.Identity
	PrivateKey ed25519.PrivateKey
	Secrets    identity.SecretStore
	Peers      *PeerStore
	AuthPath   string
	Handler    HostHandler
	// PluginMessages serves MethodPluginMessage (plugin mesh capability).
	PluginMessages PluginMessageHandler

	// Callbacks for UI updates.
	OnPeersChanged  func()
	OnNotification  func(RemoteNotification)
	OnPeerConnected func(deviceID, transport string, connected bool)
	// OnInboundClosed is called when one of a peer's inbound sessions ends,
	// with that session's connection number (jsonrpc.Conn.ID, as its
	// requests see it through jsonrpc.RequestOrder), so host-side
	// subscriptions it made (such as terminal mirrors) can be cleaned up
	// without touching those of a newer session of the same peer.
	OnInboundClosed func(deviceID string, conn uint64)
	// HostNotification and HostPeerConnected are the host's own hooks
	// (bots and the board, ADR 0012), called before the UI's above; set
	// them before Start.
	HostNotification  func(RemoteNotification)
	HostPeerConnected func(deviceID string, connected bool)

	mu           sync.Mutex
	allowControl bool
	listenAddr   string
	relayAddr    string
	pairIface    string // the interface pairing codes name; "" for all
	pairAddr     string // one more address others may reach this device at
	ln           net.Listener
	relayClient  *relay.Client
	binding      *auth.AccountBinding
	// accountSecret is the 32-byte secret derived from the trust passphrase,
	// kept in memory / OS keychain. It goes on the wire only to a phone the
	// user handed the account to, inside its E2EE session (AccountGrant).
	accountSecret []byte
	accountProof  accountProof
	emailGroup    emailGroupState
	activePair    *pendingPair
	inbound       map[string][]*inboundSession // peerDeviceID -> active inbound sessions
	outbound      map[string]*RemoteClient     // peerDeviceID -> active outbound client
	lastErr       map[string]string
	closed        bool
	cancel        context.CancelFunc

	// knock bounds handshakes from public source addresses (knock.go).
	knock knockGate

	// baseCtx is Start's context: what runs until Close (hole punching).
	baseCtx   context.Context
	discovery *accountDiscovery
	// punch is the opt-in hole punching through the signaling service
	// (signal_client.go).
	punch punchState
	// portmap runs UPnP IGD / NAT-PMP on the physical interface to expose
	// the listener port for direct IPv4 reachability without a relay.
	portmap portMapper
}

type notifyItem struct {
	method string
	params any
}

type inboundSession struct {
	// reverse is a controller sharing this inbound stream, guarded by m.mu.
	reverse *RemoteClient
	peer    TrustedPeer
	// closer ends the session: the E2EE tunnel, or a local window's
	// connection (ServeLocal).
	closer    io.Closer
	local     bool   // a window of this computer (ServeLocal)
	transport string // TransportDirect, TransportPunched, TransportRelay, TransportAlcoveRelay
	sc        *meshcrypto.SecureConn
	rpc       *jsonrpc.Conn
	notifyCh  chan notifyItem
	done      chan struct{}
}

// close ends the session's connection.
func (s *inboundSession) close() error {
	if s.closer != nil {
		return s.closer.Close()
	}
	return s.sc.Close()
}

func (s *inboundSession) enqueue(method string, params any) {
	// The cumulative input acknowledgement is carried by the screen pulse,
	// including when the video is on a dedicated relay.
	screen := method == NotifyScreenVideo || method == NotifyScreenAudio || method == NotifyScreenState || method == NotifyScreenPulse
	if (screen && !s.canStreamScreen()) || (!screen && s.transport == TransportScreenRelay) {
		return
	}
	select {
	case s.notifyCh <- notifyItem{method: method, params: params}:
	case <-s.done:
	default:
		// Real-time screen video/audio frames are droppable on transient
		// congestion — never tear down the session just because a cellular
		// link briefly backed up.
		if method == NotifyScreenVideo || method == NotifyScreenAudio || method == NotifyScreenPulse || method == NotifyTerminalFrame {
			return
		}
		// Controller stalled and filled its bounded queue: drop it so it cannot
		// slow down local runtime events or other controllers.
		_ = s.close()
	}
}

func (s *inboundSession) runNotifier() {
	for {
		select {
		case item := <-s.notifyCh:
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			err := s.rpc.Notify(ctx, item.method, item.params)
			cancel()
			if err != nil {
				_ = s.close()
				return
			}
		case <-s.done:
			return
		}
	}
}

// RemoteClient is an active outbound E2EE JSON-RPC connection to a remote Alcove.
type RemoteClient struct {
	// local is set on a client of this computer's own resident host
	// (NewLocalClient): no tunnel, the connection is closed directly.
	local        io.Closer
	DeviceID     string
	DeviceName   string
	Fingerprint  string
	SafetyNumber string
	Transport    string // TransportDirect, TransportRelay, TransportPunched or TransportAlcoveRelay

	ready chan struct{} // closed after the dialer has persisted trust and registered the client
	sc    *meshcrypto.SecureConn
	rpc   *jsonrpc.Conn
	done  chan struct{}
}

// Call invokes an RPC method on the remote Alcove over the E2EE tunnel.
func (rc *RemoteClient) Call(ctx context.Context, method string, params, result any) error {
	return rc.rpc.Call(ctx, method, params, result)
}

// Close closes the encrypted session.
func (rc *RemoteClient) Close() error {
	if rc.local != nil {
		return rc.local.Close()
	}
	return rc.sc.Close()
}

// NewLocalClient is a client of this computer's resident host over conn, a
// connection only this user can open (ADR 0017 第 2 期): the same methods
// and pushes as a paired device's, without the tunnel. handler gets the
// host's notifications.
func NewLocalClient(conn io.ReadWriteCloser, deviceID, deviceName string, handler jsonrpc.Handler) *RemoteClient {
	rc := &RemoteClient{local: conn, DeviceID: deviceID, DeviceName: deviceName, Transport: TransportLocal, done: make(chan struct{})}
	rc.rpc = jsonrpc.New(conn, conn, handler)
	go func() { rc.rpc.Serve(context.Background()); close(rc.done) }()
	return rc
}

// AdoptLocal makes a client of this computer's resident host the manager's
// connection to that device (ADR 0017 第 2 期): Connect returns it, its
// pushes go to OnNotification as a paired device's do, and its end is
// reported through OnPeerConnected. conn is the endpoint's connection after
// the handshake (app.DialHost).
func (m *Manager) AdoptLocal(conn io.ReadWriteCloser, deviceID, deviceName string) *RemoteClient {
	rc := NewLocalClient(conn, deviceID, deviceName, clientNotifyHandler{m: m, deviceID: deviceID})
	m.mu.Lock()
	m.outbound[deviceID] = rc
	cb := m.OnPeerConnected
	m.mu.Unlock()
	if cb != nil {
		cb(deviceID, TransportLocal, true)
	}
	go func() {
		<-rc.Done()
		m.mu.Lock()
		if m.outbound[deviceID] == rc {
			delete(m.outbound, deviceID)
		}
		cb := m.OnPeerConnected
		m.mu.Unlock()
		if cb != nil {
			cb(deviceID, TransportLocal, false)
		}
	}()
	return rc
}

// TransportLocal is a client of this computer's own resident host.
const TransportLocal = "local"

// ServeLocal serves a window of this computer on conn as a full controller
// (ADR 0017 第 2 期), until conn ends: its calls go to the host as a paired
// device's do, and it gets the same pushes. The caller has checked that conn
// is this user's (the endpoint's file mode and token).
func (m *Manager) ServeLocal(ctx context.Context, conn io.ReadWriteCloser, peer TrustedPeer) {
	sess := &inboundSession{peer: peer, closer: conn, local: true, notifyCh: make(chan notifyItem, 1024), done: make(chan struct{})}
	sess.rpc = jsonrpc.New(conn, conn, &inboundHandler{m: m, sess: sess})
	m.mu.Lock()
	m.inbound[peer.DeviceID] = append(m.inbound[peer.DeviceID], sess)
	m.mu.Unlock()
	go sess.runNotifier()
	defer func() {
		close(sess.done)
		m.mu.Lock()
		list := m.inbound[peer.DeviceID]
		for i, s := range list {
			if s == sess {
				m.inbound[peer.DeviceID] = append(list[:i], list[i+1:]...)
				break
			}
		}
		if len(m.inbound[peer.DeviceID]) == 0 {
			delete(m.inbound, peer.DeviceID)
		}
		m.mu.Unlock()
		_ = conn.Close()
	}()
	_ = sess.rpc.Serve(ctx)
}

// Done is closed when the underlying connection terminates.
func (rc *RemoteClient) Done() <-chan struct{} { return rc.done }

// NewManager creates a Manager with persisted peers and identity binding.
func NewManager(cfg Config) (*Manager, error) {
	if cfg.Identity == nil || len(cfg.PrivateKey) != ed25519.PrivateKeySize {
		return nil, errors.New("mesh manager requires identity and Ed25519 private key")
	}
	m := &Manager{
		Identity:     cfg.Identity,
		PrivateKey:   cfg.PrivateKey,
		Secrets:      cfg.Secrets,
		Peers:        &PeerStore{Path: cfg.PeersPath},
		AuthPath:     cfg.AuthPath,
		allowControl: cfg.AllowControl,
		listenAddr:   cfg.ListenAddr,
		relayAddr:    cfg.RelayAddr,
		inbound:      map[string][]*inboundSession{},
		outbound:     map[string]*RemoteClient{},
		lastErr:      map[string]string{},
	}
	if cfg.AuthPath != "" {
		if b, err := auth.LoadBinding(cfg.AuthPath); err == nil {
			m.binding = b
		}
	}
	m.loadEmailGroup()
	if cfg.Secrets != nil && (m.binding == nil || m.binding.Claim.Attestation == nil || !m.binding.Claim.Attestation.Federated) {
		if sec, err := cfg.Secrets.Get(accountSecretName); err == nil && len(sec) == 32 {
			m.accountSecret = sec
		}
		if raw, err := cfg.Secrets.Get(accountProofName); err == nil && len(raw) > 0 {
			var ap accountProof
			if json.Unmarshal(raw, &ap) == nil {
				m.accountProof = ap
			}
		}
	}
	return m, nil
}

// Start begins listening for direct E2EE connections and connects to the
// configured blind relay (if any).
func (m *Manager) Start(ctx context.Context) error {
	ctx, cancel := context.WithCancel(ctx)
	m.mu.Lock()
	m.cancel = cancel
	m.baseCtx = ctx
	listenAddr := m.listenAddr
	relayAddr := m.relayAddr
	m.mu.Unlock()

	if listenAddr != "" {
		ln, err := net.Listen("tcp", listenAddr)
		if err != nil && listenAddr != ":0" && listenAddr != "127.0.0.1:0" {
			// Fall back to an ephemeral port if the default fixed port is occupied.
			ln, err = net.Listen("tcp", ":0")
		}
		if err != nil {
			return fmt.Errorf("mesh direct listen %s: %w", listenAddr, err)
		}
		m.mu.Lock()
		m.ln = ln
		if a, ok := ln.Addr().(*net.TCPAddr); ok {
			m.punch.listenPort = a.Port
			m.punch.listenLoopback = a.IP.IsLoopback()
		}
		m.mu.Unlock()
		go m.acceptLoop(ctx, ln)
	}
	if relayAddr != "" {
		m.startRelayLocked(ctx, relayAddr)
	}
	m.syncPunch()
	m.syncDiscovery()
	go m.runEmailGroupRefresh(ctx)
	return nil
}

// Close shuts down the listener, relay client, and all active E2EE sessions.
func (m *Manager) Close() {
	m.mu.Lock()
	m.closed = true
	cancel := m.cancel
	ln := m.ln
	rc := m.relayClient
	m.relayClient = nil
	in := m.inbound
	m.inbound = map[string][]*inboundSession{}
	out := m.outbound
	m.outbound = map[string]*RemoteClient{}
	m.mu.Unlock()

	if cancel != nil {
		cancel()
	}
	if ln != nil {
		_ = ln.Close()
	}
	if rc != nil {
		rc.Stop()
	}
	m.stopPunch()
	m.portmap.stop()
	for _, list := range in {
		for _, s := range list {
			_ = s.close()
		}
	}
	for _, c := range out {
		_ = c.Close()
	}
}

// Configure updates runtime mesh settings (allowControl, relayAddr) dynamically.
func (m *Manager) Configure(ctx context.Context, allowControl bool, relayAddr string) {
	m.mu.Lock()
	controlChanged := m.allowControl != allowControl
	m.allowControl = allowControl
	changedRelay := m.relayAddr != relayAddr
	m.relayAddr = relayAddr
	oldRelay := m.relayClient
	if changedRelay {
		m.relayClient = nil
	}
	m.mu.Unlock()

	if changedRelay {
		if oldRelay != nil {
			oldRelay.Stop()
		}
		if relayAddr != "" {
			m.startRelayLocked(ctx, relayAddr)
		}
	}
	if !allowControl {
		// Disconnect active inbound control sessions when remote control is disabled.
		// This computer's windows (ServeLocal) are no remote control: they stay.
		m.mu.Lock()
		var drop []*inboundSession
		kept := map[string][]*inboundSession{}
		for id, list := range m.inbound {
			for _, s := range list {
				if s.local {
					kept[id] = append(kept[id], s)
				} else {
					drop = append(drop, s)
				}
			}
		}
		m.inbound = kept
		m.mu.Unlock()
		for _, s := range drop {
			_ = s.close()
		}
	}
	// Hole punching registers only while remote control is allowed.
	m.syncPunch()
	if changedRelay || controlChanged {
		m.syncDiscovery()
	}
	m.notifyPeersChanged()
}

// Controllers is how many windows and devices control this one now.
func (m *Manager) Controllers() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	n := 0
	for _, list := range m.inbound {
		n += len(list)
	}
	return n
}

// AllowControl reports whether inbound remote control is currently enabled.
func (m *Manager) AllowControl() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.allowControl
}

// RelayAddr returns the configured blind relay address.
func (m *Manager) RelayAddr() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.relayAddr
}

// RelayConnected reports whether the relay control channel is currently online.
func (m *Manager) RelayConnected() bool {
	m.mu.Lock()
	rc := m.relayClient
	m.mu.Unlock()
	return rc != nil && rc.Connected()
}

// Fingerprint returns this local device's Ed25519 public key fingerprint.
func (m *Manager) Fingerprint() string {
	return identity.Fingerprint(m.PrivateKey.Public().(ed25519.PublicKey))
}

// DirectAddrs returns the local addresses other devices can reach directly.
func (m *Manager) DirectAddrs() []string { return m.directAddrs("") }

// directAddrs is DirectAddrs of one network interface, or of all with "".
func (m *Manager) directAddrs(only string) []string {
	m.mu.Lock()
	ln, extra := m.ln, m.pairAddr
	m.mu.Unlock()
	if ln == nil {
		return nil
	}
	host, port, err := net.SplitHostPort(ln.Addr().String())
	if err != nil {
		return nil
	}
	var out []string
	seen := map[string]bool{}
	if extra != "" {
		// The user's own address comes first: it is the one that works.
		h, p, err := net.SplitHostPort(extra)
		if err != nil {
			h, p = extra, port
		}
		seen[net.JoinHostPort(h, p)] = true
		out = append(out, net.JoinHostPort(h, p))
	}
	// If bound to a specific non-wildcard address (e.g. 127.0.0.1), advertise only that address.
	if ip := net.ParseIP(host); ip != nil && !ip.IsUnspecified() {
		return append(out, net.JoinHostPort(ip.String(), port))
	}
	add := func(h string) {
		a := net.JoinHostPort(h, port)
		if !seen[a] {
			seen[a] = true
			out = append(out, a)
		}
	}
	var v6 []ipv6Cand
	if ifaces, err := net.Interfaces(); err == nil {
		for _, iface := range ifaces {
			if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 || isTunnelName(iface.Name) || only != "" && iface.Name != only {
				continue
			}
			addrs, _ := iface.Addrs()
			for _, a := range addrs {
				ipNet, ok := a.(*net.IPNet)
				if !ok || ipNet.IP == nil || ipNet.IP.IsLoopback() || ipNet.IP.IsLinkLocalUnicast() {
					continue
				}
				if ip, ok := netip.AddrFromSlice(ipNet.IP); ok && isFakeIP(ip) {
					continue
				}
				if ip4 := ipNet.IP.To4(); ip4 != nil {
					add(ip4.String())
					continue
				}
				if ip, ok := netip.AddrFromSlice(ipNet.IP); ok && ip.Is6() {
					c := ipv6Cand{iface: iface.Name, ip: ip}
					c.skip, c.stable, c.known = ipv6AddrInfo(iface.Name, ip)
					v6 = append(v6, c)
				}
			}
		}
	}
	// Include UPnP/NAT-PMP mapped external IPv4 if available.
	if ext := m.portmap.tcpAddr(); ext.IsValid() {
		a := ext.String()
		if !seen[a] {
			seen[a] = true
			out = append(out, a)
		}
	}
	// IPv6 after IPv4: on the same LAN the IPv4 address answers first; away
	// from it (a phone on 4G/5G) a global IPv6 address may be the only way
	// in without a relay. Public sources must knock (knock.go).
	for _, ip := range pickIPv6(v6) {
		add(ip.String())
	}
	// Include loopback as fallback for same-host testing / SSH tunnels.
	add("127.0.0.1")
	return out
}

// GeneratePairingCode creates a one-time pairing code valid for ttl (default 10m).
func (m *Manager) GeneratePairingCode(ttl time.Duration) (string, time.Time, error) {
	if ttl <= 0 {
		ttl = 10 * time.Minute
	}
	tok := newPairToken()
	exp := time.Now().UTC().Add(ttl)
	m.mu.Lock()
	m.activePair = &pendingPair{token: tok, expiresAt: exp}
	relayAddr := m.relayAddr
	signal := ""
	if m.punch.enabled {
		// The code tells the other device it may find this one through
		// the signaling service when its addresses do not answer.
		signal = m.punch.url
		if signal == "" {
			signal = DefaultSignalURL
		}
	}
	m.mu.Unlock()

	pubB64 := base64.StdEncoding.EncodeToString(m.PrivateKey.Public().(ed25519.PublicKey))
	code, err := EncodeInvite(PairingInvite{
		DeviceID:   m.Identity.ID,
		DeviceName: m.Identity.Device,
		PublicKey:  pubB64,
		Token:      tok,
		Addrs:      m.pairingAddrs(),
		RelayAddr:  relayAddr,
		Signal:     signal,
		ExpiresAt:  exp,
	})
	return code, exp, err
}

// BindAccount verifies an identity via GitHub, Google, Email OTP, or OIDC and
// binds it to this device's Ed25519 key.
func (m *Manager) BindAccount(ctx context.Context, req auth.LoginRequest, usePKCE bool, autoTrust bool) (*auth.AccountBinding, error) {
	if req.DeviceID == "" && m.Identity != nil {
		req.DeviceID = m.Identity.ID
	}
	if req.DevicePubKey == "" && len(m.PrivateKey) == ed25519.PrivateKeySize {
		req.DevicePubKey = base64.StdEncoding.EncodeToString(m.PrivateKey.Public().(ed25519.PublicKey))
	}
	// Legacy bindings may still supply a passphrase. New desktop logins
	// request signed grants, never a reusable provider proof for peers.
	req.UseAccountIssuer = autoTrust && req.Provider != auth.ProviderEmail && strings.TrimSpace(req.TrustPassphrase) == ""
	var verified *auth.VerifiedIdentity
	var err error
	if usePKCE {
		verified, err = auth.LoginPKCE(ctx, req)
	} else {
		verified, err = auth.VerifyWithToken(ctx, req)
	}
	if err != nil {
		return nil, err
	}
	claim := auth.SignClaim(verified.Provider, verified.Issuer, verified.Subject, verified.Display, m.Identity.ID, m.PrivateKey)
	if verified.Attestation != nil {
		claim.Attestation = verified.Attestation
	}
	acctSec := auth.DeriveAccountSecret(claim.AccountKey, req.TrustPassphrase)
	if req.UseAccountIssuer && (claim.Attestation == nil || !claim.Attestation.Federated || len(verified.GroupSecrets) == 0) {
		return nil, errors.New("认证服务未签发同账号互连凭证")
	}
	binding := &auth.AccountBinding{
		Provider:             verified.Provider,
		Issuer:               verified.Issuer,
		Subject:              verified.Subject,
		Display:              verified.Display,
		AccountKey:           claim.AccountKey,
		AutoTrustSameAccount: autoTrust,
		BoundAt:              time.Now().UTC(),
		Claim:                claim,
	}
	if m.AuthPath != "" {
		if err := auth.SaveBinding(m.AuthPath, binding); err != nil {
			return nil, err
		}
	}
	proof := accountProof{Token: verified.ProofToken, ClientID: verified.ProofClientID}
	if m.Secrets != nil {
		if len(acctSec) > 0 {
			_ = m.Secrets.Set(accountSecretName, acctSec)
		} else {
			_ = m.Secrets.Delete(accountSecretName)
		}
		if proof.Token != "" {
			if raw, err := json.Marshal(proof); err == nil {
				_ = m.Secrets.Set(accountProofName, raw)
			}
		} else {
			_ = m.Secrets.Delete(accountProofName)
		}
	}
	if binding.Claim.Attestation != nil {
		m.setEmailGroup(binding.AccountKey, verified.GroupSecrets)
	} else {
		m.clearEmailGroup()
	}
	m.mu.Lock()
	m.binding = binding
	m.accountSecret = acctSec
	m.accountProof = proof
	relayAddr := m.relayAddr
	oldRelay := m.relayClient
	m.relayClient = nil
	m.mu.Unlock()

	if oldRelay != nil {
		oldRelay.Stop()
	}
	if relayAddr != "" {
		m.startRelayLocked(context.Background(), relayAddr)
	}
	if binding.Provider == auth.ProviderEmail && len(verified.GroupSecrets) == 0 {
		// An older login answer without them: ask now, not tomorrow.
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			_ = m.refreshEmailGroup(ctx)
		}()
	}
	// Register anew, so the account group follows the account.
	m.reregisterPunch()
	m.syncDiscovery()
	m.notifyPeersChanged()
	return binding, nil
}

// UnbindAccount removes the saved identity provider binding.
func (m *Manager) UnbindAccount() error {
	if m.AuthPath != "" {
		if err := auth.SaveBinding(m.AuthPath, nil); err != nil {
			return err
		}
	}
	if m.Secrets != nil {
		_ = m.Secrets.Delete(accountSecretName)
		_ = m.Secrets.Delete(accountProofName)
	}
	m.clearEmailGroup()
	m.mu.Lock()
	m.binding = nil
	m.accountSecret = nil
	m.accountProof = accountProof{}
	relayAddr := m.relayAddr
	oldRelay := m.relayClient
	m.relayClient = nil
	m.mu.Unlock()

	if oldRelay != nil {
		oldRelay.Stop()
	}
	if relayAddr != "" {
		m.startRelayLocked(context.Background(), relayAddr)
	}
	m.reregisterPunch()
	m.syncDiscovery()
	m.notifyPeersChanged()
	return nil
}

// AccountBinding returns the current identity binding, if any.
func (m *Manager) AccountBinding() *auth.AccountBinding {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.binding == nil {
		return nil
	}
	cp := *m.binding
	return &cp
}

// DiscoverAccountPeers asks the relay for other online devices signed into the
// same bound identity account.
func (m *Manager) DiscoverAccountPeers(ctx context.Context) ([]relay.PeerPresence, error) {
	m.mu.Lock()
	b := m.binding
	rc := m.relayClient
	m.mu.Unlock()
	if b == nil {
		return nil, errors.New("尚未绑定身份账号")
	}
	if rc == nil || !rc.Connected() {
		return nil, errors.New("中继服务未连接")
	}
	return rc.ListAccountPeers(ctx, b.AccountKey)
}

// AutoPairAccountPeers discovers online devices bound to the same identity
// account and automatically establishes E2EE trust with any unrevoked device
// that is not yet trusted. Returns the number of newly paired devices.
func (m *Manager) AutoPairAccountPeers(ctx context.Context) int {
	b := m.AccountBinding()
	if b == nil || !b.AutoTrustSameAccount {
		return 0
	}
	peers, err := m.DiscoverAccountPeers(ctx)
	if err != nil || len(peers) == 0 {
		return 0
	}
	paired := 0
	for _, dp := range peers {
		if dp.DeviceID == "" || dp.DeviceID == m.Identity.ID {
			continue
		}
		if m.Peers != nil {
			if _, ok, _ := m.Peers.Get(dp.DeviceID); ok {
				continue
			}
			if m.Peers.IsRevoked(dp.DeviceID) {
				continue
			}
		}
		pctx, cancel := context.WithTimeout(ctx, 12*time.Second)
		rc, err := m.PairAccountPeer(pctx, dp)
		cancel()
		if err == nil && rc != nil {
			paired++
		}
	}
	return paired
}

// PairWithCode connects to a remote device using a one-time pairing code,
// completes E2EE mutual authentication, and saves both sides as trusted peers.
func (m *Manager) PairWithCode(ctx context.Context, code string) (*RemoteClient, error) {
	inv, err := DecodeInvite(code)
	if err != nil {
		return nil, err
	}
	if inv.DeviceID == m.Identity.ID {
		return nil, errors.New("不能与本机自身配对")
	}
	expectedPub, err := base64.StdEncoding.DecodeString(inv.PublicKey)
	if err != nil || len(expectedPub) != ed25519.PublicKeySize {
		return nil, errors.New("配对码中的设备公钥无效")
	}

	rc, err := m.dialAndHandshake(ctx, inv.DeviceID, inv.Addrs, inv.RelayAddr, inv.Signal, inv.Token, ed25519.PublicKey(expectedPub), false)
	if err != nil {
		return nil, err
	}
	addrs := inv.Addrs
	if len(rc.sc.Peer().DirectAddrs) > 0 {
		addrs = rc.sc.Peer().DirectAddrs
	}
	peer := makeTrustedPeer(
		m.PrivateKey.Public().(ed25519.PublicKey),
		rc.DeviceID,
		rc.DeviceName,
		rc.sc.Peer().PublicKey,
		addrs,
		inv.RelayAddr,
		"pairing-code",
		"",
	)
	peer.Signal = inv.Signal
	_ = m.Peers.ClearRevoked(rc.DeviceID)
	if err := m.Peers.Upsert(peer); err != nil {
		_ = rc.Close()
		return nil, err
	}
	if err := m.storeOutbound(rc); err != nil {
		return nil, err
	}
	m.notifyPeersChanged()
	return rc, nil
}

// PairAccountPeer connects to another device discovered under the same bound
// identity account (OIDC/OAuth), verifies its signed account claim inside the
// E2EE handshake, and saves it as a trusted peer.
func (m *Manager) PairAccountPeer(ctx context.Context, presence relay.PeerPresence) (*RemoteClient, error) {
	return m.connectAccount(ctx, m.AccountBinding(), presence, "")
}

// Connect returns an active E2EE RemoteClient to a trusted peer, establishing
// one (direct-first, relay-fallback) if not already connected.
func (m *Manager) Connect(ctx context.Context, deviceID string) (*RemoteClient, error) {
	return m.connect(ctx, deviceID, false)
}

func (m *Manager) connect(ctx context.Context, deviceID string, pluginMessage bool) (*RemoteClient, error) {
	m.mu.Lock()
	if existing, ok := m.outbound[deviceID]; ok {
		m.mu.Unlock()
		return existing, nil
	}
	back := m.reverseCandidateLocked(deviceID)
	localOnly := m.punch.localOnly
	fallbackRelay := m.relayAddr
	m.mu.Unlock()

	peer, ok, err := m.Peers.Get(deviceID)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, fmt.Errorf("未受信任的设备：%s", deviceID)
	}
	if peer.ControllerOnly {
		return nil, errControllerOnly
	}
	expectedPub, err := peer.PubKey()
	if err != nil {
		return nil, err
	}
	relayAddr := peer.RelayAddr
	if relayAddr == "" {
		relayAddr = fallbackRelay
	}
	if back != nil {
		rc, err := m.connectReverse(ctx, back)
		// Only replace a closed stream. Plugin messages may also use their
		// usual separate connection when remote control is disabled.
		var denied *jsonrpc.Error
		pluginOnly := pluginMessage && errors.As(err, &denied) && denied.Code == -32040
		if ctx.Err() != nil || (!errors.Is(err, jsonrpc.ErrClosed) && !pluginOnly) {
			return rc, err
		}
	}
	signal := peer.Signal
	if localOnly {
		signal = ""
	}
	rc, err := m.dialAndHandshake(ctx, peer.DeviceID, peer.DirectAddrs, relayAddr, signal, "", expectedPub, false)
	if err != nil {
		m.mu.Lock()
		m.lastErr[deviceID] = err.Error()
		m.mu.Unlock()
		return nil, err
	}
	// Only refresh connection metadata of the record as it is NOW: writing
	// back the snapshot read before the handshake would resurrect a peer
	// revoked meanwhile or undo a concurrent role change (INV-T1/T2).
	// The addresses the peer just advertised replace the stored ones, so a
	// changed IPv6 prefix or DHCP lease does not strand this record until
	// the peer happens to connect back.
	_, _ = m.Peers.Touch(peer.DeviceID, peer.PublicKey, rc.DeviceName, rc.sc.Peer().DirectAddrs, time.Now().UTC())
	// Another Connect may have connected and stored its client while this
	// one shook hands: that one stays, and this one goes unused, so neither
	// caller holds a client the other closed.
	if existing, err := m.storeOutboundUnlessConnected(rc); err == nil && existing != rc {
		return existing, nil
	}
	// On an error trust was revoked (or the manager closed) while the
	// handshake was in flight. The connection linearizes before that
	// revocation, which has already closed it; it is never registered.
	return rc, nil
}

// Disconnect closes the connection to deviceID without revoking trust.
// If both directions share this tunnel, they disconnect together.
func (m *Manager) Disconnect(deviceID string) {
	m.mu.Lock()
	rc := m.outbound[deviceID]
	delete(m.outbound, deviceID)
	m.mu.Unlock()
	if rc != nil {
		_ = rc.Close()
	}
}

// RevokePeer removes deviceID from the trust store, persists an explicit
// revocation so same-account auto-trust cannot silently rejoin, and immediately
// terminates all inbound and outbound E2EE sessions with that device.
func (m *Manager) RevokePeer(deviceID string) error {
	if err := m.Peers.MarkRevoked(deviceID); err != nil {
		return err
	}
	if err := m.Peers.Remove(deviceID); err != nil {
		return err
	}
	m.mu.Lock()
	in := m.inbound[deviceID]
	delete(m.inbound, deviceID)
	out := m.outbound[deviceID]
	delete(m.outbound, deviceID)
	delete(m.lastErr, deviceID)
	m.mu.Unlock()

	for _, s := range in {
		_ = s.close()
	}
	if out != nil {
		_ = out.Close()
	}
	m.notifyPeersChanged()
	return nil
}

// SetPeerRole updates a trusted peer's role (RoleFull or RoleReadOnly).
func (m *Manager) SetPeerRole(deviceID, role string) error {
	if err := m.Peers.SetRole(deviceID, role); err != nil {
		return err
	}
	var drop []*inboundSession
	m.mu.Lock()
	for _, s := range m.inbound[deviceID] {
		s.peer.Role = role
		if s.transport == TransportScreenRelay && role != RoleFull {
			drop = append(drop, s)
		}
	}
	m.mu.Unlock()
	for _, s := range drop {
		_ = s.close()
	}
	m.NotifyPeer(deviceID, NotifyStateChanged, StateChangedPush{Reason: "peer.role"})
	m.notifyPeersChanged()
	return nil
}

// PeerStatuses lists all trusted peers along with live connection state.
func (m *Manager) PeerStatuses() ([]PeerStatus, error) {
	peers, err := m.Peers.List()
	if err != nil {
		return nil, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]PeerStatus, 0, len(peers)+1)
	// The resident host a window attached to (AdoptLocal) is a device to
	// pick as well, though it was never paired.
	for id, rc := range m.outbound {
		if rc.Transport == TransportLocal {
			out = append(out, PeerStatus{Peer: TrustedPeer{DeviceID: id, DeviceName: rc.DeviceName, Role: RoleFull}, Connected: true, Transport: TransportLocal})
		}
	}
	for _, p := range peers {
		st := PeerStatus{Peer: p, LastError: m.lastErr[p.DeviceID], Inbound: len(m.inbound[p.DeviceID]) > 0}
		if rc, ok := m.outbound[p.DeviceID]; ok {
			st.Connected = true
			st.Transport = rc.Transport
			st.LastError = ""
		}
		out = append(out, st)
	}
	return out, nil
}

// BroadcastNotification enqueues a live notification to all connected inbound
// remote controllers over bounded per-session queues so a stalled controller
// can never block local runtime events or approval prompts.
func (m *Manager) BroadcastNotification(method string, params any) {
	m.mu.Lock()
	var sessions []*inboundSession
	for _, list := range m.inbound {
		sessions = append(sessions, list...)
	}
	m.mu.Unlock()
	for _, s := range sessions {
		s.enqueue(method, params)
	}
}

// NotifyPeer enqueues a live notification to all active inbound sessions of
// deviceID and reports whether at least one inbound session existed.
func (m *Manager) NotifyPeer(deviceID, method string, params any) bool {
	m.mu.Lock()
	sessions := append([]*inboundSession(nil), m.inbound[deviceID]...)
	m.mu.Unlock()
	for _, s := range sessions {
		s.enqueue(method, params)
	}
	return len(sessions) > 0
}

// QueueStats returns the maximum send-queue occupancy and capacity across all
// active inbound sessions for deviceID.
func (m *Manager) QueueStats(deviceID string) (queued, capacity int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, s := range m.inbound[deviceID] {
		q, c := len(s.notifyCh), cap(s.notifyCh)
		if c > capacity || (c == capacity && q > queued) {
			queued, capacity = q, c
		}
	}
	return queued, capacity
}

// BroadcastNotificationTo is BroadcastNotification for the connected
// inbound sessions whose authenticated peer keep accepts only (the
// organisation's bot lines go to the member's same-account devices).
func (m *Manager) BroadcastNotificationTo(method string, params any, keep func(TrustedPeer) bool) {
	m.mu.Lock()
	var sessions []*inboundSession
	for _, list := range m.inbound {
		for _, s := range list {
			if keep(s.peer) {
				sessions = append(sessions, s)
			}
		}
	}
	m.mu.Unlock()
	for _, s := range sessions {
		s.enqueue(method, params)
	}
}

// handshakeAuthInfo returns, from one snapshot under m.mu, the account claim
// presented in a handshake, the account secret and, when withProof is set,
// a proof claim that also carries the identity provider token. The proof
// claim is only used by the initiator of an explicit same-account pairing
// (PairAccountPeer); the handshake releases it only after the target proved
// the secret returned alongside it. Taking all three together keeps a
// concurrent BindAccount from pairing one account's secret with another
// account's token. The plain claim never carries the token, so ServerAuth
// (which any unauthenticated client receives) and ordinary connections
// never do.
func (m *Manager) handshakeAuthInfo(withProof bool) (claimRaw, proofClaim json.RawMessage, accountSecret []byte) {
	m.mu.Lock()
	b := m.binding
	proof := m.accountProof
	var c auth.SignedAccountClaim
	if b != nil {
		c = b.Claim
	}
	if len(m.accountSecret) > 0 {
		accountSecret = append([]byte(nil), m.accountSecret...)
	}
	m.mu.Unlock()
	if b == nil {
		return nil, nil, accountSecret
	}
	if len(accountSecret) == 0 {
		accountSecret = m.handshakeSecretNow()
	}
	c.ProofToken = "" // never transmit reusable OAuth tokens unless explicitly pairing
	c.ProofClientID = ""
	claimRaw, _ = json.Marshal(c)
	if withProof && c.Attestation == nil {
		c.ProofToken = proof.Token
		c.ProofClientID = proof.ClientID
		proofClaim, _ = json.Marshal(c)
	}
	return claimRaw, proofClaim, accountSecret
}

// punchStartDelay is how long a dial tries the direct addresses alone
// before it also asks the signaling service: on the same network a direct
// address answers well within it, and the service never hears of the
// connection.
var punchStartDelay = 1500 * time.Millisecond

// punchRelayWait is how long, once the direct addresses failed, a dial
// waits for a punch still under way before it goes to the relay.
const punchRelayWait = 6 * time.Second

type punchResult struct {
	conn      net.Conn
	transport string // TransportPunched or TransportAlcoveRelay
	err       error
}

// dialAndHandshake reaches targetDeviceID and runs the handshake: the
// direct addresses one by one; from punchStartDelay on, in parallel, a
// punch through signalURL when the target advertised one; then the relay.
// Transports may come up in parallel, but handshakes run one at a time, so
// a pairing token is only ever used on one of them (INV-M4).
func (m *Manager) dialAndHandshake(ctx context.Context, targetDeviceID string, directAddrs []string, relayAddr, signalURL, pairToken string, expectedPub ed25519.PublicKey, requireAccountProof bool) (*RemoteClient, error) {
	// The claim carrying the reusable IdP proof token is handed to the
	// handshake separately: it is sent only after the target device has
	// proven the account secret, never to a device that merely claims to be
	// on the same account. Device-bound email attestations carry no reusable
	// credentials and can be verified directly via the issuer's Ed25519 key.
	b := m.AccountBinding()
	hasDeviceAttestation := b != nil && b.Claim.Attestation != nil
	claimRaw, proofClaim, acctSec := m.handshakeAuthInfo(requireAccountProof)
	if requireAccountProof && len(acctSec) == 0 && !hasDeviceAttestation {
		return nil, errors.New("请重新登录账号以获取设备证明")
	}
	local := meshcrypto.LocalPeer{
		DeviceID:      m.Identity.ID,
		DeviceName:    m.Identity.Device,
		PrivateKey:    m.PrivateKey,
		PairToken:     pairToken,
		ReverseRPC:    true,
		AuthClaim:     claimRaw,
		ProofClaim:    proofClaim,
		DirectAddrs:   m.DirectAddrs(),
		AccountSecret: acctSec,
		// The caller always knows the target's key here (pairing code,
		// trust store or account list), so it always knocks.
		KnockKey: expectedPub,
	}
	authFn := func(peer meshcrypto.RemotePeer) error {
		if peer.DeviceID != targetDeviceID {
			return fmt.Errorf("device ID mismatch: got %s, want %s", peer.DeviceID, targetDeviceID)
		}
		if len(expectedPub) == ed25519.PublicKeySize && subtle.ConstantTimeCompare(peer.PublicKey, expectedPub) != 1 {
			return errors.New("remote device public key fingerprint mismatch (possible MITM)")
		}
		if requireAccountProof {
			if hasDeviceAttestation && (b.Claim.Attestation.Federated || len(acctSec) == 0) {
				// The server's claim comes with its final ack; the
				// authorizer runs again once it is there.
				if peer.AuthClaimPending {
					return nil
				}
				var rc auth.SignedAccountClaim
				if err := json.Unmarshal(peer.AuthClaim, &rc); err != nil || rc.Attestation == nil || rc.Attestation.Federated != b.Claim.Attestation.Federated {
					return errors.New("target device missing signed account attestation")
				}
				if err := auth.VerifyClaimOwnership(ctx, rc, peer.DeviceID, peer.PublicKey, b.AccountKey); err != nil {
					return fmt.Errorf("target device account attestation rejected: %w", err)
				}
				return nil
			}
			// The server's account proof arrives with its final ack (it is never
			// disclosed to unauthenticated clients); the authorizer runs again
			// once it has been checked.
			if !peer.AccountVerified && !peer.AccountProofPending {
				return errors.New("target device failed zero-knowledge account proof (possible relay spoofing)")
			}
		}
		return nil
	}

	handshakeOne := func(attemptCtx context.Context, raw net.Conn) (*meshcrypto.SecureConn, error) {
		stopCancel := context.AfterFunc(attemptCtx, func() { _ = raw.Close() })
		sc, err := meshcrypto.HandshakeClient(raw, local, authFn)
		stopCancel()
		if err != nil {
			_ = raw.Close()
			return nil, err
		}
		return sc, nil
	}

	var (
		sc        *meshcrypto.SecureConn
		transport string
		lastErr   error
	)

	// The punch, when the target can be found through a signaling service.
	var (
		punchCh    chan punchResult
		punchTaken bool
	)
	directDone := make(chan struct{})
	closeDirect := sync.OnceFunc(func() { close(directDone) })
	defer closeDirect()
	if signalURL != "" && len(expectedPub) == ed25519.PublicKeySize {
		punchCh = make(chan punchResult, 1)
		pctx, pcancel := context.WithCancel(ctx)
		go func() {
			select {
			case <-time.After(punchStartDelay):
			case <-directDone:
			case <-pctx.Done():
				punchCh <- punchResult{err: pctx.Err()}
				return
			}
			r := m.outsideDial(pctx, signalURL, expectedPub)
			punchCh <- punchResult{r.conn, r.transport, r.err}
		}()
		defer func() {
			pcancel()
			if !punchTaken {
				// Still under way, or done unused: close what it brings.
				go func() {
					if r := <-punchCh; r.conn != nil {
						_ = r.conn.Close()
					}
				}()
			}
		}()
	}
	usePunch := func(r punchResult) {
		punchTaken = true
		if r.err != nil {
			lastErr = r.err
			return
		}
		attemptCtx, attemptCancel := context.WithTimeout(ctx, 8*time.Second)
		s, err := handshakeOne(attemptCtx, r.conn)
		timedOut := errors.Is(attemptCtx.Err(), context.DeadlineExceeded)
		attemptCancel()
		// QUIC can finish opening while its stream still fails to carry
		// the encrypted handshake. Only a transport timeout may switch
		// paths here. Never replay a pairing token or retry a denial.
		if err != nil && timedOut && ctx.Err() == nil && r.transport == TransportPunched && pairToken == "" {
			raw, relayErr := m.relayDial(ctx, signalURL, expectedPub)
			if relayErr != nil {
				lastErr = relayErr
				return
			}
			relayCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
			s, err = handshakeOne(relayCtx, raw)
			cancel()
			r.transport = TransportAlcoveRelay
		}
		if err != nil {
			lastErr = err
			return
		}
		sc, transport = s, r.transport
	}
	takeReadyPunch := func() {
		if punchCh == nil || punchTaken {
			return
		}
		select {
		case r := <-punchCh:
			usePunch(r)
		default:
		}
	}

	// Try each direct address first. If TCP connects to an unrelated listener
	// (e.g. our own 127.0.0.1:29443 on another network) and E2EE handshake fails,
	// continue to the remaining addresses and fall back to the blind relay.
	for _, addr := range directAddrs {
		if addr == "" {
			continue
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if takeReadyPunch(); sc != nil {
			break
		}
		attemptCtx, attemptCancel := context.WithTimeout(ctx, 4*time.Second)
		d := &net.Dialer{Timeout: 2 * time.Second}
		raw, err := d.DialContext(attemptCtx, "tcp", addr)
		if err != nil {
			attemptCancel()
			lastErr = err
			continue
		}
		sc, err = handshakeOne(attemptCtx, raw)
		attemptCancel()
		if err == nil {
			transport = TransportDirect
			break
		}
		lastErr = err
	}
	closeDirect()

	// The direct addresses are done: wait for the punch (with a relay to
	// fall back on, only so long).
	if sc == nil && punchCh != nil && !punchTaken {
		var wait <-chan time.Time
		if relayAddr != "" {
			t := time.NewTimer(punchRelayWait)
			defer t.Stop()
			wait = t.C
		}
		select {
		case r := <-punchCh:
			usePunch(r)
		case <-wait:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}

	if sc == nil && relayAddr != "" {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		raw, err := relay.Dial(ctx, relayAddr, m.Identity.ID, m.Identity.Device, targetDeviceID)
		if err != nil {
			lastErr = err
		} else {
			sc, err = handshakeOne(ctx, raw)
			if err == nil {
				transport = TransportRelay
			} else {
				lastErr = err
			}
		}
	}

	if sc == nil {
		if lastErr == nil {
			lastErr = errors.New("没有可用的直连地址或中继服务")
		}
		return nil, lastErr
	}

	rc := remoteClient(sc, transport)
	h := &desktopHandler{clientNotifyHandler: clientNotifyHandler{m: m, deviceID: rc.DeviceID}, rc: rc}
	rc.rpc = jsonrpc.New(sc, sc, h)
	rc.ready = make(chan struct{})
	go func() {
		_ = rc.rpc.Serve(context.Background())
		_ = sc.Close()
		m.mu.Lock()
		reverse := h.reverse
		m.mu.Unlock()
		if reverse != nil {
			m.finishInbound(reverse)
		}
		m.finishOutbound(rc)
	}()
	return rc, nil
}

func remoteClient(sc *meshcrypto.SecureConn, transport string) *RemoteClient {
	peerInfo := sc.Peer()
	return &RemoteClient{
		DeviceID:     peerInfo.DeviceID,
		DeviceName:   peerInfo.DeviceName,
		Fingerprint:  peerInfo.Fingerprint,
		SafetyNumber: peerInfo.SafetyNumber,
		Transport:    transport,
		sc:           sc,
		done:         make(chan struct{}),
	}
}

func (m *Manager) finishOutbound(rc *RemoteClient) {
	m.mu.Lock()
	cur, ok := m.outbound[rc.DeviceID]
	if ok && cur == rc {
		delete(m.outbound, rc.DeviceID)
	}
	// A newer connection to the device took this one's place (two
	// Connects at once, the later one stored last): the device is still
	// connected, through it.
	replaced := ok && cur != rc
	m.mu.Unlock()
	// Done is closed before the disconnect is reported, so a consumer
	// that has seen the disconnect callback can rely on rc.Done(). The
	// callbacks are read before that, as they were before Done closed.
	onConnected, onPeersChanged := m.OnPeerConnected, m.OnPeersChanged
	close(rc.done)
	if replaced {
		if onPeersChanged != nil {
			onPeersChanged()
		}
		return
	}
	if m.HostPeerConnected != nil {
		m.HostPeerConnected(rc.DeviceID, false)
	}
	if onConnected != nil {
		onConnected(rc.DeviceID, rc.Transport, false)
	}
	if onPeersChanged != nil {
		onPeersChanged()
	}
}

// errNoLongerTrusted is returned when a connection finished its handshake
// after the device was revoked or the manager was closed.
var errNoLongerTrusted = errors.New("设备已不再受信任或连接管理器已关闭")

// storeOutbound registers rc as the active outbound connection. The trust
// store is re-checked under m.mu (RevokePeer removes the record before it
// takes m.mu to close sessions), so a connection whose device was revoked
// during the handshake is closed instead of registered.
func (m *Manager) storeOutbound(rc *RemoteClient) error {
	_, err := m.store(rc, false)
	return err
}

// storeOutboundUnlessConnected is storeOutbound unless the device already
// has an outbound connection: then rc is closed and that one returned.
func (m *Manager) storeOutboundUnlessConnected(rc *RemoteClient) (*RemoteClient, error) {
	return m.store(rc, true)
}

func (m *Manager) store(rc *RemoteClient, keepExisting bool) (*RemoteClient, error) {
	m.mu.Lock()
	if _, ok := m.stillTrustedLocked(rc.DeviceID, rc.sc.Peer().PublicKey); !ok {
		m.mu.Unlock()
		_ = rc.Close()
		return nil, errNoLongerTrusted
	}
	if existing := m.outbound[rc.DeviceID]; keepExisting && existing != nil && existing != rc {
		m.mu.Unlock()
		_ = rc.Close()
		return existing, nil
	}
	old := m.outbound[rc.DeviceID]
	m.outbound[rc.DeviceID] = rc
	close(rc.ready)
	delete(m.lastErr, rc.DeviceID)
	m.mu.Unlock()
	if old != nil && old != rc {
		_ = old.Close()
	}
	m.reportConnected(rc)
	return rc, nil
}

func (m *Manager) reportConnected(rc *RemoteClient) {
	if m.HostPeerConnected != nil {
		m.HostPeerConnected(rc.DeviceID, true)
	}
	if m.OnPeerConnected != nil {
		m.OnPeerConnected(rc.DeviceID, rc.Transport, true)
	}
}

// stillTrustedLocked reports whether deviceID is currently in the trust store
// with public key pub and the manager is open. Caller holds m.mu.
func (m *Manager) stillTrustedLocked(deviceID string, pub ed25519.PublicKey) (rec *TrustedPeer, ok bool) {
	if m.closed {
		return nil, false
	}
	p, found, err := m.Peers.Get(deviceID)
	if err != nil || !found {
		return nil, false
	}
	want, err := p.PubKey()
	if err != nil || subtle.ConstantTimeCompare(want, pub) != 1 {
		return nil, false
	}
	return p, true
}

func (m *Manager) acceptLoop(ctx context.Context, ln net.Listener) {
	for {
		conn, err := ln.Accept()
		if err != nil {
			m.mu.Lock()
			closed := m.closed
			m.mu.Unlock()
			if closed || ctx.Err() != nil {
				return
			}
			continue
		}
		go m.handleInbound(ctx, conn, TransportDirect)
	}
}

func (m *Manager) startRelayLocked(ctx context.Context, relayAddr string) {
	pubB64 := base64.StdEncoding.EncodeToString(m.PrivateKey.Public().(ed25519.PublicKey))
	pres := relay.PeerPresence{
		DeviceID:   m.Identity.ID,
		DeviceName: m.Identity.Device,
		PublicKey:  pubB64,
		Addrs:      m.DirectAddrs(),
	}
	if b := m.AccountBinding(); b != nil {
		// Only send the privacy-preserving SHA-256 AccountKey digest to the blind
		// relay; keep identifying claims (issuer, subject, email) inside the E2EE
		// handshake only.
		pres.AccountKey = b.AccountKey
	}
	rc := &relay.Client{
		RelayAddr:  relayAddr,
		Presence:   pres,
		PrivateKey: m.PrivateKey,
		OnStream: func(stream net.Conn, fromDeviceID string) {
			go m.handleInbound(ctx, stream, TransportRelay)
		},
	}
	m.mu.Lock()
	old := m.relayClient
	m.relayClient = rc
	m.mu.Unlock()
	if old != nil {
		old.Stop()
	}
	rc.Start(ctx)
}

func (m *Manager) handleInbound(ctx context.Context, raw net.Conn, transport string) {
	m.handleInboundFor(ctx, raw, transport, "")
}

func (m *Manager) handleInboundFor(ctx context.Context, raw net.Conn, transport, expectedID string) {
	defer raw.Close()

	// Remote control off still lets trusted devices in: such a session can
	// only carry plugin messages (inboundHandler.Request refuses the rest).

	// A direct connection from a public address must knock in its
	// ClientHello and is rate limited; one that is refused gets no reply at
	// all (docs/mesh-nat-traversal.md §3, INV-N1). So must every punched
	// one, whatever its source: the punch socket is open to anyone who
	// learns its address.
	hsTimeout := 15 * time.Second
	var (
		requireKnock bool
		srcIP        netip.Addr
	)
	switch transport {
	case TransportScreenRelay:
		if expectedID == "" {
			return
		}
		hsTimeout = 6 * time.Second
	case TransportDirect:
		if ip, public := publicSource(raw.RemoteAddr()); public {
			if !m.knock.admit(ip) {
				return
			}
			requireKnock, srcIP = true, ip
			hsTimeout = 8 * time.Second
		}
	case TransportPunched:
		ip := udpAddrPort(raw.RemoteAddr()).Addr()
		if !m.knock.admit(ip) {
			return
		}
		requireKnock, srcIP = true, ip
		hsTimeout = 8 * time.Second
	case TransportAlcoveRelay:
		// From the internet through the signaling service: the source is
		// the phone's public IP as the service saw it.
		ip := netip.IPv4Unspecified()
		if a, ok := raw.RemoteAddr().(relayPeerAddr); ok && a.ip.IsValid() {
			ip = a.ip
		}
		if !m.knock.admit(ip) {
			return
		}
		requireKnock, srcIP = true, ip
		hsTimeout = 8 * time.Second
	}

	hsCtx, hsCancel := context.WithTimeout(ctx, hsTimeout)
	stopCancel := context.AfterFunc(hsCtx, func() { _ = raw.Close() })

	claimRaw, _, acctSec := m.handshakeAuthInfo(false)
	local := meshcrypto.LocalPeer{
		DeviceID:      m.Identity.ID,
		DeviceName:    m.Identity.Device,
		PrivateKey:    m.PrivateKey,
		AuthClaim:     claimRaw,
		DirectAddrs:   m.DirectAddrs(),
		AccountSecret: acctSec,
		RequireKnock:  requireKnock,
	}

	var authorizedPeer TrustedPeer
	sc, err := meshcrypto.HandshakeServer(raw, local, func(remote meshcrypto.RemotePeer) error {
		if transport == TransportScreenRelay {
			// The ticket alone grants no trust or pairing rights.
			m.mu.Lock()
			defer m.mu.Unlock()
			p, ok := m.stillTrustedLocked(remote.DeviceID, remote.PublicKey)
			if remote.DeviceID != expectedID || !ok || p.Role != RoleFull || !m.allowControl {
				return errNoLongerTrusted
			}
			authorizedPeer = *p
			return nil
		}
		peer, err := m.authorizeInbound(hsCtx, remote)
		if err != nil {
			return err
		}
		authorizedPeer = peer
		return nil
	})
	stopCancel()
	hsCancel()
	if requireKnock {
		// Only genuine knock rejections count as abusive failures; transient
		// network timeouts or race-cancelled EOFs must not lock out a paired
		// phone for 10 minutes.
		m.knock.done(srcIP, err == nil || !errors.Is(err, meshcrypto.ErrKnockRejected))
	}
	if err != nil {
		// Knock failures from the internet are scanner noise: not logged.
		if !errors.Is(err, meshcrypto.ErrKnockRejected) {
			if transport == TransportScreenRelay {
				log.Print("mesh: dedicated screen relay handshake failed")
			} else {
				log.Printf("mesh inbound (%s) rejected: %v", transport, err)
			}
			lingerReject(raw)
		}
		return
	}

	sess := &inboundSession{
		peer:      authorizedPeer,
		closer:    sc,
		transport: transport,
		sc:        sc,
		notifyCh:  make(chan notifyItem, 512),
		done:      make(chan struct{}),
	}
	sess.rpc = jsonrpc.New(sc, sc, &inboundHandler{m: m, sess: sess})

	// Register the session against the trust store as it is NOW, not the
	// snapshot taken during authorization: RevokePeer/SetPeerRole/Close/
	// Configure may have run while the ack was being sent (INV-T1/T2, M10).
	m.mu.Lock()
	rec, ok := m.stillTrustedLocked(authorizedPeer.DeviceID, sc.Peer().PublicKey)
	if !ok || (transport == TransportScreenRelay && (!m.allowControl || rec.Role != RoleFull)) {
		m.mu.Unlock()
		_ = sc.Close()
		log.Printf("mesh inbound (%s) dropped: %s is no longer authorized", transport, authorizedPeer.DeviceID)
		return
	}
	sess.peer = *rec
	m.inbound[authorizedPeer.DeviceID] = append(m.inbound[authorizedPeer.DeviceID], sess)
	m.mu.Unlock()
	go sess.runNotifier()
	// The device list shows who is controlling this device right now.
	m.notifyPeersChanged()

	if transport == TransportPunched {
		kind := "QUIC"
		if _, ok := raw.(*webrtcConn); ok {
			kind = "WebRTC"
		} else if _, ok := raw.(*quicStreamConn); ok {
			m.finishPunchTo(udpAddrPort(raw.RemoteAddr()))
		}
		log.Printf("mesh punch: authenticated %s connection", kind)
	}
	if transport == TransportScreenRelay {
		log.Print("mesh: dedicated screen relay connected")
		defer log.Print("mesh: dedicated screen relay disconnected")
	} else if sc.Peer().ReverseRPC && !rec.ControllerOnly {
		// Open the return direction without waiting for the directory refresh.
		m.autoReverse(sess)
	}
	_ = sess.rpc.Serve(ctx)
	m.finishInbound(sess)
}

func (m *Manager) finishInbound(sess *inboundSession) {
	close(sess.done)
	m.mu.Lock()
	id := sess.peer.DeviceID
	list := m.inbound[id]
	for i, s := range list {
		if s == sess {
			m.inbound[id] = append(list[:i], list[i+1:]...)
			break
		}
	}
	if len(m.inbound[id]) == 0 {
		delete(m.inbound, id)
	}
	onClosed, reverse := m.OnInboundClosed, sess.reverse
	m.mu.Unlock()
	_ = sess.close()
	if reverse != nil {
		m.finishOutbound(reverse)
	}
	// Only this session's subscriptions, even if a newer one has started.
	if onClosed != nil {
		onClosed(id, sess.rpc.ID())
	}
	m.notifyPeersChanged()
}

func (m *Manager) authorizeInbound(ctx context.Context, remote meshcrypto.RemotePeer) (TrustedPeer, error) {
	// 1. Already trusted peer (verify exact Ed25519 key match).
	if existing, ok, err := m.Peers.Get(remote.DeviceID); err == nil && ok {
		pub, err := existing.PubKey()
		if err != nil || subtle.ConstantTimeCompare(pub, remote.PublicKey) != 1 {
			return TrustedPeer{}, errors.New("public key does not match trusted record")
		}
		// Refresh connection metadata only if the record still exists; never
		// write the snapshot back (that would resurrect a concurrently revoked
		// device or revert a role change).
		found, err := m.Peers.Touch(existing.DeviceID, existing.PublicKey, remote.DeviceName, remote.DirectAddrs, time.Now().UTC())
		if err != nil || !found {
			return TrustedPeer{}, errors.New("device is not trusted")
		}
		return *existing, nil
	}

	// 2. One-time pairing token (explicit user authorization; also clears prior revocation).
	if remote.PairToken != "" {
		m.mu.Lock()
		ap := m.activePair
		matched := ap != nil &&
			time.Now().UTC().Before(ap.expiresAt) &&
			subtle.ConstantTimeCompare([]byte(ap.token), []byte(remote.PairToken)) == 1
		if matched {
			// Consume one-time token immediately.
			m.activePair = nil
		}
		m.mu.Unlock()
		if matched {
			peer := makeTrustedPeer(
				m.PrivateKey.Public().(ed25519.PublicKey),
				remote.DeviceID,
				remote.DeviceName,
				remote.PublicKey,
				remote.DirectAddrs,
				m.RelayAddr(),
				"pairing-code",
				"",
			)
			peer.ControllerOnly = remote.Controller
			_ = m.Peers.ClearRevoked(remote.DeviceID)
			if err := m.Peers.Upsert(peer); err != nil {
				return TrustedPeer{}, err
			}
			m.notifyPeersChanged()
			return peer, nil
		}
		return TrustedPeer{}, errors.New("invalid or expired pairing token")
	}

	// 3. Same bound identity account (OIDC/OAuth or Email OTP device attestation)
	//    with AutoTrustSameAccount enabled. Explicitly revoked peers cannot
	//    silently rejoin. New logins present issuer-signed device proofs.
	//    Legacy OAuth peers need both the account HMAC and IdP ownership.
	if b := m.AccountBinding(); b != nil && b.AutoTrustSameAccount && m.AllowControl() && len(remote.AuthClaim) > 0 {
		if remote.AccountVerified || b.Claim.Attestation != nil {
			if m.Peers.IsRevoked(remote.DeviceID) {
				return TrustedPeer{}, errors.New("device trust was revoked; re-pair explicitly to restore access")
			}
			var claim auth.SignedAccountClaim
			if err := json.Unmarshal(remote.AuthClaim, &claim); err == nil && claim.Voucher != nil {
				return m.acceptVouched(remote, claim, b)
			} else if err == nil {
				if b.Claim.Attestation != nil && (claim.Attestation == nil || claim.Attestation.Federated != b.Claim.Attestation.Federated) {
					return TrustedPeer{}, errors.New("account device attestation required")
				}
				if !remote.AccountVerified && claim.Attestation == nil {
					return TrustedPeer{}, errors.New("account claim requires zero-knowledge account proof")
				}
				if err := auth.VerifyClaimOwnership(ctx, claim, remote.DeviceID, remote.PublicKey, b.AccountKey); err != nil {
					return TrustedPeer{}, fmt.Errorf("account claim not verified: %w", err)
				}
				if claim.AccountKey == b.AccountKey {
					peer := makeTrustedPeer(
						m.PrivateKey.Public().(ed25519.PublicKey),
						remote.DeviceID,
						remote.DeviceName,
						remote.PublicKey,
						remote.DirectAddrs,
						m.RelayAddr(),
						claim.Provider,
						claim.Display,
					)
					peer.ControllerOnly = remote.Controller
					saved, err := m.saveAccountPeer(ctx, b, peer)
					if err != nil {
						return TrustedPeer{}, err
					}
					m.notifyPeersChanged()
					return saved, nil
				}
			}
		}
	}

	return TrustedPeer{}, errors.New("device is not trusted")
}

func (m *Manager) notifyPeersChanged() {
	if m.OnPeersChanged != nil {
		m.OnPeersChanged()
	}
}

type inboundHandler struct {
	m    *Manager
	sess *inboundSession
}

func (h *inboundHandler) Request(ctx context.Context, method string, params json.RawMessage) (any, error) {
	// SetPeerRole updates sess.peer under m.mu; read it under the same lock.
	h.m.mu.Lock()
	peer := h.sess.peer
	h.m.mu.Unlock()
	if h.sess.transport == TransportScreenRelay && (!screenMethod(method) || peer.Role != RoleFull) {
		return nil, &jsonrpc.Error{Code: jsonrpc.CodeMethodNotFound, Message: "screen-only session"}
	}
	if method == MethodPluginMessage {
		// Not remote control: it only reaches a plugin the user installed
		// and granted mesh, from a full-trust paired desktop.
		return h.m.pluginMessageFor(ctx, peer, params)
	}
	if !h.sess.local && !h.m.AllowControl() {
		return nil, &jsonrpc.Error{Code: -32040, Message: "remote control is disabled on this device"}
	}
	if requiresScreenTransport(method) && !h.sess.canStreamScreen() {
		return nil, &jsonrpc.Error{Code: -32042, Message: "普通中继不传输远程桌面，请更新手机端并使用直连、打洞或高速中继"}
	}
	if method == MethodPing {
		if peer.Role == RoleFull && !h.sess.local && h.sess.transport != TransportScreenRelay {
			var p struct {
				Traversal bool `json:"traversal"`
			}
			if json.Unmarshal(params, &p) == nil && p.Traversal {
				return map[string]any{"ok": true, "stunIPv4": h.m.privateSTUN()}, nil
			}
		}
		return map[string]any{"ok": true}, nil
	}
	if method == MethodAccountGrant {
		// Answered by the mesh itself: whether the user handed this
		// desktop's account to the phone is decided here, on the desktop.
		return h.m.accountGrantFor(peer), nil
	}
	if peer.Role == RoleReadOnly && !IsReadOnlyMethod(method) {
		return nil, &jsonrpc.Error{Code: -32041, Message: "peer has read-only permission"}
	}
	if h.m.Handler == nil {
		return nil, &jsonrpc.Error{Code: jsonrpc.CodeMethodNotFound, Message: "remote handler not ready"}
	}
	result, err := h.m.Handler.HandleRemoteRequest(ctx, peer, method, params)
	if err == nil && method == MethodScreenList {
		if list, ok := result.(ScreenListResponse); ok && list.Supported {
			list.ScreenRelay = h.screenOffer(ctx, peer, params)
			return list, nil
		}
	}
	return result, err
}

// Keep a viewer's lifetime and inputs in wire order. An immediate close
// must not overtake a pending start, or a final release cross into a new view.
// Other RPCs, including chat, remain independent.
func (h *inboundHandler) InOrder(method string) bool {
	return method == MethodScreenInput || method == MethodScreenStart || method == MethodScreenStop || method == MethodScreenFocus
}

func (h *inboundHandler) Notify(method string, params json.RawMessage) {
	h.NotifyOrdered(context.Background(), method, params)
}

func (h *inboundHandler) NotifyOrdered(ctx context.Context, method string, params json.RawMessage) {
	if method == MethodScreenInput {
		// Use the request path's authorization without holding m.mu here.
		// AllowControl takes that same lock. Notifications need no reply.
		if h.m != nil && h.sess != nil {
			_, _ = h.Request(ctx, method, params)
		}
		return
	}
	h.m.mu.Lock()
	rc := h.sess.reverse
	active := rc != nil && h.m.outbound[rc.DeviceID] == rc
	h.m.mu.Unlock()
	if active {
		clientNotifyHandler{m: h.m, deviceID: rc.DeviceID}.Notify(method, params)
	}
}

type clientNotifyHandler struct {
	m        *Manager
	deviceID string
}

func (h clientNotifyHandler) Request(context.Context, string, json.RawMessage) (any, error) {
	return nil, &jsonrpc.Error{Code: jsonrpc.CodeMethodNotFound, Message: "unsupported"}
}

func (h clientNotifyHandler) Notify(method string, params json.RawMessage) {
	if h.m.HostNotification != nil {
		h.m.HostNotification(RemoteNotification{DeviceID: h.deviceID, Method: method, Params: params})
	}
	if h.m.OnNotification != nil {
		h.m.OnNotification(RemoteNotification{
			DeviceID: h.deviceID,
			Method:   method,
			Params:   params,
		})
	}
}
