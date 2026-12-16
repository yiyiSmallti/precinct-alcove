package auth

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"
)

// Build-time injectable OAuth / Email Auth defaults (set via -ldflags -X).
// Environment variables ALCOVE_GOOGLE_CLIENT_ID, ALCOVE_GOOGLE_CLIENT_SECRET,
// ALCOVE_GITHUB_CLIENT_ID, ALCOVE_AUTH_ENDPOINT, ALCOVE_AUTH_PUBKEY override
// these at runtime.
var (
	DefaultGoogleClientID     = "1067879845473-07er7o1465n8qbtng4vfqrr11mqlqolb.apps.googleusercontent.com"
	DefaultGoogleClientSecret = ""
	DefaultGitHubClientID     = "Ov23liF1go7n4RlaL0xU"
	DefaultEmailAuthEndpoint  = "https://auth.precinct.cloud"
	DefaultEmailAuthPubKey    = "RmGKNRzS+Y/ZAsZhISLxYpV5dtmMd+5jCRX9b9z4jj4="
)

// DeviceCodePrompt is delivered to the UI during GitHub OAuth Device Flow so
// the user can see and copy the short code while the browser opens.
type DeviceCodePrompt struct {
	UserCode        string
	VerificationURI string
	ExpiresIn       int
}

// DeviceAttestation is a device-bound identity proof signed by an email auth
// issuer (e.g. auth.precinct.cloud). Because it is bound to this device's
// Ed25519 public key and grants no external API access, it can be safely
// presented during E2EE handshakes without a shared passphrase.
type DeviceAttestation struct {
	Federated    bool   `json:"federated,omitempty"`
	Issuer       string `json:"issuer"`
	Email        string `json:"email"`
	AccountKey   string `json:"accountKey"`
	DeviceID     string `json:"deviceId"`
	DevicePubKey string `json:"devicePubKey"`
	IssuedAt     int64  `json:"issuedAt"`
	ExpiresAt    int64  `json:"expiresAt"`
	KeyID        string `json:"keyId,omitempty"`
	Signature    string `json:"signature"`
}

// ResolvedClientID returns the explicit client ID if provided, otherwise falls
// back to environment overrides and build-time defaults.
func ResolvedClientID(provider, explicit string) string {
	if s := strings.TrimSpace(explicit); s != "" {
		return s
	}
	switch provider {
	case ProviderGoogle:
		if v := strings.TrimSpace(os.Getenv("ALCOVE_GOOGLE_CLIENT_ID")); v != "" {
			return v
		}
		return strings.TrimSpace(DefaultGoogleClientID)
	case ProviderGitHub:
		if v := strings.TrimSpace(os.Getenv("ALCOVE_GITHUB_CLIENT_ID")); v != "" {
			return v
		}
		return strings.TrimSpace(DefaultGitHubClientID)
	default:
		return ""
	}
}

// ResolvedClientSecret returns the explicit client secret if provided, or the
// environment/build-time default for Desktop OAuth apps (e.g. Google).
func ResolvedClientSecret(provider, explicit string) string {
	if s := strings.TrimSpace(explicit); s != "" {
		return s
	}
	switch provider {
	case ProviderGoogle:
		if v := strings.TrimSpace(os.Getenv("ALCOVE_GOOGLE_CLIENT_SECRET")); v != "" {
			return v
		}
		return strings.TrimSpace(DefaultGoogleClientSecret)
	default:
		return ""
	}
}

// ResolvedEmailAuthEndpoint returns the email OTP service base URL.
func ResolvedEmailAuthEndpoint(explicit string) string {
	if s := strings.TrimRight(strings.TrimSpace(explicit), "/"); s != "" {
		return s
	}
	if v := strings.TrimRight(strings.TrimSpace(os.Getenv("ALCOVE_AUTH_ENDPOINT")), "/"); v != "" {
		return v
	}
	return strings.TrimRight(strings.TrimSpace(DefaultEmailAuthEndpoint), "/")
}

// ResolvedEmailAuthPubKey returns the pinned Ed25519 issuer public key (base64),
// if configured via build-time ldflags or environment variable.
func ResolvedEmailAuthPubKey() string {
	if v := strings.TrimSpace(os.Getenv("ALCOVE_AUTH_PUBKEY")); v != "" {
		return v
	}
	return strings.TrimSpace(DefaultEmailAuthPubKey)
}

