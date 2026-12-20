package app

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
)

type mcpGrant struct {
	Access                     string `json:"access_token"`
	Refresh                    string `json:"refresh_token"`
	Lifetime                   int64  `json:"expires_in"`
	Expires                    int64
	Client, Endpoint, Resource string
	ClientSecret               string // from a server that registers no public clients
}

type mcpIssuer struct {
	Issuer        string
	Resource      string `json:"-"`
	RequireIssuer bool   `json:"authorization_response_iss_parameter_supported"`
	Authorize     string `json:"authorization_endpoint"`
	Token         string `json:"token_endpoint"`
	Register      string `json:"registration_endpoint"`
}

func mcpOAuthRequest(ctx context.Context, endpoint, content, body string, out any) error {
	if !validMCPAddress(endpoint) {
		return errors.New("OAuth 地址需要 HTTPS 或本机回环地址")
	}
	method := "GET"
	if content != "" {
		method = "POST"
	}
	req, err := http.NewRequestWithContext(ctx, method, endpoint, strings.NewReader(body))
	if err != nil {
		return errors.New("OAuth 地址无效")
	}
	if content != "" {
		req.Header.Set("Content-Type", content)
	}
	req.Header.Set("Accept", "application/json")
	client := http.Client{Timeout: 15 * time.Second, CheckRedirect: noMCPRedirect}
	res, err := client.Do(req)
	if err != nil {
		return errors.New("无法连接 OAuth 服务")
	}
	defer res.Body.Close()
	if res.StatusCode/100 != 2 {
		return fmt.Errorf("OAuth 服务返回 HTTP %d", res.StatusCode)
	}
	if json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(out) != nil {
		return errors.New("OAuth 响应无效")
	}
	return nil
}

func discoverMCP(ctx context.Context, raw string) (mcpIssuer, string, error) {
	var issuer mcpIssuer
	if !validMCPAddress(raw) {
		return issuer, "", errors.New("OAuth 需要 HTTPS 或本机回环地址")
	}
	u, _ := url.Parse(raw)
	origin := u.Scheme + "://" + u.Host
	auth := origin
	scope := ""
	resource := raw
	places := []string{origin + "/.well-known/oauth-protected-resource" + strings.TrimSuffix(u.EscapedPath(), "/"), origin + "/.well-known/oauth-protected-resource"}
	challenge := mcpChallenge(ctx, raw)
	if m := challengeMetadata.FindStringSubmatch(challenge); m != nil {
		places = append([]string{m[1]}, places...)
	}
	for _, place := range places {
		var meta struct {
			Resource string
			Servers  []string `json:"authorization_servers"`
			Scopes   []string `json:"scopes_supported"`
		}
		if mcpOAuthRequest(ctx, place, "", "", &meta) == nil && len(meta.Servers) > 0 {
			if meta.Resource != "" && !strings.HasPrefix(strings.TrimSuffix(raw, "/")+"/", strings.TrimSuffix(meta.Resource, "/")+"/") {
				return issuer, "", errors.New("OAuth 资源与服务地址不匹配")
			}
			if meta.Resource != "" {
				resource = meta.Resource
			}
			auth = meta.Servers[0]
			scope = strings.Join(meta.Scopes, " ")
			break
		}
	}
	if m := challengeScope.FindStringSubmatch(challenge); m != nil {
		scope = m[1]
	}
	a, err := url.Parse(auth)
	if err != nil || !validMCPAddress(auth) || a.RawQuery != "" {
		return issuer, "", errors.New("OAuth 授权方地址无效")
	}
	for _, metadata := range []string{a.Scheme + "://" + a.Host + "/.well-known/oauth-authorization-server" + strings.TrimSuffix(a.EscapedPath(), "/"), strings.TrimSuffix(auth, "/") + "/.well-known/openid-configuration"} {
		var info mcpIssuer
		if mcpOAuthRequest(ctx, metadata, "", "", &info) == nil && strings.TrimSuffix(info.Issuer, "/") == strings.TrimSuffix(auth, "/") && validMCPAddress(info.Authorize) && validMCPAddress(info.Token) && validMCPAddress(info.Register) {
			info.Resource = resource
			return info, scope, nil
		}
	}
	return issuer, "", errors.New("未发现支持动态客户端注册的 OAuth 服务，可改用请求头令牌")
}

var challengeMetadata = regexp.MustCompile(`(?i)resource_metadata="([^"]+)"`)
var challengeScope = regexp.MustCompile(`(?i)\bscope="([^"]+)"`)

