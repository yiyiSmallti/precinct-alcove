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
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// A provider access token goes only to the configured account issuer.
// Neither the local binding nor the remote computer needs that credential.
func verifyFederated(ctx context.Context, req LoginRequest, token, code string) (*VerifiedIdentity, error) {
	endpoint := ResolvedEmailAuthEndpoint("")
	u, err := url.Parse(endpoint)
	if err != nil || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" ||
		(u.Scheme != "https" && !(u.Scheme == "http" && net.ParseIP(u.Hostname()).IsLoopback())) {
		return nil, errors.New("账号认证服务地址无效")
	}
	if req.Provider == ProviderWeCom && code == "" {
		token, code, _ = strings.Cut(token, ":")
	}
	issuer := strings.TrimRight(strings.TrimSpace(req.Issuer), "/")
	payload, err := json.Marshal(map[string]string{
		"provider": req.Provider, "issuer": issuer, "accessToken": token, "code": code,
		"clientId": req.ClientID, "deviceId": req.DeviceID, "devicePubKey": req.DevicePubKey,
	})
	if err != nil {
		return nil, err
	}
	r, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint+"/v1/account/verify", bytes.NewReader(payload))
	if err != nil {
		return nil, err
	}
	r.Header.Set("Content-Type", "application/json")
	client := http.Client{Timeout: 20 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	if req.HTTPClient != nil {
		client.Transport = req.HTTPClient.Transport
	}
	res, err := client.Do(r)
	if err != nil {
		return nil, errors.New("无法连接 Alcove 账号认证服务")
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("第三方账号认证失败（HTTP %d），请检查登录授权和认证服务配置", res.StatusCode)
	}
	var out struct {
		User         struct{ Provider, Issuer, Subject, Display string }
		AccountKey   string
		Attestation  *DeviceAttestation
		GroupSecrets []EmailGroupSecret
	}
	if err = json.NewDecoder(io.LimitReader(res.Body, 64<<10)).Decode(&out); err != nil {
		return nil, errors.New("账号认证响应无效")
	}
	v := out.User
	if v.Provider != req.Provider || v.Subject == "" || v.Issuer == "" || (issuer != "" && v.Issuer != issuer) || AccountKeyFor(v.Provider, v.Issuer, v.Subject) != out.AccountKey {
		return nil, errors.New("第三方账号身份不匹配")
	}
	pub, err := base64.StdEncoding.DecodeString(req.DevicePubKey)
	if err != nil || len(pub) != ed25519.PublicKeySize {
		return nil, errors.New("设备公钥无效")
	}
	if err = verifyFederatedAttestation(ctx, out.Attestation, req.DeviceID, pub, out.AccountKey, &client); err != nil {
		return nil, err
	}
	grants, err := VerifyEmailGroupSecrets(ctx, out.GroupSecrets, endpoint, out.AccountKey, req.DeviceID, pub, &client)
	if err != nil || len(grants) == 0 {
		return nil, errors.New("认证服务未返回有效的同账号连接密钥")
	}
	return &VerifiedIdentity{Provider: v.Provider, Issuer: v.Issuer, Subject: v.Subject, Display: v.Display, Attestation: out.Attestation, GroupSecrets: grants}, nil
}

// Never take the signing authority from a peer. The account key binds the
// provider, tenant/issuer and subject, independent of the displayed name.
func verifyFederatedAttestation(ctx context.Context, a *DeviceAttestation, id string, pub ed25519.PublicKey, key string, client *http.Client) error {
	issuer := ResolvedEmailAuthEndpoint("")
	if a == nil || !a.Federated || a.Issuer != issuer || a.AccountKey != key || a.DeviceID != id || a.DevicePubKey != base64.StdEncoding.EncodeToString(pub) {
		return errors.New("第三方账号设备证明不匹配")
	}
	return verifyIssuerSignature(ctx, a, client)
}
