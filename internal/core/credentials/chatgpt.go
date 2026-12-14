package credentials

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

// The ChatGPT (Codex 订阅) sign-in: the Codex CLI's OAuth flow over a plan
// login, which is also what pi-ai's openai-codex provider runs (magpie's
// ChatGPT sign-in, and dsh-llm-pi-ai's own sign-in flow). The browser signs
// in on auth.openai.com and comes back to the Codex CLI's callback address;
// the tokens go to dsh's credential record for the openai-codex route
// instead of an environment key, which is why this credential has none.

const (
	// chatgptClientID is the Codex CLI's client (OpenAI's public client for
	// ChatGPT plan sign-ins; pi-ai and magpie use it as well).
	chatgptClientID = "app_EMoamEEZ73f0CkXaXp7hrann"
	chatgptScope    = "openid profile email offline_access"
	// chatgptRedirect is the only callback OpenAI lets that client use: the
	// Codex CLI's own address on 127.0.0.1:1455.
	chatgptRedirect = "http://localhost:1455/auth/callback"
	// ChatGPT is the route id of the ChatGPT (Codex plan) subscription in
	// dsh's catalog (pi-ai's openai-codex provider).
	ChatGPT = "openai-codex"
	// ChatGPTGrantEnv carries the grant to a runtime: the sign-in's tokens,
	// which the bridge seeds dsh's credential record with. "logout" removes
	// the record instead.
	ChatGPTGrantEnv = "ALCOVE_CHATGPT_GRANT"
	// ChatGPTRecord is the credential record dsh keeps a sign-in under; the
	// bridge and pi-ai both address it by this key.
	ChatGPTRecord = "llm-pi-ai/openai-codex"
)

// chatgptSite is OpenAI's sign-in service, whose /oauth/authorize the browser
// opens and whose /oauth/token the callback exchanges at. A var, for the
// tests to point at their own server.
var chatgptSite = "https://auth.openai.com"

// chatgptListen is where the callback server answers. The authorize page's
// redirect_uri stays the registered address; a var, for the tests to take a
// free port.
var chatgptListen = "127.0.0.1:1455"

// chatgptDeadline is how long a sign-in waits for the browser.
const chatgptDeadline = 10 * time.Minute

// ChatGPTFlow is a sign-in flow: the page to open in the browser, and the
// local callback that finishes it.
type ChatGPTFlow struct {
	// URL is the sign-in page to open; the browser returns to this
	// process's callback once signed in.
	URL string

	client   *http.Client
	site     string
	verifier string
	state    string
	deadline time.Time
	ln       net.Listener
	srv      *http.Server
	results  chan chatgptResult
	closeOne sync.Once
}

// ChatGPTAuth is what a finished sign-in gives: the plan's tokens and the
// account they are for.
type ChatGPTAuth struct {
	Access    string
	Refresh   string
	Expires   time.Time
	AccountID string
	Email     string // the account's email, for the page
	Plan      string // the plan's name, for the page
}

type chatgptResult struct {
	auth *ChatGPTAuth
	err  error
}

// chatgptVerifier makes a PKCE verifier and its S256 challenge.
func chatgptVerifier() (verifier, challenge string, err error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", "", err
	}
	verifier = base64.RawURLEncoding.EncodeToString(b)
	sum := sha256.Sum256([]byte(verifier))
	return verifier, base64.RawURLEncoding.EncodeToString(sum[:]), nil
}

// ChatGPTStart opens a sign-in flow: it listens on the Codex CLI's callback
// address and returns the browser page that starts it. Wait finishes it.
func ChatGPTStart(ctx context.Context, client *http.Client) (*ChatGPTFlow, error) {
	if client == nil {
		client = http.DefaultClient
	}
	verifier, challenge, err := chatgptVerifier()
	if err != nil {
		return nil, err
	}
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return nil, err
	}
	state := hex.EncodeToString(b)
	f := &ChatGPTFlow{
		client: client, site: chatgptSite, verifier: verifier, state: state,
		deadline: time.Now().Add(chatgptDeadline), results: make(chan chatgptResult, 1),
	}
	// The callback must answer on the registered address; another Codex
	// sign-in (the CLI, magpie) holding the port is the one refusal worth
	// naming.
	ln, err := net.Listen("tcp", chatgptListen)
	if err != nil {
		return nil, fmt.Errorf("ChatGPT 登录的回调地址 127.0.0.1:1455 被占用（Codex CLI 或 magpie 正在登录？）：%w", err)
	}
	f.ln = ln
	u, err := url.Parse(f.site + "/oauth/authorize")
	if err != nil {
		f.Close()
		return nil, err
	}
	q := u.Query()
	q.Set("response_type", "code")
	q.Set("client_id", chatgptClientID)
	q.Set("redirect_uri", chatgptRedirect)
	q.Set("scope", chatgptScope)
	q.Set("code_challenge", challenge)
	q.Set("code_challenge_method", "S256")
	q.Set("state", state)
	q.Set("id_token_add_organizations", "true")
	q.Set("codex_cli_simplified_flow", "true")
	q.Set("originator", "alcove")
	u.RawQuery = q.Encode()
	f.URL = u.String()

	mux := http.NewServeMux()
	mux.HandleFunc("/auth/callback", f.callback)
	f.srv = &http.Server{Handler: mux, ReadHeaderTimeout: 10 * time.Second}
	go func() {
		if err := f.srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			f.deliver(chatgptResult{err: fmt.Errorf("回调服务：%w", err)})
		}
	}()
	return f, nil
}

