package shell

import (
	"context"
	"fmt"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/cliusage"
)

type cliLoginUI struct {
	provider string
	cancel   context.CancelFunc
	url      string
	target   string // the account signed in again, "" for a new one
}

var loginCLIAccount = (*app.App).LoginCLIAccount

// startCLILogin signs in through the browser and saves a new account, or
// gives target new tokens.
func (s *Shell) startCLILogin(provider string, target *cliusage.Account) {
	u := &s.cli
	if s.isRemote() || u.login != nil || u.saving || s.App == nil || s.App.CLI == nil {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	run := &cliLoginUI{provider: provider, cancel: cancel}
	if target != nil {
		run.target = target.Label
	}
	u.login = run
	go func() {
		defer cancel()
		auth, err := loginCLIAccount(s.App, ctx, provider, func(raw string) {
			s.post(func() {
				if u.login == run && !s.isRemote() && !s.quitting.Load() {
					run.url = raw
					openURL(raw)
				}
			})
		})
		done := fmt.Sprintf(tx("已保存 %s 账号。"), provider)
		if err == nil && target != nil {
			done = fmt.Sprintf(tx("已更新「%s」的登录。"), target.Label)
			if !s.App.CLI.Verifiable(*target, auth.AccountID, auth.AccessToken) {
				done += fmt.Sprintf(tx("%s 没有返回账号信息，无法核对是不是同一个账号。"), provider)
			}
		}
		s.post(func() {
			if u.login != run {
				return
			}
			u.login = nil
			if s.quitting.Load() || s.isRemote() {
				return
			}
			if err != nil {
				s.notice = fmt.Sprintf(tx("%s 登录失败："), provider) + describe(err)
				return
			}
			s.cliChangeWith(done, func() error {
				if target != nil {
					return s.App.CLI.UpdateAuth(*target, auth.AccountID, auth.AccessToken, auth.RefreshToken, auth.ExpiresAt)
				}
				return s.App.CLI.AddAuthUnique(provider, auth.Label, auth.AccountID, auth.AccessToken, auth.RefreshToken, auth.ExpiresAt)
			})
		})
	}()
}

func (s *Shell) cancelCLILogin() {
	if run := s.cli.login; run != nil {
		run.cancel()
		s.cli.login = nil
	}
}
