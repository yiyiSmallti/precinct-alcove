// Package auth implements common identity provider bindings (GitHub, Google,
// and generic OIDC) for Alcove multi-device discovery and trust.
//
// Identity providers are used ONLY to authenticate that two devices belong to
// the same user and to compute a privacy-preserving AccountKey for relay peer
// discovery. All peer-to-peer traffic remains strictly end-to-end encrypted
// with device-owned X25519/Ed25519 keys; identity providers never see session
// keys or user content.
package auth

import (
	"context"
	"crypto/ed25519"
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
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/fsutil"
)

// Supported identity provider identifiers.
const (
	ProviderGitHub = "github"
	ProviderGoogle = "google"
	ProviderEmail  = "email"
	ProviderWeCom  = "wecom"
	ProviderFeishu = "feishu"
	ProviderOIDC   = "oidc"
)

// ProviderSpec describes a supported identity provider for the UI.
type ProviderSpec struct {
	ID            string
	Name          string
	DefaultIssuer string
	Help          string
}

// Providers lists the built-in identity providers users can bind.
var Providers = []ProviderSpec{
	{
		ID:            ProviderGitHub,
		Name:          "GitHub",
		DefaultIssuer: "https://github.com",
		Help:          "使用 GitHub 账号绑定同一用户下的多台 Alcove 设备（支持 OAuth 或 Personal Access Token）。",
	},
	{
		ID:            ProviderGoogle,
		Name:          "Google",
		DefaultIssuer: "https://accounts.google.com",
		Help:          "使用 Google OAuth / OIDC 账号绑定同一用户下的多台设备。",
	},
	{
		ID:            ProviderEmail,
		Name:          "邮箱验证码",
		DefaultIssuer: "https://auth.precinct.cloud",
		Help:          "通过邮箱验证码验证账号归属并自动关联同一邮箱下的所有客户端。",
	},
	{
		ID:            ProviderWeCom,
		Name:          "企业微信",
		DefaultIssuer: "https://qyapi.weixin.qq.com",
		Help:          "使用企业微信账号绑定同一用户下的多台 Alcove 设备（支持企业微信扫码登录或访问令牌验证）。",
	},
	{
		ID:            ProviderFeishu,
		Name:          "飞书",
		DefaultIssuer: "https://open.feishu.cn",
		Help:          "使用飞书 / Lark 账号绑定同一用户下的多台 Alcove 设备（支持 OAuth 2.0 登录或 user_access_token 验证）。",
	},
	{
		ID:            ProviderOIDC,
		Name:          "自定义 OIDC",
		DefaultIssuer: "",
		Help:          "对接企业或自建 OIDC（Keycloak、Authelia、Authentik、Okta 等）。",
	},
}

// AccountBinding is persisted in mesh/auth.json (never contains raw OAuth tokens).
type AccountBinding struct {
	Provider             string             `json:"provider"`
	Issuer               string             `json:"issuer"`
	Subject              string             `json:"subject"`
	Display              string             `json:"display"`
	AccountKey           string             `json:"accountKey"` // sha256(provider|issuer|subject), safe for blind relay
	AutoTrustSameAccount bool               `json:"autoTrustSameAccount"`
	BoundAt              time.Time          `json:"boundAt"`
	Claim                SignedAccountClaim `json:"claim"`
}

// SignedAccountClaim binds a device's Ed25519 public key to a verified account
// identity. It is exchanged inside the E2EE handshake and optionally advertised
// on the relay for same-account peer discovery.
type SignedAccountClaim struct {
	Provider     string    `json:"provider"`
	Issuer       string    `json:"issuer"`
	Subject      string    `json:"subject"`
	Display      string    `json:"display"`
	AccountKey   string    `json:"accountKey"`
	DeviceID     string    `json:"deviceId"`
	DevicePubKey string    `json:"devicePubKey"` // base64 Ed25519 pubkey
	IssuedAt     time.Time `json:"issuedAt"`
	Signature    string    `json:"signature"` // base64 Ed25519 signature by DevicePubKey
	// ProofToken is an OAuth access token presented ONLY inside the encrypted
	// E2EE handshake so the responder can independently verify account ownership
	// with the identity provider. It is never persisted in auth.json or sent to relays.
	ProofToken string `json:"proofToken,omitempty"`
	// ProofClientID optionally carries WeCom CorpID needed during independent verification.
	ProofClientID string `json:"proofClientId,omitempty"`
	// Attestation carries a device-bound Ed25519 proof issued by an email OTP
	// authority (e.g. auth.precinct.cloud). Because it is bound to DevicePubKey
	// and holds no reusable API privileges, it may be stored and presented safely.
	Attestation *DeviceAttestation `json:"attestation,omitempty"`
	// Voucher is carried by a phone that was handed the account by one of
	// its desktops (see AccountVoucher). It is not part of the signed
	// claim: it is signed on its own by the vouching desktop.
	Voucher *AccountVoucher `json:"voucher,omitempty"`
}

