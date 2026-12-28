package mesh

import (
	"context"
	"encoding/json"
	"net"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/jsonrpc"
	meshcrypto "github.com/yiyiSmallti/precinct-alcove/internal/mesh/crypto"
	"github.com/yiyiSmallti/precinct-alcove/internal/mesh/relay"
)

type relayPulses chan ScreenPulse

func (relayPulses) Request(context.Context, string, json.RawMessage) (any, error) {
	return nil, nil
}

func (p relayPulses) Notify(method string, data json.RawMessage) {
	var pulse ScreenPulse
	if method == NotifyScreenPulse && json.Unmarshal(data, &pulse) == nil {
		p <- pulse
	}
}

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
			received := make(relayPulses, 1)
			rpc := jsonrpc.New(sc, sc, received)
			go rpc.Serve(ctx)
			for _, method := range []string{MethodPing, MethodScreenInput, MethodScreenWindows, MethodScreenFocus, MethodScreenClipboardGet, MethodScreenClipboardSet} {
				if err := rpc.Call(ctx, method, nil, nil); err != nil {
					t.Fatal(err)
				}
			}
			for _, method := range []string{MethodPluginMessage, MethodAccountGrant, methodReverseOpen, "remote.task.send"} {
				if err := rpc.Call(ctx, method, nil, nil); err == nil {
					t.Fatal("allowed", method)
				}
			}
			if len(handler.Calls()) != 5 {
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
			// Feedback travels back over the dedicated media connection.
			// A phone with video but no pulses pauses after its first click.
			want := ScreenPulse{Seq: 72, InputAck: 6, KeyLayout: "browser"}
			route.Send(NotifyScreenPulse, want)
			select {
			case got := <-received:
				if got != want {
					t.Fatalf("wrong input feedback: %+v", got)
				}
			case <-time.After(2 * time.Second):
				t.Fatal("screen relay dropped input acknowledgement")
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
	// A retryable pulse must not tear down a temporarily full queue.
	s.notifyCh = make(chan notifyItem, 1)
	s.enqueue(NotifyScreenVideo, nil)
	s.enqueue(NotifyScreenPulse, ScreenPulse{InputAck: 2})
	<-s.notifyCh
	s.enqueue(NotifyScreenPulse, ScreenPulse{InputAck: 4})
	if len(s.notifyCh) != 1 || (<-s.notifyCh).params != (ScreenPulse{InputAck: 4}) {
		t.Fatal("feedback did not recover with the next pulse")
	}
}

func TestScreenRelayAddressAndProbe(t *testing.T) {
	m, _ := newInvManager(t, "desktop")
	defer m.Close()
	const good = "203.0.113.12:29444"
	if addr, err := m.ScreenRelayAddress(); err != nil || addr != "" {
		t.Fatalf("default %q %v", addr, err)
	}
	if err := m.SetScreenRelayAddress("  " + good + "\n"); err != nil {
		t.Fatal(err)
	}
	path, _ := m.screenRelayPath()
	data, err := os.ReadFile(path)
	if err != nil || string(data) != good+"\n" {
		t.Fatal("file mismatch", err)
	}
	for _, bad := range []string{
		"127.0.0.1:22", "0.0.0.0:23", "10.2.3.4:42", "192.168.1.1:80",
		"100.64.0.1:9090", "100.127.255.254:99", "169.254.10.1:90",
		"224.2.3.4:1", "[::1]:9", "host.example:8080", "203.0.113.12:0",
		"203.0.113.12:0443", "198.19.0.5:443", "203.0.113.12:65536", "203.0.113.12:88\nother", "https://host",
	} {
		if ValidScreenRelayAddress(bad) || m.SetScreenRelayAddress(bad) == nil || m.TestScreenRelay(context.Background(), bad) == nil {
			t.Errorf("accepted %q", bad)
		}
	}
	if addr, err := m.ScreenRelayAddress(); err != nil || addr != good {
		t.Fatal("bad edit replaced good config")
	}
	if err := os.WriteFile(path, []byte("private.invalid:9000"), 0600); err != nil {
		t.Fatal(err)
	}
	if a, err := m.ScreenRelayAddress(); a != "" || err == nil || strings.Contains(err.Error(), "private.invalid") {
		t.Fatal("invalid file was offered or exposed")
	}
	for i := 0; i < 2; i++ {
		if err := m.SetScreenRelayAddress("  "); err != nil {
			t.Fatal(err)
		}
	}
	if addr, err := m.ScreenRelayAddress(); err != nil || addr != "" {
		t.Fatal("not disabled")
	}
	if (&Manager{}).SetScreenRelayAddress(good) == nil {
		t.Fatal("wrote without peers path")
	}
}

func TestScreenRelayRegistrationIsExplicitAndDoesNotSave(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	host, _ := newInvManager(t, "screen")
	defer host.Close()
	srv := relay.NewScreenServer(invPub(host.PrivateKey))
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go srv.Serve(ln)
	addr := ln.Addr().String()
	if err := host.checkScreenRegistration(ctx, addr); err != nil {
		t.Fatal(err)
	}
	other, _ := newInvManager(t, "different")
	defer other.Close()
	if err := other.checkScreenRegistration(ctx, addr); err == nil || strings.Contains(err.Error(), addr) {
		t.Fatal("wrong host accepted or endpoint leaked")
	}
	if saved, err := host.ScreenRelayAddress(); saved != "" || err != nil {
		t.Fatal("probe saved an address")
	}
}
