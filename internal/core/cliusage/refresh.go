package cliusage

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

var (
	claudeRefreshURL = "https://platform.claude.com/v1/oauth/token"
	codexRefreshURL  = "https://auth.openai.com/oauth/token"
)

const (
	claudeOAuthClientID = "9d1c250a-e61b-44d9-88ed-5944d1962f5e"
	codexOAuthClientID  = "app_EMoamEEZ73f0CkXaXp7hrann"
	refreshMargin       = 10 * time.Minute
)

var errRefreshOffline = errors.New("无法刷新访问令牌，请检查网络")

func (s *Store) transport() http.RoundTripper {
	if s.Transport != nil {
		return s.Transport
	}
	return http.DefaultTransport
}

func (s *Store) exchangeRefresh(provider, refreshToken string) (access, refresh string, expiresAt int64, err error) {
	var endpoint, contentType string
	var body io.Reader
	switch provider {
	case Claude:
		endpoint, contentType = claudeRefreshURL, "application/json"
		raw, _ := json.Marshal(map[string]string{
			"grant_type":    "refresh_token",
			"refresh_token": refreshToken,
			"client_id":     claudeOAuthClientID,
		})
		body = strings.NewReader(string(raw))
	case Codex:
		endpoint, contentType = codexRefreshURL, "application/x-www-form-urlencoded"
		form := url.Values{
			"grant_type":    {"refresh_token"},
			"refresh_token": {refreshToken},
			"client_id":     {codexOAuthClientID},
		}
		body = strings.NewReader(form.Encode())
	default:
		return "", "", 0, errors.New("未知服务")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, body)
	if err != nil {
		return "", "", 0, errors.New("无法创建令牌刷新请求")
	}
	req.Header.Set("Content-Type", contentType)
	req.Header.Set("Accept", "application/json")
	client := http.Client{Timeout: 15 * time.Second, Transport: s.transport(), CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	res, err := client.Do(req)
	if err != nil {
		return "", "", 0, errRefreshOffline
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		switch res.StatusCode {
		case http.StatusBadRequest, http.StatusUnauthorized, http.StatusForbidden:
			return "", "", 0, errors.New("登录已过期，请重新登录该账号")
		case http.StatusTooManyRequests:
			return "", "", 0, errors.New("刷新令牌被服务限流，请稍后重试")
		default:
			return "", "", 0, fmt.Errorf("无法刷新访问令牌（HTTP %d）", res.StatusCode)
		}
	}
	data, err := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	if err != nil {
		return "", "", 0, errors.New("无法读取令牌刷新结果")
	}
	var payload struct {
		AccessToken  string          `json:"access_token"`
		RefreshToken string          `json:"refresh_token"`
		ExpiresIn    json.RawMessage `json:"expires_in"`
		ExpiresAt    json.RawMessage `json:"expires_at"`
	}
	if err := json.Unmarshal(data, &payload); err != nil || strings.TrimSpace(payload.AccessToken) == "" {
		return "", "", 0, errors.New("令牌刷新结果无效")
	}
	now := time.Now()
	exp := int64(0)
	if payload.ExpiresIn != nil {
		if ms := parseMillisValue(payload.ExpiresIn, 0); ms > 0 {
			exp = now.UnixMilli() + ms
		}
	}
	if exp == 0 {
		if ms := parseMillisValue(payload.ExpiresAt, 0); ms > 0 {
			exp = ms
		} else {
			exp = TokenExpiry(payload.AccessToken)
		}
	}
	return strings.TrimSpace(payload.AccessToken), strings.TrimSpace(payload.RefreshToken), exp, nil
}
