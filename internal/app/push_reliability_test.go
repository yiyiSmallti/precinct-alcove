package app

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf16"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/identity"
	"github.com/yiyiSmallti/precinct-alcove/internal/mesh"
	alrt "github.com/yiyiSmallti/precinct-alcove/internal/runtime"
)

const pushToken = "ab34567812345678123456781234567812345678123456781234567812345678"

// pushApp is a computer with one paired phone and a push service of the test's.
func pushApp(t *testing.T, serve http.HandlerFunc) (*App, mesh.TrustedPeer) {
	t.Helper()
	srv := httptest.NewTLSServer(serve)
	t.Cleanup(srv.Close)
	old, backoff := http.DefaultTransport, pushBackoff
	http.DefaultTransport = srv.Client().Transport
	pushBackoff = []time.Duration{time.Millisecond, time.Millisecond, time.Millisecond}
	t.Setenv("ALCOVE_PUSH_URL", srv.URL)
	t.Setenv("ALCOVE_PUSH_SECRET", "fixture")
	a := &App{Identity: &identity.Identity{ID: "dev-1"}, Mesh: &mesh.Manager{Peers: &mesh.PeerStore{Path: t.TempDir() + "/peers.json"}}}
	a.Layout.Root = t.TempDir()
	t.Cleanup(func() {
		pushIdle(t, a)
		http.DefaultTransport, pushBackoff = old, backoff
	})
	p := mesh.TrustedPeer{DeviceID: "phone", PublicKey: "key", Role: mesh.RoleFull}
	if err := a.Mesh.Peers.Upsert(p); err != nil {
		t.Fatal(err)
	}
	return a, p
}

func pushIdle(t *testing.T, a *App) {
	t.Helper()
	for end := time.Now().Add(10 * time.Second); time.Now().Before(end); time.Sleep(time.Millisecond) {
		a.alerts.Lock()
		idle := a.alerts.push.workers == 0
		a.alerts.Unlock()
		if idle {
			return
		}
	}
	t.Fatal("push workers still busy")
}

func registerPhone(t *testing.T, a *App, p mesh.TrustedPeer, params string) {
	t.Helper()
	if _, err := a.registerPush(p, json.RawMessage(params)); err != nil {
		t.Fatal(err)
	}
}

// restarted is a as it comes back: the same files, nothing in memory.
func restarted(a *App) *App {
	b := &App{Identity: a.Identity, Mesh: a.Mesh, cfg: a.cfg}
	b.Layout = a.Layout
	return b
}

func TestPushSubscriptionOutlivesRestart(t *testing.T) {
	var sent atomic.Int32
	a, p := pushApp(t, func(http.ResponseWriter, *http.Request) { sent.Add(1) })
	now := time.Now()
	a.cfg.Clock = func() time.Time { return now }
	registerPhone(t, a, p, `{"token":"`+pushToken+`","mute":["done"]}`)
	path := filepath.Join(a.Layout.Root, "push-targets.json")
	if info, err := os.Stat(path); err != nil || runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Fatal(info, err)
	}
	b := restarted(a)
	alert := func(kind string) int32 {
		b.pushAlert(mesh.TaskAlert{Kind: kind, Message: "x"})
		pushIdle(t, b)
		return sent.Load()
	}
	if alert(mesh.AlertDone) != 0 || alert(mesh.AlertFailed) != 1 {
		t.Fatal("subscription or its choice lost")
	}
	// Thirty days without the phone.
	now = now.Add(29 * 24 * time.Hour)
	if alert(mesh.AlertFailed) != 2 {
		t.Fatal("expired early")
	}
	now = now.Add(2 * 24 * time.Hour)
	if alert(mesh.AlertFailed) != 2 || len(b.alerts.push.targets) != 0 {
		t.Fatal("not expired")
	}
	// Opting out holds after a restart too.
	registerPhone(t, b, p, `{"token":"`+pushToken+`"}`)
	registerPhone(t, b, p, `{"token":""}`)
	b = restarted(b)
	if alert(mesh.AlertFailed) != 2 {
		t.Fatal("came back after opting out")
	}
	// Read-only and unpaired phones get nothing and are forgotten.
	for _, lose := range []func() error{
		func() error { return b.Mesh.Peers.SetRole(p.DeviceID, mesh.RoleReadOnly) },
		func() error { return b.Mesh.RevokePeer(p.DeviceID) },
	} {
		registerPhone(t, b, p, `{"token":"`+pushToken+`"}`)
		if err := lose(); err != nil {
			t.Fatal(err)
		}
		b = restarted(b)
		if raw, _ := os.ReadFile(path); !strings.Contains(string(raw), pushToken) {
			t.Fatal("not saved")
		}
		if alert(mesh.AlertFailed) != 2 {
			t.Fatal("sent without permission")
		}
		if raw, _ := os.ReadFile(path); strings.Contains(string(raw), pushToken) {
			t.Fatalf("kept %s", raw)
		}
	}
}

