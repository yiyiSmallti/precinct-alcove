package mesh

import (
	"context"
	"errors"
	"log"
	"net"
	"net/netip"
	"strings"
	"sync"
	"time"

	"github.com/pion/datachannel"
	"github.com/pion/logging"
	"github.com/pion/transport/v5"
	"github.com/pion/transport/v5/stdnet"
	"github.com/pion/webrtc/v4"
)

const (
	webrtcDataChannelLabel = "alcove"
	webrtcGatherTimeout    = 3500 * time.Millisecond
	webrtcOpenTimeout      = 20 * time.Second
	webrtcWriteChunkSize   = 16 * 1024
	webrtcReadBufSize      = 64 * 1024
)

// Pion uses wildcard UDP sockets for server-reflexive candidates. Filtering
// host candidates alone does not scope those sockets to the physical route.
type iceNet struct {
	*stdnet.Net
	path netPath
}

func (n *iceNet) ResolveUDPAddr(network, address string) (*net.UDPAddr, error) {
	if network == "udp4" && address == DefaultSTUNServer {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		if servers := resolveSTUN(ctx, address, n.path, true); len(servers) > 0 {
			return net.UDPAddrFromAddrPort(servers[0]), nil
		}
		return nil, errors.New("no physical STUN route")
	}
	a, err := n.Net.ResolveUDPAddr(network, address)
	if err == nil && isFakeIP(a.AddrPort().Addr()) {
		return nil, errors.New("fake STUN address")
	}
	return a, err
}

func (n *iceNet) ListenUDP(network string, addr *net.UDPAddr) (transport.UDPConn, error) {
	lc := net.ListenConfig{Control: n.path.bindControl()}
	pc, err := lc.ListenPacket(context.Background(), network, addr.String())
	if err != nil {
		return nil, err
	}
	return pc.(*net.UDPConn), nil
}

// newWebRTCAPI creates a pure-Go pion/webrtc API with detached DataChannels
// so each channel exposes a standard io.ReadWriteCloser for alcove-e2ee/1.
func newWebRTCAPI() *webrtc.API {
	var se webrtc.SettingEngine
	se.DetachDataChannels()
	path := detectNetPath()
	if path.Tunnel != "" && path.PhysIndex != 0 {
		if base, err := stdnet.NewNet(); err == nil {
			se.SetNet(&iceNet{base, path})
		}
	}
	// Library errors can contain private STUN endpoints.
	se.LoggerFactory = &logging.DefaultLoggerFactory{DefaultLogLevel: logging.LogLevelDisabled}
	se.SetInterfaceFilter(func(name string) bool { return !isTunnelName(name) && (path.Phys == "" || path.Phys == name) })
	se.SetIPFilter(func(ip net.IP) bool { a, ok := netip.AddrFromSlice(ip); return ok && !isFakeIP(a) })
	// Keep ICE consent / keepalive responsive on mobile NATs.
	se.SetICETimeouts(15*time.Second, 25*time.Second, 2*time.Second)
	return webrtc.NewAPI(webrtc.WithSettingEngine(se))
}

func webrtcConfig(stunServer string) webrtc.Configuration {
	var urls []string
	if s := strings.TrimSpace(stunServer); s != "" {
		if !strings.HasPrefix(s, "stun:") {
			s = "stun:" + s
		}
		urls = append(urls, s)
	}
	if len(urls) == 0 {
		urls = []string{"stun:" + DefaultSTUNServer}
	}
	return webrtc.Configuration{
		ICEServers: []webrtc.ICEServer{{URLs: urls}},
	}
}

// waitICEGathering waits for ICE candidate gathering to finish or for timeout
// (whichever comes first) so slow/unreachable interfaces never stall signaling.
func waitICEGathering(ctx context.Context, pc *webrtc.PeerConnection, timeout time.Duration) {
	done := webrtc.GatheringCompletePromise(pc)
	t := time.NewTimer(timeout)
	defer t.Stop()
	select {
	case <-done:
	case <-t.C:
	case <-ctx.Done():
	}
}

// answerWebRTCOffer accepts a sealed WebRTC SDP offer from a phone, gathers
// ICE candidates using the free STUN server, returns the local answer SDP,
// and hands the detached DataChannel stream to m.handleInbound when it opens.
func (m *Manager) answerWebRTCOffer(ctx context.Context, offerSDP, peerIP string) (string, error) {
	return m.webRTCAnswer(ctx, offerSDP, peerIP, nil)
}

