package shell

import (
	"fmt"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/cliusage"
)

func quotaText(r cliusage.Reading) string {
	if r.Problem != "" {
		return r.Problem
	}
	if r.Balance != "" {
		return r.Balance
	}
	if len(r.Windows) == 0 {
		return "等待读取额度"
	}
	var lines []string
	for _, w := range r.Windows {
		reset := "重置时间未知"
		if !w.Reset.IsZero() {
			reset = w.Reset.Local().Format("01-02 15:04") + " 重置"
		}
		lines = append(lines, fmt.Sprintf("%s · 已用 %.1f%% · %s", w.Label, w.Used, reset))
	}
	return strings.Join(lines, "\n")
}

func (s *Shell) confirmCLI(c *ui.Context, key, label string, act func()) {
	u := &s.cli
	if u.confirm != key {
		if smallUsableButton(c, btnSecondary, label, !u.saving).Clicked() {
			u.confirm = key
		}
		return
	}
	if smallButton(c, btnGhost, "取消").Clicked() {
		u.confirm = ""
	}
	if smallUsableButton(c, btnDanger, "确认"+label, !u.saving).Clicked() {
		u.confirm = ""
		act()
	}
}

func (s *Shell) accountPage(c *ui.Context, pal *palette) {
	u := &s.cli
	ui.Text(c, "仅用于个人工作区的本机执行者。保存后每 5 分钟向对应服务查询额度。切换会备份当前选择，下次发送时生效，不改系统 CLI 登录。").FontSize(12).TextColor(pal.subtle)
	for _, provider := range []string{cliusage.Claude, cliusage.Codex} {
		active := u.cfg.Active[provider]
		settingsGroup(c, pal, provider, func() {
			prefRow(c, pal, "跟随本机", "", func() {
				if active == "" {
					tag(c, pal, "当前")
				} else {
					s.confirmCLI(c, "default-"+provider, "切回本机", func() {
						s.cliChange(func() error { return s.App.CLI.Switch(provider, active, "", false) })
					})
				}
			})
			for _, a := range u.cfg.Accounts {
				if a.Provider != provider {
					continue
				}
				ui.Column(c).Key(a.ID).Padding(12, 16).Gap(4).BorderWidth(0, 0, 1, 0).BorderColor(pal.hairline).Children(func() {
					ui.Row(c).AlignItems(ui.Center).Gap(8).Children(func() {
						ui.Text(c, a.Label).FontSize(13).FontWeight(600).SingleLine().MinWidth(0).Grow(1).Ellipsis("…")
						if active == a.ID {
							tag(c, pal, "当前")
						} else {
							s.confirmCLI(c, "switch-"+a.ID, "切换", func() { s.cliChange(func() error { return s.App.CLI.Switch(provider, active, a.ID, false) }) })
							s.confirmCLI(c, "remove-"+a.ID, "移除", func() { s.cliChange(func() error { return s.App.CLI.Remove(a) }) })
						}
					})
					r := u.readings[a.ID]
					ink := c.Theme().TextMuted
					if full, _ := r.Exhausted(time.Now()); full {
						ink = c.Theme().Danger
					}
					ui.Text(c, quotaText(r)).FontSize(12).TextColor(ink)
				})
			}
			if u.addProvider != provider {
				ui.Row(c).Padding(8, 16).Children(func() {
					if smallButton(c, btnGhost, "添加 "+provider+" 账号").Clicked() {
						u.addProvider, u.label, u.token, u.accountID = provider, "", "", ""
					}
				})
				return
			}
			s.accountForm(c, pal, provider, "OAuth 访问令牌，过期后需重新添加")
		})
	}
	settingsGroup(c, pal, "达到限额时", func() {
		for i, label := range []string{"自动换号", "重置后继续"} {
			prefRow(c, pal, label, "", func() {
				cfg := u.cfg
				on := &cfg.AutoSwitch
				hint := "切到同服务可用账号，中断任务续发一次"
				if i == 1 {
					on = &cfg.Resume
					hint = "窗口重置后，在本次运行中续发一次"
				}
				if toggle(c, on).Label(label).Disabled(u.saving).Changed() {
					s.saveCLI(cfg)
				}
				ui.Text(c, hint).FontSize(12).TextColor(pal.subtle).MinWidth(0).Padding(0, 8)
			})
		}
		for tk, retry := range u.recoveries {
			if retry.timer == nil {
				continue
			}
			prefRow(c, pal, "等待重置", "", func() {
				ui.Text(c, taskTitle(tk)).FontSize(12).MinWidth(0).Grow(1).SingleLine().Ellipsis("…")
				if smallButton(c, btnSecondary, "取消续跑").Clicked() {
					s.cancelQuotaRetry(tk)
				}
			})
		}
	})
	s.meterSettings(c, pal)
	if len(u.cfg.Accounts) > 0 {
		if smallUsableButton(c, btnSecondary, "刷新额度", !u.refreshing).Clicked() {
			u.nextQuery = time.Time{}
			s.checkQuota()
		}
	}
}

