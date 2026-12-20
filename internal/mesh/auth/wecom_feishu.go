package auth

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// verifyFeishuToken validates a Feishu / Lark user_access_token against
// /open-apis/authen/v1/user_info.
func verifyFeishuToken(ctx context.Context, client *http.Client, apiBase, token string) (*VerifiedIdentity, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, apiBase+"/open-apis/authen/v1/user_info", nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+strings.TrimSpace(token))
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("飞书用户信息请求失败：%w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("飞书认证失败：HTTP %d", resp.StatusCode)
	}
	var out struct {
		Code int    `json:"code"`
		Msg  string `json:"msg"`
		Data struct {
			UnionID string `json:"union_id"`
			OpenID  string `json:"open_id"`
			UserID  string `json:"user_id"`
			Name    string `json:"name"`
			EnName  string `json:"en_name"`
			Email   string `json:"email"`
		} `json:"data"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return nil, err
	}
	if out.Code != 0 {
		return nil, fmt.Errorf("飞书认证失败（code=%d）：%s", out.Code, out.Msg)
	}
	sub := firstNonEmpty(out.Data.UnionID, out.Data.OpenID, out.Data.UserID)
	if sub == "" {
		return nil, errors.New("飞书用户信息缺少 union_id / open_id")
	}
	name := firstNonEmpty(out.Data.Name, out.Data.EnName, sub)
	disp := name
	if out.Data.Email != "" && !strings.Contains(disp, out.Data.Email) {
		disp = name + " (" + out.Data.Email + ")"
	}
	return &VerifiedIdentity{
		Provider:   ProviderFeishu,
		Issuer:     apiBase,
		Subject:    sub,
		Display:    disp,
		ProofToken: strings.TrimSpace(token),
	}, nil
}

// loginFeishuBrowser runs Feishu / Lark OAuth 2.0 Authorization Code (+ PKCE)
// flow using a local loopback callback.
func loginFeishuBrowser(ctx context.Context, client *http.Client, req LoginRequest) (*VerifiedIdentity, error) {
	apiBase := strings.TrimRight(strings.TrimSpace(req.Issuer), "/")
	if apiBase == "" {
		apiBase = "https://open.feishu.cn"
	}
	authBase := apiBase
	switch apiBase {
	case "https://open.feishu.cn":
		authBase = "https://accounts.feishu.cn"
	case "https://open.larksuite.com":
		authBase = "https://accounts.larksuite.com"
	}

	verifier := randBase64URL(32)
	sum := sha256.Sum256([]byte(verifier))
	challenge := base64.RawURLEncoding.EncodeToString(sum[:])
	state := randBase64URL(16)

	redirectURI, waitCode, cleanup, err := startLoopbackCallback(state)
	if err != nil {
		return nil, err
	}
	defer cleanup()

	u, err := url.Parse(authBase + "/open-apis/authen/v1/authorize")
	if err != nil {
		return nil, err
	}
	q := u.Query()
	q.Set("client_id", strings.TrimSpace(req.ClientID))
	q.Set("redirect_uri", redirectURI)
	q.Set("response_type", "code")
	q.Set("state", state)
	q.Set("code_challenge", challenge)
	q.Set("code_challenge_method", "S256")
	u.RawQuery = q.Encode()

	if err := req.BrowserOpener(u.String()); err != nil {
		return nil, fmt.Errorf("打开飞书授权页失败：%w", err)
	}
	code, err := waitCode(ctx)
	if err != nil {
		return nil, err
	}

	body := map[string]string{
		"grant_type":    "authorization_code",
		"client_id":     strings.TrimSpace(req.ClientID),
		"code":          code,
		"redirect_uri":  redirectURI,
		"code_verifier": verifier,
	}
	if sec := strings.TrimSpace(req.ClientSecret); sec != "" {
		body["client_secret"] = sec
	}
	rawBody, _ := json.Marshal(body)
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, apiBase+"/open-apis/authen/v2/oauth/token", bytes.NewReader(rawBody))
	if err != nil {
		return nil, err
	}
	httpReq.Header.Set("Content-Type", "application/json; charset=utf-8")
	resp, err := client.Do(httpReq)
	if err != nil {
		return nil, fmt.Errorf("飞书换取访问令牌失败：%w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("飞书换取令牌失败：HTTP %d", resp.StatusCode)
	}
	var tok struct {
		Code        int    `json:"code"`
		Error       string `json:"error"`
		AccessToken string `json:"access_token"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&tok); err != nil {
		return nil, err
	}
	if tok.AccessToken == "" {
		return nil, fmt.Errorf("飞书令牌响应异常（code=%d, error=%s）", tok.Code, tok.Error)
	}
	if req.UseAccountIssuer {
		return verifyFederated(ctx, req, tok.AccessToken, "")
	}
	return verifyFeishuToken(ctx, client, apiBase, tok.AccessToken)
}