// HasBuiltInOAuth reports whether a built-in or environment-configured OAuth
// Client ID is available for direct one-click browser login.
func HasBuiltInOAuth(provider string) bool {
	return ResolvedClientID(provider, "") != ""
}

// LoginGitHubDevice runs the OAuth 2.0 Device Authorization Grant for GitHub,
// which requires only a public Client ID (no client_secret and no callback port).
func LoginGitHubDevice(ctx context.Context, req LoginRequest) (*VerifiedIdentity, error) {
	clientID := ResolvedClientID(ProviderGitHub, req.ClientID)
	if clientID == "" {
		return nil, errors.New("未配置 GitHub OAuth Client ID（可在高级选项填写，或设置 ALCOVE_GITHUB_CLIENT_ID）")
	}
	client := req.HTTPClient
	if client == nil {
		client = &http.Client{Timeout: 15 * time.Second}
	}
	issuer := "https://github.com"
	apiBase := "https://api.github.com"
	if s := strings.TrimRight(strings.TrimSpace(req.Issuer), "/"); s != "" && s != issuer {
		issuer = s
		apiBase = s
	}

	form := url.Values{
		"client_id": {clientID},
		"scope":     {"read:user user:email"},
	}
	dcReq, err := http.NewRequestWithContext(ctx, http.MethodPost, issuer+"/login/device/code", strings.NewReader(form.Encode()))
	if err != nil {
		return nil, err
	}
	dcReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	dcReq.Header.Set("Accept", "application/json")
	dcResp, err := client.Do(dcReq)
	if err != nil {
		return nil, fmt.Errorf("request GitHub device code: %w", err)
	}
	defer dcResp.Body.Close()
	if dcResp.StatusCode < 200 || dcResp.StatusCode >= 300 {
		body, _ := io.ReadAll(io.LimitReader(dcResp.Body, 512))
		return nil, fmt.Errorf("GitHub device code failed: HTTP %d %s", dcResp.StatusCode, strings.TrimSpace(string(body)))
	}
	var dc struct {
		DeviceCode      string `json:"device_code"`
		UserCode        string `json:"user_code"`
		VerificationURI string `json:"verification_uri"`
		ExpiresIn       int    `json:"expires_in"`
		Interval        int    `json:"interval"`
		Error           string `json:"error"`
		ErrorDesc       string `json:"error_description"`
	}
	if err := json.NewDecoder(dcResp.Body).Decode(&dc); err != nil {
		return nil, err
	}
	if dc.Error != "" {
		return nil, fmt.Errorf("GitHub device auth error: %s (%s)", dc.Error, dc.ErrorDesc)
	}
	if dc.DeviceCode == "" || dc.UserCode == "" {
		return nil, errors.New("GitHub device code response incomplete")
	}
	if dc.VerificationURI == "" {
		dc.VerificationURI = issuer + "/login/device"
	}
	if dc.Interval <= 0 {
		dc.Interval = 5
	}
	if dc.ExpiresIn <= 0 {
		dc.ExpiresIn = 900
	}

	if req.OnDeviceCode != nil {
		req.OnDeviceCode(DeviceCodePrompt{
			UserCode:        dc.UserCode,
			VerificationURI: dc.VerificationURI,
			ExpiresIn:       dc.ExpiresIn,
		})
	}
	if req.BrowserOpener != nil {
		_ = req.BrowserOpener(dc.VerificationURI)
	}

	deadline := time.Now().Add(time.Duration(dc.ExpiresIn) * time.Second)
	pollInterval := time.Duration(dc.Interval) * time.Second
	if pollInterval < 10*time.Millisecond {
		pollInterval = 10 * time.Millisecond
	}

	for {
		if time.Now().After(deadline) {
			return nil, errors.New("GitHub 授权码已过期，请重新登录")
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(pollInterval):
		}

		pollForm := url.Values{
			"client_id":   {clientID},
			"device_code": {dc.DeviceCode},
			"grant_type":  {"urn:ietf:params:oauth:grant-type:device_code"},
		}
		pReq, err := http.NewRequestWithContext(ctx, http.MethodPost, issuer+"/login/oauth/access_token", strings.NewReader(pollForm.Encode()))
		if err != nil {
			return nil, err
		}
		pReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		pReq.Header.Set("Accept", "application/json")
		pResp, err := client.Do(pReq)
		if err != nil {
			return nil, err
		}
		var tok struct {
			AccessToken string `json:"access_token"`
			Error       string `json:"error"`
			ErrorDesc   string `json:"error_description"`
			Interval    int    `json:"interval"`
		}
		decErr := json.NewDecoder(pResp.Body).Decode(&tok)
		pResp.Body.Close()
		if decErr != nil {
			return nil, decErr
		}
		if tok.AccessToken != "" {
			if req.UseAccountIssuer {
				return verifyFederated(ctx, req, tok.AccessToken, "")
			}
			return verifyGitHubToken(ctx, client, apiBase, issuer, tok.AccessToken)
		}
		switch tok.Error {
		case "authorization_pending":
			continue
		case "slow_down":
			if tok.Interval > 0 {
				pollInterval = time.Duration(tok.Interval) * time.Second
			} else {
				pollInterval += 5 * time.Second
			}
			continue
		case "expired_token":
			return nil, errors.New("GitHub 授权码已过期，请重新登录")
		case "access_denied":
			return nil, errors.New("已取消 GitHub 授权")
		default:
			return nil, fmt.Errorf("GitHub 授权失败: %s %s", tok.Error, tok.ErrorDesc)
		}
	}
}

