package cliusage

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/credentials"
)

func testJWT(t *testing.T, claims map[string]any) string {
	t.Helper()
	head, _ := json.Marshal(map[string]string{"alg": "none"})
	body, err := json.Marshal(claims)
	if err != nil {
		t.Fatal(err)
	}
	return base64.RawURLEncoding.EncodeToString(head) + "." + base64.RawURLEncoding.EncodeToString(body) + ".sig"
}

func TestLimitErrorActualCLILines(t *testing.T) {
	for _, line := range []string{
		"You've hit your session limit · resets 3pm (America/New_York)",
		"You’ve hit your weekly limit · resets Nov 20, 3pm",
		"Claude AI usage limit reached|1700000000",
		"You've hit your Opus limit · resets 3pm",
		"You've hit your limit · resets 3pm",
		"You’ve hit your usage limit.",
	} {
		if !LimitError(line) {
			t.Errorf("not detected: %q", line)
		}
	}
	for _, line := range []string{"connection lost", "network timeout", "模型已回复"} {
		if LimitError(line) {
			t.Errorf("false positive: %q", line)
		}
	}
}

func TestQuotaResetAndExhausted(t *testing.T) {
	now := time.Unix(1700000000, 0)
	r := Reading{At: now, Windows: []Window{
		{Label: "5 小时", Used: 99, Reset: now.Add(4 * time.Hour)},
		{Label: "7 天", Used: 100, Reset: now.Add(30 * time.Hour)},
		{Label: "模型", Used: 100, Reset: now.Add(2 * time.Hour), Scoped: true},
	}}
	if full, reset := r.Exhausted(now); !full || !reset.Equal(now.Add(30*time.Hour)) {
		t.Fatal(full, reset)
	}
	if next := r.NextReset(now); !next.Equal(now.Add(4 * time.Hour)) {
		t.Fatal("earliest reset", next)
	}
	if nxt := (Reading{At: now, Windows: []Window{{Used: 100}}}).NextReset(now); !nxt.IsZero() {
		t.Fatal(nxt)
	}
}

func TestTokenRefreshRotatesAndUsesTransport(t *testing.T) {
	for _, provider := range []string{Claude, Codex} {
		t.Run(provider, func(t *testing.T) {
			var requests int
			var gotCT, gotBody string
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				requests++
				gotCT = r.Header.Get("Content-Type")
				b, _ := io.ReadAll(r.Body)
				gotBody = string(b)
				w.Header().Set("Content-Type", "application/json")
				fmt.Fprint(w, `{"access_token":"new-access","refresh_token":"new-refresh","expires_in":3600}`)
			}))
			defer srv.Close()
			oldClaude, oldCodex := claudeRefreshURL, codexRefreshURL
			claudeRefreshURL, codexRefreshURL = srv.URL, srv.URL
			defer func() { claudeRefreshURL, codexRefreshURL = oldClaude, oldCodex }()
			s := Store{Path: filepath.Join(t.TempDir(), "accounts.json"), Secrets: &credentials.MemorySecrets{}}
			accountID := ""
			if provider == Codex {
				accountID = "acct-codex"
			}
			if err := s.AddAuth(provider, "refresh-"+provider, accountID, "old-access", "old-refresh", time.Now().Add(-time.Minute).UnixMilli()); err != nil {
				t.Fatal(err)
			}
			c, _ := s.Read()
			a := c.Accounts[0]
			if a.RefreshParts == 0 || a.ExpiresAt > time.Now().UnixMilli() {
				t.Fatal("auth metadata", a)
			}
			got, err := s.Token(a)
			if err != nil || got != "new-access" || requests != 1 {
				t.Fatal(got, requests, err)
			}
			if !strings.Contains(gotBody, `"grant_type":"refresh_token"`) && !strings.Contains(gotBody, "grant_type=refresh_token") {
				t.Fatal("refresh body", gotBody)
			}
			if !strings.Contains(gotBody, "old-refresh") || !strings.Contains(gotBody, "refresh_token") {
				t.Fatal("old refresh not sent", gotBody)
			}
			if provider == Claude {
				if gotCT != "application/json" || !strings.Contains(gotBody, `"client_id":"`+claudeOAuthClientID+`"`) {
					t.Fatal("claude request", gotCT, gotBody)
				}
			} else if gotCT != "application/x-www-form-urlencoded" || !strings.Contains(gotBody, "client_id="+codexOAuthClientID) {
				t.Fatal("codex request", gotCT, gotBody)
			}
			c, _ = s.Read()
			updated := c.Accounts[0]
			if updated.ExpiresAt < time.Now().Add(30*time.Minute).UnixMilli() || updated.ExpiresAt > time.Now().Add(2*time.Hour).UnixMilli() {
				t.Fatal("expiry not rotated", updated)
			}
			if next, err := s.Token(updated); err != nil || next != "new-access" || requests != 1 {
				t.Fatal("refresh not persisted", next, requests, err)
			}
			sec := s.Secrets.(*credentials.MemorySecrets)
			if raw, err := sec.Get(updated.refreshKey(0)); err != nil || string(raw) != "new-refresh" {
				t.Fatal("rotated refresh not saved", string(raw), err)
			}
			if err := s.Remove(updated); err != nil {
				t.Fatal(err)
			}
			if _, err := sec.Get(updated.refreshKey(0)); err == nil {
				t.Fatal("refresh secret retained")
			}
		})
	}
}

