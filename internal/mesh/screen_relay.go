package mesh

import (
	"context"
	"encoding/json"
	"log"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/mesh/relay"
)

const TransportScreenRelay = "screen-relay"

type ScreenRelayOffer struct {
	Address string `json:"address"`
	Ticket  string `json:"ticket"`
}

func screenMethod(method string) bool {
	switch method {
	case MethodPing, MethodScreenList, MethodScreenStart, MethodScreenStop, MethodScreenInput, MethodScreenKeyframe,
		MethodScreenWindows, MethodScreenClipboardGet, MethodScreenClipboardSet:
		return true
	}
	return false
}

// Only an already authorized, relayed viewer can request a separate stream.
// This opt-in is local to the host. Never use its address for general RPC.
func (h *inboundHandler) screenOffer(ctx context.Context, peer TrustedPeer, params json.RawMessage) *ScreenRelayOffer {
	if peer.Role != RoleFull || h.sess.local || (h.sess.transport != TransportRelay && h.sess.transport != TransportAlcoveRelay) {
		return nil
	}
	var req struct {
		Want bool `json:"wantScreenRelay"`
	}
	if json.Unmarshal(params, &req) != nil || !req.Want || h.m.Peers == nil || h.m.Peers.Path == "" {
		return nil
	}
	data, err := os.ReadFile(filepath.Join(filepath.Dir(h.m.Peers.Path), "screen-relay.addr"))
	if err != nil {
		return nil
	}
	ap, err := netip.ParseAddrPort(strings.TrimSpace(string(data)))
	if err != nil || !ap.Addr().Is4() || !isPublicIPv4(ap.Addr()) || ap.Port() == 0 {
		return nil
	}
	// Match the viewer's public IPv4 checks, including carrier NAT.
	b := ap.Addr().As4()
	if b[0] == 0 || b[0] >= 224 || (b[0] == 100 && b[1] >= 64 && b[1] <= 127) {
		return nil
	}
	return h.m.prepareScreenRelay(ctx, peer.DeviceID, ap.String())
}

func (m *Manager) prepareScreenRelay(ctx context.Context, deviceID, addr string) *ScreenRelayOffer {
	m.mu.Lock()
	base := m.baseCtx
	m.mu.Unlock()
	if base == nil || base.Err() != nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, 2500*time.Millisecond)
	defer cancel()
	ticket, c, err := relay.PrepareScreen(ctx, addr, m.PrivateKey)
	if err != nil {
		log.Print("mesh: screen relay reservation unavailable")
		return nil
	}
	go func() {
		defer c.Close()
		stop := context.AfterFunc(base, func() { _ = c.Close() })
		defer stop()
		if relay.AwaitScreen(c) == nil {
			m.handleInboundFor(base, c, TransportScreenRelay, deviceID)
		}
	}()
	return &ScreenRelayOffer{Address: addr, Ticket: ticket}
}
