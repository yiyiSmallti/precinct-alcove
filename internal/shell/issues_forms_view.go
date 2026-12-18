package shell

import (
	"fmt"
	"net"
	"net/url"
	"slices"
	"strings"

	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/issues"
)

func (s *Shell) issueSourcesPage(c *ui.Context, pal *palette) {
	u := &s.issues
	t := c.Theme()
	columnPage(c, pal, colW, func() {
		if u.form != nil {
			s.issueSourceFormCard(c, pal, u.form)
			return
		}
		ui.Row(c).AlignItems(ui.Center).Gap(16).Children(func() {
			ui.Text(c, tx("令牌存在系统的凭据存储里，不写进配置文件。GitHub 和 GitLab 也可以直接用本机 gh、glab 的登录。")).
				FontSize(12.5).TextColor(t.TextMuted).LineHeight(1.5).Grow(1).MinWidth(0)
			if button(c, btnPrimary, tx("添加来源")).Clicked() {
				s.openNewSourceForm(issues.ProviderGitHub, issues.AuthToken)
			}
		})
		for _, src := range u.sources {
			cardBox(c, pal, cardPlain).Key("source:"+src.ID).Padding(12, 16).Gap(4).Children(func() {
				ui.Row(c).AlignItems(ui.Center).Gap(8).Children(func() {
					tag(c, pal, issues.ProviderLabel(src.Provider))
					ui.Text(c, src.DisplayName()).FontSize(14).FontWeight(600).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
					if smallButton(c, btnSecondary, tx("编辑")).Clicked() {
						s.openEditSourceForm(src)
					}
					key, label := "issue-source:"+src.ID, tx("删除")
					if s.danger.waiting(key) {
						label = tx("确认删除")
					}
					if removalButton(c, label).Clicked() && s.danger.press(key) {
						s.deleteIssueSource(src.ID)
					}
				})
				about := src.EffectiveBaseURL()
				if src.EffectiveAuthMode() == issues.AuthCLI {
					info, _ := issues.ProviderMeta(src.Provider)
					about += fmt.Sprintf(tx(" · 用 %s 的登录"), info.CLIName)
				}
				if src.Target != "" {
					about += " · " + src.Target
				}
				ui.Text(c, about).FontSize(12).TextColor(t.TextMuted).SingleLine().Ellipsis("…")
			})
		}
	})
}

// sentInClear reports whether a token sent to address could be read on the way:
// a plain http address anywhere but this computer.
func sentInClear(address string) bool {
	u, err := url.Parse(strings.TrimSpace(address))
	if err != nil || !strings.EqualFold(u.Scheme, "http") {
		return false
	}
	ip := net.ParseIP(u.Hostname())
	return !strings.EqualFold(u.Hostname(), "localhost") && (ip == nil || !ip.IsLoopback())
}