// mcpChallenge is what the server says about signing in when asked without
// a token, "" when it says nothing.
func mcpChallenge(ctx context.Context, raw string) string {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, raw, strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"ping"}`))
	if err != nil {
		return ""
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	client := http.Client{CheckRedirect: noMCPRedirect}
	res, err := client.Do(req)
	if err != nil {
		return ""
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusUnauthorized {
		return ""
	}
	return strings.Join(res.Header.Values("WWW-Authenticate"), ", ")
}

func (g *mcpGrant) exchange(ctx context.Context, resource string, form url.Values) error {
	form.Set("client_id", g.Client)
	form.Set("resource", resource)
	if g.ClientSecret != "" {
		form.Set("client_secret", g.ClientSecret)
	}
	next := mcpGrant{Client: g.Client, Endpoint: g.Endpoint}
	if err := mcpOAuthRequest(ctx, g.Endpoint, "application/x-www-form-urlencoded", form.Encode(), &next); err != nil {
		return err
	}
	if next.Access == "" {
		return errors.New("没有取得访问令牌")
	}
	next.Client, next.Endpoint, next.Resource = g.Client, g.Endpoint, resource
	next.ClientSecret = g.ClientSecret
	if next.Refresh == "" {
		next.Refresh = g.Refresh
	}
	next.Expires = 0
	if next.Lifetime > 0 {
		next.Expires = time.Now().Unix() + next.Lifetime
	}
	*g = next
	return nil
}

func browserMCPGrant(ctx context.Context, resource string, open func(string) error) (mcpGrant, error) {
	var g mcpGrant
	issuer, scope, err := discoverMCP(ctx, resource)
	if err != nil {
		return g, err
	}
	resource = issuer.Resource
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return g, err
	}
	defer ln.Close()
	redirect := "http://" + ln.Addr().String() + "/callback"
	registration, _ := json.Marshal(agentMap{"client_name": "Alcove", "redirect_uris": []string{redirect}, "grant_types": []string{"authorization_code", "refresh_token"}, "response_types": []string{"code"}, "token_endpoint_auth_method": "none"})
	var client struct {
		ID     string `json:"client_id"`
		Secret string `json:"client_secret"`
	}
	if err := mcpOAuthRequest(ctx, issuer.Register, "application/json", string(registration), &client); err != nil {
		return g, err
	}
	if client.ID == "" {
		return g, errors.New("服务没有分配客户端标识")
	}
	state := rand.Text()
	verifier := rand.Text() + rand.Text()
	challenge := sha256.Sum256([]byte(verifier))
	u, _ := url.Parse(issuer.Authorize)
	q := u.Query()
	for k, v := range map[string]string{"client_id": client.ID, "resource": resource, "response_type": "code", "state": state, "code_challenge_method": "S256", "code_challenge": base64.RawURLEncoding.EncodeToString(challenge[:]), "redirect_uri": redirect} {
		q.Set(k, v)
	}
	if scope != "" {
		q.Set("scope", scope)
	}
	u.RawQuery = q.Encode()
	result := make(chan string, 1)
	srv := &http.Server{ReadHeaderTimeout: 5 * time.Second, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		q := r.URL.Query()
		invalid := len(q["state"]) != 1 || q.Get("state") != state || (q.Get("code") == "") == (q.Get("error") == "") || len(q["code"])+len(q["error"]) != 1
		if len(q["iss"]) > 1 || (issuer.RequireIssuer || q.Has("iss")) && q.Get("iss") != issuer.Issuer {
			invalid = true
		}
		if invalid || r.Method != "GET" || r.URL.Path != "/callback" || r.Host != ln.Addr().String() {
			http.Error(w, "请求无效", 400)
			return
		}
		fmt.Fprint(w, "已收到授权结果，请返回 Alcove。")
		select {
		case result <- r.URL.Query().Get("code"):
		default:
		}
	})}
	go srv.Serve(ln)
	defer srv.Close()
	if err := open(u.String()); err != nil {
		return g, errors.New("无法打开浏览器")
	}
	select {
	case <-ctx.Done():
		return g, errors.New("登录已取消或超时")
	case code := <-result:
		if code == "" {
			return g, errors.New("未授予访问权限")
		}
		g.Client, g.Endpoint, g.ClientSecret = client.ID, issuer.Token, client.Secret
		err := g.exchange(ctx, resource, url.Values{"grant_type": {"authorization_code"}, "code": {code}, "redirect_uri": {redirect}, "code_verifier": {verifier}})
		return g, err
	}
}

func (a *App) oauthKey(v MCPServer) string {
	return fmt.Sprintf("%s/oauth/%x", a.bridgeKey(v), sha256.Sum256([]byte(v.URL)))
}
func (a *App) clearOAuth(v MCPServer) {
	if v.OAuth {
		a.dropGrant(a.oauthKey(v))
	}
}

// Windows keeps at most 2560 bytes in one credential, less than some access
// tokens. A longer grant is split: the parts first, then the head naming
// them, so another process never reads half of two grants.
const grantPart = 2000

type grantHead struct {
	Parts string `json:"parts"`
	Count int    `json:"count"`
}

func (a *App) grantHead(key string) (grantHead, []byte) {
	var head grantHead
	b, err := a.cfg.Secrets.Get(key)
	if err == nil {
		_ = json.Unmarshal(b, &head)
	}
	return head, b
}

func (a *App) dropParts(key string, head grantHead) {
	for i := range min(head.Count, 100) {
		_ = a.cfg.Secrets.Delete(fmt.Sprintf("%s/%s/%d", key, head.Parts, i))
	}
}

func (a *App) dropGrant(key string) {
	head, _ := a.grantHead(key)
	_ = a.cfg.Secrets.Delete(key)
	a.dropParts(key, head)
}

func (a *App) saveGrant(v MCPServer, g mcpGrant) error {
	b, err := json.Marshal(g)
	if err != nil {
		return err
	}
	key := a.oauthKey(v)
	old, _ := a.grantHead(key)
	var head grantHead
	if len(b) > grantPart {
		head.Parts = rand.Text()
		for part := range slices.Chunk(b, grantPart) {
			if err := a.cfg.Secrets.Set(fmt.Sprintf("%s/%s/%d", key, head.Parts, head.Count), part); err != nil {
				a.dropParts(key, head)
				return err
			}
			head.Count++
		}
		if b, err = json.Marshal(head); err != nil {
			return err
		}
	}
	if err := a.cfg.Secrets.Set(key, b); err != nil {
		a.dropParts(key, head)
		return err
	}
	a.dropParts(key, old)
	return nil
}

func (a *App) loadGrant(v MCPServer) (mcpGrant, error) {
	var g mcpGrant
	key := a.oauthKey(v)
	head, b := a.grantHead(key)
	if head.Count > 0 {
		b = nil
		for i := range min(head.Count, 100) {
			part, err := a.cfg.Secrets.Get(fmt.Sprintf("%s/%s/%d", key, head.Parts, i))
			if err != nil {
				return g, errSignInAgain
			}
			b = append(b, part...)
		}
	}
	if json.Unmarshal(b, &g) != nil || g.Access == "" {
		return g, errSignInAgain
	}
	return g, nil
}

var errSignInAgain = errors.New("登录已失效，请在 Alcove 里重新登录这个 MCP 服务")

var oauthRefresh sync.Mutex

// oauthAccess is a usable access token. refused is one the server turned
// down although it had not expired, "" for none.
func (a *App) oauthAccess(ctx context.Context, v MCPServer, refused string) (string, error) {
	oauthRefresh.Lock()
	defer oauthRefresh.Unlock()
	g, err := a.loadGrant(v)
	if err != nil {
		return "", err
	}
	if g.Access != refused && (g.Expires == 0 || g.Expires > time.Now().Unix()+15) {
		return g.Access, nil
	}
	if g.Refresh == "" {
		return "", errSignInAgain
	}
	used := g.Access
	err = g.exchange(ctx, g.Resource, url.Values{"grant_type": {"refresh_token"}, "refresh_token": {g.Refresh}})
	// Another client's bridge may have used up the same refresh token, or
	// the user may have signed out meanwhile.
	now, loadErr := a.loadGrant(v)
	if loadErr != nil {
		return "", loadErr
	}
	if now.Access != used {
		return now.Access, nil
	}
	if err != nil {
		return "", fmt.Errorf("登录没能续期：%w", err)
	}
	return g.Access, a.saveGrant(v, g)
}

// A nil opener disconnects the saved grant. Never hold the app lock while
// waiting for the browser, or attach its result to a changed server.
func (a *App) MCPLogin(ctx context.Context, v MCPServer, open func(string) error) error {
	if v.Plugin != "" || v.Type != MCPHTTP {
		return ErrMCPRead
	}
	var grant mcpGrant
	if open != nil {
		for _, h := range v.Headers {
			if strings.EqualFold(h.Key, "Authorization") {
				return errors.New("请先移除手动填写的 Authorization 请求头")
			}
		}
		var err error
		grant, err = browserMCPGrant(ctx, v.URL, open)
		if err != nil {
			return err
		}
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	f, err := a.readMCPFile()
	if err != nil {
		return err
	}
	for i, s := range f.Servers {
		if !bytes.Equal(bridgeDigest(v), bridgeDigest(s)) {
			continue
		}
		if s.BridgeID == "" {
			s.BridgeID = rand.Text()
		}
		old := s
		if open != nil {
			if err := a.saveGrant(s, grant); err != nil {
				return err
			}
		}
		s.OAuth = open != nil
		if err := a.bindBridge(s); err != nil {
			return err
		}
		f.Servers[i] = s
		if err := a.writeMCPFile(f); err != nil {
			_ = a.bindBridge(old)
			return err
		}
		if open == nil {
			a.clearOAuth(old)
		}
		return nil
	}
	return errors.New("服务已更改，请重新登录")
}
