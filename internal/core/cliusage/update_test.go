package cliusage

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/credentials"
)

func codexJWT(t *testing.T, account, user string, exp time.Time) string {
	t.Helper()
	return testJWT(t, map[string]any{"exp": exp.Unix(), "email": user + "@example.com",
		"https://api.openai.com/auth": map[string]any{"chatgpt_account_id": account, "chatgpt_user_id": user}})
}

func TestReimportUpdatesExpiredCurrentAccount(t *testing.T) {
	past, future := time.Now().Add(-time.Hour), time.Now().Add(2*time.Hour)
	for _, provider := range []string{Claude, Codex} {
		t.Run(provider, func(t *testing.T) {
			home := t.TempDir()
			t.Setenv("CLAUDE_CONFIG_DIR", home)
			t.Setenv("CODEX_HOME", home)
			login := func(user string, exp time.Time) string {
				if provider == Codex {
					token := codexJWT(t, "team", user, exp)
					put(t, filepath.Join(home, "auth.json"), `{"tokens":{"access_token":"`+token+`","refresh_token":"cli-refresh"}}`)
					return token
				}
				token := fmt.Sprintf("sk-ant-oat01-%s-%d", user, exp.Unix())
				put(t, filepath.Join(home, ".credentials.json"), `{"claudeAiOauth":{"accessToken":"`+token+`","refreshToken":"cli-refresh","expiresAt":`+fmt.Sprint(exp.UnixMilli())+`}}`)
				put(t, filepath.Join(home, ".claude.json"), `{"oauthAccount":{"accountUuid":"`+user+`","organizationUuid":"org","emailAddress":"`+user+`@example.com"}}`)
				return token
			}
			s := Store{Path: filepath.Join(home, "accounts.json"), Secrets: &credentials.MemorySecrets{}}
			login("ann", past)
			if err := s.ImportLocal(provider, ""); err != nil {
				t.Fatal(err)
			}
			c, _ := s.Read()
			a := c.Accounts[0]
			if a.Label != "ann@example.com" {
				t.Fatal("label", a)
			}
			if err := s.Switch(provider, "", a.ID, false); err != nil {
				t.Fatal(err)
			}
			if err := s.Rename(a, "工作"); err != nil {
				t.Fatal(err)
			}
			if err := s.ImportLocal(provider, ""); err == nil || !strings.Contains(err.Error(), "也已过期") {
				t.Fatal("an expired login was reported as an update", err)
			}
			token := login("ann", future)
			if err := s.ImportLocal(provider, ""); err != nil {
				t.Fatal(err)
			}
			c, _ = s.Read()
			if len(c.Accounts) != 1 || c.Active[provider] != a.ID || c.Accounts[0].Label != "工作" {
				t.Fatal("import did not update the current account", c)
			}
			if got, err := s.Token(a); err != nil || got != token {
				t.Fatal("token not replaced", err)
			}
			// Another person, including one in the same ChatGPT workspace,
			// is a separate account and cannot overwrite this one.
			login("bob", future)
			if err := s.UpdateLocal(a); !errors.Is(err, errOtherLogin) {
				t.Fatal("another login replaced the account", err)
			}
			if err := s.ImportLocal(provider, ""); err != nil {
				t.Fatal(err)
			}
			if c, _ = s.Read(); len(c.Accounts) != 2 {
				t.Fatal("second login not added", c.Accounts)
			}
			if got, err := s.Token(a); err != nil || got != token {
				t.Fatal("first account changed", err)
			}
		})
	}
}

func TestUpdateAuthKeepsRefreshTokenAndOpaqueAccounts(t *testing.T) {
	s := Store{Path: filepath.Join(t.TempDir(), "accounts.json"), Secrets: &credentials.MemorySecrets{}}
	exp := time.Now().Add(time.Hour).UnixMilli()
	if err := s.AddAuth(Claude, "one", "", "old", "refresh", exp); err != nil {
		t.Fatal(err)
	}
	c, _ := s.Read()
	a := c.Accounts[0]
	// Longer, then shorter than one vault item.
	for _, token := range []string{strings.Repeat("n", chunk*2+5), "short"} {
		if err := s.UpdateAuth(a, "", token, "", exp); err != nil {
			t.Fatal(err)
		}
		if got, err := s.Token(a); err != nil || got != token {
			t.Fatal("updated token", len(got), err)
		}
	}
	c, _ = s.Read()
	if got, err := s.refreshToken(c.Accounts[0]); err != nil || got != "refresh" {
		t.Fatal("refresh token lost", err)
	}
	if err := s.Add(Claude, "two", "", "second"); err != nil {
		t.Fatal(err)
	}
	if err := s.UpdateAuth(a, "", "second", "", exp); err == nil || !strings.Contains(err.Error(), "two") {
		t.Fatal("one login saved under two accounts", err)
	}
}