func (s *Shell) issueSourceFormCard(c *ui.Context, pal *palette, f *issueSourceForm) {
	t := c.Theme()
	u := &s.issues
	narrow := narrowForm(c)
	info, _ := issues.ProviderMeta(f.provider)
	usable := !f.busy
	title := tx("添加来源")
	if f.id != "" {
		title = fmt.Sprintf(tx("编辑 %s 来源"), info.Name)
	}
	cardBox(c, pal, cardPlain).Key("source-form:" + string(f.provider)).Padding(16).Gap(12).Children(func() {
		ui.Text(c, title).FontSize(15).FontWeight(600)

		if f.id == "" {
			formField(c, tx("平台"), "", narrow, func() {
				ui.Row(c).Gap(8).Wrap().Children(func() {
					for _, p := range issues.Providers {
						on := f.provider == p.ID
						chip := chipButton(c, pal, "provider:"+string(p.ID), p.Name, on)
						chip.Children(func() { ui.Text(c, p.Name).FontSize(12.5).SingleLine() })
						if chip.Clicked() && !on && usable {
							s.setFormProvider(f, p.ID)
						}
					}
				})
			})
		}
		if info.SupportsCLI {
			st := u.cliStatus[f.provider]
			hint := fmt.Sprintf(tx("需要先在终端里用 %s 登录"), info.CLIName)
			switch {
			case st.LoggedIn && st.Account != "":
				hint = fmt.Sprintf(tx("%s 已登录：%s"), info.CLIName, st.Account)
			case st.LoggedIn:
				hint = fmt.Sprintf(tx("%s 已登录"), info.CLIName)
			case st.Error != "":
				hint = st.Error
			}
			formField(c, tx("登录方式"), hint, narrow, func() {
				segmentTrack(c, pal, "auth", func() {
					if segment(c, pal, "token", tx("填写令牌"), tx("填写令牌"), f.authMode != issues.AuthCLI) && usable {
						f.authMode = issues.AuthToken
					}
					if segment(c, pal, "cli", fmt.Sprintf(tx("用 %s 的登录"), info.CLIName), fmt.Sprintf(tx("用 %s 的登录"), info.CLIName), f.authMode == issues.AuthCLI) && usable {
						f.authMode = issues.AuthCLI
					}
				})
			})
		}
		if info.SupportsServer {
			formField(c, tx("自建服务器"), tx("打开后按 Jira Server / Data Center 连接，用个人访问令牌"), narrow, func() { toggle(c, &f.jiraServer).Label(tx("自建服务器")) })
		}
		formField(c, tx("服务地址"), tx("自建或企业版填自己的地址；换地址要重新填令牌"), narrow, func() {
			ui.Column(c).Gap(4).Grow(1).MinWidth(0).Children(func() {
				textField(c, pal, &f.baseURL, btnM, usable).Placeholder(info.DefaultBaseURL).Label(tx("服务地址"))
				if sentInClear(f.baseURL) {
					ui.Text(c, tx("这个地址不是 https，令牌会在网络上明文传送。")).FontSize(12).TextColor(t.Danger)
				}
			})
		})
		if info.NeedsEmail && !f.jiraServer {
			formField(c, tx("账号邮箱"), tx("和 API 令牌配对使用"), narrow, func() {
				textField(c, pal, &f.email, btnM, usable).Placeholder("you@company.com").Label(tx("账号邮箱")).Grow(1)
			})
		}
		if f.authMode != issues.AuthCLI {
			hint := ""
			switch {
			case f.hasToken:
				hint = tx("已保存，留空则不变")
			case f.provider == issues.ProviderGitea:
				hint = tx("留空则用 git 为这个地址保存的登录")
			}
			formField(c, tx("访问令牌"), hint, narrow, func() {
				textField(c, pal, &f.token, btnM, usable).Password().Placeholder(tx("粘贴访问令牌")).Label(tx("访问令牌")).Grow(1)
			})
		}
		formField(c, tx(info.TargetLabel), tx("可以不填"), narrow, func() {
			ui.Column(c).Gap(4).Grow(1).MinWidth(0).Children(func() {
				textField(c, pal, &f.target, btnM, usable).Placeholder(tx(info.TargetHint)).Label(tx(info.TargetLabel))
				var seen []string
				ui.Row(c).Gap(4).Wrap().Children(func() {
					for _, d := range u.detected {
						if d.Provider != f.provider || slices.Contains(seen, d.BaseURL+d.Target) || len(seen) == 6 {
							continue
						}
						seen = append(seen, d.BaseURL+d.Target)
						if smallUsableButton(c, btnGhost, d.Target, usable).Clicked() && usable {
							f.target = d.Target
							if f.id == "" {
								f.baseURL = d.BaseURL
							}
						}
					}
				})
			})
		})
		formField(c, tx("名称"), tx("可以不填"), narrow, func() {
			textField(c, pal, &f.label, btnM, usable).Placeholder(tx("例如：团队主仓库")).Label(tx("名称")).Grow(1)
		})
		if f.err != "" {
			ui.Text(c, f.err).FontSize(12.5).TextColor(t.Danger).Selectable()
		}
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			if usableButton(c, btnPrimary, tx("保存"), usable).Clicked() && usable {
				s.saveSourceForm()
			}
			if usableButton(c, btnSecondary, tx("取消"), usable).Clicked() && usable {
				u.form = nil
				u.manage = len(u.sources) > 0
			}
			if f.busy {
				ui.Spinner(c)
			}
		})
	})
}

