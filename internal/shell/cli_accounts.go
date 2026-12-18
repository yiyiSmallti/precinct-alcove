package shell

import (
	"fmt"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/cliusage"
)

func (s *Shell) quotaText(r cliusage.Reading) string {
	left := s.deviceSettings().Interface.UsageLeft
	if r.Problem != "" {
		if rest, ok := strings.CutPrefix(r.Problem, "无法读取额度（HTTP "); ok {
			return tx("无法读取额度（HTTP ") + rest
		}
		return tx(r.Problem)
	}
	if r.Balance != "" {
		if rest, ok := strings.CutPrefix(r.Balance, "余额 "); ok {
			return tx("余额 ") + rest
		}
		return tx(r.Balance)
	}
	if len(r.Windows) == 0 {
		return tx("等待读取额度")
	}
	var lines []string
	for _, w := range r.Windows {
		reset := tx("重置时间未知")
		if !w.Reset.IsZero() {
			reset = fmt.Sprintf(tx("%s 重置"), w.Reset.Local().Format("01-02 15:04"))
		}
		if left {
			lines = append(lines, fmt.Sprintf(tx("%s · 剩余 %.1f%% · %s"), quotaLabel(w.Label), max(0, 100-w.Used), reset))
			continue
		}
		lines = append(lines, fmt.Sprintf(tx("%s · 已用 %.1f%% · %s"), quotaLabel(w.Label), w.Used, reset))
	}
	return strings.Join(lines, "\n")
}

func quotaLabel(label string) string {
	if t := tx(label); t != label {
		return t
	}
	for _, unit := range []string{" 天", " 小时", " 分钟"} {
		if strings.HasSuffix(label, unit) {
			return strings.TrimSuffix(label, unit) + tx(unit)
		}
	}
	return label
}

func (s *Shell) confirmCLI(c *ui.Context, key, label string, act func()) {
	u := &s.cli
	if u.confirm != key {
		if smallUsableButton(c, btnSecondary, label, !u.saving).Clicked() {
			u.confirm = key
		}
		return
	}
	if smallButton(c, btnGhost, tx("取消")).Clicked() {
		u.confirm = ""
	}
	if smallUsableButton(c, btnDanger, tx("确认")+label, !u.saving).Clicked() {
		u.confirm = ""
		act()
	}
}

