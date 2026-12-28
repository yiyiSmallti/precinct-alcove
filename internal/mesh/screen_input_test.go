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
	if method != MethodScreenInput {
		r <- method
		return nil, nil
	}
	var input ScreenInputRequest
	if err := json.Unmarshal(p, &input); err != nil {
		return nil, err
	}
	r <- input.Kind
	return nil, nil
}

// Opening, typing, closing and immediately reopening must not let either
// viewer's events (including notifications) cross the start/stop boundary.
func TestPhoneScreenInput(t *testing.T) {
	const wire = `{"jsonrpc":"2.0","id":0,"method":"remote.screen.start","params":{}}
{"jsonrpc":"2.0","method":"remote.screen.input","params":{"kind":"move","x":0.5,"y":0.3}}
{"jsonrpc":"2.0","id":1,"method":"remote.screen.input","params":{"kind":"leftDown"}}
{"jsonrpc":"2.0","id":2,"method":"remote.screen.input","params":{"kind":"leftUp"}}
{"jsonrpc":"2.0","method":"remote.screen.input","params":{"kind":"scroll","deltaY":2}}
{"jsonrpc":"2.0","id":3,"method":"remote.screen.input","params":{"kind":"keyDown"}}
{"jsonrpc":"2.0","id":4,"method":"remote.screen.input","params":{"kind":"keyUp"}}
{"jsonrpc":"2.0","id":5,"method":"remote.screen.stop","params":{}}
{"jsonrpc":"2.0","id":6,"method":"remote.screen.start","params":{"preview":true}}
{"jsonrpc":"2.0","id":7,"method":"remote.screen.stop","params":{}}
`
	for _, transport := range []string{TransportDirect, TransportPunched, TransportScreenRelay} {
		t.Run(transport, func(t *testing.T) {
			want := []string{MethodScreenStart, "move", "leftDown", "leftUp", "scroll", "keyDown", "keyUp", MethodScreenStop, MethodScreenStart, MethodScreenStop}
			got := make(screenInputRecorder, len(want))
			m := &Manager{allowControl: true, Handler: got}
			h := &inboundHandler{m: m, sess: &inboundSession{peer: TrustedPeer{Role: RoleFull}, transport: transport}}
			conn := jsonrpc.New(strings.NewReader(wire), io.Discard, h)
			go conn.Serve(context.Background())
			deadline := time.After(2 * time.Second)
			for _, want := range want {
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

// Pairing and discovery still work through a real encrypted control relay.
func TestControlRelayRejectsScreenStream(t *testing.T) {
	failPunch(t)
	p := newPunchPair(t)
	h := &recHandler{}
	p.host.Handler = h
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
	if err := rc.Call(ctx, MethodScreenList, nil, nil); err != nil {
		t.Fatal(err)
	}
	if err := rc.rpc.Notify(ctx, MethodScreenInput, ScreenInputRequest{Kind: "move"}); err != nil {
		t.Fatal(err)
	}
	for _, method := range []string{MethodScreenStart, MethodScreenInput, MethodScreenKeyframe, MethodScreenStop, MethodScreenWindows, MethodScreenFocus, MethodScreenClipboardGet, MethodScreenClipboardSet} {
		if err := rc.Call(ctx, method, nil, nil); err == nil {
			t.Fatal("control relay accepted", method)
		}
	}
	if err := rc.Call(ctx, MethodPing, nil, nil); err != nil {
		t.Fatal(err)
	}
	if calls := h.Calls(); len(calls) != 1 || !strings.HasSuffix(calls[0], MethodScreenList) {
		t.Fatal(calls)
	}
}

func TestScreenRouteAndBacklog(t *testing.T) {
	for _, transport := range []string{TransportAlcoveRelay, TransportRelay, TransportDirect, TransportPunched, TransportScreenRelay} {
		t.Run(transport, func(t *testing.T) {
			s := &inboundSession{rpc: jsonrpc.New(strings.NewReader(""), io.Discard, nil), transport: transport, notifyCh: make(chan notifyItem, 512)}
			defer s.rpc.Serve(context.Background())
			m := &Manager{inbound: map[string][]*inboundSession{"phone": {s}}}
			route := m.ScreenRoute("phone", s.rpc.ID())
			if m.ScreenRoute("other", s.rpc.ID()).Send != nil || m.ScreenRoute("phone", s.rpc.ID()+1).Send != nil {
				t.Fatal("matched wrong viewer")
			}
			if transport == TransportRelay || transport == TransportAlcoveRelay {
				for _, method := range []string{NotifyScreenVideo, NotifyScreenAudio, NotifyScreenState, NotifyScreenPulse} {
					s.enqueue(method, nil)
				}
				if route.Send != nil || len(s.notifyCh) != 0 {
					t.Fatal("media on ordinary relay")
				}
				s.enqueue(NotifyStateChanged, nil)
				if len(s.notifyCh) != 1 {
					t.Fatal("lost control notification")
				}
				return
			}
			if route.Send == nil || route.Busy() {
				t.Fatal("missing route")
			}
			for range 6 {
				route.Send(NotifyScreenVideo, ScreenVideoPush{})
			}
			if !route.Busy() {
				t.Fatal("missed video backlog")
			}
		})
	}
}

type notificationPath chan uint64

func (path notificationPath) HandleRemoteRequest(ctx context.Context, _ TrustedPeer, _ string, _ json.RawMessage) (any, error) {
	path <- jsonrpc.RequestOrder(ctx).Conn()
	return nil, nil
}

func TestScreenInputNotificationsKeepViewerConnection(t *testing.T) {
	path := make(notificationPath, 2)
	m := &Manager{allowControl: true, Handler: path}
	h := &inboundHandler{m: m, sess: &inboundSession{peer: TrustedPeer{Role: RoleFull}, transport: TransportDirect}}
	const wire = "{\"jsonrpc\":\"2.0\",\"method\":\"remote.screen.input\",\"params\":{\"kind\":\"move\"}}\n" +
		"{\"jsonrpc\":\"2.0\",\"id\":1,\"method\":\"remote.screen.input\",\"params\":{\"kind\":\"leftDown\"}}\n"
	conn := jsonrpc.New(strings.NewReader(wire), io.Discard, h)
	go conn.Serve(context.Background())
	for i := 0; i < 2; i++ {
		select {
		case id := <-path:
			if id == 0 || id != conn.ID() {
				t.Fatalf("event %d had path %d, want %d", i, id, conn.ID())
			}
		case <-time.After(2 * time.Second):
			t.Fatal("no screen input")
		}
	}
}