func (s *Shell) issueCreatePage(c *ui.Context, pal *palette, info issues.ProviderInfo) {
	u := &s.issues
	f := u.create
	t := c.Theme()
	narrow := narrowForm(c)
	usable := !f.busy
	columnPage(c, pal, colW, func() {
		cardBox(c, pal, cardPlain).Padding(16).Gap(12).Children(func() {
			ui.Text(c, fmt.Sprintf(tx("新建 %s Issue"), info.Name)).FontSize(15).FontWeight(600)
			formField(c, info.TargetLabel, "", narrow, func() {
				ui.Row(c).Gap(8).AlignItems(ui.Center).Grow(1).MinWidth(0).Children(func() {
					in := textField(c, pal, &f.target, btnM, usable).Placeholder(info.TargetLabel).Label(info.TargetLabel).Grow(1).MinWidth(0)
					if in.Submitted() {
						s.loadCreateMeta()
					}
					if len(u.meta.Scopes) > 0 {
						opts := make([]pickOption, 0, len(u.meta.Scopes))
						for _, sc := range u.meta.Scopes {
							opts = append(opts, pickOption{id: sc.Key, text: sc.Name, sub: sc.Key, on: strings.EqualFold(sc.Key, f.target)})
						}
						s.issuePicker(c, pal, "create-scope", fmt.Sprintf(tx("选择%s"), tx(info.TargetLabel)), tx("选择"), false, usable, opts, "", func(id string) {
							f.target = id
							s.loadCreateMeta()
						})
					}
					if strings.TrimSpace(f.target) != f.metaTarget && smallUsableButton(c, btnSecondary, tx("读取可选项"), usable).Clicked() && usable {
						s.loadCreateMeta()
					}
					if u.createMetaJob.running() {
						ui.Spinner(c)
					}
				})
			})
			if len(f.meta.IssueTypes) > 0 {
				formField(c, tx("类型"), "", narrow, func() {
					if f.issueType == "" {
						f.issueType = f.meta.IssueTypes[0].ID
					}
					now := ""
					opts := make([]pickOption, 0, len(f.meta.IssueTypes))
					for _, it := range f.meta.IssueTypes {
						if it.ID == f.issueType {
							now = it.Name
						}
						opts = append(opts, pickOption{id: it.ID, text: it.Name, on: it.ID == f.issueType})
					}
					s.issuePicker(c, pal, "create-type", tx("选择类型"), now, false, usable, opts, "", func(id string) { f.issueType = id })
				})
			}
			formField(c, tx("标题"), "", narrow, func() {
				textField(c, pal, &f.title, btnM, usable).Placeholder(tx("一句话说清问题或需求")).Label(tx("标题")).Grow(1)
			})
			hint := tx("支持 Markdown")
			if info.ID == issues.ProviderJira {
				hint = tx("按纯文本保存")
			}
			formField(c, tx("描述"), hint, narrow, func() {
				areaField(c, pal, &f.body, btnM, usable).Placeholder(tx("背景、复现步骤或验收标准…")).Label(tx("描述")).Grow(1).MinHeight(120)
			})
			formField(c, tx("负责人"), "", narrow, func() {
				ui.Row(c).Gap(4).Wrap().Children(func() {
					for i, a := range f.assignees {
						if removableChip(c, pal, "who:"+a.Handle(), a.Display(), fmt.Sprintf(tx("移除负责人 %s"), a.Display()), usable) {
							f.assignees = slices.Delete(slices.Clone(f.assignees), i, i+1)
							break
						}
					}
					rest := slices.DeleteFunc(slices.Clone(f.meta.Assignees), func(p issues.User) bool { return hasIssueUser(f.assignees, p) })
					s.issuePicker(c, pal, "create-who", tx("添加负责人"), tx("添加"), false, usable, userOptions(rest, func(issues.User) bool { return false }), tx("使用"), func(id string) {
						who := issues.User{Login: id}
						for _, p := range rest {
							if p.Handle() == id {
								who = p
							}
						}
						if !hasIssueUser(f.assignees, who) {
							f.assignees = append(f.assignees, who)
						}
					})
				})
			})
			formField(c, tx("标签"), "", narrow, func() {
				ui.Row(c).Gap(4).Wrap().Children(func() {
					for i, name := range f.labels {
						if removableChip(c, pal, "label:"+name, name, fmt.Sprintf(tx("移除标签 %s"), name), usable) {
							f.labels = slices.Delete(slices.Clone(f.labels), i, i+1)
							break
						}
					}
					rest := slices.DeleteFunc(slices.Clone(f.meta.Labels), func(l issues.Label) bool { return slices.Contains(f.labels, l.Name) })
					s.issuePicker(c, pal, "create-label", tx("添加标签"), tx("添加"), false, usable, labelOptions(rest, func(string) bool { return false }), tx("使用"), func(id string) {
						if !slices.Contains(f.labels, id) {
							f.labels = append(f.labels, id)
						}
					})
				})
			})
			if f.err != "" {
				ui.Text(c, f.err).FontSize(12.5).TextColor(t.Danger).Selectable()
			}
			ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
				if usableButton(c, btnPrimary, tx("创建 Issue"), usable).Clicked() && usable {
					s.submitCreateIssue()
				}
				if usableButton(c, btnSecondary, tx("取消"), usable).Clicked() && usable {
					u.create = nil
				}
				if f.busy {
					ui.Spinner(c)
				}
			})
		})
	})
}
