package cliusage

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"
)

// LocalAuth is a login already held by the installed Claude Code or Codex
// CLI. It is read for quota observation and imported into the vault only when
// the user asks for it; reading it changes neither the CLI files nor the CLI.
type LocalAuth struct {
	Provider     string
	AccountID    string
	Label        string
	AccessToken  string
	RefreshToken string
	ExpiresAt    int64 // unix milliseconds; 0 when the token states none
}

func (a LocalAuth) Expired(now time.Time, margin time.Duration) bool {
	return a.ExpiresAt > 0 && now.UnixMilli() >= a.ExpiresAt-margin.Milliseconds()
}

func claudeConfigDir() string {
	if d := os.Getenv("CLAUDE_CONFIG_DIR"); d != "" {
		return d
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".claude")
}

func codexHomeDir() string {
	if d := os.Getenv("CODEX_HOME"); d != "" {
		return d
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".codex")
}

// ReadLocalAuth reads the current machine login of provider. It only looks at
// the CLI's own standard locations.
func ReadLocalAuth(provider string) (LocalAuth, error) {
	switch provider {
	case Claude:
		return readClaudeLocalAuth()
	case Codex:
		return readCodexLocalAuth()
	}
	return LocalAuth{}, errors.New("未知服务")
}

func readClaudeLocalAuth() (LocalAuth, error) {
	path := filepath.Join(claudeConfigDir(), ".credentials.json")
	raw, err := os.ReadFile(path)
	if err != nil || len(raw) == 0 {
		if runtime.GOOS == "darwin" {
			if raw = readClaudeKeychain(); len(raw) == 0 {
				return LocalAuth{}, errors.New("未找到本机 Claude 登录")
			}
		} else {
			return LocalAuth{}, errors.New("未找到本机 Claude 登录")
		}
	}
	var data struct {
		OAuth *struct {
			AccessToken      string          `json:"accessToken"`
			RefreshToken     string          `json:"refreshToken"`
			ExpiresAt        json.RawMessage `json:"expiresAt"`
			SubscriptionType string          `json:"subscriptionType"`
			RateLimitTier    string          `json:"rateLimitTier"`
		} `json:"claudeAiOauth"`
	}
	if err := json.Unmarshal(raw, &data); err != nil || data.OAuth == nil {
		return LocalAuth{}, errors.New("本机 Claude 登录记录无法读取")
	}
	access := strings.TrimSpace(data.OAuth.AccessToken)
	if access == "" {
		return LocalAuth{}, errors.New("本机 Claude 登录未提供访问令牌")
	}
	email := JWTEmail(access)
	accountID, stateEmail := claudeIdentity()
	if email == "" {
		email = stateEmail
	}
	label := "本机 Claude"
	if email != "" {
		label = email
	}
	return LocalAuth{
		Provider:     Claude,
		AccountID:    accountID,
		Label:        label,
		AccessToken:  access,
		RefreshToken: strings.TrimSpace(data.OAuth.RefreshToken),
		ExpiresAt:    parseMillisValue(data.OAuth.ExpiresAt, TokenExpiry(access)),
	}, nil
}

// claudeIdentity reads which account and organization the CLI is logged in
// to. Claude's own tokens are opaque, so this is what tells a renewed login
// from another account's.
func claudeIdentity() (id, email string) {
	dir := os.Getenv("CLAUDE_CONFIG_DIR")
	if dir == "" {
		dir, _ = os.UserHomeDir()
	}
	raw, err := os.ReadFile(filepath.Join(dir, ".claude.json"))
	if err != nil {
		return "", ""
	}
	var state struct {
		OAuth struct {
			Account string `json:"accountUuid"`
			Org     string `json:"organizationUuid"`
			Email   string `json:"emailAddress"`
		} `json:"oauthAccount"`
	}
	if json.Unmarshal(raw, &state) != nil || state.OAuth.Account == "" || strings.ContainsAny(state.OAuth.Account+state.OAuth.Org, " \r\n\t\x00") {
		return "", ""
	}
	id = state.OAuth.Account
	if state.OAuth.Org != "" {
		id += "/" + state.OAuth.Org
	}
	return id, strings.TrimSpace(state.OAuth.Email)
}

func readClaudeKeychain() []byte {
	user := os.Getenv("USER")
	if user == "" {
		user = os.Getenv("USERNAME")
	}
	if user == "" {
		user = "claude-code-user"
	}
	if !regexp.MustCompile(`^[a-zA-Z0-9._-]+$`).MatchString(user) {
		user = "claude-code-user"
	}
	services := []string{"Claude Code-credentials"}
	if d := os.Getenv("CLAUDE_CONFIG_DIR"); d != "" {
		sum := sha256.Sum256([]byte(filepath.Clean(d)))
		services = append([]string{fmt.Sprintf("Claude Code-credentials-%x", sum[:4])}, services...)
	}
	for _, service := range services {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		out, err := exec.CommandContext(ctx, "security", "find-generic-password", "-s", service, "-a", user, "-w").Output()
		cancel()
		if err == nil && len(strings.TrimSpace(string(out))) > 0 {
			return []byte(strings.TrimSpace(string(out)))
		}
	}
	return nil
}