type failSecrets struct {
	credentials.MemorySecrets
	key string
	err error
}

func (f *failSecrets) Set(key string, v []byte) error {
	if f.key != "" && strings.Contains(key, f.key) {
		f.key = ""
		return errors.New("vault locked")
	}
	return f.MemorySecrets.Set(key, v)
}

func (f *failSecrets) Get(key string) ([]byte, error) {
	if f.err != nil {
		return nil, f.err
	}
	return f.MemorySecrets.Get(key)
}

func TestFailedUpdateRestoresTokens(t *testing.T) {
	vault := &failSecrets{}
	s := Store{Path: filepath.Join(t.TempDir(), "accounts.json"), Secrets: vault}
	old := strings.Repeat("o", chunk+10)
	if err := s.AddAuth(Claude, "one", "", old, "old-refresh", time.Now().Add(time.Hour).UnixMilli()); err != nil {
		t.Fatal(err)
	}
	c, _ := s.Read()
	vault.key = "/refresh/"
	if err := s.UpdateAuth(c.Accounts[0], "", "new", "new-refresh", time.Now().Add(time.Hour).UnixMilli()); err == nil {
		t.Fatal("vault failure ignored")
	}
	if got, err := s.Token(c.Accounts[0]); err != nil || got != old {
		t.Fatal("previous token not restored", len(got), err)
	}
	if got, err := s.refreshToken(c.Accounts[0]); err != nil || got != "old-refresh" {
		t.Fatal("previous refresh token not restored", got, err)
	}
}

func TestRenameDuringRefreshKeepsRotatedToken(t *testing.T) {
	s := Store{Path: filepath.Join(t.TempDir(), "accounts.json"), Secrets: &credentials.MemorySecrets{}}
	if err := s.AddAuth(Claude, "before", "", "old", "single-use", time.Now().Add(-time.Minute).UnixMilli()); err != nil {
		t.Fatal(err)
	}
	c, _ := s.Read()
	a := c.Accounts[0]
	requests := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		if err := s.Rename(a, "after"); err != nil {
			t.Error(err)
		}
		io.WriteString(w, `{"access_token":"new","refresh_token":"rotated","expires_in":3600}`)
	}))
	defer srv.Close()
	old := claudeRefreshURL
	claudeRefreshURL = srv.URL
	defer func() { claudeRefreshURL = old }()
	// a still carries the old name, like a launch or quota check would.
	for range 2 {
		if got, err := s.Token(a); err != nil || got != "new" {
			t.Fatal("renamed account lost its token", got, err)
		}
	}
	c, _ = s.Read()
	if got, err := s.refreshToken(c.Accounts[0]); err != nil || got != "rotated" || c.Accounts[0].Label != "after" || requests != 1 {
		t.Fatal(got, err, c.Accounts, requests)
	}
}

func TestStoredSecretsNeverChecksExpiry(t *testing.T) {
	vault := &failSecrets{}
	s := Store{Path: filepath.Join(t.TempDir(), "accounts.json"), Secrets: vault,
		Transport: transport(func(*http.Request) (*http.Response, error) {
			t.Error("contacted a service")
			return nil, errors.New("offline")
		})}
	past := time.Now().Add(-time.Hour).UnixMilli()
	long := strings.Repeat("a", chunk) + "tail"
	if err := errors.Join(s.AddAuth(Claude, "imported", "", "imported-token", "", past), s.AddAuth(Claude, "browser", "", long, "browser-refresh", past)); err != nil {
		t.Fatal(err)
	}
	got, err := s.StoredSecrets()
	if err != nil || len(got) != 3 || string(got[0]) != "imported-token" || string(got[1]) != long || string(got[2]) != "browser-refresh" {
		t.Fatal(len(got), err)
	}
	c, _ := s.Read()
	_ = vault.Delete(c.Accounts[0].key(0))
	if got, err = s.StoredSecrets(); err != nil || len(got) != 2 {
		t.Fatal("a missing vault item blocked the others", len(got), err)
	}
	vault.err = errors.New("vault locked")
	if _, err = s.StoredSecrets(); err == nil {
		t.Fatal("an unreadable vault must not look clean")
	}
}
