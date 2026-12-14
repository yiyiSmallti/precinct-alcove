package app

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/yiyiSmallti/precinct-alcove/internal/mesh"
)

func TestTaskAlertPushRegistration(t *testing.T) {
	a := &App{}
	peer := mesh.TrustedPeer{DeviceID: "phone", PublicKey: "key"}
	register := func(raw string) error { _, err := a.registerPush(peer, json.RawMessage(raw)); return err }
	valid := `{"token":"0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"}`
	t.Setenv("ALCOVE_PUSH_URL", "http://example.invalid/push")
	t.Setenv("ALCOVE_PUSH_SECRET", "fixture")
	if register(valid) == nil {
		t.Fatal("accepted plaintext transport")
	}
	t.Setenv("ALCOVE_PUSH_URL", "https://example.invalid/push")
	if register(`{"token":"bad"}`) == nil || register(valid) != nil || a.alerts.targets["phone"].publicKey != "key" {
		t.Fatal("registration")
	}
	if register(`{"token":""}`) != nil || len(a.alerts.targets) != 0 {
		t.Fatal("unsubscribe")
	}
}

func TestTaskAlertPushDelivery(t *testing.T) {
	var sent atomic.Int32
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]string
		if r.Header.Get("Authorization") != "Bearer fixture" || json.NewDecoder(r.Body).Decode(&body) != nil || body["message"] != "有操作等你审批" || len(body) != 2 {
			t.Error("wrong provider request")
		}
		sent.Add(1)
		w.WriteHeader(http.StatusGone)
	}))
	defer srv.Close()
	t.Setenv("ALCOVE_PUSH_URL", srv.URL)
	t.Setenv("ALCOVE_PUSH_SECRET", "fixture")
	store := &mesh.PeerStore{Path: t.TempDir() + "/peers.json"}
	a := &App{Mesh: &mesh.Manager{Peers: store}}
	p := mesh.TrustedPeer{DeviceID: "phone", PublicKey: "key"}
	if err := store.Upsert(p); err != nil {
		t.Fatal(err)
	}
	register := func() pushTarget {
		if _, err := a.registerPush(p, json.RawMessage(`{"token":"ab34567812345678123456781234567812345678123456781234567812345678"}`)); err != nil {
			t.Fatal(err)
		}
		return a.alerts.targets[p.DeviceID]
	}
	a.sendPush(p.DeviceID, register(), "有操作等你审批", srv.Client().Transport)
	if sent.Load() != 1 || len(a.alerts.targets) != 0 {
		t.Fatal("expired token not removed")
	}
	target := register()
	if err := store.MarkRevoked(p.DeviceID); err != nil {
		t.Fatal(err)
	}
	a.sendPush(p.DeviceID, target, "有操作等你审批", srv.Client().Transport)
	if sent.Load() != 1 {
		t.Fatal("sent after revocation")
	}
}

func TestTaskAlertPushProviderFile(t *testing.T) {
	t.Setenv("ALCOVE_PUSH_URL", "")
	t.Setenv("ALCOVE_PUSH_SECRET", "")
	a := &App{}
	a.Layout.Root = t.TempDir()
	path := filepath.Join(a.Layout.Root, "push-provider.json")
	if err := os.WriteFile(path, []byte(`{"url":"https://push.example.invalid/push","secret":"fixture"}`), 0600); err != nil {
		t.Fatal(err)
	}
	if c := a.pushProvider(); c.URL != "https://push.example.invalid/push" || c.Secret != "fixture" {
		t.Fatal("missing file config")
	}
	t.Setenv("ALCOVE_PUSH_URL", "https://other.invalid")
	if a.pushProvider() != (pushProvider{}) {
		t.Fatal("mixed file and environment")
	}
}
