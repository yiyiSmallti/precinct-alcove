package connectors

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/credentials"
)

func testLink(t *testing.T, p string, h Handler) *link {
	t.Helper()
	m := New(t.TempDir(), &credentials.MemorySecrets{}, h, nil)
	c := Config{Platform: p, Bot: "index", Owner: "42", Enabled: true}
	l := newLink(t.Context(), c, m)
	l.keys = Keys{Token: "test-long-secret-123"}
	return l
}
func await[T any](t *testing.T, ch <-chan T) T {
	t.Helper()
	select {
	case v := <-ch:
		return v
	case <-time.After(5 * time.Second):
		t.Fatal("no reply")
		var zero T
		return zero
	}
}
func TestConnectorApprovalBoundToOwnerAndThread(t *testing.T) {
	calls := make(chan Turn, 5)
	replies := make(chan string, 5)
	l := testLink(t, Webhook, func(ctx context.Context, turn Turn) (string, error) {
		calls <- turn
		if turn.Text == "ask" {
			return turn.Ask(ctx, "执行？", true, func(s string) bool { return s == "允许" })
		}
		return "done", nil
	})
	l.cfg.Allow = []string{"member"}
	l.send = func(_ context.Context, _ message, s string) error { replies <- s; return nil }
	post := func(id, user, thread, text string, want int) {
		t.Helper()
		if status := l.receive(message{ID: id, Sender: user, Chat: "dm", Thread: thread, Text: text}); status != want {
			t.Fatalf("%s: %d, want %d", id, status, want)
		}
	}
	post("0", "stranger", "a", "ask", 403)
	post("1", "42", "a", "ask", 202)
	first := await(t, calls)
	post("1", "42", "a", "ask", 200)
	post("2", "42", "a", "second", 202)
	v := await(t, replies)
	_, suffix, ok := strings.Cut(v, "/允许 ")
	if !ok {
		t.Fatal(v)
	}
	cmd := "/允许 " + strings.Fields(suffix)[0]
	post("3", "member", "a", cmd, 409)
	post("4", "42", "b", cmd, 409)
	post("5", "42", "a", cmd, 202)
	post("6", "42", "a", cmd, 409)
	if got := await(t, replies); got != "允许" {
		t.Fatal(got)
	}
	if got := await(t, calls); got.Session != first.Session || got.Text != "second" {
		t.Fatal(got)
	}
	post("7", "42", "b", "third", 202)
	if got := await(t, calls); got.Session == first.Session {
		t.Fatal("shared session")
	}
}
func TestConnectorSensitiveAndRate(t *testing.T) {
	l := testLink(t, Telegram, nil)
	var sent string
	l.send = func(_ context.Context, _ message, s string) error { sent = s; return nil }
	for _, text := range []string{"api_key: unintended", "Bearer private", l.keys.Token} {
		l.nextSend = time.Time{}
		if err := l.reply(t.Context(), message{}, text); err == nil || strings.Contains(sent, text) {
			t.Fatal(sent)
		}
	}
	l.cfg.AllowSensitive = true
	l.nextSend = time.Time{}
	if err := l.reply(t.Context(), message{}, "api_key: allowed"); err != nil || sent != "api_key: allowed" {
		t.Fatal(sent)
	}
	for i := range 21 {
		id := string(rune('a' + i))
		code := l.receive(message{ID: id, Chat: "room", Sender: "42", Text: "/回答 stale test"})
		if i < 20 && code != 409 || i == 20 && code != 429 {
			t.Fatalf("%d: %d", i, code)
		}
	}
}
func TestConnectorConfigPreservesUnknownAndSeparatesKeys(t *testing.T) {
	l := testLink(t, Slack, nil)
	m := l.manager
	prev := `{"platform":"slack","future":{"key":3}}`
	path := m.path(Slack)
	if err := os.WriteFile(path, []byte(prev), 0600); err != nil {
		t.Fatal(err)
	}
	l.keys.Aux = "app-secret"
	if err := m.Save(l.cfg, l.keys); err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(path)
	bak, _ := os.ReadFile(path + ".bak")
	if string(bak) != prev || !strings.Contains(string(raw), "future") || strings.Contains(string(raw), "secret") {
		t.Fatal(string(raw), string(bak))
	}
	if k, err := m.keys(Slack, Keys{}); err != nil || k != l.keys {
		t.Fatal(err)
	}
	l.cfg.Owner = ""
	if err := m.Save(l.cfg, Keys{}); err == nil {
		t.Fatal("owner required")
	}
	l.cfg.Enabled = false
	if err := m.Save(l.cfg, Keys{}); err != nil {
		t.Fatal(err)
	}
	if c, err := m.Load(Slack); err != nil || c.Enabled || c.Owner != "42" {
		t.Fatal(c, err)
	}
}
func TestConnectorWebhookAuthAndNoRedirect(t *testing.T) {
	l := testLink(t, Webhook, func(context.Context, Turn) (string, error) { return "ok", nil })
	l.send = func(context.Context, message, string) error { return nil }
	for _, c := range []struct {
		auth, sender string
		want         int
	}{{"", "42", 401}, {l.keys.Token, "24", 403}, {l.keys.Token, "42", 202}} {
		raw, _ := json.Marshal(message{ID: "1", Sender: c.sender, Chat: "dm", Text: "hi"})
		req := httptest.NewRequest("POST", "/chat", strings.NewReader(string(raw)))
		req.Header.Set("Authorization", "Bearer "+c.auth)
		w := httptest.NewRecorder()
		l.incoming(w, req)
		if w.Code != c.want {
			t.Fatal(w.Code)
		}
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" || !strings.HasPrefix(r.Header.Get("X-Alcove-Signature"), "sha256=") || r.Header.Get("Authorization") != "" {
			t.Error("unsafe callback")
		}
		http.Redirect(w, r, "/forbidden", 307)
	}))
	defer srv.Close()
	outgoing := testLink(t, Webhook, nil)
	outgoing.keys.Aux = srv.URL
	if outgoing.sendHook(t.Context(), message{}, "hi") == nil {
		t.Fatal("redirect accepted")
	}
}
