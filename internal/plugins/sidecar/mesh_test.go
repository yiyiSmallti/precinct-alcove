package sidecar

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/yiyiSmallti/precinct-alcove/internal/jsonrpc"
)

type fakeMesh struct {
	sentPlugin, sentDevice string
	sentPayload            json.RawMessage
}

func (f *fakeMesh) Peers(context.Context) ([]MeshPeer, error) {
	return []MeshPeer{{DeviceID: "d1", Name: "Mac", PublicKey: "pk", Online: true}}, nil
}

func (f *fakeMesh) Send(_ context.Context, plugin, device string, payload json.RawMessage) (json.RawMessage, error) {
	f.sentPlugin, f.sentDevice, f.sentPayload = plugin, device, payload
	return json.RawMessage(`{"ok":true}`), nil
}

func meshAPI(caps ...string) (*api, *fakeMesh) {
	f := &fakeMesh{}
	p := &plugin{m: &Manager{Services: Services{Mesh: f}}, name: "cloister", caps: map[string]bool{}}
	for _, c := range caps {
		p.caps[c] = true
	}
	return &api{p: p}, f
}

func TestMeshCapabilityGating(t *testing.T) {
	a, _ := meshAPI("bots")
	for _, m := range []string{"mesh.peers", "mesh.send"} {
		_, err := a.Request(context.Background(), m, json.RawMessage(`{"device_id":"d1","payload":{}}`))
		var je *jsonrpc.Error
		if !errors.As(err, &je) || je.Code != CodeNotGranted {
			t.Fatalf("%s without mesh: %v", m, err)
		}
	}
}

func TestMeshPeersAndSend(t *testing.T) {
	a, f := meshAPI(MeshCap)
	out, err := a.Request(context.Background(), "mesh.peers", nil)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(out)
	if string(b) != `{"peers":[{"device_id":"d1","name":"Mac","public_key":"pk","online":true}]}` {
		t.Fatalf("peers = %s", b)
	}
	out, err = a.Request(context.Background(), "mesh.send", json.RawMessage(`{"device_id":"d1","payload":{"code":"x"}}`))
	if err != nil {
		t.Fatal(err)
	}
	b, _ = json.Marshal(out)
	if string(b) != `{"reply":{"ok":true}}` || f.sentPlugin != "cloister" || f.sentDevice != "d1" || string(f.sentPayload) != `{"code":"x"}` {
		t.Fatalf("send = %s, %+v", b, f)
	}
	big := `{"device_id":"d1","payload":"` + strings.Repeat("x", MaxMeshPayload) + `"}`
	if _, err := a.Request(context.Background(), "mesh.send", json.RawMessage(big)); err == nil {
		t.Fatal("oversized payload accepted")
	}
	if _, err := a.Request(context.Background(), "mesh.send", json.RawMessage(`{"payload":{}}`)); err == nil {
		t.Fatal("send without device_id accepted")
	}
}

func TestMeshMessageNeedsCapability(t *testing.T) {
	m := &Manager{plugins: map[string]*plugin{}}
	m.plugins["cloister"] = &plugin{m: m, name: "cloister", caps: map[string]bool{"bots": true}}
	if _, err := m.MeshMessage(context.Background(), "cloister", MeshFrom{DeviceID: "d"}, json.RawMessage(`{}`)); !errors.Is(err, ErrNotPermitted) {
		t.Fatalf("plugin without mesh: %v", err)
	}
	if _, err := m.MeshMessage(context.Background(), "other", MeshFrom{DeviceID: "d"}, json.RawMessage(`{}`)); err == nil {
		t.Fatal("message to a plugin that is not installed")
	}
	m.plugins["cloister"].caps[MeshCap] = true
	if _, err := m.MeshMessage(context.Background(), "cloister", MeshFrom{DeviceID: "d"}, json.RawMessage(`{}`)); !errors.Is(err, ErrNotRunning) {
		t.Fatalf("stopped plugin: %v", err)
	}
}
