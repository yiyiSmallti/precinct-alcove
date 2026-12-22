package mesh

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/pion/webrtc/v4"
)

func TestTrickleICEAnswer(t *testing.T) {
	host, _ := newInvManager(t, "ice-host")
	defer host.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	phone, err := startWebRTCOffer(ctx, "")
	if err != nil {
		t.Fatal(err)
	}
	defer phone.close()
	x := newICEExchange()
	var lines, remote []string
	for _, s := range strings.Split(phone.offerSDP, "\r\n") {
		if strings.HasPrefix(s, "a=candidate:") {
			remote = append(remote, s[2:])
		} else if s != "a=end-of-candidates" {
			lines = append(lines, s)
		}
	}
	answer, err := host.webRTCAnswer(ctx, strings.Join(lines, "\r\n"), "127.0.0.1", x)
	if err != nil {
		t.Fatal(err)
	}
	defer x.pc.Close()
	if strings.Contains(answer, "a=candidate:") || strings.Contains(answer, "a=end-of-candidates") {
		t.Fatal("answer must precede candidate gathering")
	}
	if err := phone.pc.SetRemoteDescription(webrtc.SessionDescription{Type: webrtc.SDPTypeAnswer, SDP: answer}); err != nil {
		t.Fatal(err)
	}
	if len(remote) == 0 {
		t.Fatal("missing phone candidates")
	}
	for _, v := range remote {
		if err := x.pc.AddICECandidate(webrtc.ICECandidateInit{Candidate: v}); err != nil {
			t.Fatal(err)
		}
	}
	for {
		select {
		case v := <-x.local:
			if err := phone.pc.AddICECandidate(webrtc.ICECandidateInit{Candidate: v}); err != nil {
				t.Fatal(err)
			}
		case raw := <-phone.openCh:
			_ = raw.Close()
			return
		case err := <-phone.errCh:
			t.Fatal(err)
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
}
