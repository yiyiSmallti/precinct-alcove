package mesh

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/fsutil"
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
		MethodScreenWindows, MethodScreenFocus, MethodScreenClipboardGet, MethodScreenClipboardSet:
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
	if json.Unmarshal(params, &req) != nil || !req.Want {
		return nil
	}
	addr, err := h.m.ScreenRelayAddress()
	if err != nil || addr == "" {
		return nil
	}
	return h.m.prepareScreenRelay(ctx, peer.DeviceID, addr)
}

// Use the same checks when editing, testing and offering a dedicated relay.
// Do not resolve hostnames or send a phone to a local or carrier NAT address.
func ValidScreenRelayAddress(value string) bool {
	ap, err := netip.ParseAddrPort(strings.TrimSpace(value))
	if err != nil || !ap.Addr().Is4() || !isPublicIPv4(ap.Addr()) || ap.Port() == 0 || ap.String() != strings.TrimSpace(value) {
		return false
	}
	b := ap.Addr().As4()
	return b[0] != 0 && b[0] < 224 && !(b[0] == 100 && b[1] >= 64 && b[1] <= 127)
}

func (m *Manager) screenRelayPath() (string, error) {
	if m.Peers == nil || m.Peers.Path == "" {
		return "", errors.New("screen relay settings unavailable")
	}
	return filepath.Join(filepath.Dir(m.Peers.Path), "screen-relay.addr"), nil
}

var errScreenRelayAddress = errors.New("invalid screen relay address")

// ScreenRelayAddress reads the existing opt-in file. Errors and diagnostics
// never contain the supplied endpoint, keys or reservation.
func (m *Manager) ScreenRelayAddress() (string, error) {
	path, err := m.screenRelayPath()
	if err != nil {
		return "", err
	}
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", errors.New("screen relay settings unreadable")
	}
	addr := strings.TrimSpace(string(data))
	if addr != "" && !ValidScreenRelayAddress(addr) {
		return "", errScreenRelayAddress
	}
	return addr, nil
}

// SetScreenRelayAddress takes effect on the next offer. Existing streams
// and the relay for ordinary traffic are left alone.
func (m *Manager) SetScreenRelayAddress(value string) error {
	path, err := m.screenRelayPath()
	if err != nil {
		return err
	}
	addr := strings.TrimSpace(value)
	if addr == "" {
		err = os.Remove(path)
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
	} else {
		if !ValidScreenRelayAddress(addr) {
			return errScreenRelayAddress
		}
		err = fsutil.WriteFile(path, []byte(addr+"\n"), 0o600)
	}
	if err != nil {
		return errors.New("screen relay settings could not be saved")
	}
	return nil
}

// TestScreenRelay registers this computer once without saving anything,
// opening a viewer or requesting a screen capture.
func (m *Manager) TestScreenRelay(ctx context.Context, value string) error {
	if !ValidScreenRelayAddress(value) {
		return errScreenRelayAddress
	}
	return m.checkScreenRegistration(ctx, strings.TrimSpace(value))
}

func (m *Manager) checkScreenRegistration(ctx context.Context, addr string) error {
	ctx, cancel := context.WithTimeout(ctx, 2500*time.Millisecond)
	defer cancel()
	_, c, err := relay.PrepareScreen(ctx, addr, m.PrivateKey)
	if err != nil {
		return errors.New("screen relay registration unavailable")
	}
	_ = c.Close()
	return nil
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
