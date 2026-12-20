package shell

import (
	"context"
	"strings"

	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
)

type chatGPTLoginUI struct {
	cancel context.CancelFunc
	url    string
}

func (s *Shell) chatGPTForm(c *ui.Context, pal *palette) {
	f := &s.form
	ui.Row(c).Padding(12, 16).Gap(8).AlignItems(ui.Center).Children(func() {
		msg, ink := tx("用 ChatGPT 账号连接内置 Index，无需 API 密钥。名称可留空。"), pal.subtle
		switch {
		case s.isRemote():
			msg = tx("请在运行 Alcove 的电脑上登录 ChatGPT。")
		case f.err != "":
			msg, ink = f.err, c.Theme().Danger
		case f.saving:
			msg = tx("正在保存 ChatGPT 连接…")
		case f.chatGPT != nil:
			msg = tx("请在浏览器中完成授权，返回后会自动连接。")
		}
		ui.Text(c, msg).FontSize(12.5).TextColor(ink).Grow(1).MinWidth(0).Selectable()
		if f.saving || f.chatGPT != nil {
			ui.Spinner(c)
		}
		if usableButton(c, btnSecondary, tx("取消"), !f.saving).Clicked() {
			s.dropForm()
			return
		}
		if s.isRemote() || f.saving {
			return
		}
		if run := f.chatGPT; run != nil {
			if run.url != "" && button(c, btnSecondary, tx("重新打开浏览器")).Clicked() {
				openURL(run.url)
			}
		} else if button(c, btnPrimary, tx("使用 ChatGPT 登录")).Clicked() {
			s.startChatGPT()
		}
	})
}

var loginChatGPT = (*app.App).LoginChatGPT

func (s *Shell) startChatGPT() {
	if s.isRemote() || s.form.chatGPT != nil || s.form.saving {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	run := &chatGPTLoginUI{cancel: cancel}
	s.form.chatGPT = run
	s.form.err = ""
	go func() {
		defer cancel()
		auth, err := loginChatGPT(s.App, ctx, func(raw string) {
			s.post(func() {
				if s.form.chatGPT == run && !s.isRemote() {
					run.url = raw
					openURL(raw)
				}
			})
		})
		s.post(func() {
			if s.form.chatGPT != run {
				return
			}
			s.form.chatGPT = nil
			if s.isRemote() {
				s.dropForm()
				return
			}
			if err != nil {
				s.form.err = describe(err)
				return
			}
			if strings.TrimSpace(s.form.label) == "" {
				s.form.label = "ChatGPT 个人"
			}
			s.form.saving = true
			s.saveCredential(&auth)
		})
	}()
}
