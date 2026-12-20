package mesh

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"io"
	"testing"
	"time"

	"github.com/pion/webrtc/v4"
	"github.com/yiyiSmallti/precinct-alcove/internal/jsonrpc"
	meshcrypto "github.com/yiyiSmallti/precinct-alcove/internal/mesh/crypto"
)

func TestWebRTC_DataChannelE2EEAndPing(t *testing.T) {
	host, _ := newInvManager(t, "webrtc-host")
	phoneKey := invKey(t)
	trustPeer(t, host, "phone-1", phoneKey, nil)

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	// Phone creates a WebRTC offer (no STUN needed for loopback test, empty stun uses host candidates).
	offerSess, err := startWebRTCOffer(ctx, "")
	if err != nil {
		t.Fatalf("startWebRTCOffer: %v", err)
	}
	defer offerSess.close()

	// Desktop answers the offer and hands the DataChannel into handleInbound.
	answerSDP, err := host.answerWebRTCOffer(ctx, offerSess.offerSDP, "127.0.0.1")
	if err != nil {
		t.Fatalf("answerWebRTCOffer: %v", err)
	}

	rawConn, err := offerSess.acceptAnswer(ctx, answerSDP, "127.0.0.1")
	if err != nil {
		t.Fatalf("acceptAnswer: %v", err)
	}
	defer rawConn.Close()

	// Run full alcove-e2ee/1 client handshake with knock over the WebRTC DataChannel.
	hostPub := host.PrivateKey.Public().(ed25519.PublicKey)
	local := meshcrypto.LocalPeer{
		DeviceID:   "phone-1",
		DeviceName: "iPhone",
		PrivateKey: phoneKey,
		KnockKey:   hostPub,
	}
	sc, err := meshcrypto.HandshakeClient(rawConn, local, nil)
	if err != nil {
		t.Fatalf("HandshakeClient over WebRTC: %v", err)
	}
	defer sc.Close()

	// Verify ping RPC succeeds over the E2EE-over-WebRTC tunnel.
	rpc := jsonrpc.New(sc, sc, nil)
	go func() { _ = rpc.Serve(ctx) }()

	var pong map[string]any
	if err := rpc.Call(ctx, MethodPing, nil, &pong); err != nil {
		t.Fatalf("MethodPing over WebRTC failed: %v", err)
	}
	if ok, _ := pong["ok"].(bool); !ok {
		t.Fatalf("unexpected ping response: %#v", pong)
	}
}

func TestWebRTC_LargeStreamChunkingAndCloseUnblocksRead(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	offerSess, err := startWebRTCOffer(ctx, "")
	if err != nil {
		t.Fatalf("startWebRTCOffer: %v", err)
	}
	defer offerSess.close()

	api := newWebRTCAPI()
	pc, err := api.NewPeerConnection(webrtcConfig(""))
	if err != nil {
		t.Fatalf("NewPeerConnection: %v", err)
	}
	defer pc.Close()

	serverConnCh := make(chan *webrtcConn, 1)
	pc.OnDataChannel(func(dc *webrtc.DataChannel) {
		dc.OnOpen(func() {
			raw, err := dc.Detach()
			if err != nil {
				return
			}
			serverConnCh <- newWebRTCConn(pc, raw, parsePeerUDPAddr("127.0.0.1"))
		})
	})

	if err := pc.SetRemoteDescription(webrtc.SessionDescription{Type: webrtc.SDPTypeOffer, SDP: offerSess.offerSDP}); err != nil {
		t.Fatalf("SetRemoteDescription: %v", err)
	}
	ans, err := pc.CreateAnswer(nil)
	if err != nil {
		t.Fatalf("CreateAnswer: %v", err)
	}
	if err := pc.SetLocalDescription(ans); err != nil {
		t.Fatalf("SetLocalDescription: %v", err)
	}
	waitICEGathering(ctx, pc, webrtcGatherTimeout)

	clientConn, err := offerSess.acceptAnswer(ctx, pc.LocalDescription().SDP, "127.0.0.1")
	if err != nil {
		t.Fatalf("acceptAnswer: %v", err)
	}
	defer clientConn.Close()

	var serverConn *webrtcConn
	select {
	case serverConn = <-serverConnCh:
	case <-ctx.Done():
		t.Fatal("timed out waiting for server DataChannel")
	}
	defer serverConn.Close()

	// 100 KiB payload > single SCTP chunk (16 KiB) and > read scratch (64 KiB).
	payload := make([]byte, 100*1024)
	_, _ = rand.Read(payload)

	errCh := make(chan error, 1)
	go func() {
		_, err := clientConn.Write(payload)
		errCh <- err
	}()

	got := make([]byte, len(payload))
	if _, err := io.ReadFull(serverConn, got); err != nil {
		t.Fatalf("ReadFull 100 KiB over WebRTC: %v", err)
	}
	if err := <-errCh; err != nil {
		t.Fatalf("Write 100 KiB over WebRTC: %v", err)
	}
	if !bytes.Equal(got, payload) {
		t.Fatal("100 KiB payload corrupted over WebRTC")
	}

	// INV-C6: closing unblocks a stalled reader promptly.
	readDone := make(chan error, 1)
	go func() {
		var b [16]byte
		_, err := serverConn.Read(b[:])
		readDone <- err
	}()
	time.Sleep(50 * time.Millisecond)
	_ = serverConn.Close()
	select {
	case err := <-readDone:
		if err == nil {
			t.Fatal("expected read error after Close")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Close did not unblock stalled Read (INV-C6)")
	}
}