func (m *Manager) webRTCAnswer(ctx context.Context, offerSDP, peerIP string, ice *iceExchange) (string, error) {
	api := newWebRTCAPI()
	cfg := webrtcConfig(m.stunServer())
	if host := m.privateSTUN(); host != "" {
		cfg.ICEServers[0].URLs = append(cfg.ICEServers[0].URLs, "stun:"+host+":29445", "stun:"+host+":3478")
	}
	pc, err := api.NewPeerConnection(cfg)
	if err != nil {
		return "", err
	}

	opened := make(chan struct{})
	var openOnce sync.Once
	markOpened := func() { openOnce.Do(func() { close(opened) }) }

	remoteAddr := parsePeerUDPAddr(peerIP)

	pc.OnDataChannel(func(dc *webrtc.DataChannel) {
		if dc.Label() != webrtcDataChannelLabel {
			_ = dc.Close()
			return
		}
		dc.OnOpen(func() {
			raw, err := dc.Detach()
			if err != nil {
				log.Printf("mesh webrtc: detach failed: %v", err)
				_ = pc.Close()
				return
			}
			markOpened()
			conn := newWebRTCConn(pc, raw, remoteAddr)
			go m.handleInbound(ctx, conn, TransportPunched)
		})
	})

	pc.OnICEConnectionStateChange(func(state webrtc.ICEConnectionState) {
		if state == webrtc.ICEConnectionStateFailed || state == webrtc.ICEConnectionStateClosed {
			_ = pc.Close()
		}
	})

	if err := pc.SetRemoteDescription(webrtc.SessionDescription{
		Type: webrtc.SDPTypeOffer,
		SDP:  offerSDP,
	}); err != nil {
		_ = pc.Close()
		return "", err
	}

	answer, err := pc.CreateAnswer(nil)
	if err != nil {
		_ = pc.Close()
		return "", err
	}
	if ice != nil {
		ice.gather(pc, opened)
	}
	if err := pc.SetLocalDescription(answer); err != nil {
		_ = pc.Close()
		return "", err
	}

	localDesc := &answer
	if ice == nil {
		waitICEGathering(ctx, pc, webrtcGatherTimeout)
		localDesc = pc.LocalDescription()
	}
	if localDesc == nil || localDesc.SDP == "" {
		_ = pc.Close()
		return "", errors.New("webrtc: empty local answer SDP")
	}

	// Reap the PeerConnection if the DataChannel never opens in time.
	go func() {
		t := time.NewTimer(webrtcOpenTimeout)
		defer t.Stop()
		select {
		case <-opened:
		case <-t.C:
			_ = pc.Close()
		case <-ctx.Done():
			_ = pc.Close()
		}
	}()

	return localDesc.SDP, nil
}

// webrtcOfferSession holds a client-side WebRTC PeerConnection created before
// sending the SDP offer, ready to complete once the peer's answer SDP arrives.
type webrtcOfferSession struct {
	pc       *webrtc.PeerConnection
	offerSDP string
	openCh   chan datachannel.ReadWriteCloser
	errCh    chan error
}

// startWebRTCOffer creates a PeerConnection + "alcove" DataChannel and gathers
// ICE candidates for the offer SDP.
func startWebRTCOffer(ctx context.Context, stunServer string) (*webrtcOfferSession, error) {
	api := newWebRTCAPI()
	pc, err := api.NewPeerConnection(webrtcConfig(stunServer))
	if err != nil {
		return nil, err
	}
	ordered := true
	dc, err := pc.CreateDataChannel(webrtcDataChannelLabel, &webrtc.DataChannelInit{
		Ordered: &ordered,
	})
	if err != nil {
		_ = pc.Close()
		return nil, err
	}

	s := &webrtcOfferSession{
		pc:     pc,
		openCh: make(chan datachannel.ReadWriteCloser, 1),
		errCh:  make(chan error, 1),
	}

	dc.OnOpen(func() {
		raw, err := dc.Detach()
		if err != nil {
			select {
			case s.errCh <- err:
			default:
			}
			return
		}
		select {
		case s.openCh <- raw:
		default:
			_ = raw.Close()
		}
	})

	pc.OnICEConnectionStateChange(func(state webrtc.ICEConnectionState) {
		if state == webrtc.ICEConnectionStateFailed || state == webrtc.ICEConnectionStateClosed {
			select {
			case s.errCh <- errors.New("webrtc ICE failed"):
			default:
			}
		}
	})

	offer, err := pc.CreateOffer(nil)
	if err != nil {
		_ = pc.Close()
		return nil, err
	}
	if err := pc.SetLocalDescription(offer); err != nil {
		_ = pc.Close()
		return nil, err
	}

	waitICEGathering(ctx, pc, webrtcGatherTimeout)
	localDesc := pc.LocalDescription()
	if localDesc == nil || localDesc.SDP == "" {
		_ = pc.Close()
		return nil, errors.New("webrtc: empty local offer SDP")
	}
	s.offerSDP = localDesc.SDP
	return s, nil
}