// callback is the browser's return: it exchanges the code and answers the
// page.
func (f *ChatGPTFlow) callback(w http.ResponseWriter, r *http.Request) {
	if got := r.URL.Query().Get("state"); got != f.state {
		f.deliver(chatgptResult{err: errors.New("登录回调的状态不符，请重新登录")})
		f.page(w, "登录没有完成，可以回到 Alcove 重试。")
		return
	}
	if e := r.URL.Query().Get("error"); e != "" {
		msg := r.URL.Query().Get("error_description")
		if msg == "" {
			msg = e
		}
		f.deliver(chatgptResult{err: fmt.Errorf("ChatGPT 登录被拒绝：%s", msg)})
		f.page(w, "登录没有完成，可以回到 Alcove 重试。")
		return
	}
	code := r.URL.Query().Get("code")
	if code == "" {
		f.deliver(chatgptResult{err: errors.New("登录回调没有授权码")})
		f.page(w, "登录没有完成，可以回到 Alcove 重试。")
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	auth, err := f.exchange(ctx, code)
	f.deliver(chatgptResult{auth: auth, err: err})
	if err != nil {
		f.page(w, "登录没有完成，可以回到 Alcove 重试。")
		return
	}
	f.page(w, "登录完成，可以回到 Alcove 了。")
}

// page answers the browser's callback with a short page.
func (f *ChatGPTFlow) page(w http.ResponseWriter, text string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	io.WriteString(w, "<!doctype html><meta charset=utf-8><title>Alcove</title>"+
		"<p style=\"font:16px/1.6 -apple-system,system-ui,sans-serif;margin:3em\">"+text+"</p>")
}

// deliver hands the flow's one result to Wait.
func (f *ChatGPTFlow) deliver(r chatgptResult) {
	select {
	case f.results <- r:
	default:
	}
}

// Wait waits for the browser to finish the sign-in.
func (f *ChatGPTFlow) Wait(ctx context.Context) (*ChatGPTAuth, error) {
	defer f.Close()
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case r := <-f.results:
		return r.auth, r.err
	case <-time.After(time.Until(f.deadline)):
		return nil, errors.New("ChatGPT 登录超时，请重新登录")
	}
}

// Close stops the callback server; the flow's Wait returns ctx or deadline
// after it, if it is still waiting.
func (f *ChatGPTFlow) Close() {
	f.closeOne.Do(func() {
		if f.srv != nil {
			f.srv.Close()
		}
	})
}

// chatgptTokens is the token endpoint's answer.
type chatgptTokens struct {
	Access    string `json:"access_token"`
	Refresh   string `json:"refresh_token"`
	ID        string `json:"id_token"`
	ExpiresIn int64  `json:"expires_in"`
}

// token asks OpenAI's token endpoint with form values.
func (f *ChatGPTFlow) token(ctx context.Context, form url.Values) (*chatgptTokens, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, f.site+"/oauth/token", strings.NewReader(form.Encode()))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	res, err := f.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	if err != nil {
		return nil, err
	}
	var t chatgptTokens
	if err := json.Unmarshal(raw, &t); err != nil {
		if res.StatusCode/100 != 2 {
			return nil, fmt.Errorf("ChatGPT 登录失败（HTTP %d）：%s", res.StatusCode, strings.TrimSpace(string(raw)))
		}
		return nil, fmt.Errorf("ChatGPT 登录的回答看不懂：%w", err)
	}
	if res.StatusCode/100 != 2 {
		var e struct {
			Error            string `json:"error"`
			ErrorDescription string `json:"error_description"`
		}
		_ = json.Unmarshal(raw, &e)
		said := e.ErrorDescription
		if said == "" {
			said = e.Error
		}
		if said == "" {
			said = strings.TrimSpace(string(raw))
		}
		return nil, fmt.Errorf("ChatGPT 登录失败（HTTP %d）：%s", res.StatusCode, said)
	}
	if t.Access == "" || t.Refresh == "" {
		return nil, errors.New("ChatGPT 登录没有拿到 token")
	}
	return &t, nil
}

