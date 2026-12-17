package shell

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/cliusage"
)

// An expired current account is renewed from its own row: it keeps its name
// and stays current, whether it was imported or signed in through a browser.
func TestRenewExpiredCurrentAccountFromPage(t *testing.T) {
	for _, refresh := range []string{"", "dead-refresh"} {
		t.Run("refresh="+refresh, func(t *testing.T) {
			s, tt := quotaTestShell(t)
			s.App.CLI.Transport = cliOfflineTransport(func(*http.Request) (*http.Response, error) {
				return nil, errors.New("offline")
			})
			if err := s.App.CLI.AddAuth(cliusage.Claude, "工作", "", "old-token", refresh, time.Now().Add(-time.Hour).UnixMilli()); err != nil {
				t.Fatal(err)
			}
			cfg, _ := s.App.CLI.Read()
			a := cfg.Accounts[0]
			if err := s.App.CLI.Switch(cliusage.Claude, "", a.ID, false); err != nil {
				t.Fatal(err)
			}
			cfg, _ = s.App.CLI.Read()
			future := time.Now().Add(time.Hour).UnixMilli()
			dir := t.TempDir()
			t.Setenv("CLAUDE_CONFIG_DIR", dir)
			body := fmt.Sprintf(`{"claudeAiOauth":{"accessToken":"new-token","refreshToken":"cli","expiresAt":%d}}`, future)
			if err := os.WriteFile(filepath.Join(dir, ".credentials.json"), []byte(body), 0600); err != nil {
				t.Fatal(err)
			}
			oldLogin, oldOpen := loginCLIAccount, openURL
			t.Cleanup(func() { loginCLIAccount, openURL = oldLogin, oldOpen })
			openURL = func(string) {}
			loginCLIAccount = func(*app.App, context.Context, string, func(string)) (cliusage.LocalAuth, error) {
				return cliusage.LocalAuth{Provider: cliusage.Claude, Label: "Claude 账号", AccessToken: "new-token", RefreshToken: "new-refresh", ExpiresAt: future}, nil
			}
			s.mu.Lock()
			s.cli.cfg = cfg
			s.cli.readings = map[string]cliusage.Reading{a.ID: {Problem: "已过期"}}
			s.cli.nextQuery = time.Now().Add(time.Hour)
			s.mu.Unlock()
			steps := []string{"账号与额度", "用本机登录更新", "确认用本机登录更新"}
			if refresh != "" {
				steps = []string{"账号与额度", "重新登录"}
			}
			tt.Frame()
			for _, step := range steps {
				if err := tt.Click(step); err != nil {
					t.Fatalf("%v %v", err, tt.Texts())
				}
				tt.Frame()
			}
			until(t, tt, s, func() bool {
				c, _ := s.App.CLI.Read()
				return c.Accounts[0].ExpiresAt == future && !s.cli.saving && s.cli.login == nil
			})
			c, _ := s.App.CLI.Read()
			if len(c.Accounts) != 1 || c.Accounts[0].Label != "工作" || c.Active[cliusage.Claude] != a.ID {
				t.Fatal("account was not renewed in place", c)
			}
			if got, err := s.App.CLI.Token(a); err != nil || got != "new-token" {
				t.Fatal(got, err)
			}
		})
	}
}

func TestReplaceAccountTokenFromPage(t *testing.T) {
	s, tt := quotaTestShell(t)
	s.App.CLI.Transport = cliOfflineTransport(func(*http.Request) (*http.Response, error) {
		return nil, errors.New("offline")
	})
	if err := s.App.CLI.Add(cliusage.Claude, "手工", "", "old-token"); err != nil {
		t.Fatal(err)
	}
	cfg, _ := s.App.CLI.Read()
	s.mu.Lock()
	s.cli.cfg = cfg
	s.mu.Unlock()
	tt.Frame()
	for _, step := range []string{"账号与额度", "填写新令牌"} {
		if err := tt.Click(step); err != nil {
			t.Fatalf("%v %v", err, tt.Texts())
		}
		tt.Frame()
	}
	s.mu.Lock()
	s.cli.token = "new-token"
	s.mu.Unlock()
	tt.Frame()
	if err := tt.Click("更新令牌"); err != nil {
		t.Fatalf("%v %v", err, tt.Texts())
	}
	until(t, tt, s, func() bool {
		got, err := s.App.CLI.Token(cfg.Accounts[0])
		return err == nil && got == "new-token" && !s.cli.saving && s.cli.updating == ""
	})
}
