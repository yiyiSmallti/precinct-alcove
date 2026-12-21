package mesh

import (
	"context"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/pion/webrtc/v4"
)

// Per-installation opt-in. Only share over an authenticated full-control
// connection. Never put the address in an invite, a log or the Worker.
func (m *Manager) privateSTUN() string {
	if m.Peers == nil || m.Peers.Path == "" || m.stunServer() != DefaultSTUNServer || !m.PunchEnabled() {
		return ""
	}
	b, err := os.ReadFile(filepath.Join(filepath.Dir(m.Peers.Path), "stun.ip"))
	if err != nil {
		return ""
	}
	ip, err := netip.ParseAddr(strings.TrimSpace(string(b)))
	if err != nil || !publicMapping(ip) {
		return ""
	}
	return ip.String()
}

const maxICE = 16

type iceExchange struct {
	pc       *webrtc.PeerConnection
	opened   <-chan struct{}
	local    chan string
	incoming chan []byte
}

func newICEExchange() *iceExchange {
	return &iceExchange{local: make(chan string, maxICE), incoming: make(chan []byte, maxICE)}
}

func (x *iceExchange) gather(pc *webrtc.PeerConnection, opened <-chan struct{}) {
	x.pc, x.opened = pc, opened
	pc.OnICECandidate(func(c *webrtc.ICECandidate) {
		var value string
		if c != nil {
			value = c.ToJSON().Candidate
		}
		select {
		case x.local <- value:
		default:
		}
	})
}

// Exchange only for this authenticated signal socket and SID. Neither
// candidate handling nor a stalled peer may block the desktop read loop.
func (x *iceExchange) exchange(ctx context.Context, ws *wsConn, keys signalKeys, sid []byte) {
	timer := time.NewTimer(9 * time.Second)
	defer timer.Stop()
	seen := map[string]bool{}
	sent := 0
	remoteDone := false
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
			return
		case <-x.opened:
			return
		case v := <-x.local:
			if sent >= maxICE || len(v) > 1024 {
				continue
			}
			sealed, err := keys.seal("ice-down", sid, candidateList{V: signalVersion, TS: time.Now().Unix(), Addrs: []string{}, SDP: v}, nil)
			if err != nil || len(sealed) > 2048 {
				continue
			}
			if ws.send(sigMsg{T: "ice", SID: sid, Sealed: sealed}) != nil {
				return
			}
			sent++
		case blob := <-x.incoming:
			if remoteDone || len(seen) >= maxICE {
				continue
			}
			cand, _, err := keys.open("ice-up", sid, blob, time.Now())
			if err != nil || seen[cand.SDP] || len(cand.SDP) > 1024 || strings.ContainsAny(cand.SDP, "\r\n\x00") {
				continue
			}
			seen[cand.SDP] = true
			remoteDone = cand.SDP == ""
			_ = x.pc.AddICECandidate(webrtc.ICECandidateInit{Candidate: cand.SDP})
		}
	}
}