// verifyWeComToken validates a WeCom (企业微信) access_token (+ optional OAuth code)
// against /cgi-bin/auth/getuserinfo and enriches display info via /cgi-bin/user/get
// when available.
func verifyWeComToken(ctx context.Context, client *http.Client, apiBase, corpID, token, code string) (*VerifiedIdentity, error) {
	token = strings.TrimSpace(token)
	// Allow convenient "access_token:code" shorthand in single token input.
	if code == "" && strings.Contains(token, ":") {
		if t, c, ok := strings.Cut(token, ":"); ok && t != "" && c != "" {
			token, code = t, c
		}
	}
	u, err := url.Parse(apiBase + "/cgi-bin/auth/getuserinfo")
	if err != nil {
		return nil, err
	}
	q := u.Query()
	q.Set("access_token", token)
	if code != "" {
		q.Set("code", code)
	}
	u.RawQuery = q.Encode()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, err
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("企业微信用户信息请求失败：%w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("企业微信认证失败：HTTP %d", resp.StatusCode)
	}
	var out struct {
		ErrCode    int    `json:"errcode"`
		ErrMsg     string `json:"errmsg"`
		UserID     string `json:"userid"`
		UserIDAlt  string `json:"UserId"`
		OpenUserID string `json:"open_userid"`
		OpenID     string `json:"openid"`
		OpenIDAlt  string `json:"OpenId"`
		CorpID     string `json:"corpid"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return nil, err
	}
	if out.ErrCode != 0 {
		return nil, fmt.Errorf("企业微信认证失败（errcode=%d）：%s", out.ErrCode, out.ErrMsg)
	}
	uid := firstNonEmpty(out.UserID, out.UserIDAlt)
	sub := firstNonEmpty(out.OpenUserID, uid, out.OpenID, out.OpenIDAlt)
	if sub == "" {
		return nil, errors.New("企业微信用户信息缺少 userid / open_userid")
	}
	// The corp namespace must come from the identity provider's answer; the
	// caller-supplied corpID is only a fallback when the IdP omits it.
	effectiveCorp := firstNonEmpty(out.CorpID, corpID)
	if effectiveCorp != "" {
		sub = effectiveCorp + "/" + sub
	}
	disp := firstNonEmpty(uid, sub)
	// Best-effort enrichment for human-readable name/email.
	if uid != "" {
		if name, email := fetchWeComUserProfile(ctx, client, apiBase, token, uid); name != "" {
			disp = name
			if email != "" {
				disp = name + " (" + email + ")"
			}
		}
	}
	proof := token
	if code != "" {
		proof = token + ":" + code
	}
	return &VerifiedIdentity{
		Provider:      ProviderWeCom,
		Issuer:        apiBase,
		Subject:       sub,
		Display:       disp,
		ProofToken:    proof,
		ProofClientID: effectiveCorp,
	}, nil
}

func fetchWeComUserProfile(ctx context.Context, client *http.Client, apiBase, token, userID string) (name, email string) {
	u, err := url.Parse(apiBase + "/cgi-bin/user/get")
	if err != nil {
		return "", ""
	}
	q := u.Query()
	q.Set("access_token", token)
	q.Set("userid", userID)
	u.RawQuery = q.Encode()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return "", ""
	}
	resp, err := client.Do(req)
	if err != nil {
		return "", ""
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", ""
	}
	var out struct {
		ErrCode int    `json:"errcode"`
		Name    string `json:"name"`
		Email   string `json:"email"`
		BizMail string `json:"biz_mail"`
	}
	if json.NewDecoder(resp.Body).Decode(&out) != nil || out.ErrCode != 0 {
		return "", ""
	}
	return out.Name, firstNonEmpty(out.BizMail, out.Email)
}

// loginWeComBrowser runs WeCom (企业微信) CorpApp SSO QR-code login.
func loginWeComBrowser(ctx context.Context, client *http.Client, req LoginRequest) (*VerifiedIdentity, error) {
	corpID := strings.TrimSpace(req.ClientID)
	corpSecret := strings.TrimSpace(req.ClientSecret)
	agentID := strings.TrimSpace(req.AgentID)
	if corpID == "" || (!req.UseAccountIssuer && corpSecret == "") {
		return nil, errors.New("企业微信浏览器登录缺少企业配置")
	}
	apiBase := strings.TrimRight(strings.TrimSpace(req.Issuer), "/")
	if apiBase == "" {
		apiBase = "https://qyapi.weixin.qq.com"
	}
	loginBase := "https://login.work.weixin.qq.com"
	if apiBase != "https://qyapi.weixin.qq.com" {
		loginBase = apiBase
	}

	state := randBase64URL(16)
	redirectURI, waitCode, cleanup, err := startLoopbackCallback(state)
	if err != nil {
		return nil, err
	}
	defer cleanup()

	u, err := url.Parse(loginBase + "/wwlogin/sso/login")
	if err != nil {
		return nil, err
	}
	q := u.Query()
	q.Set("login_type", "CorpApp")
	q.Set("appid", corpID)
	if agentID != "" {
		q.Set("agentid", agentID)
	}
	q.Set("redirect_uri", redirectURI)
	q.Set("state", state)
	u.RawQuery = q.Encode()

	if err := req.BrowserOpener(u.String()); err != nil {
		return nil, fmt.Errorf("打开企业微信扫码页失败：%w", err)
	}
	code, err := waitCode(ctx)
	if err != nil {
		return nil, err
	}

	if req.UseAccountIssuer && corpSecret == "" {
		return verifyFederated(ctx, req, "", code)
	}

	// Exchange CorpID + CorpSecret for corp access_token.
	tokURL, err := url.Parse(apiBase + "/cgi-bin/gettoken")
	if err != nil {
		return nil, err
	}
	tq := tokURL.Query()
	tq.Set("corpid", corpID)
	tq.Set("corpsecret", corpSecret)
	tokURL.RawQuery = tq.Encode()

	httpReq, err := http.NewRequestWithContext(ctx, http.MethodGet, tokURL.String(), nil)
	if err != nil {
		return nil, err
	}
	resp, err := client.Do(httpReq)
	if err != nil {
		return nil, fmt.Errorf("获取企业微信 access_token 失败：%w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("获取企业微信 access_token 失败：HTTP %d", resp.StatusCode)
	}
	var tok struct {
		ErrCode     int    `json:"errcode"`
		ErrMsg      string `json:"errmsg"`
		AccessToken string `json:"access_token"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&tok); err != nil {
		return nil, err
	}
	if tok.ErrCode != 0 || tok.AccessToken == "" {
		return nil, fmt.Errorf("获取企业微信 access_token 失败（errcode=%d）：%s", tok.ErrCode, tok.ErrMsg)
	}
	if req.UseAccountIssuer {
		return verifyFederated(ctx, req, tok.AccessToken, code)
	}
	return verifyWeComToken(ctx, client, apiBase, corpID, tok.AccessToken, code)
}

