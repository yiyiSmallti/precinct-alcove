package app

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"sync/atomic"
	"testing"
	"time"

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
	if register(`{"token":"bad"}`) == nil || register(valid) != nil || a.alerts.push.targets["phone"].PublicKey != "key" {
		t.Fatal("registration")
	}
	if register(`{"token":""}`) != nil || len(a.alerts.push.targets) != 0 {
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
	register := func() {
		if _, err := a.registerPush(p, json.RawMessage(`{"token":"ab34567812345678123456781234567812345678123456781234567812345678"}`)); err != nil {
			t.Fatal(err)
		}
	}
	job := pushJob{device: p.DeviceID, category: pushNeedsYou, body: pushBody{Message: "有操作等你审批"}, at: a.now()}
	send := func() bool { return a.sendPush(job, srv.Client().Transport) }
	register()
	if send() || sent.Load() != 1 || len(a.alerts.push.targets) != 0 {
		t.Fatal("expired token not removed")
	}
	register()
	if err := store.MarkRevoked(p.DeviceID); err != nil {
		t.Fatal(err)
	}
	if send() || sent.Load() != 1 {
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

// A phone that turned a category off gets none of it; a phone that says
// nothing about categories, as older ones, gets all.
func TestTaskAlertPushCategories(t *testing.T) {
	got := make(chan string, 16)
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct{ Token, Message string }
		json.NewDecoder(r.Body).Decode(&body)
		got <- body.Token[:2] + body.Message
	}))
	defer srv.Close()
	old := http.DefaultTransport
	http.DefaultTransport = srv.Client().Transport
	defer func() { http.DefaultTransport = old }()
	t.Setenv("ALCOVE_PUSH_URL", srv.URL)
	t.Setenv("ALCOVE_PUSH_SECRET", "fixture")
	store := &mesh.PeerStore{Path: t.TempDir() + "/peers.json"}
	a := &App{Mesh: &mesh.Manager{Peers: store}}
	const rest = "34567812345678123456781234567812345678123456781234567812345678"
	for id, params := range map[string]string{
		"old":  `{"token":"aa` + rest + `"}`,
		"some": `{"token":"bb` + rest + `","mute":["done","other","later"]}`,
	} {
		p := mesh.TrustedPeer{DeviceID: id, PublicKey: "key"}
		if err := store.Upsert(p); err != nil {
			t.Fatal(err)
		}
		out, err := a.registerPush(p, json.RawMessage(params))
		if err != nil {
			t.Fatal(err)
		}
		if raw, _ := json.Marshal(out); string(raw) != `{"filters":true}` {
			t.Fatalf("answer = %s", raw)
		}
	}
	for _, c := range []struct {
		alert mesh.TaskAlert
		want  []string
	}{
		{mesh.TaskAlert{Kind: mesh.AlertDone, Message: "1"}, []string{"aa1"}},
		{mesh.TaskAlert{Message: "2"}, []string{"aa2"}},
		{mesh.TaskAlert{Message: "3", NeedsUser: true}, []string{"aa3", "bb3"}},
		{mesh.TaskAlert{Kind: mesh.AlertFailed, Message: "4"}, []string{"aa4", "bb4"}},
	} {
		a.pushAlert(c.alert)
		var sent []string
		for range c.want {
			select {
			case m := <-got:
				sent = append(sent, m)
			case <-time.After(5 * time.Second):
				t.Fatalf("%+v: sent %v, want %v", c.alert, sent, c.want)
			}
		}
		slices.Sort(sent)
		if !slices.Equal(sent, c.want) {
			t.Fatalf("%+v: sent %v, want %v", c.alert, sent, c.want)
		}
	}
	time.Sleep(100 * time.Millisecond)
	if len(got) != 0 {
		t.Fatalf("a muted alert was sent: %s", <-got)
	}
}