func (s *Shell) accountForm(c *ui.Context, pal *palette, provider, hint string) {
	u := &s.cli
	prefRow(c, pal, "名称", "", func() { textField(c, pal, &u.label, btnM, !u.saving).Grow(1).Label("账号名称") })
	if provider == "Gemini" {
		prefRow(c, pal, "项目 ID", "", func() { textField(c, pal, &u.accountID, btnM, !u.saving).Grow(1).Placeholder("Google Cloud 项目 ID") })
	}
	if provider == cliusage.Codex {
		prefRow(c, pal, "账号 ID", "", func() { textField(c, pal, &u.accountID, btnM, !u.saving).Grow(1).Placeholder("ChatGPT Account ID") })
	}
	prefRow(c, pal, "访问令牌", "", func() {
		textField(c, pal, &u.token, btnM, !u.saving).Password().Grow(1).Placeholder(hint)
	})
	ui.Row(c).Padding(8, 16).Gap(8).Children(func() {
		if smallUsableButton(c, btnPrimary, "保存到系统凭据库", !u.saving && u.label != "" && u.token != "").Clicked() {
			label, account, token := u.label, u.accountID, u.token
			u.token, u.addProvider = "", ""
			s.cliChange(func() error { return s.App.CLI.Add(provider, label, account, token) })
		}
		if smallButton(c, btnGhost, "取消").Clicked() {
			u.token, u.addProvider = "", ""
		}
	})
}

func (s *Shell) meterSettings(c *ui.Context, pal *palette) {
	u := &s.cli
	s.collapsibleGroup(c, pal, "cli-meters", "其他服务额度", "仅查询，不切换执行账号", false, func() {
		for _, a := range u.cfg.Accounts {
			if a.Provider == cliusage.Claude || a.Provider == cliusage.Codex {
				continue
			}
			ui.Row(c).Key(a.ID).Padding(12, 16).AlignItems(ui.Center).Gap(8).Children(func() {
				ui.Column(c).Grow(1).MinWidth(0).Gap(4).Children(func() {
					ui.Text(c, a.Provider+" · "+a.Label).FontSize(13).FontWeight(600)
					ui.Text(c, quotaText(u.readings[a.ID])).FontSize(12).TextColor(pal.subtle)
				})
				s.confirmCLI(c, "remove-"+a.ID, "移除", func() { s.cliChange(func() error { return s.App.CLI.Remove(a) }) })
			})
		}
		ui.Row(c).Padding(8, 16).Gap(8).Wrap().Children(func() {
			for _, provider := range cliusage.MeterProviders() {
				if smallButton(c, btnGhost, "添加 "+provider).Clicked() {
					u.addProvider, u.label, u.token, u.accountID = provider, "", "", ""
				}
			}
		})
		for _, provider := range cliusage.MeterProviders() {
			if provider == u.addProvider {
				ui.Text(c, provider+" · 仅向该服务查询额度或余额").FontSize(12).TextColor(pal.subtle).Padding(4, 16)
				s.accountForm(c, pal, provider, "服务访问令牌或 API 密钥")
			}
		}
	})
}
