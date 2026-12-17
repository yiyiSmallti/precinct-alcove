package mesh

import (
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/mesh/auth"
	"github.com/yiyiSmallti/precinct-alcove/internal/mesh/relay"
)

// Each binding has its own discovery lifetime. Directory entries, including
// encrypted LAN announcements, are hints only. The handshake proves ownership.
type accountDiscovery struct {
	ctx     context.Context
	cancel  context.CancelFunc
	binding *auth.AccountBinding
	list    chan struct{}
	found   chan accountTarget
}

type accountTarget struct {
	relay.PeerPresence
	signal string
}

func (d *accountDiscovery) listNow() {
	select {
	case d.list <- struct{}{}:
	default:
	}
}

func (m *Manager) syncDiscovery() {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.discovery != nil {
		m.discovery.cancel()
		m.discovery = nil
	}
	if m.closed || m.baseCtx == nil || !m.allowControl || m.binding == nil || !m.binding.AutoTrustSameAccount {
		return
	}
	ctx, cancel := context.WithCancel(m.baseCtx)
	d := &accountDiscovery{ctx: ctx, cancel: cancel, binding: m.binding, list: make(chan struct{}, 1), found: make(chan accountTarget, 64)}
	m.discovery = d
	go d.run(m)
	if m.punch.enabled {
		go d.groups(m)
		if m.punch.group == "listed" {
			d.listNow()
		}
	}
	if m.relayAddr != "" {
		go d.relayPeers(m)
	}
	if m.ln != nil {
		go d.lan(m, m.ln.Addr().String())
	}
}

func (d *accountDiscovery) offer(p accountTarget) {
	select {
	case d.found <- p:
	case <-d.ctx.Done():
	}
}

func (d *accountDiscovery) groups(m *Manager) {
	// Up to 16 computers share a 30 lists/minute budget. A new arrival
	// lists immediately and opens both directions, so idle polls can be slow.
	t := time.NewTimer(time.Minute)
	defer t.Stop()
	for {
		select {
		case <-d.ctx.Done():
			return
		case <-d.list:
		case <-t.C:
		}
		list, err := m.ListGroupDevices(d.ctx)
		if err == nil {
			for _, p := range list {
				d.offer(accountTarget{PeerPresence: relay.PeerPresence{DeviceID: p.DeviceID, PublicKey: p.PublicKey}, signal: m.SignalURL()})
			}
		}
		t.Reset(time.Minute)
	}
}

func (d *accountDiscovery) relayPeers(m *Manager) {
	t := time.NewTimer(2 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-d.ctx.Done():
			return
		case <-t.C:
		}
		list, err := m.DiscoverAccountPeers(d.ctx)
		if err == nil {
			for _, p := range list {
				// The relay doesn't authenticate advertised IPs. Only dial
				// addresses learned over LAN or in a verified handshake.
				p.Addrs = nil
				d.offer(accountTarget{PeerPresence: p})
			}
		}
		t.Reset(20 * time.Second)
	}
}

func (d *accountDiscovery) run(m *Manager) {
	active := make(map[string]bool)
	done := make(chan string, 4)
	for {
		var next <-chan accountTarget
		if len(active) < cap(done) {
			next = d.found
		}
		select {
		case <-d.ctx.Done():
			return
		case id := <-done:
			delete(active, id)
		case p := <-next:
			id := p.DeviceID
			if id == "" || id == m.Identity.ID || active[id] {
				continue
			}
			m.mu.Lock()
			connected := m.outbound[id] != nil
			m.mu.Unlock()
			if connected || m.Peers.IsRevoked(id) {
				continue
			}
			active[id] = true
			go func() {
				defer func() { done <- id }()
				// Stagger simultaneous logins, without relying on the other
				// end seeing our announcement or having a reachable listener.
				if m.Identity.ID > id {
					select {
					case <-d.ctx.Done():
						return
					case <-time.After(time.Second):
					}
				}
				ctx, cancel := context.WithTimeout(d.ctx, 25*time.Second)
				defer cancel()
				_, err := m.connectAccount(ctx, d.binding, p.PeerPresence, p.signal)
				if err != nil && d.ctx.Err() == nil {
					m.mu.Lock()
					if m.discovery == d && m.outbound[id] == nil && !m.Peers.IsRevoked(id) {
						m.lastErr[id] = err.Error()
					}
					m.mu.Unlock()
				}
			}()
		}
	}
}

