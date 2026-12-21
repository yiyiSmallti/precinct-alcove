package mesh

import (
	"context"
	"encoding/json"
	"slices"

	"github.com/yiyiSmallti/precinct-alcove/internal/jsonrpc"
)

// Both directions use the same JSON-RPC reader, with separate request IDs
// per caller. Advertising support in the encrypted handshake does not
// subscribe the peer to this dialer's notifications.
const methodReverseOpen = "remote.reverse.open"

// Caller holds m.mu. A reverse session is never itself a candidate.
func (m *Manager) reverseCandidateLocked(id string) *inboundSession {
	var best *inboundSession
	for _, s := range m.inbound[id] {
		if s.transport == TransportScreenRelay || s.sc == nil || s.peer.ControllerOnly || !s.sc.Peer().ReverseRPC {
			continue
		}
		best = s
		if s.transport == TransportDirect || s.transport == TransportPunched {
			break
		}
	}
	return best
}

func (m *Manager) connectReverse(ctx context.Context, s *inboundSession) (*RemoteClient, error) {
	if err := s.rpc.Call(ctx, methodReverseOpen, nil, nil); err != nil {
		return nil, err
	}
	rc := remoteClient(s.sc, s.transport)
	rc.rpc = s.rpc
	m.mu.Lock()
	if existing := m.outbound[rc.DeviceID]; existing != nil {
		m.mu.Unlock()
		return existing, nil
	}
	p, ok := m.stillTrustedLocked(rc.DeviceID, s.sc.Peer().PublicKey)
	if !ok || p.ControllerOnly || !slices.Contains(m.inbound[rc.DeviceID], s) || s.reverse != nil {
		m.mu.Unlock()
		return nil, errNoLongerTrusted
	}
	s.reverse = rc
	m.outbound[rc.DeviceID] = rc
	delete(m.lastErr, rc.DeviceID)
	m.mu.Unlock()
	m.reportConnected(rc)
	return rc, nil
}

// desktopHandler serves requests on a connection this computer dialed.
// Only a registered, still-trusted desktop can open the reverse direction.
type desktopHandler struct {
	clientNotifyHandler
	rc      *RemoteClient
	reverse *inboundSession // guarded by m.mu
}

func (h *desktopHandler) Request(ctx context.Context, method string, params json.RawMessage) (any, error) {
	if method == methodReverseOpen {
		// The peer may ask immediately after the handshake, before the
		// pairing flow has finished writing its trust record.
		select {
		case <-h.rc.ready:
		case <-h.rc.rpc.Done():
			return nil, jsonrpc.ErrClosed
		}
	}
	m := h.m
	m.mu.Lock()
	if m.outbound[h.deviceID] != h.rc {
		m.mu.Unlock()
		return nil, jsonrpc.ErrClosed
	}
	if !m.allowControl {
		m.mu.Unlock()
		return nil, &jsonrpc.Error{Code: -32040, Message: "remote control is disabled on this device"}
	}
	if method == methodReverseOpen && h.reverse == nil {
		p, ok := m.stillTrustedLocked(h.deviceID, h.rc.sc.Peer().PublicKey)
		if !ok || p.ControllerOnly {
			m.mu.Unlock()
			return nil, errNoLongerTrusted
		}
		select {
		case <-h.rc.rpc.Done():
			m.mu.Unlock()
			return nil, jsonrpc.ErrClosed
		default:
		}
		s := &inboundSession{
			peer: *p, closer: h.rc.sc, transport: h.rc.Transport, rpc: h.rc.rpc,
			notifyCh: make(chan notifyItem, 128), done: make(chan struct{}),
		}
		h.reverse = s
		m.inbound[h.deviceID] = append(m.inbound[h.deviceID], s)
		m.mu.Unlock()
		go s.runNotifier()
		m.notifyPeersChanged()
		return nil, nil
	}
	s := h.reverse
	m.mu.Unlock()
	if s == nil {
		return nil, errNoLongerTrusted
	}
	if method == methodReverseOpen {
		return nil, nil
	}
	return (&inboundHandler{m: m, sess: s}).Request(ctx, method, params)
}
