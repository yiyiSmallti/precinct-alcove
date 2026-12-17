package app

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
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

func TestCodexSystemLaunchUsesWrapperProvider(t *testing.T) {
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
	auth, ok := codexSystemAuth()
	if !ok || auth.AccountID != "acct-follow" || auth.AccessToken != token {
		t.Fatal(auth, ok)
	}
	bin, _ := os.Executable()
	acct := cliusage.Account{ID: "system:" + cliusage.Codex, Provider: cliusage.Codex, Label: "跟随本机", AccountID: auth.AccountID}
	env, gen, err := cliEnvironment(acct, auth.AccessToken, []string{"PRECINCT_RUNTIME_BIN=" + bin})
	if err != nil || gen != "cli/system:"+cliusage.Codex ||
		!slices.Contains(env, "ALCOVE_CODEX_TOKEN="+token) || !slices.Contains(env, "ALCOVE_CODEX_ACCOUNT=acct-follow") {
		t.Fatal(env, gen, err)
	}
	// Expired machine login is not injected as a wrapper account.
	if err := os.WriteFile(filepath.Join(home, "auth.json"), []byte(`{"tokens":{"access_token":"expired","refresh_token":"r","expires_at":1}}`), 0600); err != nil {
		t.Fatal(err)
	}
	if _, ok := codexSystemAuth(); ok {
		t.Fatal("expired machine login accepted")
	}
}
