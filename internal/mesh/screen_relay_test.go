package mesh

import (
	"context"
	"net"
	"testing"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/jsonrpc"
	meshcrypto "github.com/yiyiSmallti/precinct-alcove/internal/mesh/crypto"
	"github.com/yiyiSmallti/precinct-alcove/internal/mesh/relay"
)

func TestDedicatedScreenRelay(t *testing.T) {
	for _, name := range []string{"viewer", "other-paired", "revoked", "read-only"} {
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			host, handler := newInvManager(t, "host")
			defer host.Close()
			if err := host.Start(ctx); err != nil {
				t.Fatal(err)
			}
			srv := relay.NewScreenServer(invPub(host.PrivateKey))
			ln, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			defer ln.Close()
			go srv.Serve(ln)
			key := invKey(t)
			trustPeer(t, host, "phone", key, nil)
			offer := host.prepareScreenRelay(ctx, "phone", ln.Addr().String())
			if offer == nil {
				t.Fatal("no reservation")
			}
			id := "phone"
			switch name {
			case "other-paired":
				id = "other"
				key = invKey(t)
				trustPeer(t, host, id, key, nil)
			case "revoked":
				if err := host.RevokePeer(id); err != nil {
					t.Fatal(err)
				}
			case "read-only":
				if err := host.SetPeerRole(id, RoleReadOnly); err != nil {
					t.Fatal(err)
				}
			}
			raw, err := relay.Dial(ctx, offer.Address, "", "", offer.Ticket)
			if err != nil {
				t.Fatal(err)
			}
			defer raw.Close()
			raw.SetDeadline(time.Now().Add(4 * time.Second))
			sc, err := meshcrypto.HandshakeClient(raw, meshcrypto.LocalPeer{DeviceID: id, PrivateKey: key, ReverseRPC: true}, nil)
			if name != "viewer" {
				if err == nil {
					t.Fatal("ticket accepted wrong viewer")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			defer sc.Close()
			rpc := jsonrpc.New(sc, sc, nil)
			go rpc.Serve(ctx)
			for _, method := range []string{MethodPing, MethodScreenInput, MethodScreenWindows, MethodScreenClipboardGet, MethodScreenClipboardSet} {
				if err := rpc.Call(ctx, method, nil, nil); err != nil {
					t.Fatal(err)
				}
			}
			for _, method := range []string{MethodPluginMessage, MethodAccountGrant, methodReverseOpen, "remote.task.send"} {
				if err := rpc.Call(ctx, method, nil, nil); err == nil {
					t.Fatal("allowed", method)
				}
			}
			if len(handler.Calls()) != 4 {
				t.Fatal(handler.Calls())
			}
			host.mu.Lock()
			s := host.inbound[id][0]
			reverse := host.reverseCandidateLocked(id)
			host.mu.Unlock()
			if reverse != nil {
				t.Fatal("reverse traffic on media connection")
			}
			route := host.ScreenRoute(id, s.rpc.ID())
			if !route.FastRelay || route.Send == nil {
				t.Fatal("incorrect route")
			}
			if err := host.SetPeerRole(id, RoleReadOnly); err != nil {
				t.Fatal(err)
			}
			select {
			case <-rpc.Done():
			case <-ctx.Done():
				t.Fatal("media session survived role downgrade")
			}
		})
	}
}

func TestScreenRelayQueue(t *testing.T) {
	s := &inboundSession{transport: TransportScreenRelay, notifyCh: make(chan notifyItem, 512)}
	s.enqueue(NotifyStateChanged, nil)
	if len(s.notifyCh) != 0 {
		t.Fatal("forwarded control notifications")
	}
	for i := 0; i < 6; i++ {
		s.enqueue(NotifyScreenVideo, nil)
	}
	if !s.screenBusy() {
		t.Fatal("unbounded video backlog")
	}
}