func TestRefreshRejectedDoesNotExposeResponse(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "secret-body-token", http.StatusUnauthorized)
	}))
	defer srv.Close()
	old := claudeRefreshURL
	claudeRefreshURL = srv.URL
	defer func() { claudeRefreshURL = old }()
	s := Store{Path: filepath.Join(t.TempDir(), "accounts.json"), Secrets: &credentials.MemorySecrets{}}
	if err := s.AddAuth(Claude, "expired", "", "old-access", "old-refresh", time.Now().Add(-time.Minute).UnixMilli()); err != nil {
		t.Fatal(err)
	}
	c, _ := s.Read()
	if _, err := s.Token(c.Accounts[0]); err == nil || !strings.Contains(err.Error(), "登录已过期") || strings.Contains(err.Error(), "secret-body-token") {
		t.Fatal(err)
	}
}

func TestReadLocalAuthImportAndSystemQuota(t *testing.T) {
	home := t.TempDir()
	claudeDir, codexDir := filepath.Join(home, "claude"), filepath.Join(home, "codex")
	t.Setenv("CLAUDE_CONFIG_DIR", claudeDir)
	t.Setenv("CODEX_HOME", codexDir)
	exp := time.Now().Add(2 * time.Hour).Unix()
	claudeToken := testJWT(t, map[string]any{"exp": exp, "email": "claude@example.com"})
	codexToken := testJWT(t, map[string]any{
		"exp": exp, "email": "codex@example.com",
		"https://api.openai.com/auth": map[string]any{"chatgpt_account_id": "acct-codex-1"},
	})
	put(t, filepath.Join(claudeDir, ".credentials.json"), `{"claudeAiOauth":{"accessToken":"`+claudeToken+`","refreshToken":"claude-refresh","expiresAt":`+fmt.Sprint(exp*1000)+`}}`)
	put(t, filepath.Join(codexDir, "auth.json"), `{"tokens":{"access_token":"`+codexToken+`","refresh_token":"codex-refresh","expires_at":`+fmt.Sprint(exp*1000)+`}}`)

	ca, err := ReadLocalAuth(Claude)
	if err != nil || ca.AccountID != "" || ca.RefreshToken != "claude-refresh" || ca.Label != "claude@example.com" || ca.ExpiresAt != exp*1000 {
		t.Fatal(ca, err)
	}
	xa, err := ReadLocalAuth(Codex)
	if err != nil || xa.AccountID != "acct-codex-1" || xa.Label != "codex@example.com" || xa.RefreshToken != "codex-refresh" {
		t.Fatal(xa, err)
	}

	store := Store{Path: filepath.Join(home, "accounts.json"), Secrets: &credentials.MemorySecrets{}}
	if err := store.ImportLocal(Claude, ""); err != nil {
		t.Fatal(err)
	}
	if err := store.ImportLocal(Codex, ""); err != nil {
		t.Fatal(err)
	}
	cfg, err := store.Read()
	if err != nil || len(cfg.Accounts) != 2 {
		t.Fatal(cfg, err)
	}
	byProvider := map[string]Account{}
	for _, a := range cfg.Accounts {
		byProvider[a.Provider] = a
		if a.RefreshParts != 0 || a.ExpiresAt < exp*1000 || a.Parts == 0 {
			t.Fatal("imported metadata", a)
		}
		if _, err := store.Secrets.Get(a.refreshKey(0)); err == nil {
			t.Fatal("import copied the CLI's single-use refresh token")
		}
	}
	if a := byProvider[Codex]; a.AccountID != "acct-codex-1" || a.Label != "codex@example.com" {
		t.Fatal("codex import", a)
	}
	if tok, err := store.Token(byProvider[Claude]); err != nil || tok != claudeToken {
		t.Fatal("imported token", err)
	}

	var authHeader, beta string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		authHeader, beta = r.Header.Get("Authorization"), r.Header.Get("anthropic-beta")
		io.WriteString(w, `{"five_hour":{"utilization":42,"resets_at":"2099-01-02T00:00:00Z"},"seven_day":{"utilization":10,"resets_at":"2099-01-03T00:00:00Z"}}`)
	}))
	defer srv.Close()
	store.Transport = transport(func(r *http.Request) (*http.Response, error) {
		r.URL.Scheme = "http"
		r.URL.Host = srv.Listener.Addr().String()
		return http.DefaultTransport.RoundTrip(r)
	})
	r := store.Quota(context.Background(), SystemAccount(Claude))
	if r.Problem != "" || len(r.Windows) < 1 || r.Windows[0].Used != 42 || authHeader != "Bearer "+claudeToken || beta == "" {
		t.Fatal(r, authHeader, beta)
	}
}

