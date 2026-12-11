package mesh

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/identity"
)

func pluginMsgManager(t *testing.T, id string) *Manager {
	t.Helper()
	dir := t.TempDir()
	m, err := NewManager(Config{
		Identity:     &identity.Identity{ID: id, Device: id + "-dev"},
		PrivateKey:   invKey(t),
		PeersPath:    filepath.Join(dir, "peers.json"),
		AuthPath:     filepath.Join(dir, "auth.json"),
		ListenAddr:   "127.0.0.1:0",
		AllowControl: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	m.Handler = &recHandler{}
	if err := m.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(m.Close)
	return m
}

// pairPluginMsg makes a and b trust each other; b sees a with role.
func pairPluginMsg(t *testing.T, a, b *Manager, roleOfBAtA string) {
	t.Helper()
	trustPeer(t, b, a.Identity.ID, a.PrivateKey, a.DirectAddrs())
	trustPeer(t, a, b.Identity.ID, b.PrivateKey, b.DirectAddrs())
	if roleOfBAtA != RoleFull {
		if err := a.Peers.SetRole(b.Identity.ID, roleOfBAtA); err != nil {
			t.Fatal(err)
		}
	}
}

func TestPluginMessage_RoundTrip(t *testing.T) {
	a := pluginMsgManager(t, "aaaa")
	b := pluginMsgManager(t, "bbbb")
	pairPluginMsg(t, a, b, RoleFull)
	var gotFrom TrustedPeer
	var gotPlugin string
	a.PluginMessages = func(_ context.Context, from TrustedPeer, plugin string, payload json.RawMessage) (json.RawMessage, error) {
		gotFrom, gotPlugin = from, plugin
		return json.RawMessage(`{"echo":` + string(payload) + `}`), nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	reply, err := b.SendPluginMessage(ctx, "aaaa", "cloister", json.RawMessage(`{"code":"123"}`))
	if err != nil {
		t.Fatal(err)
	}
	if string(reply) != `{"echo":{"code":"123"}}` {
		t.Fatalf("reply = %s", reply)
	}
	if gotPlugin != "cloister" || gotFrom.DeviceID != "bbbb" || gotFrom.PublicKey == "" {
		t.Fatalf("delivered plugin %q from %+v", gotPlugin, gotFrom)
	}
}

func TestPluginMessage_ReadOnlyPeerRejected(t *testing.T) {
	a := pluginMsgManager(t, "aaaa")
	b := pluginMsgManager(t, "bbbb")
	pairPluginMsg(t, a, b, RoleReadOnly)
	called := false
	a.PluginMessages = func(context.Context, TrustedPeer, string, json.RawMessage) (json.RawMessage, error) {
		called = true
		return json.RawMessage(`{}`), nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if _, err := b.SendPluginMessage(ctx, "aaaa", "cloister", json.RawMessage(`{}`)); err == nil {
		t.Fatal("read-only sender was accepted")
	}
	if called {
		t.Fatal("plugin heard a read-only sender")
	}
	// a will not send to b either: b is read-only there.
	if _, err := a.SendPluginMessage(ctx, "bbbb", "cloister", json.RawMessage(`{}`)); err == nil || !strings.Contains(err.Error(), "full-trust") {
		t.Fatalf("send to read-only peer: %v", err)
	}
}

func TestPluginMessage_UnknownAndLimits(t *testing.T) {
	b := pluginMsgManager(t, "bbbb")
	ctx := context.Background()
	if _, err := b.SendPluginMessage(ctx, "nobody", "cloister", json.RawMessage(`{}`)); err == nil {
		t.Fatal("sent to an unpaired device")
	}
	big := json.RawMessage(`"` + strings.Repeat("x", MaxPluginPayload) + `"`)
	if _, err := b.SendPluginMessage(ctx, "nobody", "cloister", big); err == nil {
		t.Fatal("oversized payload accepted")
	}
	// An untrusted key never gets past the handshake to the plugin.
	a := pluginMsgManager(t, "aaaa")
	trustPeer(t, b, "aaaa", a.PrivateKey, a.DirectAddrs())
	called := false
	a.PluginMessages = func(context.Context, TrustedPeer, string, json.RawMessage) (json.RawMessage, error) {
		called = true
		return nil, nil
	}
	cctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if _, err := b.SendPluginMessage(cctx, "aaaa", "cloister", json.RawMessage(`{}`)); err == nil || called {
		t.Fatalf("unknown sender reached the plugin: err %v called %v", err, called)
	}
}

func TestPluginPeers_FullOnly(t *testing.T) {
	m, _ := newInvManager(t, "host")
	trustPeer(t, m, "full1", invKey(t), nil)
	trustPeer(t, m, "ro1", invKey(t), nil)
	trustPeer(t, m, "phone", invKey(t), nil)
	if err := m.Peers.SetRole("ro1", RoleReadOnly); err != nil {
		t.Fatal(err)
	}
	p, _, _ := m.Peers.Get("phone")
	p.ControllerOnly = true
	if err := m.Peers.Upsert(*p); err != nil {
		t.Fatal(err)
	}
	ps, err := m.PluginPeers()
	if err != nil {
		t.Fatal(err)
	}
	if len(ps) != 1 || ps[0].DeviceID != "full1" || ps[0].PublicKey == "" || ps[0].Online {
		t.Fatalf("peers = %+v", ps)
	}
}

// Plugin messages are not remote control: they arrive with it switched off,
// while other remote.* calls are still refused.
func TestPluginMessage_RemoteControlOff(t *testing.T) {
	a := pluginMsgManager(t, "aaaa")
	b := pluginMsgManager(t, "bbbb")
	pairPluginMsg(t, a, b, RoleFull)
	a.mu.Lock()
	a.allowControl = false
	a.mu.Unlock()
	a.PluginMessages = func(context.Context, TrustedPeer, string, json.RawMessage) (json.RawMessage, error) {
		return json.RawMessage(`"ok"`), nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	reply, err := b.SendPluginMessage(ctx, "aaaa", "cloister", json.RawMessage(`{}`))
	if err != nil || string(reply) != `"ok"` {
		t.Fatalf("plugin message with remote control off: %s, %v", reply, err)
	}
	rc, err := b.Connect(ctx, "aaaa")
	if err != nil {
		t.Fatal(err)
	}
	if err := rc.Call(ctx, MethodSnapshot, nil, nil); err == nil || !strings.Contains(err.Error(), "disabled") {
		t.Fatalf("snapshot with remote control off: %v", err)
	}
}
