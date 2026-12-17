package shell

import (
	"context"
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/cliusage"
)

type cliOfflineTransport func(*http.Request) (*http.Response, error)

func (f cliOfflineTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestAccountPageLoginAddsAccount(t *testing.T) {
	s, tt := quotaTestShell(t)
	s.App.CLI.Transport = cliOfflineTransport(func(*http.Request) (*http.Response, error) {
		return nil, errors.New("offline")
	})
	oldLogin, oldOpen := loginCLIAccount, openURL
	t.Cleanup(func() { loginCLIAccount, openURL = oldLogin, oldOpen })
	opened := ""
	openURL = func(raw string) { opened = raw }
	loginCLIAccount = func(_ *app.App, _ context.Context, provider string, open func(string)) (cliusage.LocalAuth, error) {
		if provider != cliusage.Claude {
			t.Fatal("wrong provider", provider)
		}
		open("https://claude.ai/oauth/authorize?code=test")
		return cliusage.LocalAuth{
			Provider: provider, Label: "browser@example.com",
			AccessToken: "browser-token", RefreshToken: "browser-refresh",
			ExpiresAt: time.Now().Add(time.Hour).UnixMilli(),
		}, nil
	}
	tt.Frame()
	if err := tt.Click("账号与额度"); err != nil {
		t.Fatalf("%v %v", err, tt.Texts())
	}
	tt.Frame()
	if err := tt.Click("登录 Claude 账号"); err != nil {
		t.Fatalf("%v %v", err, tt.Texts())
	}
	tt.Frame()
	until(t, tt, s, func() bool {
		cfg, _ := s.App.CLI.Read()
		return opened == "https://claude.ai/oauth/authorize?code=test" && len(cfg.Accounts) == 1 &&
			!s.cli.saving && s.cli.login == nil
	})
	cfg, err := s.App.CLI.Read()
	if err != nil || len(cfg.Accounts) != 1 {
		t.Fatal(cfg, err)
	}
	a := cfg.Accounts[0]
	if a.Provider != cliusage.Claude || a.Label != "browser@example.com" || a.RefreshParts == 0 || a.ExpiresAt <= time.Now().UnixMilli() {
		t.Fatal("logged-in account", a)
	}
}