// acceptAnswer applies the remote answer SDP and waits until the DataChannel opens.
func (s *webrtcOfferSession) acceptAnswer(ctx context.Context, answerSDP, peerIP string) (net.Conn, error) {
	if err := s.pc.SetRemoteDescription(webrtc.SessionDescription{
		Type: webrtc.SDPTypeAnswer,
		SDP:  answerSDP,
	}); err != nil {
		_ = s.pc.Close()
		return nil, err
	}
	select {
	case raw := <-s.openCh:
		return newWebRTCConn(s.pc, raw, parsePeerUDPAddr(peerIP)), nil
	case err := <-s.errCh:
		_ = s.pc.Close()
		return nil, err
	case <-ctx.Done():
		_ = s.pc.Close()
		return nil, ctx.Err()
	}
}

func (s *webrtcOfferSession) close() {
	_ = s.pc.Close()
}

func parsePeerUDPAddr(ipStr string) *net.UDPAddr {
	if ip, err := netip.ParseAddr(strings.TrimSpace(ipStr)); err == nil {
		return net.UDPAddrFromAddrPort(netip.AddrPortFrom(ip.Unmap(), 0))
	}
	return &net.UDPAddr{IP: net.IPv4zero, Port: 0}
}

// webrtcConn adapts a detached pion DataChannel + PeerConnection to net.Conn.
// It buffers message-oriented SCTP reads into a byte stream and chunks large
// writes, and closing it tears down the entire PeerConnection (INV-C6).
type webrtcConn struct {
	pc     *webrtc.PeerConnection
	raw    datachannel.ReadWriteCloser
	remote net.Addr

	rmu     sync.Mutex
	readBuf []byte
	scratch []byte

	wmu    sync.Mutex
	closed chan struct{}
	once   sync.Once
}

func newWebRTCConn(pc *webrtc.PeerConnection, raw datachannel.ReadWriteCloser, remote net.Addr) *webrtcConn {
	return &webrtcConn{
		pc:      pc,
		raw:     raw,
		remote:  remote,
		scratch: make([]byte, webrtcReadBufSize),
		closed:  make(chan struct{}),
	}
}

func (c *webrtcConn) Read(p []byte) (int, error) {
	c.rmu.Lock()
	defer c.rmu.Unlock()

	if len(c.readBuf) > 0 {
		n := copy(p, c.readBuf)
		c.readBuf = c.readBuf[n:]
		return n, nil
	}
	for {
		n, err := c.raw.Read(c.scratch)
		if n > 0 {
			copied := copy(p, c.scratch[:n])
			if copied < n {
				c.readBuf = append(c.readBuf[:0], c.scratch[copied:n]...)
			}
			return copied, nil
		}
		if err != nil {
			return 0, err
		}
	}
}

func (c *webrtcConn) Write(p []byte) (int, error) {
	c.wmu.Lock()
	defer c.wmu.Unlock()

	select {
	case <-c.closed:
		return 0, net.ErrClosed
	default:
	}

	written := 0
	for len(p) > 0 {
		chunk := p
		if len(chunk) > webrtcWriteChunkSize {
			chunk = p[:webrtcWriteChunkSize]
		}
		n, err := c.raw.Write(chunk)
		written += n
		if err != nil {
			return written, err
		}
		p = p[n:]
	}
	return written, nil
}

func (c *webrtcConn) Close() error {
	var err error
	c.once.Do(func() {
		close(c.closed)
		_ = c.raw.Close()
		err = c.pc.Close()
	})
	return err
}

func (c *webrtcConn) LocalAddr() net.Addr              { return &net.UDPAddr{IP: net.IPv4zero, Port: 0} }
func (c *webrtcConn) RemoteAddr() net.Addr             { return c.remote }
func (c *webrtcConn) SetDeadline(time.Time) error      { return nil }
func (c *webrtcConn) SetReadDeadline(time.Time) error  { return nil }
func (c *webrtcConn) SetWriteDeadline(time.Time) error { return nil }
