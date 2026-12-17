package app

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/cliusage"
)

func loginTestJWT(t *testing.T, claims map[string]any) string {
	t.Helper()
	head, _ := json.Marshal(map[string]string{"alg": "none"})
	body, err := json.Marshal(claims)
	if err != nil {
		t.Fatal(err)
	}
	return base64.RawURLEncoding.EncodeToString(head) + "." + base64.RawURLEncoding.EncodeToString(body) + ".sig"
}

func writeFakeOAuthModule(t *testing.T, dir, file, provider, token, refresh string) {
	t.Helper()
	pi := filepath.Join(dir, "@earendil-works", "pi-ai")
	oauthDir := filepath.Join(pi, "dist", "auth", "oauth")
	if err := os.MkdirAll(oauthDir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pi, "package.json"), []byte(`{"type":"module"}`), 0600); err != nil {
		t.Fatal(err)
	}
	host := "claude.ai"
	if provider == "Codex" {
		host = "auth.openai.com"
	}
	src := fmt.Sprintf(`export const %s = {
  async login(interaction) {
    interaction.notify({ type: 'auth_url', url: 'https://%s/oauth/authorize?code=fixture' })
    interaction.notify({ type: 'auth_url', url: 'https://evil.example/oauth/authorize?code=bad' })
    const picked = await interaction.prompt({ type: 'select' })
    if (picked !== 'browser') throw Error('wrong flow')
    return { type: 'oauth', access: %q, refresh: %q, expires: Date.now() + 3600000 }
  }
}`, map[string]string{"Claude": "anthropicOAuth", "Codex": "openaiCodexOAuth"}[provider], host, token, refresh)
	if err := os.WriteFile(filepath.Join(oauthDir, file), []byte(src), 0600); err != nil {
		t.Fatal(err)
	}
}

func TestLoginCLIAccountBrowserFlow(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not installed")
	}
	exp := time.Now().Add(time.Hour).Unix()
	claudeToken := loginTestJWT(t, map[string]any{"exp": exp, "email": "login-claude@example.com"})
	codexToken := loginTestJWT(t, map[string]any{
		"exp": exp, "email": "login-codex@example.com",
		"https://api.openai.com/auth": map[string]any{"chatgpt_account_id": "acct-from-login"},
	})
	modules := t.TempDir()
	writeFakeOAuthModule(t, modules, "anthropic.js", "Claude", claudeToken, "claude-login-refresh")
	writeFakeOAuthModule(t, modules, "openai-codex.js", "Codex", codexToken, "codex-login-refresh")
	a, err := New(Config{
		DataDir: t.TempDir(), Node: node, RuntimeModules: modules,
		Secrets: &memSecrets{m: map[string][]byte{}}, MeshListenAddr: "-",
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		provider, label, accountID, refresh, token string
	}{
		{cliusage.Claude, "login-claude@example.com", "", "claude-login-refresh", claudeToken},
		{cliusage.Codex, "login-codex@example.com", "acct-from-login", "codex-login-refresh", codexToken},
	} {
		var opened []string
		auth, err := a.LoginCLIAccount(context.Background(), tc.provider, func(raw string) { opened = append(opened, raw) })
		if err != nil {
			t.Fatal(tc.provider, err)
		}
		if auth.Provider != tc.provider || auth.Label != tc.label || auth.AccountID != tc.accountID ||
			auth.AccessToken != tc.token || auth.RefreshToken != tc.refresh || auth.ExpiresAt <= time.Now().UnixMilli() {
			t.Fatal("bad login result", auth)
		}
		if len(opened) != 1 || opened[0] != fmt.Sprintf("https://%s/oauth/authorize?code=fixture", map[string]string{"Claude": "claude.ai", "Codex": "auth.openai.com"}[tc.provider]) {
			t.Fatal("auth URL filtering", opened)
		}
	}
}

func TestCodexFollowMachineLeavesEnvironmentAndConfigUnchanged(t *testing.T) {
	home := t.TempDir()
	t.Setenv("CODEX_HOME", home)
	exp := time.Now().Add(2 * time.Hour).Unix()
	token := loginTestJWT(t, map[string]any{
		"exp": exp, "email": "follow@example.com",
		"https://api.openai.com/auth": map[string]any{"chatgpt_account_id": "acct-follow"},
	})
	if err := os.WriteFile(filepath.Join(home, "auth.json"), []byte(`{"tokens":{"access_token":"`+token+`","refresh_token":"follow-refresh"}}`), 0600); err != nil {
		t.Fatal(err)
	}
	config := "model_provider = \"company-gateway\"\n"
	configPath := filepath.Join(home, "config.toml")
	if err := os.WriteFile(configPath, []byte(config), 0600); err != nil {
		t.Fatal(err)
	}
	store := &cliusage.Store{Path: filepath.Join(t.TempDir(), "cli.json"), Secrets: &memSecrets{m: map[string][]byte{}}}
	a := &App{CLI: store}
	bin, _ := os.Executable()
	env, gen, err := a.cliLaunch("codex-native", "", []string{"PRECINCT_RUNTIME_BIN=" + bin, "OPENAI_API_KEY=user-key"})
	if err != nil || len(env) != 0 || gen != "" {
		t.Fatal("follow-machine launch overrode environment", env, gen, err)
	}
	after, err := os.ReadFile(configPath)
	if err != nil || string(after) != config {
		t.Fatal("follow-machine launch changed config.toml", string(after), err)
	}
}

func TestLoginClaudeOpaqueTokenGetsFallbackLabel(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not installed")
	}
	modules := t.TempDir()
	writeFakeOAuthModule(t, modules, "anthropic.js", "Claude", "sk-ant-oat01-opaque-token", "claude-login-refresh")
	a, err := New(Config{
		DataDir: t.TempDir(), Node: node, RuntimeModules: modules,
		Secrets: &memSecrets{m: map[string][]byte{}}, MeshListenAddr: "-",
	})
	if err != nil {
		t.Fatal(err)
	}
	auth, err := a.LoginCLIAccount(context.Background(), cliusage.Claude, nil)
	if err != nil {
		t.Fatal(err)
	}
	if auth.Label != "Claude 账号" || auth.RefreshToken != "claude-login-refresh" || auth.AccessToken != "sk-ant-oat01-opaque-token" {
		t.Fatal("opaque Claude login", auth)
	}
	if err := a.CLI.AddAuthUnique(cliusage.Claude, auth.Label, auth.AccountID, auth.AccessToken, auth.RefreshToken, auth.ExpiresAt); err != nil {
		t.Fatal(err)
	}
	if err := a.CLI.AddAuthUnique(cliusage.Claude, auth.Label, auth.AccountID, "sk-ant-oat01-second", "claude-refresh-2", auth.ExpiresAt); err != nil {
		t.Fatal(err)
	}
	cfg, err := a.CLI.Read()
	if err != nil || len(cfg.Accounts) != 2 || cfg.Accounts[1].Label != "Claude 账号 2" {
		t.Fatal(cfg, err)
	}
}
