package shell

import (
	"fmt"
	"slices"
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

// confirmCLI is a row's button that asks once more before it acts; tip says
// what it will do. With tintDanger it is one that removes or ends something.
func (s *Shell) confirmCLI(c *ui.Context, tint btnTint, key, label, tip string, act func()) {
	u := &s.cli
	first, second := btnSecondary, btnSecondary
	if tint == tintDanger {
		first, second = btnGhost, btnDanger
	}
	if u.confirm != key {
		if pushButton(c, first, btnS, label, !u.saving, tint).Tooltip(tip).Clicked() {
			u.confirm = key
		}
		return
	}
	if smallButton(c, btnGhost, tx("取消")).Clicked() {
		u.confirm = ""
	}
	if smallUsableButton(c, second, tx("确认")+label, !u.saving).Tooltip(tip).Clicked() {
		u.confirm = ""
		act()
	}
}

func (s *Shell) confirmRemoval(c *ui.Context, a cliusage.Account) {
	s.confirmCLI(c, tintDanger, "remove-"+a.ID, tx("移除"), "", func() { s.cliChange(func() error { return s.App.CLI.Remove(a) }) })
}

// The columns of an account's row. The quota's and the buttons' widths are
// fixed and the name takes the rest, so that the bars of every account stand
// under each other; a row narrower than accountMin stacks them instead.
const (
	accountMin      float32 = 620
	accountRoomy    float32 = 720 // from here on the quota has its full width
	accountQuotaW   float32 = 348
	accountQuotaMin float32 = 308
	accountActionsW float32 = 188

	quotaLabelW float32 = 60
	quotaUsedW  float32 = 76
	quotaResetW float32 = 108

	// quotaLow is the share used from which a window is nearly out.
	quotaLow = 80
)

// accountRow is one account: its name and state, its quota, and everything
// that can be done with it. below is what an action opened, under the row.
func (s *Shell) accountRow(c *ui.Context, pal *palette, id, name string, state func(), quota func(), actions func(), below func()) {
	row := ui.Column(c).Key(id).Padding(12, 0).Gap(8).BorderWidth(0, 0, 1, 0).BorderColor(pal.hairline)
	w := row.LayoutBounds().W
	narrow := w > 0 && w < accountMin
	quotaW := accountQuotaW
	if w > 0 && w < accountRoomy {
		quotaW = accountQuotaMin
	}
	who := func() {
		ui.Column(c).Grow(1).Basis(0).MinWidth(0).Gap(4).Children(func() {
			ui.Text(c, name).FontSize(13).FontWeight(600).SingleLine().Ellipsis("…").Tooltip(name)
			ui.Row(c).Gap(8).Wrap().AlignItems(ui.Center).Children(state)
		})
	}
	buttons := func() {
		ui.Row(c).Width(accountActionsW).Shrink(0).Gap(4).Wrap().Justify(ui.End).AlignItems(ui.Center).Children(actions)
	}
	row.Children(func() {
		ui.Row(c).Gap(16).AlignItems(ui.Center).Children(func() {
			who()
			if !narrow {
				ui.Column(c).Width(quotaW).Shrink(0).Gap(4).Children(quota)
			}
			buttons()
		})
		if narrow {
			ui.Column(c).Gap(4).Children(quota)
		}
		if below != nil {
			below()
		}
	})
}

// quotaBars is an account's quota, a line for each window: its name, a thin
// bar, the share and when it starts over. What has no share is said in words.
func (s *Shell) quotaBars(c *ui.Context, pal *palette, r cliusage.Reading) {
	t := c.Theme()
	if r.Problem != "" || r.Balance != "" || len(r.Windows) == 0 {
		ui.Text(c, s.quotaText(r)).FontSize(12).FontFeatures("tnum").TextColor(t.TextMuted)
		return
	}
	left := s.deviceSettings().Interface.UsageLeft
	for i, w := range r.Windows {
		share, text := w.Used, tx("已用 %.1f%%")
		if left {
			share, text = max(0, 100-w.Used), tx("剩余 %.1f%%")
		}
		ink, fill := t.Text, t.Accent
		if w.Used >= quotaLow {
			fill = pal.waiting
		}
		if full, _ := (cliusage.Reading{Windows: []cliusage.Window{w}}).Exhausted(time.Now()); full {
			ink = dangerInk(t)
		}
		reset := tx("重置时间未知")
		if !w.Reset.IsZero() {
			reset = fmt.Sprintf(tx("%s 重置"), w.Reset.Local().Format("01-02 15:04"))
		}
		ui.Row(c).Key(i).Height(20).Gap(8).AlignItems(ui.Center).Children(func() {
			label := quotaLabel(w.Label)
			ui.Text(c, label).FontSize(12).TextColor(t.TextMuted).Width(quotaLabelW).Shrink(0).SingleLine().Ellipsis("…").Tooltip(label)
			shareBar(c, pal, float32(share/100), fill).Grow(1).MinWidth(0)
			ui.Text(c, fmt.Sprintf(text, share)).FontSize(12).FontWeight(500).FontFeatures("tnum").TextColor(ink).Width(quotaUsedW).Shrink(0).TextAlign(ui.End).SingleLine()
			ui.Text(c, reset).FontSize(12).FontFeatures("tnum").TextColor(pal.subtle).Width(quotaResetW).Shrink(0).TextAlign(ui.End).SingleLine().Ellipsis("…").Tooltip(reset)
		})
	}
}

// shareBar is a thin bar filled to frac of its width.
func shareBar(c *ui.Context, pal *palette, frac float32, fill ui.Color) ui.Element {
	return ui.Box(c).Height(5).Draw(func(p *ui.Painter, r ui.Rect) {
		p.Fill(r, pal.hairline, 2.5)
		if frac > 0 {
			p.Fill(ui.Rect{X: r.X, Y: r.Y, W: max(r.H, r.W*min(1, frac)), H: r.H}, fill, 2.5)
		}
	})
}

func (s *Shell) accountPage(c *ui.Context, pal *palette) {
	for _, provider := range []string{cliusage.Claude, cliusage.Codex} {
		settingsGroup(c, pal, provider, func() { s.providerAccounts(c, pal, provider) })
	}
	u := &s.cli
	settingsGroup(c, pal, tx("达到限额时"), func() {
		prefRow(c, pal, tx("自动换号"), "", func() {
			cfg := u.cfg
			if toggle(c, &cfg.AutoSwitch).Label(tx("自动换号")).Disabled(u.saving).
				Tooltip(tx("切到同服务可用账号，中断任务续发一次。等重置后继续在「执行者 › 回合恢复」里设置。")).Changed() {
				s.saveCLI(cfg)
			}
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
}

// providerAccounts is the machine's own login and the saved accounts of one
// service, with the ways to add another at the foot.
func (s *Shell) providerAccounts(c *ui.Context, pal *palette, provider string) {
	u := &s.cli
	active := u.cfg.Active[provider]
	current := func() { tag(c, pal, tx("当前")) }
	switchTip := ""
	if provider == cliusage.Codex {
		switchTip = tx("切换账号后，原有任务保留上下文并改用新账号。在 config.toml 自定义模型服务下建立的任务例外，会继续使用原服务。")
	}
	s.accountRow(c, pal, "follow-"+provider, tx("跟随本机"), func() {
		if active == "" {
			current()
		}
	}, func() {
		if r, ok := u.readings[cliusage.SystemAccount(provider).ID]; ok {
			s.quotaBars(c, pal, r)
		}
	}, func() {
		if active != "" {
			s.confirmCLI(c, tintNone, "default-"+provider, tx("切回本机"), switchTip, func() {
				s.cliChange(func() error { return s.App.CLI.Switch(provider, active, "", false) })
			})
		}
	}, nil)
	for _, a := range u.cfg.Accounts {
		if a.Provider != provider {
			continue
		}
		r := u.readings[a.ID]
		s.accountRow(c, pal, a.ID, a.Label, func() {
			if active == a.ID {
				current()
			}
			if a.RefreshParts == 0 {
				ui.Text(c, tx("不会自动续期")).FontSize(12).TextColor(pal.subtle).SingleLine()
			}
		}, func() { s.quotaBars(c, pal, r) }, func() {
			if smallUsableButton(c, btnGhost, tx("重命名"), !u.saving).Clicked() {
				u.renaming, u.renameText = a.ID, a.Label
			}
			if active != a.ID {
				s.confirmCLI(c, tintNone, "switch-"+a.ID, tx("切换"), switchTip, func() {
					s.cliChange(func() error { return s.App.CLI.Switch(provider, active, a.ID, false) })
				})
				s.confirmRemoval(c, a)
			}
			s.accountRenewal(c, a, r.Problem != "" && !r.Offline)
		}, func() {
			s.accountRename(c, pal, a)
			s.accountToken(c, pal, a)
		})
	}
	if run := u.login; run != nil && run.provider == provider {
		ui.Row(c).Padding(12, 0).Gap(8).Wrap().AlignItems(ui.Center).Children(func() {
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
	if u.addProvider == provider {
		s.accountForm(c, pal, provider, tx("OAuth 访问令牌；可先在 CLI 登录后导入"))
		return
	}
	addTip := tx("仅用于个人工作区的本机执行者，终端始终使用系统 CLI 登录。浏览器登录的账号保存在系统凭据库并自动续期；导入本机登录或手工添加只保存当前访问令牌，不会自动续期。每 5 分钟查询额度，跟随本机时读取本机 CLI 已登录账号的额度。")
	ui.Row(c).Padding(12, 0).Gap(8).Wrap().Children(func() {
		if smallButton(c, btnSecondary, fmt.Sprintf(tx("添加 %s 账号"), provider)).Tooltip(addTip).Clicked() {
			u.addProvider, u.label, u.token, u.accountID, u.updating = provider, "", "", "", ""
		}
		if smallUsableButton(c, btnSecondary, fmt.Sprintf(tx("登录 %s 账号"), provider), !u.saving && u.login == nil && !s.isRemote()).Tooltip(addTip).Clicked() {
			s.startCLILogin(provider, nil)
		}
		if smallUsableButton(c, btnSecondary, tx("导入本机登录"), !u.saving).
			Tooltip(tx("导入本机登录只复制当前访问令牌，不改动本机 CLI 的登录，也不会占用其刷新令牌；过期后请重新导入，或使用浏览器登录账号自动续期。")).Clicked() {
			s.cliChangeWith(tx("已导入本机登录的当前访问令牌，不会自动续期；已保存过的账号会直接更新。"), func() error { return s.App.CLI.ImportLocal(provider, "") })
		}
	})
}

// accountRenewal gives an account whose login ran out new tokens in place,
// without removing the record or changing which account is current.
func (s *Shell) accountRenewal(c *ui.Context, a cliusage.Account, problem bool) {
	u := &s.cli
	if a.RefreshParts > 0 {
		if problem && smallUsableButton(c, btnSecondary, tx("重新登录"), !u.saving && u.login == nil && !s.isRemote()).Clicked() {
			s.startCLILogin(a.Provider, &a)
		}
		return
	}
	if u.updating == a.ID {
		return
	}
	s.confirmCLI(c, tintNone, "update-"+a.ID, tx("用本机登录更新"), "", func() {
		s.cliChangeWith(fmt.Sprintf(tx("已更新 %s 的访问令牌。"), a.Label), func() error { return s.App.CLI.UpdateLocal(a) })
	})
	if smallUsableButton(c, btnGhost, tx("填写新令牌"), !u.saving).Clicked() {
		u.updating, u.addProvider, u.token = a.ID, "", ""
	}
}

// accountRename is the field a row's 重命名 opens.
func (s *Shell) accountRename(c *ui.Context, pal *palette, a cliusage.Account) {
	u := &s.cli
	if u.renaming != a.ID {
		return
	}
	prefRow(c, pal, tx("名称"), "", func() {
		textField(c, pal, &u.renameText, btnM, !u.saving).Width(prefFieldW).Shrink(1).MinWidth(0).Label(tx("账号名称"))
	})
	ui.Row(c).Padding(4, 0).Gap(8).Children(func() {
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

// accountToken is the field a row's 填写新令牌 opens.
func (s *Shell) accountToken(c *ui.Context, pal *palette, a cliusage.Account) {
	u := &s.cli
	if u.updating != a.ID {
		return
	}
	prefRow(c, pal, tx("访问令牌"), "", func() {
		textField(c, pal, &u.token, btnM, !u.saving).Password().Width(prefFieldW).Shrink(1).MinWidth(0).Label(tx("新访问令牌"))
	})
	ui.Row(c).Padding(4, 0).Gap(8).Children(func() {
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
	prefRow(c, pal, tx("名称"), "", func() {
		textField(c, pal, &u.label, btnM, !u.saving).Width(prefFieldW).Shrink(1).MinWidth(0).Label(tx("账号名称"))
	})
	if provider == "Gemini" {
		prefRow(c, pal, tx("项目 ID"), "", func() {
			textField(c, pal, &u.accountID, btnM, !u.saving).Width(prefFieldW).Shrink(1).MinWidth(0).Placeholder(tx("Google Cloud 项目 ID"))
		})
	}
	if provider == cliusage.Codex {
		prefRow(c, pal, tx("账号 ID"), "", func() {
			textField(c, pal, &u.accountID, btnM, !u.saving).Width(prefFieldW).Shrink(1).MinWidth(0).Placeholder(tx("留空自动读取 ChatGPT Account ID"))
		})
	}
	prefRow(c, pal, tx("访问令牌"), "", func() {
		textField(c, pal, &u.token, btnM, !u.saving).Password().Width(prefFieldW).Shrink(1).MinWidth(0).Placeholder(hint)
	})
	ui.Row(c).Padding(12, 0).Gap(8).Children(func() {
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

// meterSettings is the services only asked for their quota. It stands open
// once there is an account in it, whose buttons are then in sight.
func (s *Shell) meterSettings(c *ui.Context, pal *palette) {
	u := &s.cli
	meters := slices.DeleteFunc(slices.Clone(u.cfg.Accounts), func(a cliusage.Account) bool {
		return a.Provider == cliusage.Claude || a.Provider == cliusage.Codex
	})
	s.collapsibleGroup(c, pal, "cli-meters", tx("其他服务额度"), "", len(meters) > 0, func() {
		for _, a := range meters {
			s.accountRow(c, pal, a.ID, a.Label, func() {
				ui.Text(c, a.Provider).FontSize(12).TextColor(pal.subtle).SingleLine()
			}, func() { s.quotaBars(c, pal, u.readings[a.ID]) }, func() { s.confirmRemoval(c, a) }, nil)
		}
		ui.Row(c).Padding(12, 0).Gap(8).Wrap().Children(func() {
			for _, provider := range cliusage.MeterProviders() {
				if smallButton(c, btnGhost, fmt.Sprintf(tx("添加 %s"), provider)).Clicked() {
					u.addProvider, u.label, u.token, u.accountID, u.updating = provider, "", "", "", ""
				}
			}
		})
		if slices.Contains(cliusage.MeterProviders(), u.addProvider) {
			ui.Text(c, u.addProvider).FontSize(13).FontWeight(600).Padding(4, 0)
			s.accountForm(c, pal, u.addProvider, tx("服务访问令牌或 API 密钥"))
		}
	})
}
