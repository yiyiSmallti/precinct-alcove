package shell

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/cliusage"
)

// Claude's login says nothing of whose it is: the page names the account to
// sign in to before, and says afterwards that nobody could check.
func TestClaudeReloginSaysItCannotCheck(t *testing.T) {
	s, tt := quotaTestShell(t)
	s.App.CLI.Transport = cliOfflineTransport(func(*http.Request) (*http.Response, error) { return nil, errors.New("offline") })
	if err := s.App.CLI.AddAuth(cliusage.Claude, "工作", "", "old-token", "dead", time.Now().Add(time.Hour).UnixMilli()); err != nil {
		t.Fatal(err)
	}
	cfg, _ := s.App.CLI.Read()
	a := cfg.Accounts[0]
	oldLogin, oldOpen := loginCLIAccount, openURL
	t.Cleanup(func() { loginCLIAccount, openURL = oldLogin, oldOpen })
	openURL = func(string) {}
	authorized := make(chan struct{})
	loginCLIAccount = func(*app.App, context.Context, string, func(string)) (cliusage.LocalAuth, error) {
		<-authorized
		return cliusage.LocalAuth{Provider: cliusage.Claude, AccessToken: "new-token", RefreshToken: "new", ExpiresAt: time.Now().Add(time.Hour).UnixMilli()}, nil
	}
	s.mu.Lock()
	s.cli.cfg = cfg
	s.cli.nextQuery = time.Now().Add(time.Hour)
	// Offline is no reason to sign in again.
	s.cli.readings = map[string]cliusage.Reading{a.ID: {Problem: "额度查询失败，请检查网络", Offline: true}}
	s.mu.Unlock()
	tt.Frame()
	if err := tt.Click("账号与额度"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if slices.Contains(tt.Texts(), "重新登录") {
		t.Fatal("offline offers a new login")
	}
	s.mu.Lock()
	s.cli.readings = map[string]cliusage.Reading{a.ID: {Problem: "登录已过期，请重新登录该账号"}}
	s.mu.Unlock()
	tt.Frame()
	if err := tt.Click("重新登录"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !strings.Contains(strings.Join(tt.Texts(), "\n"), "请确认浏览器里登录的是「工作」这个账号") {
		t.Fatal("the account to sign in to is not named", tt.Texts())
	}
	close(authorized)
	until(t, tt, s, func() bool { return strings.Contains(s.notice, "无法核对是不是同一个账号") })
}

func TestEncryptedHistoryOfAnotherAccount(t *testing.T) {
	f := failureOf(`{"error":{"code":"invalid_encrypted_content","message":"The encrypted content could not be verified. (401)"}}`)
	if f.Reason != "这个任务的历史来自另一个账号" || !strings.Contains(f.Note, "换回原来的账号可以继续") || f.Action != actAccount {
		t.Fatalf("%+v", f)
	}
	if cliusage.LimitError("invalid_encrypted_content") {
		t.Fatal("taken as a usage limit, which would try again by itself")
	}
}