// AccountKeyFor computes a privacy-preserving deterministic key for an account
// so the relay can group devices of the same user without learning emails or names.
//
// The historical encoding joins the fields with '|' and is kept unchanged for
// fields that contain no '|' (every key computed so far stays the same). When
// a field contains '|', that encoding is ambiguous, so a length-prefixed
// encoding under a different domain prefix is used instead; the two domains
// never collide, so the mapping is injective.
func AccountKeyFor(provider, issuer, subject string) string {
	fields := []string{
		strings.ToLower(strings.TrimSpace(provider)),
		strings.TrimRight(strings.TrimSpace(issuer), "/"),
		strings.TrimSpace(subject),
	}
	h := sha256.New()
	if !anyContains(fields, "|") {
		h.Write([]byte("alcove-account-v1:"))
		h.Write([]byte(strings.Join(fields, "|")))
	} else {
		h.Write([]byte("alcove-account-v2:"))
		h.Write(lengthPrefixed(fields...))
	}
	return hex.EncodeToString(h.Sum(nil))
}

func anyContains(fields []string, sep string) bool {
	for _, f := range fields {
		if strings.Contains(f, sep) {
			return true
		}
	}
	return false
}

// lengthPrefixed is an unambiguous concatenation: each field is preceded by
// its decimal byte length and a ':'.
func lengthPrefixed(fields ...string) []byte {
	var b []byte
	for _, f := range fields {
		b = fmt.Appendf(b, "%d:%s", len(f), f)
	}
	return b
}

// SignClaim creates a device-signed claim binding this device's Ed25519 key to
// the verified account.
func SignClaim(provider, issuer, subject, display, deviceID string, priv ed25519.PrivateKey) SignedAccountClaim {
	pub := priv.Public().(ed25519.PublicKey)
	claim := SignedAccountClaim{
		Provider:     provider,
		Issuer:       strings.TrimRight(issuer, "/"),
		Subject:      subject,
		Display:      display,
		AccountKey:   AccountKeyFor(provider, issuer, subject),
		DeviceID:     deviceID,
		DevicePubKey: base64.StdEncoding.EncodeToString(pub),
		IssuedAt:     time.Now().UTC(),
	}
	sig := ed25519.Sign(priv, claimPayload(claim))
	claim.Signature = base64.StdEncoding.EncodeToString(sig)
	return claim
}

// VerifyClaim validates that a SignedAccountClaim is properly signed by its
// embedded DevicePubKey and matches expectedPub and expectedDeviceID.
func VerifyClaim(c SignedAccountClaim, expectedDeviceID string, expectedPub ed25519.PublicKey) error {
	if c.Provider == "" || c.Subject == "" || c.AccountKey == "" {
		return errors.New("incomplete account claim")
	}
	if c.DeviceID != expectedDeviceID {
		return errors.New("account claim deviceId mismatch")
	}
	if c.AccountKey != AccountKeyFor(c.Provider, c.Issuer, c.Subject) {
		return errors.New("account claim key mismatch")
	}
	pubBytes, err := base64.StdEncoding.DecodeString(c.DevicePubKey)
	if err != nil || len(pubBytes) != ed25519.PublicKeySize || string(pubBytes) != string(expectedPub) {
		return errors.New("account claim public key mismatch")
	}
	sigBytes, err := base64.StdEncoding.DecodeString(c.Signature)
	if err != nil || len(sigBytes) != ed25519.SignatureSize {
		return errors.New("malformed account claim signature")
	}
	if !ed25519.Verify(expectedPub, claimPayload(c), sigBytes) {
		return errors.New("invalid account claim signature")
	}
	return nil
}

