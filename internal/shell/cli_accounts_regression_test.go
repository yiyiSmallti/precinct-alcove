package shell

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/cliusage"
)

func TestLoginStoresMultipleClaudeAccountsWithUniqueNames(t *testing.T) {
	s, tt := quotaTestShell(t)
	s.App.CLI.Transport = cliOfflineTransport(func(*http.Request) (*http.Response, error) {
		return nil, errors.New("offline")
	})
	oldLogin, oldOpen := loginCLIAccount, openURL
	t.Cleanup(func() { loginCLIAccount, openURL = oldLogin, oldOpen })
	openURL = func(string) {}
	var calls atomic.Int32
	loginCLIAccount = func(_ *app.App, _ context.Context, provider string, open func(string)) (cliusage.LocalAuth, error) {
		if provider != cliusage.Claude {
			t.Fatal("wrong provider", provider)
		}
		n := calls.Add(1)
		open("https://claude.ai/oauth/authorize?code=test")
		return cliusage.LocalAuth{
			Provider: provider, Label: "Claude 账号",
			AccessToken:  "sk-ant-oat01-opaque-" + string(rune('0'+n)),
			RefreshToken: "refresh-" + string(rune('0'+n)),
			ExpiresAt:    time.Now().Add(time.Hour).UnixMilli(),
		}, nil
	}
	tt.Frame()
	if err := tt.Click("账号与额度"); err != nil {
		t.Fatalf("%v %v", err, tt.Texts())
	}
	tt.Frame()
	for want := 1; want <= 2; want++ {
		if err := tt.Click("登录 Claude 账号"); err != nil {
			t.Fatalf("login %d: %v %v", want, err, tt.Texts())
		}
		tt.Frame()
		until(t, tt, s, func() bool {
			cfg, _ := s.App.CLI.Read()
			return len(cfg.Accounts) == want && !s.cli.saving && s.cli.login == nil
		})
	}
	cfg, err := s.App.CLI.Read()
	if err != nil || len(cfg.Accounts) != 2 {
		t.Fatal(cfg, err)
	}
	if cfg.Accounts[0].Label != "Claude 账号" || cfg.Accounts[1].Label != "Claude 账号 2" {
		t.Fatal("unique account labels", cfg.Accounts)
	}
	for _, a := range cfg.Accounts {
		if a.RefreshParts == 0 {
			t.Fatal("browser login did not save refresh token", a)
		}
	}
}