func (s *Shell) accountPage(c *ui.Context, pal *palette) {
	u := &s.cli
	ui.Text(c, tx("仅用于个人工作区的本机执行者，终端始终使用系统 CLI 登录。浏览器登录的账号保存在系统凭据库并自动续期；导入本机登录或手工添加只保存当前访问令牌，不会自动续期。每 5 分钟查询额度，跟随本机时读取本机 CLI 已登录账号的额度。")).FontSize(12).TextColor(pal.subtle)
	for _, provider := range []string{cliusage.Claude, cliusage.Codex} {
		active := u.cfg.Active[provider]
		settingsGroup(c, pal, provider, func() {
			ui.Column(c).Key("follow-"+provider).Padding(12, 16).Gap(4).BorderWidth(0, 0, 1, 0).BorderColor(pal.hairline).Children(func() {
				ui.Row(c).AlignItems(ui.Center).Gap(8).Children(func() {
					ui.Text(c, tx("跟随本机")).FontSize(13).FontWeight(600).SingleLine().MinWidth(0).Grow(1).Ellipsis("…")
					if active == "" {
						tag(c, pal, tx("当前"))
					} else {
						s.confirmCLI(c, "default-"+provider, tx("切回本机"), func() {
							s.cliChange(func() error { return s.App.CLI.Switch(provider, active, "", false) })
						})
					}
				})
				if r, ok := u.readings[cliusage.SystemAccount(provider).ID]; ok {
					ink := c.Theme().TextMuted
					if full, _ := r.Exhausted(time.Now()); full {
						ink = c.Theme().Danger
					}
					ui.Text(c, s.quotaText(r)).FontSize(12).TextColor(ink)
				}
			})
			for _, a := range u.cfg.Accounts {
				if a.Provider != provider {
					continue
				}
				ui.Column(c).Key(a.ID).Padding(12, 16).Gap(4).BorderWidth(0, 0, 1, 0).BorderColor(pal.hairline).Children(func() {
					ui.Row(c).AlignItems(ui.Center).Gap(8).Children(func() {
						ui.Text(c, a.Label).FontSize(13).FontWeight(600).SingleLine().MinWidth(0).Grow(1).Ellipsis("…")
						if smallUsableButton(c, btnGhost, tx("重命名"), !u.saving).Clicked() {
							u.renaming, u.renameText = a.ID, a.Label
						}
						if active == a.ID {
							tag(c, pal, tx("当前"))
						} else {
							s.confirmCLI(c, "switch-"+a.ID, tx("切换"), func() { s.cliChange(func() error { return s.App.CLI.Switch(provider, active, a.ID, false) }) })
							s.confirmCLI(c, "remove-"+a.ID, tx("移除"), func() { s.cliChange(func() error { return s.App.CLI.Remove(a) }) })
						}
					})
					if u.renaming == a.ID {
						prefRow(c, pal, tx("名称"), "", func() {
							textField(c, pal, &u.renameText, btnM, !u.saving).Grow(1).Label(tx("账号名称"))
						})
						ui.Row(c).Padding(8, 16).Gap(8).Children(func() {
							label := strings.TrimSpace(u.renameText)
							if smallUsableButton(c, btnPrimary, tx("保存名称"), !u.saving && label != "" && label != a.Label).Clicked() {
								u.renaming, u.renameText = "", ""
								s.cliChange(func() error { return s.App.CLI.Rename(a, label) })
							}
							if smallButton(c, btnGhost, tx("取消")).Clicked() {
								u.renaming, u.renameText = "", ""
							}
						})
					}
					r := u.readings[a.ID]
					ink := c.Theme().TextMuted
					if full, _ := r.Exhausted(time.Now()); full {
						ink = c.Theme().Danger
					}
					ui.Text(c, s.quotaText(r)).FontSize(12).TextColor(ink)
					s.accountRenewal(c, pal, a, r.Problem != "" && !r.Offline)
				})
			}
			if provider == cliusage.Codex {
				ui.Text(c, tx("切换账号后，原有任务保留上下文并改用新账号。在 config.toml 自定义模型服务下建立的任务例外，会继续使用原服务。")).FontSize(12).TextColor(pal.subtle).Padding(8, 16, 0)
			}
			if run := u.login; run != nil && run.provider == provider {
				ui.Row(c).Padding(8, 16).Gap(8).Wrap().AlignItems(ui.Center).Children(func() {
					wait := tx("等待浏览器授权，完成后会保存到系统凭据库。")
					if run.target != "" {
						wait = fmt.Sprintf(tx("等待浏览器授权。请确认浏览器里登录的是「%s」这个账号。"), run.target)
					}
					ui.Text(c, wait).FontSize(12).TextColor(pal.subtle).MinWidth(0).Grow(1)
					if run.url != "" && smallButton(c, btnGhost, tx("重新打开浏览器")).Clicked() {
						openURL(run.url)
					}
					if smallButton(c, btnGhost, tx("取消登录")).Clicked() {
						s.cancelCLILogin()
					}
				})
				return
			}
			if u.addProvider != provider {
				ui.Row(c).Padding(8, 16).Gap(8).Wrap().Children(func() {
					if smallButton(c, btnGhost, fmt.Sprintf(tx("添加 %s 账号"), provider)).Clicked() {
						u.addProvider, u.label, u.token, u.accountID, u.updating = provider, "", "", "", ""
					}
					if smallUsableButton(c, btnGhost, fmt.Sprintf(tx("登录 %s 账号"), provider), !u.saving && u.login == nil && !s.isRemote()).Clicked() {
						s.startCLILogin(provider, nil)
					}
					if smallUsableButton(c, btnGhost, tx("导入本机登录"), !u.saving).Clicked() {
						s.cliChangeWith(tx("已导入本机登录的当前访问令牌，不会自动续期；已保存过的账号会直接更新。"), func() error { return s.App.CLI.ImportLocal(provider, "") })
					}
				})
				ui.Text(c, tx("导入本机登录只复制当前访问令牌，不改动本机 CLI 的登录，也不会占用其刷新令牌；过期后请重新导入，或使用浏览器登录账号自动续期。")).FontSize(12).TextColor(pal.subtle).Padding(0, 16, 8)
				return
			}
			s.accountForm(c, pal, provider, tx("OAuth 访问令牌；可先在 CLI 登录后导入"))
		})
	}
	settingsGroup(c, pal, tx("达到限额时"), func() {
		prefRow(c, pal, tx("自动换号"), "", func() {
			cfg := u.cfg
			if toggle(c, &cfg.AutoSwitch).Label(tx("自动换号")).Disabled(u.saving).Changed() {
				s.saveCLI(cfg)
			}
			ui.Text(c, tx("切到同服务可用账号，中断任务续发一次。等重置后继续在「执行者 › 回合恢复」里设置。")).FontSize(12).TextColor(pal.subtle).MinWidth(0).Padding(0, 8)
		})
		for tk, retry := range u.recoveries {
			label := tx("等待额度查询")
			if retry.timer != nil {
				label = tx("等待重置")
			}
			prefRow(c, pal, label, "", func() {
				ui.Text(c, taskTitle(tk)).FontSize(12).MinWidth(0).Grow(1).SingleLine().Ellipsis("…")
				if smallButton(c, btnSecondary, tx("取消续跑")).Clicked() {
					s.cancelQuotaRetry(tk)
				}
			})
		}
	})
	s.meterSettings(c, pal)
	ui.Row(c).Children(func() {
		if smallUsableButton(c, btnSecondary, tx("刷新额度"), !u.refreshing).Clicked() {
			u.nextQuery = time.Time{}
			s.checkQuota()
		}
	})
}