func TestImportLocalSecondAccountAndUniqueNames(t *testing.T) {
	home := t.TempDir()
	claudeDir := filepath.Join(home, "claude")
	t.Setenv("CLAUDE_CONFIG_DIR", claudeDir)
	exp := time.Now().Add(2 * time.Hour).Unix()
	store := Store{Path: filepath.Join(home, "accounts.json"), Secrets: &credentials.MemorySecrets{}}
	for i, token := range []string{"sk-ant-oat-opaque-one", "sk-ant-oat-opaque-two"} {
		put(t, filepath.Join(claudeDir, ".credentials.json"), `{"claudeAiOauth":{"accessToken":"`+token+`","refreshToken":"cli-refresh-`+fmt.Sprint(i)+`","expiresAt":`+fmt.Sprint(exp*1000)+`}}`)
		if err := store.ImportLocal(Claude, ""); err != nil {
			t.Fatal(err)
		}
	}
	cfg, err := store.Read()
	if err != nil || len(cfg.Accounts) != 2 {
		t.Fatal(cfg, err)
	}
	if cfg.Accounts[0].Label != "本机 Claude" || cfg.Accounts[1].Label != "本机 Claude 2" {
		t.Fatal("imported labels", cfg.Accounts)
	}
	for _, a := range cfg.Accounts {
		if a.RefreshParts != 0 {
			t.Fatal("imported refresh token", a)
		}
	}
}

