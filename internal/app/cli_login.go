package app

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"net"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/cliusage"
	"github.com/yiyiSmallti/precinct-alcove/internal/netproxy"
)

//go:embed cli_login.mjs
var cliLoginScript string

// LoginCLIAccount runs the same PKCE browser login the first-party CLIs use,
// without printing or saving anything until the result is stored in the
// account vault. The loopback callback is on the CLIs' standard ports.
func (a *App) LoginCLIAccount(ctx context.Context, provider string, open func(string)) (cliusage.LocalAuth, error) {
	var empty cliusage.LocalAuth
	if provider != cliusage.Claude && provider != cliusage.Codex {
		return empty, errors.New("未知服务")
	}
	file := "anthropic.js"
	if provider == cliusage.Codex {
		file = "openai-codex.js"
		// Codex browser login shares port 1455 with ChatGPT and Codex CLI.
		// Without the callback the SDK cannot complete an unattended login.
		ln, err := net.Listen("tcp4", "127.0.0.1:1455")
		if err != nil {
			return empty, errors.New("登录端口 1455 被占用，请结束其他登录后重试")
		}
		ln.Close()
	}
	st, err := a.Settings()
	if err != nil {
		return empty, err
	}
	read := a.cfg.ReadSystemProxy
	if read == nil {
		read = netproxy.ReadSystem
	}
	proxy, _, err := netproxy.Resolve(ctx, st.NetworkProxy, os.Environ(), read)
	if err != nil {
		return empty, err
	}
	sdk := filepath.Join(a.cfg.RuntimeModules, "@earendil-works", "pi-ai", "dist", "auth", "oauth", file)
	if _, err := os.Stat(sdk); err != nil || a.cfg.Node == "" || !filepath.IsAbs(a.cfg.RuntimeModules) {
		return empty, errors.New("缺少本机账号登录组件，请更新 Alcove")
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, a.cfg.Node, "--use-env-proxy", "--input-type=module", "--eval", cliLoginScript, sdk, provider)
	cmd.Env = append(proxy.Env(), "PI_OAUTH_CALLBACK_HOST=127.0.0.1")
	out, err := cmd.StdoutPipe()
	if err != nil {
		return empty, errors.New("无法启动账号登录组件")
	}
	if err := cmd.Start(); err != nil {
		return empty, errors.New("无法启动账号登录组件")
	}
	dec := json.NewDecoder(out)
	var result struct {
		URL  string
		Auth *struct {
			Access    string
			Refresh   string
			Expires   int64
			AccountID string `json:"accountId"`
		}
	}
	for dec.Decode(&result) == nil {
		if result.URL != "" && open != nil {
			if u, err := url.Parse(result.URL); err == nil && validCLILoginURL(provider, u) {
				open(result.URL)
			}
			result.URL = ""
		}
	}
	err = cmd.Wait()
	if ctx.Err() != nil {
		return empty, errors.New("登录超时或已取消，请重试")
	}
	if err != nil || result.Auth == nil || strings.TrimSpace(result.Auth.Access) == "" || strings.TrimSpace(result.Auth.Refresh) == "" {
		return empty, errors.New("账号授权未完成，请检查网络后重试")
	}
	access := strings.TrimSpace(result.Auth.Access)
	expires := result.Auth.Expires
	if expires <= 0 {
		expires = cliusage.TokenExpiry(access)
	}
	auth := cliusage.LocalAuth{
		Provider:     provider,
		AccessToken:  access,
		RefreshToken: strings.TrimSpace(result.Auth.Refresh),
		ExpiresAt:    expires,
	}
	if provider == cliusage.Claude {
		auth.Label = cliusage.JWTEmail(access)
		if auth.Label == "" {
			auth.Label = "Claude 账号"
		}
		return auth, nil
	}
	auth.AccountID = strings.TrimSpace(result.Auth.AccountID)
	if auth.AccountID == "" {
		auth.AccountID = cliusage.CodexAccountID(access)
	}
	if auth.AccountID == "" {
		return empty, errors.New("登录结果缺少 ChatGPT 账号 ID，请重试")
	}
	auth.Label = cliusage.JWTEmail(access)
	if auth.Label == "" {
		auth.Label = "Codex 账号"
	}
	return auth, nil
}

func validCLILoginURL(provider string, u *url.URL) bool {
	if u.Scheme != "https" || u.User != nil {
		return false
	}
	if provider == cliusage.Claude {
		return u.Host == "claude.ai" && u.Path == "/oauth/authorize"
	}
	return u.Host == "auth.openai.com" && u.Path == "/oauth/authorize"
}