// claimPayload is the signed encoding of a claim. The historical '|'-joined
// form is kept for claims whose fields contain no '|' (existing signatures
// stay valid); otherwise a length-prefixed form under a different domain is
// signed so a signature cannot be moved to a claim that splits differently.
func claimPayload(c SignedAccountClaim) []byte {
	fields := []string{c.Provider, c.Issuer, c.Subject, c.AccountKey, c.DeviceID, c.DevicePubKey}
	if !anyContains(fields, "|") {
		return []byte(fmt.Sprintf("alcove-claim-v1|%s|%s|%s|%s|%s|%s|%d",
			c.Provider, c.Issuer, c.Subject, c.AccountKey, c.DeviceID, c.DevicePubKey, c.IssuedAt.Unix()))
	}
	return fmt.Appendf([]byte("alcove-claim-v2|"), "%s%d", lengthPrefixed(fields...), c.IssuedAt.Unix())
}

// LoginRequest holds parameters for authenticating with a supported identity provider.
type LoginRequest struct {
	// UseAccountIssuer exchanges a provider credential for a device-bound
	// attestation and account discovery keys at the Alcove issuer.
	UseAccountIssuer bool
	Provider         string // github, google, wecom, feishu, oidc
	// Issuer is required for custom OIDC; optional override for other providers
	// (e.g. https://open.larksuite.com for Lark, or local servers in tests).
	Issuer string
	// AccessToken allows direct token-based verification (e.g. GitHub PAT,
	// Feishu user_access_token, or WeCom corp access_token).
	AccessToken string
	// AuthCode is an optional one-time OAuth code (used by WeCom token verification
	// when authenticating with access_token + code without launching a browser).
	AuthCode string
	// ClientID + BrowserOpener enable interactive browser OAuth 2.0 sign-in.
	// For WeCom this is CorpID; for Feishu this is App ID.
	ClientID string
	// ClientSecret is optional (required by WeCom CorpSecret and Feishu App Secret
	// for browser OAuth code exchange).
	ClientSecret string
	// AgentID is the WeCom CorpApp AgentID for SSO QR login.
	AgentID string
	// TrustPassphrase is a user-chosen secret shared across the user's own
	// devices to derive a zero-knowledge AccountSecret for same-account
	// auto-trust. Neither the passphrase nor any OAuth token is ever sent on
	// the wire; only a per-session transcript HMAC is exchanged.
	TrustPassphrase string
	// Email and EmailCode are used for ProviderEmail OTP verification.
	Email     string
	EmailCode string
	// DeviceID and DevicePubKey identify the local device for device-bound
	// attestations (populated automatically by mesh.Manager.BindAccount).
	DeviceID     string
	DevicePubKey string
	// UseDeviceFlow instructs GitHub browser login to use OAuth Device Flow
	// (requires only a public Client ID, no client_secret or loopback callback).
	UseDeviceFlow bool
	OnDeviceCode  func(DeviceCodePrompt)
	BrowserOpener func(authURL string) error
	// HTTPClient overrides http.DefaultClient when non-nil.
	HTTPClient *http.Client
}

// DeriveAccountSecret derives a 32-byte key from accountKey and a user-chosen
// trust passphrase. Returns nil when passphrase is empty.
func DeriveAccountSecret(accountKey, passphrase string) []byte {
	passphrase = strings.TrimSpace(passphrase)
	if accountKey == "" || passphrase == "" {
		return nil
	}
	h := sha256.New()
	h.Write([]byte("alcove-account-secret-v1|"))
	h.Write([]byte(accountKey))
	h.Write([]byte("|"))
	h.Write([]byte(passphrase))
	return h.Sum(nil)
}

// VerifiedIdentity is returned after verifying an account with an identity provider.
type VerifiedIdentity struct {
	Provider      string
	Issuer        string
	Subject       string
	Display       string
	ProofToken    string // verified access token (stored in OS keychain, never in auth.json)
	ProofClientID string
	Attestation   *DeviceAttestation // device-bound signed proof (email OTP)
	// GroupSecrets (email OTP) are the account group secrets the auth
	// service issued along with the attestation, verified, current first.
	GroupSecrets []EmailGroupSecret
}