func startLoopbackCallback(state string) (redirectURI string, waitCode func(context.Context) (string, error), cleanup func(), err error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return "", nil, nil, fmt.Errorf("start OAuth callback server: %w", err)
	}
	redirectURI = "http://" + ln.Addr().String() + "/callback"
	codeCh := make(chan string, 1)
	errCh := make(chan error, 1)
	srv := &http.Server{
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/callback" {
				http.NotFound(w, r)
				return
			}
			q := r.URL.Query()
			if q.Get("state") != state {
				// Any local process or web page can hit the loopback port; a
				// request without the right state must not affect the login.
				http.Error(w, "state mismatch", http.StatusBadRequest)
				return
			}
			if e := q.Get("error"); e != "" {
				http.Error(w, "authorization failed: "+e, http.StatusBadRequest)
				sendOnce(errCh, fmt.Errorf("OAuth error: %s", e))
				return
			}
			code := q.Get("code")
			if code == "" {
				http.Error(w, "missing code", http.StatusBadRequest)
				sendOnce(errCh, errors.New("missing OAuth code"))
				return
			}
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = io.WriteString(w, "<html><body><h3>Alcove 设备认证已完成，可关闭此页面。</h3></body></html>")
			sendOnce(codeCh, code)
		}),
	}
	go srv.Serve(ln)
	cleanup = func() {
		_ = srv.Close()
		_ = ln.Close()
	}
	waitCode = func(ctx context.Context) (string, error) {
		select {
		case code := <-codeCh:
			return code, nil
		case err := <-errCh:
			return "", err
		case <-ctx.Done():
			return "", ctx.Err()
		case <-time.After(3 * time.Minute):
			return "", errors.New("OAuth 登录超时")
		}
	}
	return redirectURI, waitCode, cleanup, nil
}

// sendOnce delivers v without blocking the callback handler if a result is
// already pending (repeated callbacks are ignored).
func sendOnce[T any](ch chan T, v T) {
	select {
	case ch <- v:
	default:
	}
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}