func TestManualRefreshQuotaWithoutSavedAccounts(t *testing.T) {
	s, tt := quotaTestShell(t)
	claudeDir := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", claudeDir)
	if err := os.MkdirAll(claudeDir, 0700); err != nil {
		t.Fatal(err)
	}
	body := fmt.Sprintf(`{"claudeAiOauth":{"accessToken":"sk-ant-oat01-local","refreshToken":"local-refresh","expiresAt":%d}}`, time.Now().Add(time.Hour).UnixMilli())
	if err := os.WriteFile(filepath.Join(claudeDir, ".credentials.json"), []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
	s.App.CLI.Transport = cliOfflineTransport(func(*http.Request) (*http.Response, error) {
		return nil, errors.New("offline")
	})
	s.mu.Lock()
	s.cli.cfg = cliusage.Config{Active: map[string]string{}, Hidden: map[string]bool{}}
	s.cli.readings = nil
	s.cli.nextQuery = time.Now().Add(time.Hour)
	s.mu.Unlock()
	tt.Frame()
	if err := tt.Click("账号与额度"); err != nil {
		t.Fatalf("%v %v", err, tt.Texts())
	}
	tt.Frame()
	if !tt.HasText("刷新额度") {
		t.Fatal("refresh button hidden without saved accounts", tt.Texts())
	}
	// What an import copies is said by its button, not by text on the page.
	if tt.HasText("不会占用其刷新令牌") {
		t.Fatal("import hint on the page", tt.Texts())
	}
	if r, ok := tt.Find("导入本机登录"); !ok {
		t.Fatal("import button missing", tt.Texts())
	} else {
		tt.Move(r.X+r.W/2, r.Y+r.H/2)
	}
	tt.Frame()
	tt.Advance(2 * time.Second)
	tt.Frame()
	if !tt.HasText("不会占用其刷新令牌") || !tt.HasText("自动续期") {
		t.Fatal("import hint missing", tt.Texts())
	}
	if err := tt.Click("刷新额度"); err != nil {
		t.Fatalf("%v %v", err, tt.Texts())
	}
	sys := cliusage.SystemAccount(cliusage.Claude)
	until(t, tt, s, func() bool {
		_, ok := s.cli.readings[sys.ID]
		return ok && !s.cli.refreshing
	})
}

func TestRenameAccountFromPage(t *testing.T) {
	s, tt := quotaTestShell(t)
	if err := s.App.CLI.Add(cliusage.Claude, "旧名称", "", "opaque-token"); err != nil {
		t.Fatal(err)
	}
	cfg, _ := s.App.CLI.Read()
	s.mu.Lock()
	s.cli.cfg = cfg
	s.mu.Unlock()
	tt.Frame()
	if err := tt.Click("账号与额度"); err != nil {
		t.Fatalf("%v %v", err, tt.Texts())
	}
	tt.Frame()
	if !tt.HasText("不会自动续期") {
		t.Fatal("no-auto-renew hint missing for token-only account", tt.Texts())
	}
	if err := tt.Click("重命名"); err != nil {
		t.Fatalf("%v %v", err, tt.Texts())
	}
	tt.Frame()
	if !tt.HasText("保存名称") {
		t.Fatal("rename form not shown", tt.Texts())
	}
	s.mu.Lock()
	s.cli.renameText = "新名称"
	s.mu.Unlock()
	tt.Frame()
	if err := tt.Click("保存名称"); err != nil {
		t.Fatalf("%v %v", err, tt.Texts())
	}
	until(t, tt, s, func() bool {
		c, _ := s.App.CLI.Read()
		a, ok := c.Find(cliusage.Claude, cfg.Accounts[0].ID)
		return ok && a.Label == "新名称" && !s.cli.saving
	})
}

func TestQuotaRouteMatchesTokenFingerprint(t *testing.T) {
	if !cliRouteMatches("cli/acct/0123456789ab", "cli/acct") || !cliRouteMatches("cli/acct", "cli/acct") {
		t.Fatal("fingerprinted route not matched")
	}
	if cliRouteMatches("cli/acct2/0123456789ab", "cli/acct") || cliRouteMatches("cli/acct/0123456789ab", "") {
		t.Fatal("route matched another account or native launch")
	}
	if !cliRouteMatches("", "") {
		t.Fatal("native route not matched")
	}
}

// A saved account's row shows everything that can be done with it, and
// removing asks before it acts.
func TestAccountRowShowsEveryAction(t *testing.T) {
	s, tt := quotaTestShell(t)
	s.App.CLI.Transport = cliOfflineTransport(func(*http.Request) (*http.Response, error) {
		return nil, errors.New("offline")
	})
	if err := s.App.CLI.Add(cliusage.Claude, "备用", "", "opaque-token"); err != nil {
		t.Fatal(err)
	}
	cfg, _ := s.App.CLI.Read()
	s.mu.Lock()
	s.cli.cfg = cfg
	s.cli.nextQuery = time.Now().Add(time.Hour)
	s.cli.readings = map[string]cliusage.Reading{cfg.Accounts[0].ID: {At: time.Now(), Windows: []cliusage.Window{{Label: "5 小时", Used: 42.5}}}}
	s.mu.Unlock()
	tt.Frame()
	if err := tt.Click("账号与额度"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	for _, want := range []string{"42.5%", "重置时间未知", "重命名", "切换", "移除", "用本机登录更新", "填写新令牌", "添加 Claude 账号", "登录 Claude 账号", "导入本机登录", "刷新额度"} {
		if !tt.HasText(want) {
			t.Errorf("%q is not on the page: %v", want, tt.Texts())
		}
	}
	if err := tt.Click("移除"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if c, _ := s.App.CLI.Read(); len(c.Accounts) != 1 {
		t.Fatal("removed without asking")
	}
	if err := tt.Click("确认移除"); err != nil {
		t.Fatal(err)
	}
	until(t, tt, s, func() bool {
		c, _ := s.App.CLI.Read()
		return len(c.Accounts) == 0 && !s.cli.saving
	})
}