// exchange trades the callback's code for the plan's tokens.
func (f *ChatGPTFlow) exchange(ctx context.Context, code string) (*ChatGPTAuth, error) {
	form := url.Values{}
	form.Set("grant_type", "authorization_code")
	form.Set("client_id", chatgptClientID)
	form.Set("code", code)
	form.Set("code_verifier", f.verifier)
	form.Set("redirect_uri", chatgptRedirect)
	t, err := f.token(ctx, form)
	if err != nil {
		return nil, err
	}
	return chatgptAuthOf(t)
}

// chatgptAuthOf reads a token answer into the sign-in's facts.
func chatgptAuthOf(t *chatgptTokens) (*ChatGPTAuth, error) {
	claims := chatgptClaims(t.Access)
	authAny, _ := claims["https://api.openai.com/auth"].(map[string]any)
	account, _ := authAny["chatgpt_account_id"].(string)
	if account == "" {
		return nil, errors.New("ChatGPT 登录的 token 里没有账号 ID")
	}
	auth := &ChatGPTAuth{
		Access:    t.Access,
		Refresh:   t.Refresh,
		Expires:   time.Now().Add(time.Duration(t.ExpiresIn) * time.Second),
		AccountID: account,
		Plan:      claimStr(authAny["chatgpt_plan_type"]),
	}
	if id := chatgptClaims(t.ID); id != nil {
		auth.Email = claimStr(id["email"])
	}
	if auth.Email == "" {
		auth.Email = claimStr(claims["email"])
	}
	return auth, nil
}

// claimStr is a JWT claim's string form, "" for anything else.
func claimStr(v any) string {
	s, _ := v.(string)
	return s
}

// chatgptClaims decodes a JWT's payload without verifying it: the sign-in
// only reads who the account is.
func chatgptClaims(tok string) map[string]any {
	parts := strings.Split(tok, ".")
	if len(parts) != 3 {
		return nil
	}
	raw, err := base64.RawURLEncoding.DecodeString(strings.TrimRight(parts[1], "="))
	if err != nil {
		return nil
	}
	var m map[string]any
	if json.Unmarshal(raw, &m) != nil {
		return nil
	}
	return m
}

// ChatGPTRefresh renews an expired grant's tokens.
func ChatGPTRefresh(ctx context.Context, client *http.Client, refresh string) (*ChatGPTAuth, error) {
	if client == nil {
		client = http.DefaultClient
	}
	f := &ChatGPTFlow{client: client, site: chatgptSite}
	form := url.Values{}
	form.Set("grant_type", "refresh_token")
	form.Set("refresh_token", refresh)
	form.Set("client_id", chatgptClientID)
	t, err := f.token(ctx, form)
	if err != nil {
		return nil, err
	}
	return chatgptAuthOf(t)
}

// Grant is the credential's stored key: pi-ai's oauth credential (the dsh
// store keeps it verbatim) with the account's email and plan for the page.
func (a ChatGPTAuth) Grant() string {
	b, _ := json.Marshal(struct {
		Type      string `json:"type"`
		Access    string `json:"access"`
		Refresh   string `json:"refresh"`
		Expires   int64  `json:"expires"`
		AccountID string `json:"accountId"`
		Email     string `json:"email,omitempty"`
		Plan      string `json:"plan,omitempty"`
	}{"oauth", a.Access, a.Refresh, a.Expires.UnixMilli(), a.AccountID, a.Email, a.Plan})
	return string(b)
}

// ChatGPTGrantOf reads a credential's stored key.
func ChatGPTGrantOf(key string) (ChatGPTAuth, error) {
	var g struct {
		Type      string `json:"type"`
		Access    string `json:"access"`
		Refresh   string `json:"refresh"`
		Expires   int64  `json:"expires"`
		AccountID string `json:"accountId"`
		Email     string `json:"email,omitempty"`
		Plan      string `json:"plan,omitempty"`
	}
	if err := json.Unmarshal([]byte(key), &g); err != nil {
		return ChatGPTAuth{}, fmt.Errorf("ChatGPT 凭据看不懂：%w", err)
	}
	if g.Type != "oauth" || g.Access == "" || g.Refresh == "" || g.AccountID == "" {
		return ChatGPTAuth{}, errors.New("ChatGPT 凭据不完整，请重新登录")
	}
	return ChatGPTAuth{
		Access: g.Access, Refresh: g.Refresh, Expires: time.UnixMilli(g.Expires),
		AccountID: g.AccountID, Email: g.Email, Plan: g.Plan,
	}, nil
}

// chatgptGrantEnv is what a runtime is given: pi-ai's oauth credential,
// without the page's own fields.
func chatgptGrantEnv(a ChatGPTAuth) string {
	b, _ := json.Marshal(struct {
		Type      string `json:"type"`
		Access    string `json:"access"`
		Refresh   string `json:"refresh"`
		Expires   int64  `json:"expires"`
		AccountID string `json:"accountId"`
	}{"oauth", a.Access, a.Refresh, a.Expires.UnixMilli(), a.AccountID})
	return string(b)
}