func (m *Manager) autoReverse(s *inboundSession) {
	m.mu.Lock()
	d := m.discovery
	m.mu.Unlock()
	if d == nil {
		return
	}
	remote := s.sc.Peer()
	var claim auth.SignedAccountClaim
	if json.Unmarshal(remote.AuthClaim, &claim) != nil || claim.AccountKey != d.binding.AccountKey {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(d.ctx, 15*time.Second)
		defer cancel()
		if !remote.AccountVerified && (claim.Attestation == nil || auth.VerifyClaimOwnership(ctx, claim, remote.DeviceID, remote.PublicKey, d.binding.AccountKey) != nil) {
			return
		}
		if ctx.Err() == nil {
			_, _ = m.connectReverse(ctx, s)
		}
	}()
}

// connectAccount is shared by manual discovery, login and background refresh.
// A pinned key cannot be replaced by the directory, even during a reconnect.
func (m *Manager) connectAccount(ctx context.Context, b *auth.AccountBinding, p relay.PeerPresence, signal string) (*RemoteClient, error) {
	if b == nil {
		return nil, errors.New("尚未绑定身份账号")
	}
	pub, err := base64.StdEncoding.DecodeString(p.PublicKey)
	if err != nil || len(pub) != ed25519.PublicKeySize || p.DeviceID == "" || p.DeviceID == m.Identity.ID {
		return nil, errors.New("目标设备身份无效")
	}
	if m.Peers.IsRevoked(p.DeviceID) {
		return nil, errors.New("这台设备的信任已被撤销，需要重新配对")
	}
	old, ok, err := m.Peers.Get(p.DeviceID)
	if err != nil {
		return nil, err
	}
	if ok {
		if old.PublicKey != p.PublicKey || old.ControllerOnly {
			return nil, errNoLongerTrusted
		}
		if len(p.Addrs) == 0 {
			p.Addrs = old.DirectAddrs
		}
	}
	m.mu.Lock()
	existing, back := m.outbound[p.DeviceID], m.reverseCandidateLocked(p.DeviceID)
	m.mu.Unlock()
	if existing != nil {
		if !ok || existing.Transport == TransportLocal {
			return nil, errNoLongerTrusted
		}
		return existing, nil
	}
	if back != nil {
		return m.connectReverse(ctx, back)
	}
	addr := m.RelayAddr()
	rc, err := m.dialAndHandshake(ctx, p.DeviceID, p.Addrs, addr, signal, "", pub, !ok)
	if err != nil {
		return nil, err
	}
	addrs := rc.sc.Peer().DirectAddrs
	if len(addrs) == 0 {
		addrs = p.Addrs
	}
	peer := makeTrustedPeer(m.PrivateKey.Public().(ed25519.PublicKey), rc.DeviceID, rc.DeviceName, rc.sc.Peer().PublicKey, addrs, addr, b.Provider, b.Display)
	peer.Signal = signal
	if _, err = m.saveAccountPeer(ctx, b, peer); err != nil {
		_ = rc.Close()
		return nil, err
	}
	rc, err = m.storeOutboundUnlessConnected(rc)
	m.notifyPeersChanged()
	return rc, err
}

// Serialize account changes with the final trust check. The store lock also
// covers revocation, role edits and a simultaneous inbound handshake.
func (m *Manager) saveAccountPeer(ctx context.Context, b *auth.AccountBinding, p TrustedPeer) (TrustedPeer, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if ctx.Err() != nil || m.closed || m.binding == nil || m.binding.AccountKey != b.AccountKey || !m.binding.BoundAt.Equal(b.BoundAt) {
		return TrustedPeer{}, errNoLongerTrusted
	}
	return m.Peers.saveAccountPeer(p)
}
