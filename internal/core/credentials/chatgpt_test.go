package credentials

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// jwtFor is a JWT with payload claims, unsigned: the sign-in only reads it.
func jwtFor(claims map[string]any) string {
	head := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"none"}`))
	b, _ := json.Marshal(claims)
	return head + "." + base64.RawURLEncoding.EncodeToString(b) + ".sig"
}

// chatgptTokensFor is the token endpoint's answer for an account.
func chatgptTokensFor(account, email, plan string) map[string]any {
	return map[string]any{
		"access_token": jwtFor(map[string]any{
			"email": email,
			"https://api.openai.com/auth": map[string]any{
				"chatgpt_account_id": account,
				"chatgpt_plan_type":  plan,
			},
		}),
		"refresh_token": "ref-1",
		"id_token":      jwtFor(map[string]any{"email": email}),
		"expires_in":    3600,
	}
}

// chatgptStub answers the token endpoint, checking the exchange's form.
func chatgptStub(t *testing.T) (*httptest.Server, *url.Values) {
	t.Helper()
	var mu sync.Mutex
	last := &url.Values{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/oauth/token" || r.Method != http.MethodPost {
			http.Error(w, "not found", http.StatusNotFound)
			return
		}
		_ = r.ParseForm()
		mu.Lock()
		*last = r.PostForm
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(chatgptTokensFor("acct-1", "zc@example.com", "pro"))
	}))
	t.Cleanup(srv.Close)
	return srv, last
}

// withChatGPT points the sign-in at srv, listening on a free port.
func withChatGPT(t *testing.T, srv *httptest.Server) {
	t.Helper()
	site, listen := chatgptSite, chatgptListen
	t.Cleanup(func() { chatgptSite, chatgptListen = site, listen })
	chatgptSite, chatgptListen = srv.URL, "127.0.0.1:0"
}

func TestChatGPTStartURL(t *testing.T) {
	srv, _ := chatgptStub(t)
	withChatGPT(t, srv)
	f, err := ChatGPTStart(context.Background(), srv.Client())
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	u, err := url.Parse(f.URL)
	if err != nil {
		t.Fatal(err)
	}
	q := u.Query()
	for _, tc := range []struct{ key, want string }{
		{"client_id", chatgptClientID},
		{"redirect_uri", chatgptRedirect},
		{"scope", chatgptScope},
		{"code_challenge_method", "S256"},
		{"state", f.state},
		{"response_type", "code"},
		{"codex_cli_simplified_flow", "true"},
	} {
		if got := q.Get(tc.key); got != tc.want {
			t.Fatalf("%s = %q, want %q", tc.key, got, tc.want)
		}
	}
	if q.Get("code_challenge") == "" || strings.Contains(q.Get("code_challenge"), f.verifier) {
		t.Fatalf("the challenge should be the S256 of the verifier, not the verifier: %q", q.Get("code_challenge"))
	}
}

func TestChatGPTSignIn(t *testing.T) {
	srv, form := chatgptStub(t)
	withChatGPT(t, srv)
	f, err := ChatGPTStart(context.Background(), srv.Client())
	if err != nil {
		t.Fatal(err)
	}
	// The browser comes back to the callback with the code.
	addr := f.ln.Addr().String()
	go func() {
		res, err := http.Get("http://" + addr + "/auth/callback?code=code-1&state=" + url.QueryEscape(f.state))
		if err == nil {
			res.Body.Close()
		}
	}()
	auth, err := f.Wait(context.Background())
	if err != nil {
		t.Fatalf("wait: %v", err)
	}
	if auth.AccountID != "acct-1" || auth.Email != "zc@example.com" || auth.Plan != "pro" {
		t.Fatalf("auth: %+v", auth)
	}
	if auth.Refresh != "ref-1" || auth.Access == "" || auth.Expires.Before(time.Now().Add(time.Hour-time.Minute)) {
		t.Fatalf("tokens: %+v", auth)
	}
	if got := (*form).Get("grant_type"); got != "authorization_code" {
		t.Fatalf("the exchange's grant_type: %q", got)
	}
	if got := (*form).Get("code_verifier"); got != f.verifier {
		t.Fatalf("the exchange's code_verifier: %q", got)
	}
	if got := (*form).Get("redirect_uri"); got != chatgptRedirect {
		t.Fatalf("the exchange's redirect_uri: %q", got)
	}
}

func TestChatGPTCallbackRefusals(t *testing.T) {
	srv, _ := chatgptStub(t)
	withChatGPT(t, srv)
	// A callback with the wrong state is refused, and the flow is over.
	f, err := ChatGPTStart(context.Background(), srv.Client())
	if err != nil {
		t.Fatal(err)
	}
	addr := f.ln.Addr().String()
	go func() {
		res, err := http.Get("http://" + addr + "/auth/callback?code=code-1&state=wrong")
		if err == nil {
			res.Body.Close()
		}
	}()
	if _, err := f.Wait(context.Background()); err == nil || !strings.Contains(err.Error(), "状态") {
		t.Fatalf("wrong state: %v", err)
	}
	// A refusal on the page says who said no.
	f2, err := ChatGPTStart(context.Background(), srv.Client())
	if err != nil {
		t.Fatal(err)
	}
	addr2 := f2.ln.Addr().String()
	go func() {
		res, err := http.Get("http://" + addr2 + "/auth/callback?error=access_denied&error_description=the%20user%20denied&state=" + url.QueryEscape(f2.state))
		if err == nil {
			res.Body.Close()
		}
	}()
	if _, err := f2.Wait(context.Background()); err == nil || !strings.Contains(err.Error(), "被拒绝") {
		t.Fatalf("refused: %v", err)
	}
}

func TestChatGPTRefresh(t *testing.T) {
	srv, form := chatgptStub(t)
	withChatGPT(t, srv)
	auth, err := ChatGPTRefresh(context.Background(), srv.Client(), "ref-old")
	if err != nil {
		t.Fatalf("refresh: %v", err)
	}
	if auth.Refresh != "ref-1" || auth.AccountID != "acct-1" {
		t.Fatalf("refreshed: %+v", auth)
	}
	if (*form).Get("grant_type") != "refresh_token" || (*form).Get("refresh_token") != "ref-old" {
		t.Fatalf("the refresh's form: %v", *form)
	}
	// A refusal answers with its status and what it said.
	bad := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		w.Write([]byte(`{"error":"invalid_grant","error_description":"token expired"}`))
	}))
	defer bad.Close()
	withChatGPT(t, bad)
	if _, err := ChatGPTRefresh(context.Background(), bad.Client(), "gone"); err == nil || !strings.Contains(err.Error(), "token expired") {
		t.Fatalf("refused refresh: %v", err)
	}
}

func TestChatGPTGrant(t *testing.T) {
	auth := ChatGPTAuth{
		Access: "acc", Refresh: "ref", Expires: time.UnixMilli(1800000000000),
		AccountID: "acct-1", Email: "zc@example.com", Plan: "pro",
	}
	got, err := ChatGPTGrantOf(auth.Grant())
	if err != nil {
		t.Fatalf("round trip: %v", err)
	}
	if got.Access != "acc" || got.Refresh != "ref" || got.AccountID != "acct-1" || got.Email != "zc@example.com" || got.Plan != "pro" {
		t.Fatalf("round trip: %+v", got)
	}
	// The runtime's seed is pi-ai's credential: no page fields.
	var env map[string]any
	if err := json.Unmarshal([]byte(chatgptGrantEnv(auth)), &env); err != nil {
		t.Fatal(err)
	}
	if env["type"] != "oauth" || env["access"] != "acc" || env["refresh"] != "ref" || env["accountId"] != "acct-1" {
		t.Fatalf("grant env: %v", env)
	}
	if _, ok := env["email"]; ok {
		t.Fatalf("the grant env carries the page's fields: %v", env)
	}
	for _, bad := range []string{"", "{}", `{"type":"oauth"}`, `{"type":"api","access":"a","refresh":"r","accountId":"x"}`} {
		if _, err := ChatGPTGrantOf(bad); err == nil {
			t.Fatalf("grant %q should be refused", bad)
		}
	}
}

func TestLaunchEnvChatGPT(t *testing.T) {
	dir := t.TempDir()
	s := &Store{Path: filepath.Join(dir, "credentials.json"), Secrets: &memSecrets{m: map[string][]byte{}}}
	auth := ChatGPTAuth{Access: "acc", Refresh: "ref", Expires: time.Now().Add(time.Hour), AccountID: "acct-1", Email: "zc@example.com", Plan: "pro"}
	c, err := s.Add("zc@example.com", ChatGPT, "", auth.Grant(), "")
	if err != nil {
		t.Fatalf("add: %v", err)
	}
	provider, model, env, err := s.LaunchEnv(c.ID)
	if err != nil {
		t.Fatalf("launch env: %v", err)
	}
	if provider != ChatGPT || model != "gpt-6.1-sol" {
		t.Fatalf("provider %q model %q", provider, model)
	}
	grant := envValue(env, ChatGPTGrantEnv)
	if grant == "" || strings.Contains(grant, "zc@example.com") {
		t.Fatalf("the grant env should be pi-ai's credential without the page fields: %q", grant)
	}
	var g map[string]any
	if json.Unmarshal([]byte(grant), &g); err != nil || g["accountId"] != "acct-1" {
		t.Fatalf("the grant env: %q (%v)", grant, err)
	}
	// Signing out rides the next launch, once.
	if err := s.ChatGPTSignOut(); err != nil {
		t.Fatal(err)
	}
	_, _, env2, err := s.LaunchEnv(c.ID)
	if err != nil {
		t.Fatal(err)
	}
	if v := envValue(env2, ChatGPTGrantEnv); v != "logout" {
		t.Fatalf("the sign-out env: %q", v)
	}
	_, _, env3, err := s.LaunchEnv(c.ID)
	if err != nil {
		t.Fatal(err)
	}
	if v := envValue(env3, ChatGPTGrantEnv); v == "logout" {
		t.Fatalf("the sign-out should ride one launch only: %q", v)
	}
}

// envValue is env's value for key, "" when absent.
func envValue(env []string, key string) string {
	for _, kv := range env {
		if v, ok := strings.CutPrefix(kv, key+"="); ok {
			return v
		}
	}
	return ""
}

// memSecrets is a SecretStore over a map.
type memSecrets struct {
	mu sync.Mutex
	m  map[string][]byte
}

func (s *memSecrets) Set(key string, value []byte) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.m[key] = append([]byte(nil), value...)
	return nil
}

func (s *memSecrets) Get(key string) ([]byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	v, ok := s.m[key]
	if !ok {
		return nil, ErrNotFound
	}
	return v, nil
}

func (s *memSecrets) Delete(key string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.m, key)
	return nil
}