func TestPushRetriesWhatMayPass(t *testing.T) {
	for _, c := range []struct {
		name    string
		answers []int
		want    int32
		kept    bool
	}{
		{"recovers", []int{500, 429, 200}, 3, true},
		{"gives up", []int{503, 503, 503, 503, 200}, 4, true},
		{"refused", []int{400, 200}, 1, true},
		{"gone", []int{502, 410, 200}, 2, false},
		{"cut", []int{0, 200}, 2, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			var n atomic.Int32
			var mu sync.Mutex
			ids := map[string]bool{}
			a, p := pushApp(t, func(w http.ResponseWriter, r *http.Request) {
				var body pushBody
				json.NewDecoder(r.Body).Decode(&body)
				mu.Lock()
				ids[body.ID] = true
				mu.Unlock()
				code := c.answers[n.Add(1)-1]
				if code == 0 {
					panic(http.ErrAbortHandler)
				}
				w.WriteHeader(code)
			})
			registerPhone(t, a, p, `{"token":"`+pushToken+`"}`)
			a.sendAlert(mesh.TaskAlert{Message: "x"})
			pushIdle(t, a)
			_, kept := a.alerts.push.targets[p.DeviceID]
			if n.Load() != c.want || kept != c.kept || len(ids) != 1 || ids[""] {
				t.Fatalf("%d requests, kept %v, ids %v", n.Load(), kept, ids)
			}
		})
	}
}

// Every slot busy only makes the later alerts wait, and never the caller.
func TestPushQueue(t *testing.T) {
	gate := make(chan struct{})
	var sent atomic.Int32
	a, p := pushApp(t, func(http.ResponseWriter, *http.Request) { <-gate; sent.Add(1) })
	registerPhone(t, a, p, `{"token":"`+pushToken+`"}`)
	for range 50 {
		a.pushAlert(mesh.TaskAlert{Message: "x"})
	}
	close(gate)
	pushIdle(t, a)
	if sent.Load() != 50 {
		t.Fatalf("sent %d of 50", sent.Load())
	}
	a.alerts.push.workers = pushWorkers // none to take from the queue
	for range maxPushJobs + 10 {
		a.pushAlert(mesh.TaskAlert{Message: "x"})
	}
	if n := len(a.alerts.push.queue); n != maxPushJobs {
		t.Fatalf("queue holds %d", n)
	}
	a.alerts.push.workers, a.alerts.push.queue = 0, nil
}

func TestPushText(t *testing.T) {
	for in, want := range map[string]string{
		"短":                      "短",
		strings.Repeat("字", 100): strings.Repeat("字", 100),
		strings.Repeat("字", 101): strings.Repeat("字", 99) + "…",
		strings.Repeat("😀", 50):  strings.Repeat("😀", 50),
		strings.Repeat("😀", 51):  strings.Repeat("😀", 49) + "…",
	} {
		got := pushText(in)
		if got != want || len(utf16.Encode([]rune(got))) > 100 {
			t.Fatalf("%q", got)
		}
	}
}

// The service learns ids only, and of an alert with names in it the fixed
// words.
func TestPushData(t *testing.T) {
	got := make(chan map[string]any, 1)
	a, p := pushApp(t, func(_ http.ResponseWriter, r *http.Request) {
		var body map[string]any
		json.NewDecoder(r.Body).Decode(&body)
		got <- body
	})
	registerPhone(t, a, p, `{"token":"`+pushToken+`"}`)
	a.remote = newRemoteBroker(a, nil)
	_, finish := a.TrackExternalApproval("ws-1", "terminal:term-1", alrt.ApprovalRequest{RequestID: "req-1", SessionID: "term-1", ToolName: "Bash", Reason: "rm -rf 机密"})
	defer finish()
	body := <-got
	if body["message"] != "有操作等你审批" || body["id"] != a.RecentAlerts()[0].ID {
		t.Fatalf("%v", body)
	}
	data, _ := json.Marshal(body["data"])
	if string(data) != `{"d":"dev-1","k":"approval","n":1,"r":"req-1","s":"term-1","w":"ws-1"}` {
		t.Fatalf("data = %s", data)
	}
	if al := a.RecentAlerts()[0]; al.Workspace != "ws-1" || al.Request != "req-1" {
		t.Fatalf("%+v", al)
	}
	finish()

	a.sendAlert(mesh.TaskAlert{Message: "「机密」好了", Push: "任务交付了", Title: "机密", Session: "/Users/me/机密", Bot: "bot-1"})
	raw, _ := json.Marshal(<-got)
	if s := string(raw); strings.Contains(s, "机密") || strings.Contains(s, "/Users") || !strings.Contains(s, "任务交付了") || !strings.Contains(s, `"data":{"b":"bot-1","d":"dev-1","k":"other"}`) {
		t.Fatalf("sent %s", s)
	}
	if raw, _ := json.Marshal(a.RecentAlerts()[0]); strings.Contains(string(raw), "任务交付了") {
		t.Fatalf("push words in the alert: %s", raw)
	}
}