// RequestEmailCode asks the email auth service to send a 6-digit verification
// code to the given email address.
func RequestEmailCode(ctx context.Context, endpoint, email string, httpClient *http.Client) error {
	ep := ResolvedEmailAuthEndpoint(endpoint)
	if ep == "" {
		return errors.New("未配置邮箱认证服务地址")
	}
	email = normalizeEmail(email)
	if !strings.Contains(email, "@") || strings.HasPrefix(email, "@") || strings.HasSuffix(email, "@") {
		return errors.New("请输入有效的邮箱地址")
	}
	client := httpClient
	if client == nil {
		client = &http.Client{Timeout: 15 * time.Second}
	}
	body, _ := json.Marshal(map[string]string{"email": email})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, ep+"/v1/email/start", bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("发送验证码失败: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		var e struct {
			Error string `json:"error"`
		}
		_ = json.NewDecoder(io.LimitReader(resp.Body, 1024)).Decode(&e)
		if e.Error != "" {
			return errors.New(e.Error)
		}
		return fmt.Errorf("发送验证码失败: HTTP %d", resp.StatusCode)
	}
	return nil
}

// VerifyEmailCode verifies a 6-digit email OTP with the email auth service and
// obtains a device-bound Ed25519 attestation for automatic multi-device trust.
func VerifyEmailCode(ctx context.Context, req LoginRequest) (*VerifiedIdentity, error) {
	ep := ResolvedEmailAuthEndpoint(req.Issuer)
	if ep == "" {
		return nil, errors.New("未配置邮箱认证服务地址")
	}
	email := normalizeEmail(req.Email)
	if !strings.Contains(email, "@") {
		return nil, errors.New("请输入有效的邮箱地址")
	}
	code := strings.TrimSpace(req.EmailCode)
	if code == "" {
		return nil, errors.New("请输入邮箱验证码")
	}
	if strings.TrimSpace(req.DeviceID) == "" || strings.TrimSpace(req.DevicePubKey) == "" {
		return nil, errors.New("缺少设备标识，无法签发设备绑定证明")
	}
	client := req.HTTPClient
	if client == nil {
		client = &http.Client{Timeout: 15 * time.Second}
	}
	payload, _ := json.Marshal(map[string]string{
		"email":        email,
		"code":         code,
		"deviceId":     req.DeviceID,
		"devicePubKey": req.DevicePubKey,
	})
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, ep+"/v1/email/verify", bytes.NewReader(payload))
	if err != nil {
		return nil, err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Accept", "application/json")
	resp, err := client.Do(httpReq)
	if err != nil {
		return nil, fmt.Errorf("校验验证码失败: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		var e struct {
			Error string `json:"error"`
		}
		_ = json.NewDecoder(io.LimitReader(resp.Body, 1024)).Decode(&e)
		if e.Error != "" {
			return nil, errors.New(e.Error)
		}
		return nil, fmt.Errorf("校验验证码失败: HTTP %d", resp.StatusCode)
	}
	var out struct {
		Issuer      string             `json:"issuer"`
		Email       string             `json:"email"`
		AccountKey  string             `json:"accountKey"`
		Attestation *DeviceAttestation `json:"attestation"`
		// GroupSecrets: §8.1.1; absent when the service issues none.
		GroupSecrets []EmailGroupSecret `json:"groupSecrets"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return nil, err
	}
	if out.Attestation == nil {
		return nil, errors.New("认证服务未返回设备绑定证明")
	}
	issuer := strings.TrimRight(strings.TrimSpace(out.Issuer), "/")
	if issuer == "" {
		issuer = ep
	}
	verifiedEmail := normalizeEmail(out.Email)
	if verifiedEmail == "" {
		verifiedEmail = email
	}
	expectedKey := AccountKeyFor(ProviderEmail, issuer, verifiedEmail)
	pubBytes, err := base64.StdEncoding.DecodeString(req.DevicePubKey)
	if err != nil || len(pubBytes) != ed25519.PublicKeySize {
		return nil, errors.New("本地设备公钥格式无效")
	}
	if err := VerifyDeviceAttestation(ctx, out.Attestation, issuer, req.DeviceID, ed25519.PublicKey(pubBytes), expectedKey, req.HTTPClient); err != nil {
		return nil, fmt.Errorf("邮箱设备证明校验失败: %w", err)
	}
	// Group secrets that do not verify are dropped: the account group is
	// then unavailable, login is not affected.
	groups, _ := VerifyEmailGroupSecrets(ctx, out.GroupSecrets, issuer, expectedKey, req.DeviceID, ed25519.PublicKey(pubBytes), req.HTTPClient)
	return &VerifiedIdentity{
		Provider:     ProviderEmail,
		Issuer:       issuer,
		Subject:      verifiedEmail,
		Display:      verifiedEmail,
		Attestation:  out.Attestation,
		GroupSecrets: groups,
	}, nil
}

// AttestationPayload returns the canonical byte string signed by the email auth
// issuer's Ed25519 private key.
func AttestationPayload(a *DeviceAttestation) []byte {
	if a.Federated {
		return []byte(fmt.Sprintf("alcove-account-attest-v1|%s|%s|%s|%s|%d|%d", a.Issuer, a.AccountKey, a.DeviceID, a.DevicePubKey, a.IssuedAt, a.ExpiresAt))
	}
	return []byte(fmt.Sprintf("alcove-email-attest-v1|%s|%s|%s|%s|%s|%d|%d",
		strings.TrimRight(strings.TrimSpace(a.Issuer), "/"),
		normalizeEmail(a.Email),
		strings.TrimSpace(a.AccountKey),
		strings.TrimSpace(a.DeviceID),
		strings.TrimSpace(a.DevicePubKey),
		a.IssuedAt,
		a.ExpiresAt,
	))
}

// VerifyDeviceAttestation checks that att is validly signed by the trusted
// email auth issuer, not expired, and bound to expectedDeviceID, expectedPub,
// and expectedAccountKey.
func VerifyDeviceAttestation(ctx context.Context, att *DeviceAttestation, expectedIssuer, expectedDeviceID string, expectedPub ed25519.PublicKey, expectedAccountKey string, httpClient *http.Client) error {
	if att == nil || att.Federated {
		return errors.New("missing email device attestation")
	}
	attIssuer := strings.TrimRight(strings.TrimSpace(att.Issuer), "/")
	expIssuer := strings.TrimRight(strings.TrimSpace(expectedIssuer), "/")
	if attIssuer == "" || (expIssuer != "" && attIssuer != expIssuer) {
		return errors.New("attestation issuer mismatch")
	}
	email := normalizeEmail(att.Email)
	if email == "" {
		return errors.New("attestation missing email")
	}
	if att.DeviceID != expectedDeviceID {
		return errors.New("attestation deviceId mismatch")
	}
	pubBytes, err := base64.StdEncoding.DecodeString(att.DevicePubKey)
	if err != nil || len(pubBytes) != ed25519.PublicKeySize || string(pubBytes) != string(expectedPub) {
		return errors.New("attestation device public key mismatch")
	}
	wantKey := AccountKeyFor(ProviderEmail, attIssuer, email)
	if att.AccountKey != wantKey || (expectedAccountKey != "" && att.AccountKey != expectedAccountKey) {
		return errors.New("attestation account key mismatch")
	}
	return verifyIssuerSignature(ctx, att, httpClient)
}

func verifyIssuerSignature(ctx context.Context, att *DeviceAttestation, httpClient *http.Client) error {
	now := time.Now().Unix()
	if att.ExpiresAt <= now {
		return errors.New("attestation expired")
	}
	if att.IssuedAt > now+300 {
		return errors.New("attestation issued in the future")
	}
	sigBytes, err := base64.StdEncoding.DecodeString(att.Signature)
	if err != nil || len(sigBytes) != ed25519.SignatureSize {
		return errors.New("malformed attestation signature")
	}
	issuerKeys, err := resolveIssuerPubKeys(ctx, strings.TrimRight(strings.TrimSpace(att.Issuer), "/"), httpClient)
	if err != nil {
		return err
	}
	payload := AttestationPayload(att)
	for _, k := range issuerKeys {
		if ed25519.Verify(k, payload, sigBytes) {
			return nil
		}
	}
	return errors.New("invalid attestation signature")
}

type cachedIssuerKeys struct {
	keys      []ed25519.PublicKey
	fetchedAt time.Time
}

var (
	issuerKeyCacheMu sync.Mutex
	issuerKeyCache   = map[string]cachedIssuerKeys{}
)

func resolveIssuerPubKeys(ctx context.Context, issuer string, httpClient *http.Client) ([]ed25519.PublicKey, error) {
	// If pinned via build-time ldflags or env AND issuer matches default endpoint,
	// prefer the pinned key without network I/O.
	if pinned := ResolvedEmailAuthPubKey(); pinned != "" && issuer == ResolvedEmailAuthEndpoint("") {
		raw, err := base64.StdEncoding.DecodeString(pinned)
		if err == nil && len(raw) == ed25519.PublicKeySize {
			return []ed25519.PublicKey{ed25519.PublicKey(raw)}, nil
		}
	}

	issuerKeyCacheMu.Lock()
	if c, ok := issuerKeyCache[issuer]; ok && time.Since(c.fetchedAt) < 15*time.Minute && len(c.keys) > 0 {
		keys := c.keys
		issuerKeyCacheMu.Unlock()
		return keys, nil
	}
	issuerKeyCacheMu.Unlock()

	client := httpClient
	if client == nil {
		client = &http.Client{Timeout: 10 * time.Second}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, issuer+"/.well-known/alcove-auth.json", nil)
	if err != nil {
		return nil, err
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("fetch auth issuer key: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("fetch auth issuer key: HTTP %d", resp.StatusCode)
	}
	var doc struct {
		PublicKey  string   `json:"publicKey"`
		PublicKeys []string `json:"publicKeys"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&doc); err != nil {
		return nil, err
	}
	var all []string
	if doc.PublicKey != "" {
		all = append(all, doc.PublicKey)
	}
	all = append(all, doc.PublicKeys...)
	var keys []ed25519.PublicKey
	for _, s := range all {
		raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(s))
		if err == nil && len(raw) == ed25519.PublicKeySize {
			keys = append(keys, ed25519.PublicKey(raw))
		}
	}
	if len(keys) == 0 {
		return nil, errors.New("auth issuer published no valid Ed25519 public keys")
	}
	issuerKeyCacheMu.Lock()
	issuerKeyCache[issuer] = cachedIssuerKeys{keys: keys, fetchedAt: time.Now()}
	issuerKeyCacheMu.Unlock()
	return keys, nil
}

func normalizeEmail(email string) string {
	return strings.ToLower(strings.TrimSpace(email))
}