// accountRenewal gives an account whose login ran out new tokens in place,
// without removing the record or changing which account is current.
func (s *Shell) accountRenewal(c *ui.Context, pal *palette, a cliusage.Account, problem bool) {
	u := &s.cli
	if a.RefreshParts > 0 {
		if problem && smallUsableButton(c, btnGhost, tx("重新登录"), !u.saving && u.login == nil && !s.isRemote()).Clicked() {
			s.startCLILogin(a.Provider, &a)
		}
		return
	}
	ui.Text(c, tx("仅保存访问令牌，不会自动续期；过期后可在此更新。")).FontSize(12).TextColor(pal.subtle)
	if u.updating != a.ID {
		ui.Row(c).Gap(8).Wrap().Children(func() {
			s.confirmCLI(c, "update-"+a.ID, tx("用本机登录更新"), func() {
				s.cliChangeWith(fmt.Sprintf(tx("已更新 %s 的访问令牌。"), a.Label), func() error { return s.App.CLI.UpdateLocal(a) })
			})
			if smallUsableButton(c, btnGhost, tx("填写新令牌"), !u.saving).Clicked() {
				u.updating, u.addProvider, u.token = a.ID, "", ""
			}
		})
		return
	}
	prefRow(c, pal, tx("访问令牌"), "", func() {
		textField(c, pal, &u.token, btnM, !u.saving).Password().Grow(1).Label(tx("新访问令牌"))
	})
	ui.Row(c).Padding(8, 16).Gap(8).Children(func() {
		if smallUsableButton(c, btnPrimary, tx("更新令牌"), !u.saving && strings.TrimSpace(u.token) != "").Clicked() {
			token := u.token
			u.token, u.updating = "", ""
			s.cliChangeWith(fmt.Sprintf(tx("已更新 %s 的访问令牌。"), a.Label), func() error { return s.App.CLI.UpdateAuth(a, "", token, "", 0) })
		}
		if smallButton(c, btnGhost, tx("取消")).Clicked() {
			u.token, u.updating = "", ""
		}
	})
}

func (s *Shell) accountForm(c *ui.Context, pal *palette, provider, hint string) {
	u := &s.cli
	prefRow(c, pal, tx("名称"), "", func() { textField(c, pal, &u.label, btnM, !u.saving).Grow(1).Label(tx("账号名称")) })
	if provider == "Gemini" {
		prefRow(c, pal, tx("项目 ID"), "", func() {
			textField(c, pal, &u.accountID, btnM, !u.saving).Grow(1).Placeholder(tx("Google Cloud 项目 ID"))
		})
	}
	if provider == cliusage.Codex {
		prefRow(c, pal, tx("账号 ID"), tx("可留空，自动从令牌读取"), func() {
			textField(c, pal, &u.accountID, btnM, !u.saving).Grow(1).Placeholder(tx("留空自动读取 ChatGPT Account ID"))
		})
	}
	prefRow(c, pal, tx("访问令牌"), "", func() {
		textField(c, pal, &u.token, btnM, !u.saving).Password().Grow(1).Placeholder(hint)
	})
	ui.Row(c).Padding(8, 16).Gap(8).Children(func() {
		if smallUsableButton(c, btnPrimary, tx("保存到系统凭据库"), !u.saving && u.label != "" && u.token != "").Clicked() {
			label, account, token := u.label, u.accountID, u.token
			u.token, u.addProvider = "", ""
			s.cliChange(func() error { return s.App.CLI.Add(provider, label, account, token) })
		}
		if smallButton(c, btnGhost, tx("取消")).Clicked() {
			u.token, u.addProvider = "", ""
		}
	})
}

func (s *Shell) meterSettings(c *ui.Context, pal *palette) {
	u := &s.cli
	s.collapsibleGroup(c, pal, "cli-meters", tx("其他服务额度"), tx("仅查询，不切换执行账号"), false, func() {
		for _, a := range u.cfg.Accounts {
			if a.Provider == cliusage.Claude || a.Provider == cliusage.Codex {
				continue
			}
			ui.Row(c).Key(a.ID).Padding(12, 16).AlignItems(ui.Center).Gap(8).Children(func() {
				ui.Column(c).Grow(1).MinWidth(0).Gap(4).Children(func() {
					ui.Text(c, a.Provider+" · "+a.Label).FontSize(13).FontWeight(600)
					ui.Text(c, s.quotaText(u.readings[a.ID])).FontSize(12).TextColor(pal.subtle)
				})
				s.confirmCLI(c, "remove-"+a.ID, tx("移除"), func() { s.cliChange(func() error { return s.App.CLI.Remove(a) }) })
			})
		}
		ui.Row(c).Padding(8, 16).Gap(8).Wrap().Children(func() {
			for _, provider := range cliusage.MeterProviders() {
				if smallButton(c, btnGhost, fmt.Sprintf(tx("添加 %s"), provider)).Clicked() {
					u.addProvider, u.label, u.token, u.accountID, u.updating = provider, "", "", "", ""
				}
			}
		})
		for _, provider := range cliusage.MeterProviders() {
			if provider == u.addProvider {
				ui.Text(c, fmt.Sprintf(tx("%s · 仅向该服务查询额度或余额"), provider)).FontSize(12).TextColor(pal.subtle).Padding(4, 16)
				s.accountForm(c, pal, provider, tx("服务访问令牌或 API 密钥"))
			}
		}
	})
}