// VerifyClaimOwnership checks the claim's Ed25519 signature AND independently
// verifies account ownership against the identity provider using the peer's
// ProofToken (presented inside the E2EE handshake) or device-bound Attestation.
// This prevents a forged self-signed claim with a public user ID from gaining
// automatic trust.
func VerifyClaimOwnership(ctx context.Context, c SignedAccountClaim, expectedDeviceID string, expectedPub ed25519.PublicKey, expectedAccountKey string) error {
	if err := VerifyClaim(c, expectedDeviceID, expectedPub); err != nil {
		return err
	}
	if c.AccountKey != expectedAccountKey {
		return errors.New("account key mismatch")
	}
	if c.Provider != ProviderEmail && c.Attestation != nil {
		return verifyFederatedAttestation(ctx, c.Attestation, expectedDeviceID, expectedPub, expectedAccountKey, nil)
	}
	if c.Provider == ProviderEmail && c.Attestation != nil {
		return VerifyDeviceAttestation(ctx, c.Attestation, c.Issuer, expectedDeviceID, expectedPub, expectedAccountKey, nil)
	}
	if strings.TrimSpace(c.ProofToken) == "" {
		return errors.New("missing independently verifiable identity proof token")
	}
	v, err := VerifyWithToken(ctx, LoginRequest{
		Provider:    c.Provider,
		Issuer:      c.Issuer,
		ClientID:    c.ProofClientID,
		AccessToken: c.ProofToken,
	})
	if err != nil {
		return fmt.Errorf("independent identity verification failed: %w", err)
	}
	// A WeCom access token is issued per corp, but auth/getuserinfo does not
	// echo the corp ID, so when the IdP omits it the namespace falls back to
	// the claim's ProofClientID (as the binding device's own login did).
	// Whenever the IdP does name a corp, that one is used.
	if AccountKeyFor(v.Provider, v.Issuer, v.Subject) != expectedAccountKey {
		return errors.New("verified identity does not match expected account")
	}
	return nil
}

// VerifyWithToken verifies an access token (or email OTP) against GitHub,
// Google, Email, WeCom, Feishu, or an OIDC provider and returns the canonical
// account identity.
func VerifyWithToken(ctx context.Context, req LoginRequest) (*VerifiedIdentity, error) {
	if req.Provider == ProviderEmail {
		return VerifyEmailCode(ctx, req)
	}
	if req.UseAccountIssuer {
		return verifyFederated(ctx, req, strings.TrimSpace(req.AccessToken), strings.TrimSpace(req.AuthCode))
	}
	if strings.TrimSpace(req.AccessToken) == "" {
		return nil, errors.New("access token is required")
	}
	client := req.HTTPClient
	if client == nil {
		client = &http.Client{Timeout: 15 * time.Second}
	}
	switch req.Provider {
	case ProviderGitHub:
		apiBase := strings.TrimRight(req.Issuer, "/")
		issuer := "https://github.com"
		if apiBase == "" || apiBase == "https://github.com" {
			apiBase = "https://api.github.com"
		} else {
			issuer = apiBase
		}
		return verifyGitHubToken(ctx, client, apiBase, issuer, req.AccessToken)
	case ProviderGoogle:
		base := strings.TrimRight(req.Issuer, "/")
		issuer := "https://accounts.google.com"
		userinfoURL := "https://openidconnect.googleapis.com/v1/userinfo"
		if base != "" && base != issuer {
			issuer = base
			userinfoURL = base + "/userinfo"
		}
		return verifyOIDCUserInfo(ctx, client, ProviderGoogle, issuer, userinfoURL, req.AccessToken)
	case ProviderFeishu:
		apiBase := strings.TrimRight(strings.TrimSpace(req.Issuer), "/")
		if apiBase == "" {
			apiBase = "https://open.feishu.cn"
		}
		return verifyFeishuToken(ctx, client, apiBase, req.AccessToken)
	case ProviderWeCom:
		apiBase := strings.TrimRight(strings.TrimSpace(req.Issuer), "/")
		if apiBase == "" {
			apiBase = "https://qyapi.weixin.qq.com"
		}
		return verifyWeComToken(ctx, client, apiBase, strings.TrimSpace(req.ClientID), req.AccessToken, strings.TrimSpace(req.AuthCode))
	case ProviderOIDC:
		issuer := strings.TrimRight(strings.TrimSpace(req.Issuer), "/")
		if issuer == "" {
			return nil, errors.New("OIDC issuer URL is required")
		}
		disc, err := discoverOIDC(ctx, client, issuer)
		if err != nil {
			return nil, err
		}
		if disc.UserInfoEndpoint == "" {
			return nil, errors.New("OIDC discovery missing userinfo_endpoint")
		}
		return verifyOIDCUserInfo(ctx, client, ProviderOIDC, issuer, disc.UserInfoEndpoint, req.AccessToken)
	default:
		return nil, fmt.Errorf("unsupported identity provider: %s", req.Provider)
	}
}