func readCodexLocalAuth() (LocalAuth, error) {
	path := filepath.Join(codexHomeDir(), "auth.json")
	raw, err := os.ReadFile(path)
	if err != nil || len(raw) == 0 {
		return LocalAuth{}, errors.New("未找到本机 Codex 登录")
	}
	var data struct {
		Tokens *struct {
			AccessToken  string          `json:"access_token"`
			RefreshToken string          `json:"refresh_token"`
			AccountID    string          `json:"account_id"`
			IDToken      string          `json:"id_token"`
			ExpiresAt    json.RawMessage `json:"expires_at"`
		} `json:"tokens"`
	}
	if err := json.Unmarshal(raw, &data); err != nil || data.Tokens == nil {
		return LocalAuth{}, errors.New("本机 Codex 登录记录无法读取")
	}
	access := strings.TrimSpace(data.Tokens.AccessToken)
	if access == "" {
		return LocalAuth{}, errors.New("本机 Codex 登录未提供访问令牌")
	}
	accountID := strings.TrimSpace(data.Tokens.AccountID)
	if accountID == "" {
		accountID = CodexAccountID(access)
	}
	if accountID == "" {
		accountID = CodexAccountID(data.Tokens.IDToken)
	}
	email := JWTEmail(access)
	if email == "" {
		email = JWTEmail(data.Tokens.IDToken)
	}
	label := "本机 Codex"
	if email != "" {
		label = email
	}
	return LocalAuth{
		Provider:     Codex,
		AccountID:    accountID,
		Label:        label,
		AccessToken:  access,
		RefreshToken: strings.TrimSpace(data.Tokens.RefreshToken),
		ExpiresAt:    parseMillisValue(data.Tokens.ExpiresAt, TokenExpiry(access)),
	}, nil
}

func parseMillisValue(raw json.RawMessage, fallback int64) int64 {
	if len(raw) == 0 || string(raw) == "null" {
		return fallback
	}
	text := strings.Trim(strings.TrimSpace(string(raw)), `"`)
	if text == "" {
		return fallback
	}
	v, err := strconv.ParseFloat(text, 64)
	if err != nil || v <= 0 {
		return fallback
	}
	if v < 1e11 {
		v *= 1000
	}
	return int64(v)
}

func jwtClaims(token string) map[string]any {
	parts := strings.Split(strings.TrimSpace(token), ".")
	if len(parts) < 2 {
		return nil
	}
	payload := strings.TrimRight(parts[1], "=")
	raw, err := base64.RawURLEncoding.DecodeString(payload)
	if err != nil {
		raw, err = base64.URLEncoding.DecodeString(parts[1])
	}
	if err != nil {
		return nil
	}
	var claims map[string]any
	if json.Unmarshal(raw, &claims) != nil {
		return nil
	}
	return claims
}

func claimString(claims map[string]any, path ...string) string {
	var cur any = claims
	for _, key := range path {
		m, ok := cur.(map[string]any)
		if !ok {
			return ""
		}
		cur = m[key]
	}
	s, _ := cur.(string)
	return strings.TrimSpace(s)
}

func TokenExpiry(token string) int64 {
	claims := jwtClaims(token)
	if claims == nil {
		return 0
	}
	switch v := claims["exp"].(type) {
	case float64:
		if v > 0 {
			return int64(v) * 1000
		}
	case string:
		if n, err := strconv.ParseFloat(v, 64); err == nil && n > 0 {
			return int64(n) * 1000
		}
	}
	return 0
}

func JWTEmail(token string) string {
	claims := jwtClaims(token)
	if claims == nil {
		return ""
	}
	if email := claimString(claims, "email"); email != "" {
		return email
	}
	return claimString(claims, "https://api.openai.com/profile", "email")
}

// CodexAccountID extracts the ChatGPT account id a Codex access or id token
// already carries, so users need not look it up themselves.
func CodexAccountID(token string) string {
	claims := jwtClaims(token)
	if claims == nil {
		return ""
	}
	for _, id := range []string{
		claimString(claims, "https://api.openai.com/auth", "chatgpt_account_id"),
		claimString(claims, "chatgpt_account_id"),
	} {
		if id != "" {
			return id
		}
	}
	return ""
}
