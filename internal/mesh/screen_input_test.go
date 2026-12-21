package mesh

import (
	"context"
	"encoding/json"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/jsonrpc"
)

type screenInputRecorder chan string

func (r screenInputRecorder) HandleRemoteRequest(_ context.Context, _ TrustedPeer, method string, p json.RawMessage) (any, error) {
	var input ScreenInputRequest
	if err := json.Unmarshal(p, &input); err != nil {
		return nil, err
	}
	r <- input.Kind
	return nil, nil
}

// A phone tap starts with a notification. The reader must still be able to
// process the button requests, later gestures and unrelated mesh work.
func TestPhoneScreenInput(t *testing.T) {
	const wire = `{"jsonrpc":"2.0","method":"remote.screen.input","params":{"kind":"move","x":0.5,"y":0.3}}
{"jsonrpc":"2.0","id":1,"method":"remote.screen.input","params":{"kind":"leftDown"}}
{"jsonrpc":"2.0","id":2,"method":"remote.screen.input","params":{"kind":"leftUp"}}
{"jsonrpc":"2.0","method":"remote.screen.input","params":{"kind":"scroll","deltaY":2}}
{"jsonrpc":"2.0","id":3,"method":"remote.screen.input","params":{"kind":"keyDown"}}
{"jsonrpc":"2.0","id":4,"method":"remote.screen.input","params":{"kind":"keyUp"}}
`
	for _, transport := range []string{TransportAlcoveRelay, TransportRelay, TransportDirect, TransportPunched, TransportScreenRelay} {
		t.Run(transport, func(t *testing.T) {
			got := make(screenInputRecorder, 6)
			m := &Manager{allowControl: true, Handler: got}
			h := &inboundHandler{m: m, sess: &inboundSession{peer: TrustedPeer{Role: RoleFull}, transport: transport}}
			conn := jsonrpc.New(strings.NewReader(wire), io.Discard, h)
			go conn.Serve(context.Background())
			deadline := time.After(2 * time.Second)
			for _, want := range []string{"move", "leftDown", "leftUp", "scroll", "keyDown", "keyUp"} {
				select {
				case kind := <-got:
					if kind != want {
						t.Fatalf("got %s, want %s", kind, want)
					}
				case <-deadline:
					t.Fatalf("blocked waiting for %s", want)
				}
			}
			select {
			case <-conn.Done():
			case <-deadline:
				t.Fatal("RPC reader stalled")
			}
		})
	}
}

func TestScreenInputNotificationPermissions(t *testing.T) {
	for _, tc := range []struct {
		name, role     string
		enabled, local bool
		want           int
	}{
		{"disabled", RoleFull, false, false, 0},
		{"read-only", RoleReadOnly, true, false, 0},
		{"local", RoleFull, false, true, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			handler := &recHandler{}
			m := &Manager{allowControl: tc.enabled, Handler: handler}
			h := &inboundHandler{m: m, sess: &inboundSession{peer: TrustedPeer{Role: tc.role}, local: tc.local}}
			h.Notify(MethodScreenInput, json.RawMessage(`{"kind":"move"}`))
			if n := len(handler.Calls()); n != tc.want {
				t.Fatalf("got %d calls, want %d", n, tc.want)
			}
		})
	}
}

// Exercise both directions over an encrypted stream through the local relay.
// The original lockup also prevented NotifyPeer from forwarding the next frame.
func TestRelayScreenInputAndVideo(t *testing.T) {
	failPunch(t)
	p := newPunchPair(t)
	got := make(screenInputRecorder, 3)
	p.host.Handler = got
	video := make(chan struct{}, 1)
	p.dialer.OnNotification = func(n RemoteNotification) {
		if n.Method == NotifyScreenVideo {
			video <- struct{}{}
		}
	}
	code, _, err := p.host.GeneratePairingCode(time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	inv, err := DecodeInvite(code)
	if err != nil {
		t.Fatal(err)
	}
	inv.Addrs = nil
	code, err = EncodeInvite(inv)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	rc, err := p.dialer.PairWithCode(ctx, code)
	if err != nil {
		t.Fatal(err)
	}
	if rc.Transport != TransportAlcoveRelay {
		t.Fatalf("unexpected transport %s", rc.Transport)
	}
	if err := rc.rpc.Notify(ctx, MethodScreenInput, ScreenInputRequest{Kind: "move", X: 0.5, Y: 0.3}); err != nil {
		t.Fatal(err)
	}
	for _, kind := range []string{"leftDown", "leftUp"} {
		if err := rc.Call(ctx, MethodScreenInput, ScreenInputRequest{Kind: kind, X: 0.5, Y: 0.3}, nil); err != nil {
			t.Fatal(err)
		}
	}
	for _, want := range []string{"move", "leftDown", "leftUp"} {
		select {
		case kind := <-got:
			if kind != want {
				t.Fatalf("got %s, want %s", kind, want)
			}
		case <-ctx.Done():
			t.Fatalf("missing %s", want)
		}
	}
	if !p.host.NotifyPeer("dialer", NotifyScreenVideo, ScreenVideoPush{Seq: 1, Data: []byte{1}}) {
		t.Fatal("viewer disconnected")
	}
	select {
	case <-video:
	case <-ctx.Done():
		t.Fatal("no frame after tap")
	}
	if err := rc.Call(ctx, MethodPing, nil, nil); err != nil {
		t.Fatal(err)
	}
}

func TestScreenRouteTracksViewerAndRelayBacklog(t *testing.T) {
	direct := &inboundSession{rpc: jsonrpc.New(strings.NewReader(""), io.Discard, nil), transport: TransportDirect, notifyCh: make(chan notifyItem, 512)}
	relay := &relayConn{pending: make([]byte, 12<<10), firstAt: time.Now().Add(-time.Second)}
	slow := &inboundSession{rpc: jsonrpc.New(strings.NewReader(""), io.Discard, nil), transport: TransportAlcoveRelay, relay: relay, notifyCh: make(chan notifyItem, 512)}
	defer direct.rpc.Serve(context.Background())
	defer slow.rpc.Serve(context.Background())
	m := &Manager{inbound: map[string][]*inboundSession{"phone": {slow, direct}}}
	r := m.ScreenRoute("phone", slow.rpc.ID())
	if !r.LimitedRelay || !r.Busy() {
		t.Fatal("missed encrypted relay backlog")
	}
	relay.pending = nil
	if r.Busy() {
		t.Fatal("drained relay should resume")
	}
	for range 6 {
		r.Send(NotifyScreenAudio, ScreenAudioPush{})
	}
	if !r.Busy() {
		t.Fatal("missed notification backlog")
	}
	d := m.ScreenRoute("phone", direct.rpc.ID())
	if d.LimitedRelay || d.Busy() {
		t.Fatal("old relay throttled the direct connection")
	}
	d.Send(NotifyScreenVideo, ScreenVideoPush{Keyframe: true})
	if len(slow.notifyCh) != 6 || len(direct.notifyCh) != 1 {
		t.Fatal("media sent to wrong connection")
	}
	if m.ScreenRoute("other", direct.rpc.ID()).Send != nil {
		t.Fatal("matched another viewer")
	}
}