// LoginPKCE runs a standard OAuth 2.0 Authorization Code + PKCE flow using a
// loopback callback server and opens the user's browser via req.BrowserOpener.
// For GitHub with UseDeviceFlow enabled, it runs OAuth 2.0 Device Flow instead.
func LoginPKCE(ctx context.Context, req LoginRequest) (*VerifiedIdentity, error) {
	if req.Provider == ProviderGitHub && req.UseDeviceFlow {
		return LoginGitHubDevice(ctx, req)
	}
	clientID := ResolvedClientID(req.Provider, req.ClientID)
	clientSecret := ResolvedClientSecret(req.Provider, req.ClientSecret)
	if clientID == "" {
		return nil, errors.New("OAuth client_id is required for browser login")
	}
	req.ClientID = clientID
	req.ClientSecret = clientSecret
	if req.BrowserOpener == nil {
		return nil, errors.New("browser opener is not available")
	}
	client := req.HTTPClient
	if client == nil {
		client = &http.Client{Timeout: 15 * time.Second}
	}

	var authEP, tokenEP, userinfoEP, issuer, scope string
	switch req.Provider {
	case ProviderGoogle:
		issuer = "https://accounts.google.com"
		if req.Issuer != "" {
			issuer = strings.TrimRight(req.Issuer, "/")
		}
		disc, err := discoverOIDC(ctx, client, issuer)
		if err != nil {
			return nil, err
		}
		authEP, tokenEP, userinfoEP = disc.AuthorizationEndpoint, disc.TokenEndpoint, disc.UserInfoEndpoint
		scope = "openid email profile"
	case ProviderOIDC:
		issuer = strings.TrimRight(strings.TrimSpace(req.Issuer), "/")
		if issuer == "" {
			return nil, errors.New("OIDC issuer URL is required")
		}
		disc, err := discoverOIDC(ctx, client, issuer)
		if err != nil {
			return nil, err
		}
		authEP, tokenEP, userinfoEP = disc.AuthorizationEndpoint, disc.TokenEndpoint, disc.UserInfoEndpoint
		scope = "openid email profile"
	case ProviderGitHub:
		issuer = "https://github.com"
		if req.Issuer != "" {
			issuer = strings.TrimRight(req.Issuer, "/")
		}
		authEP = issuer + "/login/oauth/authorize"
		tokenEP = issuer + "/login/oauth/access_token"
		scope = "read:user user:email"
	case ProviderFeishu:
		return loginFeishuBrowser(ctx, client, req)
	case ProviderWeCom:
		return loginWeComBrowser(ctx, client, req)
	default:
		return nil, fmt.Errorf("unsupported identity provider: %s", req.Provider)
	}

	verifier := randBase64URL(32)
	sum := sha256.Sum256([]byte(verifier))
	challenge := base64.RawURLEncoding.EncodeToString(sum[:])
	state := randBase64URL(16)

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, fmt.Errorf("start OAuth callback server: %w", err)
	}
	defer ln.Close()
	redirectURI := "http://" + ln.Addr().String() + "/callback"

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
	defer srv.Close()

	u, err := url.Parse(authEP)
	if err != nil {
		return nil, err
	}
	q := u.Query()
	q.Set("response_type", "code")
	q.Set("client_id", req.ClientID)
	q.Set("redirect_uri", redirectURI)
	q.Set("scope", scope)
	q.Set("state", state)
	q.Set("code_challenge", challenge)
	q.Set("code_challenge_method", "S256")
	u.RawQuery = q.Encode()

	if err := req.BrowserOpener(u.String()); err != nil {
		return nil, fmt.Errorf("open browser: %w", err)
	}

	var code string
	select {
	case code = <-codeCh:
	case err := <-errCh:
		return nil, err
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-time.After(3 * time.Minute):
		return nil, errors.New("OAuth login timed out")
	}

	form := url.Values{
		"grant_type":    {"authorization_code"},
		"code":          {code},
		"redirect_uri":  {redirectURI},
		"client_id":     {req.ClientID},
		"code_verifier": {verifier},
	}
	if req.ClientSecret != "" {
		form.Set("client_secret", req.ClientSecret)
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, tokenEP, strings.NewReader(form.Encode()))
	if err != nil {
		return nil, err
	}
	httpReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	httpReq.Header.Set("Accept", "application/json")
	resp, err := client.Do(httpReq)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("token exchange failed: HTTP %d", resp.StatusCode)
	}
	var tok struct {
		AccessToken string `json:"access_token"`
		Error       string `json:"error"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&tok); err != nil {
		return nil, err
	}
	if tok.AccessToken == "" {
		return nil, fmt.Errorf("token exchange error: %s", tok.Error)
	}
	if req.UseAccountIssuer {
		return verifyFederated(ctx, req, tok.AccessToken, "")
	}
	if req.Provider == ProviderGitHub {
		apiBase := "https://api.github.com"
		if req.Issuer != "" && req.Issuer != "https://github.com" {
			apiBase = strings.TrimRight(req.Issuer, "/")
		}
		return verifyGitHubToken(ctx, client, apiBase, issuer, tok.AccessToken)
	}
	return verifyOIDCUserInfo(ctx, client, req.Provider, issuer, userinfoEP, tok.AccessToken)
}

type oidcDiscovery struct {
	Issuer                string `json:"issuer"`
	AuthorizationEndpoint string `json:"authorization_endpoint"`
	TokenEndpoint         string `json:"token_endpoint"`
	UserInfoEndpoint      string `json:"userinfo_endpoint"`
}

func discoverOIDC(ctx context.Context, client *http.Client, issuer string) (*oidcDiscovery, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(issuer, "/")+"/.well-known/openid-configuration", nil)
	if err != nil {
		return nil, err
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("OIDC discovery: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("OIDC discovery HTTP %d", resp.StatusCode)
	}
	var d oidcDiscovery
	if err := json.NewDecoder(resp.Body).Decode(&d); err != nil {
		return nil, err
	}
	return &d, nil
}

func verifyGitHubToken(ctx context.Context, client *http.Client, apiBase, issuer, token string) (*VerifiedIdentity, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, apiBase+"/user", nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "application/vnd.github+json")
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("GitHub auth failed: HTTP %d", resp.StatusCode)
	}
	var u struct {
		ID    int64  `json:"id"`
		Login string `json:"login"`
		Name  string `json:"name"`
		Email string `json:"email"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&u); err != nil {
		return nil, err
	}
	if u.ID == 0 {
		return nil, errors.New("GitHub response missing user id")
	}
	disp := u.Login
	if u.Email != "" {
		disp = u.Login + " (" + u.Email + ")"
	}
	return &VerifiedIdentity{
		Provider:   ProviderGitHub,
		Issuer:     issuer,
		Subject:    fmt.Sprintf("%d", u.ID),
		Display:    disp,
		ProofToken: token,
	}, nil
}