func TestImportLocalExpiredTokenDoesNotRefreshCLI(t *testing.T) {
	home := t.TempDir()
	claudeDir := filepath.Join(home, "claude")
	t.Setenv("CLAUDE_CONFIG_DIR", claudeDir)
	path := filepath.Join(claudeDir, ".credentials.json")
	raw := `{"claudeAiOauth":{"accessToken":"expired-access","refreshToken":"cli-single-use-refresh","expiresAt":1}}`
	put(t, path, raw)
	var requests int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		fmt.Fprint(w, `{"access_token":"stolen","refresh_token":"stolen-refresh","expires_in":3600}`)
	}))
	defer srv.Close()
	old := claudeRefreshURL
	claudeRefreshURL = srv.URL
	defer func() { claudeRefreshURL = old }()
	store := Store{Path: filepath.Join(home, "accounts.json"), Secrets: &credentials.MemorySecrets{}}
	if err := store.ImportLocal(Claude, ""); err != nil {
		t.Fatal(err)
	}
	cfg, _ := store.Read()
	if _, err := store.Token(cfg.Accounts[0]); err == nil || !strings.Contains(err.Error(), "已过期") {
		t.Fatal("expired imported token did not ask for re-import", err)
	}
	if requests != 0 {
		t.Fatal("imported account refreshed the CLI's refresh token", requests)
	}
	after, _ := os.ReadFile(path)
	if string(after) != raw {
		t.Fatal("import changed the CLI login file")
	}
}

func TestAddAuthUniqueAndRenamePreserveMetadata(t *testing.T) {
	store := Store{Path: filepath.Join(t.TempDir(), "accounts.json"), Secrets: &credentials.MemorySecrets{}}
	for i, token := range []string{"opaque-token-one", "opaque-token-two"} {
		if err := store.AddAuthUnique(Claude, "Claude 账号", "", token, "refresh-"+fmt.Sprint(i), time.Now().Add(time.Hour).UnixMilli()); err != nil {
			t.Fatal(err)
		}
	}
	cfg, err := store.Read()
	if err != nil || len(cfg.Accounts) != 2 {
		t.Fatal(cfg, err)
	}
	if cfg.Accounts[0].Label != "Claude 账号" || cfg.Accounts[1].Label != "Claude 账号 2" {
		t.Fatal("unique labels", cfg.Accounts)
	}
	if err := store.AddAuthUnique(Codex, "codex", "same-account", "opaque-codex", "", time.Now().Add(time.Hour).UnixMilli()); err != nil {
		t.Fatal(err)
	}
	if err := store.AddAuthUnique(Codex, "codex", "same-account", "opaque-codex-2", "", time.Now().Add(time.Hour).UnixMilli()); err != nil {
		t.Fatal(err)
	}
	if c, _ := store.Read(); len(c.Accounts) != 3 {
		t.Fatal("duplicate Codex identity added instead of updated", c.Accounts)
	}
	// Plant unknown fields on the first account row; renaming must keep them.
	var raw map[string]json.RawMessage
	b, _ := os.ReadFile(store.Path)
	if err := json.Unmarshal(b, &raw); err != nil {
		t.Fatal(err)
	}
	var rows []map[string]json.RawMessage
	if err := json.Unmarshal(raw["Accounts"], &rows); err != nil {
		t.Fatal(err)
	}
	rows[0]["FutureField"], _ = json.Marshal("keep-me")
	raw["Accounts"], _ = json.Marshal(rows)
	b, _ = json.Marshal(raw)
	if err := os.WriteFile(store.Path, b, 0600); err != nil {
		t.Fatal(err)
	}
	target := cfg.Accounts[0]
	if err := store.Rename(target, cfg.Accounts[1].Label); err == nil {
		t.Fatal("rename accepted a duplicate label")
	}
	if err := store.Rename(target, "工作账号"); err != nil {
		t.Fatal(err)
	}
	after, err := store.Read()
	if err != nil {
		t.Fatal(err)
	}
	renamed, ok := after.Find(Claude, target.ID)
	if !ok || renamed.Label != "工作账号" || renamed.Parts != target.Parts || renamed.RefreshParts != target.RefreshParts {
		t.Fatal("renamed account", renamed, ok)
	}
	if tok, err := store.Token(renamed); err != nil || tok != "opaque-token-one" {
		t.Fatal("rename lost token", tok, err)
	}
	current, _ := os.ReadFile(store.Path)
	if !strings.Contains(string(current), `"FutureField": "keep-me"`) {
		t.Fatal("rename dropped unknown field", string(current))
	}
	backup, _ := os.ReadFile(store.Path + ".bak")
	if !strings.Contains(string(backup), "Claude 账号 2") {
		t.Fatal("rename did not back up previous file")
	}
}
