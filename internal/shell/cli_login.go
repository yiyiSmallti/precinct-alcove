package shell

import (
	"context"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
)

type cliLoginUI struct {
	provider string
	cancel   context.CancelFunc
	url      string
}

var loginCLIAccount = (*app.App).LoginCLIAccount

func (s *Shell) startCLILogin(provider string) {
	u := &s.cli
	if s.isRemote() || u.login != nil || u.saving || s.App == nil || s.App.CLI == nil {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	run := &cliLoginUI{provider: provider, cancel: cancel}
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
		s.post(func() {
			if u.login != run {
				return
			}
			u.login = nil
			if s.quitting.Load() || s.isRemote() {
				return
			}
			if err != nil {
				s.notice = provider + " 登录失败：" + describe(err)
				return
			}
			s.cliChangeWith("已保存 "+provider+" 账号。", func() error {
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