func verifyOIDCUserInfo(ctx context.Context, client *http.Client, provider, issuer, userinfoURL, token string) (*VerifiedIdentity, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, userinfoURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%s userinfo failed: HTTP %d", provider, resp.StatusCode)
	}
	var u struct {
		Sub   string `json:"sub"`
		Email string `json:"email"`
		Name  string `json:"name"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&u); err != nil {
		return nil, err
	}
	if u.Sub == "" {
		return nil, errors.New("OIDC userinfo missing sub")
	}
	disp := u.Email
	if disp == "" {
		disp = u.Name
	}
	if disp == "" {
		disp = u.Sub
	}
	return &VerifiedIdentity{
		Provider:   provider,
		Issuer:     issuer,
		Subject:    u.Sub,
		Display:    disp,
		ProofToken: token,
	}, nil
}

// LoadBinding loads the saved AccountBinding from path (returns nil, nil if absent).
func LoadBinding(path string) (*AccountBinding, error) {
	var b AccountBinding
	if err := fsutil.ReadJSON(path, &b); err != nil {
		return nil, err
	}
	if b.AccountKey == "" {
		return nil, nil
	}
	return &b, nil
}

// SaveBinding persists b to path with 0600 permissions, stripping any in-memory
// proof token so raw OAuth tokens are never written to disk in auth.json.
func SaveBinding(path string, b *AccountBinding) error {
	if b == nil {
		return fsutil.WriteJSON(path, struct{}{}, 0o600)
	}
	sanitized := *b
	sanitized.Claim.ProofToken = ""
	return fsutil.WriteJSON(path, &sanitized, 0o600)
}

func randBase64URL(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}
