package shell

import (
	"errors"
	"fmt"
	"os"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/browser"
)

// browserSettingsState is the 浏览器 page's own state.
type browserSettingsState struct {
	loaded              bool
	home, agent         string // the fields, as typed
	homeErr, agentErr   string
	customAgent         bool // 自定义 is picked and not saved yet
	profile, profileErr string
	busy                bool // a profile is being cleared or deleted
	cookies             cookieImport
}

var (
	browserZooms  = []int{50, 67, 75, 80, 90, 100, 110, 125, 150, 175, 200}
	browserSleeps = []int{0, 1, 4, 12, 24}
)

// settingMenu is a setting's value as a button that opens its choices.
func settingMenu(c *ui.Context, label, value string, items func(*ui.Menu)) {
	button(c, btnSecondary, value).Label(label + " " + value).PopoverMenuButton(items)
}

// browserSettings draws the 浏览器 page. It is about this computer's browser,
// also while the window shows another device.
func (s *Shell) browserSettings(c *ui.Context, pal *palette) {
	st := &s.browserUI
	o := s.browserOpts()
	if !st.loaded {
		st.loaded, st.home, st.agent = true, o.Home, o.UserAgent
	}
	if s.elsewhere() {
		ui.Text(c, tx("这里管的是你面前这台电脑上的浏览器，不是正在控制的设备。")).FontSize(13).TextColor(c.Theme().TextMuted)
	}
	s.browserGeneral(c, pal, st, o)
	s.browserLinkSettings(c, pal, o)
	s.browserProfileSettings(c, pal, st, o)
	s.browserPrivacySettings(c, pal, o)
	settingsGroup(c, pal, "Agent", func() {
		prefRow(c, pal, tx("让 Agent 使用浏览器"), "", func() {
			on := !o.AgentOff
			if toggle(c, &on).Label(tx("让 Agent 使用浏览器")).Changed() {
				s.askAgentBrowser(on)
			}
		})
	})
}

// askAgentBrowser lets agents use the browser or not. Switching it off under
// an operation at work stops that one, so only then is it asked about.
func (s *Shell) askAgentBrowser(on bool) {
	run := func() { s.setBrowserOpts(func(o *app.BrowserOptions) { o.AgentOff = !on }) }
	working := false
	for _, q := range s.browserQueues {
		working = working || q.stop != nil
	}
	if on || !working {
		run()
		return
	}
	s.ask = &askBox{title: tx("不让 Agent 使用浏览器？"), body: tx("正在进行的浏览器操作会立刻停下。"), ok: tx("停止并关闭"), run: run}
}

// settingText is a row's text field with 保存, which shows while there is
// something to save.
func settingText(c *ui.Context, pal *palette, label, placeholder string, value *string, saved, problem string) bool {
	save := false
	ui.Column(c).Gap(4).Width(prefFieldW).MaxWidthPercent(100).Children(func() {
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			save = textField(c, pal, value, btnM, true).Label(label).Placeholder(placeholder).Grow(1).MinWidth(0).Submitted()
			if strings.TrimSpace(*value) != saved && button(c, btnSecondary, tx("保存")).Label(tx("保存")+" "+label).Clicked() {
				save = true
			}
		})
		if problem != "" {
			ui.Text(c, problem).FontSize(12).TextColor(c.Theme().Danger)
		}
	})
	return save
}

func (s *Shell) browserGeneral(c *ui.Context, pal *palette, st *browserSettingsState, o app.BrowserOptions) {
	settingsGroup(c, pal, tx("新标签"), func() {
		prefRow(c, pal, tx("主页"), "", func() {
			if settingText(c, pal, tx("主页"), "https://example.com", &st.home, o.Home, st.homeErr) {
				s.saveBrowserHome()
			}
		}).Tooltip(tx("新标签先打开这个网址。留空就显示收藏。"))
		engine := s.profileFor("").Engine
		prefRow(c, pal, tx("搜索引擎"), "", func() {
			settingMenu(c, tx("搜索引擎"), engine, func(m *ui.Menu) {
				for _, name := range browser.Engines {
					if m.Item(name).Radio(name == engine).Chosen() {
						s.setSearchEngine(name)
					}
				}
			})
		})
		prefRow(c, pal, tx("默认缩放"), "", func() {
			settingMenu(c, tx("默认缩放"), fmt.Sprintf("%d%%", o.PageZoom()), func(m *ui.Menu) {
				for _, z := range browserZooms {
					if m.Item(fmt.Sprintf("%d%%", z)).Radio(z == o.PageZoom()).Chosen() {
						s.setBrowserOpts(func(o *app.BrowserOptions) { o.Zoom = z })
					}
				}
			})
		}).Tooltip(tx("只影响新打开的标签。"))
		s.browserIdentityRow(c, pal, st, o)
		prefRow(c, pal, tx("后台标签省内存"), "", func() {
			name := func(h int) string {
				if h == 0 {
					return tx("未开启")
				}
				return fmt.Sprintf(tx("%d 小时"), h)
			}
			settingMenu(c, tx("后台标签省内存"), name(o.SleepHours), func(m *ui.Menu) {
				for _, h := range browserSleeps {
					if m.Item(name(h)).Radio(h == o.SleepHours).Chosen() {
						s.setBrowserOpts(func(o *app.BrowserOptions) { o.SleepHours = h })
					}
				}
			})
		}).Tooltip(tx("多久没看就先关掉网页，再看时重新打开。正在播放或填了内容的不会关。"))
	})
}

// saveBrowserHome keeps the 主页 field, if it names a page.
func (s *Shell) saveBrowserHome() {
	st := &s.browserUI
	home := ""
	if strings.TrimSpace(st.home) != "" {
		if home = homeAddress(st.home); home == "" {
			st.homeErr = tx("请输入完整的网址")
			return
		}
	}
	st.home, st.homeErr = home, ""
	s.setBrowserOpts(func(o *app.BrowserOptions) { o.Home = home })
}

func (s *Shell) browserIdentityRow(c *ui.Context, pal *palette, st *browserSettingsState, o app.BrowserOptions) {
	names := map[string]string{"": tx("默认"), app.BrowserAsSafari: "Safari", app.BrowserAsCustom: tx("自定义")}
	choices := []string{"", app.BrowserAsSafari, app.BrowserAsCustom}
	if runtime.GOOS != "darwin" {
		choices = []string{"", app.BrowserAsCustom}
	}
	cur := o.Identity
	if st.customAgent {
		cur = app.BrowserAsCustom
	}
	if !slices.Contains(choices, cur) {
		cur = ""
	}
	prefRow(c, pal, tx("浏览器标识"), "", func() {
		ui.Column(c).Gap(8).Grow(1).MinWidth(0).AlignItems(ui.Start).Children(func() {
			settingMenu(c, tx("浏览器标识"), names[cur], func(m *ui.Menu) {
				for _, id := range choices {
					if !m.Item(names[id]).Radio(id == cur).Chosen() {
						continue
					}
					st.agentErr = ""
					if st.customAgent = id == app.BrowserAsCustom && o.UserAgent == ""; !st.customAgent {
						s.setBrowserOpts(func(o *app.BrowserOptions) { o.Identity = id })
					}
				}
			})
			if cur == app.BrowserAsCustom {
				ui.Row(c).WidthPercent(100).Children(func() {
					if settingText(c, pal, tx("自定义标识"), "Mozilla/5.0 …", &st.agent, o.UserAgent, st.agentErr) {
						s.saveBrowserAgent()
					}
				})
			}
		})
	}).Tooltip(tx("有网站说浏览器不支持时，可以换一个试试。只影响新标签。"))
}

func (s *Shell) saveBrowserAgent() {
	st := &s.browserUI
	agent := userAgentText(st.agent)
	if agent == "" {
		st.agentErr = tx("请输入 512 个字符以内的英文标识")
		return
	}
	st.agent, st.agentErr, st.customAgent = agent, "", false
	s.setBrowserOpts(func(o *app.BrowserOptions) { o.Identity, o.UserAgent = app.BrowserAsCustom, agent })
}

func (s *Shell) browserLinkSettings(c *ui.Context, pal *palette, o app.BrowserOptions) {
	settingsGroup(c, pal, tx("链接"), func() {
		prefRow(c, pal, tx("点链接时用"), "", func() {
			cur := 0
			if o.OpenLinks == app.BrowserLinksInApp {
				cur = 1
			}
			if segmentPick(c, pal, "browser-links", tx("点链接时用"), &cur, tx("系统浏览器"), tx("内置浏览器")) {
				s.setBrowserOpts(func(o *app.BrowserOptions) { o.OpenLinks = []string{"", app.BrowserLinksInApp}[cur] })
			}
		}).Tooltip(tx("登录网页和工作区以外的链接总是用系统浏览器。"))
		prefRow(c, pal, tx("点 localhost 链接时用"), "", func() {
			values := []string{"", app.BrowserLinksInApp, app.BrowserLinksSystem}
			cur := max(0, slices.Index(values, o.Localhost))
			if segmentPick(c, pal, "browser-localhost", tx("点 localhost 链接时用"), &cur, tx("和上面一样"), tx("内置浏览器"), tx("系统浏览器")) {
				s.setBrowserOpts(func(o *app.BrowserOptions) { o.Localhost = values[cur] })
			}
		})
		prefRow(c, pal, tx("按住 Shift 用另一种浏览器"), "", func() {
			on := o.ShiftFlips
			if toggle(c, &on).Label(tx("按住 Shift 用另一种浏览器")).Changed() {
				s.setBrowserOpts(func(o *app.BrowserOptions) { o.ShiftFlips = on })
			}
		})
	})
}

func (s *Shell) newTabsName(o app.BrowserOptions) string {
	if name, ok := strings.CutPrefix(o.NewTabs, app.BrowserTabsNamed); ok {
		return name
	}
	if o.NewTabs == app.BrowserTabsIsolated {
		return tx("每个工作区分开")
	}
	return tx("共享")
}

func (s *Shell) browserProfileSettings(c *ui.Context, pal *palette, st *browserSettingsState, o app.BrowserOptions) {
	settingsGroup(c, pal, tx("配置档"), func() {
		prefRow(c, pal, tx("新标签的配置档"), "", func() {
			settingMenu(c, tx("新标签的配置档"), s.newTabsName(o), func(m *ui.Menu) {
				pick := func(value, label string) {
					if m.Item(label).Radio(o.NewTabs == value).Chosen() {
						s.setBrowserOpts(func(o *app.BrowserOptions) { o.NewTabs = value })
					}
				}
				pick("", tx("共享"))
				pick(app.BrowserTabsIsolated, tx("每个工作区分开"))
				for _, name := range s.profileFor("").Profiles {
					pick(app.BrowserTabsNamed+name, name)
				}
			})
		}).Tooltip(tx("登录、收藏和历史各自分开。Agent 只用共享的。"))
		prefRow(c, pal, tx("管理配置档"), "", func() {
			ui.Column(c).Gap(8).Grow(1).MinWidth(0).Children(func() {
				for _, p := range s.webScopes() {
					s.browserProfileRow(c, p, !st.busy)
				}
				ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
					in := textField(c, pal, &st.profile, btnS, true).Label(tx("新配置档名称")).Placeholder(tx("新配置档名称")).Grow(1).MinWidth(0)
					if smallUsableButton(c, btnSecondary, tx("新建"), strings.TrimSpace(st.profile) != "").Label(tx("新建配置档")).Clicked() || in.Submitted() {
						s.addWebProfile()
					}
				})
				if st.profileErr != "" {
					ui.Text(c, st.profileErr).FontSize(12).TextColor(c.Theme().Danger)
				}
			})
		})
		s.cookieImportRow(c, pal)
	})
}

func (s *Shell) addWebProfile() {
	st := &s.browserUI
	shared := s.profileFor("")
	if err := shared.AddProfile(strings.TrimSpace(st.profile)); err != nil {
		st.profileErr = tx(err.Error())
		return
	}
	st.profile, st.profileErr = "", ""
	s.saveBrowser(shared)
}

func (s *Shell) browserProfileRow(c *ui.Context, p webScope, usable bool) {
	clearKey, deleteKey := "web-clear:"+p.scope, "web-delete:"+p.scope
	ui.Row(c).Key("web-profile:" + p.scope).Gap(8).AlignItems(ui.Center).Children(func() {
		ui.Text(c, p.name).FontSize(13).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
		if !s.danger.waiting(deleteKey) && s.confirmStep(c, clearKey, tx("清除数据"), tx("确认清除"), usable) {
			s.clearWebProfile(p)
		}
		if p.named != "" && !s.danger.waiting(clearKey) && s.confirmStep(c, deleteKey, tx("删除"), tx("确认删除"), usable) {
			s.deleteWebProfile(p)
		}
	})
	if s.danger.waiting(clearKey) {
		ui.Text(c, tx("会退出网站登录，并重新载入正开着的网页。")).FontSize(12).TextColor(c.Theme().Danger)
	}
	if s.danger.waiting(deleteKey) {
		ui.Text(c, tx("会关掉用它的标签，并删除它的登录、收藏和历史。删了找不回来。")).FontSize(12).TextColor(c.Theme().Danger)
	}
}

func (s *Shell) browserPrivacySettings(c *ui.Context, pal *palette, o app.BrowserOptions) {
	settingsGroup(c, pal, tx("数据与权限"), func() {
		prefRow(c, pal, tx("下载位置"), "", func() {
			ui.Row(c).Gap(8).AlignItems(ui.Center).Grow(1).MinWidth(0).Children(func() {
				shown := o.Downloads
				if shown == "" {
					shown = tx("系统的下载文件夹")
				}
				ui.Text(c, shown).FontSize(13).SingleLine().Ellipsis("…").MinWidth(0).Tooltip(shown)
				if s.PickFolder != nil && smallButton(c, btnSecondary, tx("更改…")).Label(tx("更改下载位置")).Clicked() {
					s.pickDownloads()
				}
				if o.Downloads != "" && smallButton(c, btnGhost, tx("恢复默认")).Label(tx("恢复默认下载位置")).Clicked() {
					s.setBrowserOpts(func(o *app.BrowserOptions) { o.Downloads = "" })
				}
			})
		}).Tooltip(tx("Agent 指定了位置的文件除外。"))
		prefRow(c, pal, tx("网站权限"), "", func() {
			grants := s.siteGrants()
			if len(grants) == 0 {
				ui.Text(c, tx("还没有")).FontSize(13).TextColor(pal.subtle)
				return
			}
			ui.Column(c).Gap(8).Grow(1).MinWidth(0).Children(func() {
				for _, g := range grants {
					kind := tx(permissionNames[mygo.Permission(g.kind)])
					ui.Row(c).Key("grant:" + g.profile.scope + "|" + g.origin + "|" + g.kind).Gap(8).AlignItems(ui.Center).Children(func() {
						text := g.origin + " · " + kind
						if g.profile.scope != "" {
							text += " · " + g.profile.name
						}
						ui.Text(c, text).FontSize(13).SingleLine().Ellipsis("…").Grow(1).MinWidth(0).Tooltip(text)
						if !webRemembersGrants && smallButton(c, btnSecondary, tx("撤销")).Label(tx("撤销")+" "+g.origin+" "+kind).Clicked() {
							s.revokeSite(g)
						}
					})
				}
				if webRemembersGrants {
					// No 撤销 beside them then, so say how it is done.
					ui.Text(c, tx("要收回，请清除那个配置档的数据。")).FontSize(12).TextColor(pal.subtle)
				}
			})
		})
		prefRow(c, pal, tx("浏览历史"), "", func() { s.browserHistoryRow(c) })
	})
}

func (s *Shell) browserHistoryRow(c *ui.Context) {
	ranges := []string{"最近一小时", "今天", "全部"}
	for _, r := range ranges {
		key := "web-history:" + r
		if !s.danger.waiting(key) {
			continue
		}
		ui.Column(c).Gap(4).MinWidth(0).AlignItems(ui.End).Children(func() {
			ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
				ui.Text(c, tx(r)).FontSize(13)
				if s.confirmStep(c, key, "", tx("确认清除"), true) {
					now := s.nowT()
					since := time.Time{}
					switch r {
					case "最近一小时":
						since = now.Add(-time.Hour)
					case "今天":
						since = time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
					}
					if n := s.clearWebHistory(since); n == 0 {
						s.notice = tx("这段时间没有历史记录")
					} else {
						s.notice = fmt.Sprintf(tx("已清除 %d 条历史记录"), n)
					}
				}
			})
			ui.Text(c, tx("从所有配置档里清除。清除后找不回来。")).FontSize(12).TextColor(c.Theme().Danger)
		})
		return
	}
	button(c, btnSecondary, tx("清除历史…")).PopoverMenuButton(func(m *ui.Menu) {
		for _, r := range ranges {
			if m.Item(tx(r)).Chosen() {
				s.danger.press("web-history:" + r)
			}
		}
	})
}

// pickDownloads asks for the folder downloads go to.
func (s *Shell) pickDownloads() {
	pick := s.PickFolder
	go func() {
		dir, err := pick()
		if err == nil && dir == "" {
			return
		}
		if err == nil {
			var info os.FileInfo
			if info, err = os.Stat(dir); err == nil && !info.IsDir() {
				err = errors.New(tx("这不是文件夹"))
			}
		}
		s.post(func() {
			if err != nil {
				s.notice = tx("无法使用这个文件夹：") + describe(err)
				return
			}
			s.setBrowserOpts(func(o *app.BrowserOptions) { o.Downloads = dir })
		})
	}()
}

// browserSettingRows indexes what browserSettings draws.
func (s *Shell) browserSettingRows(add settingIndex) {
	row := func(title, keywords string) { add("", title, title, "浏览器 browser "+keywords) }
	row(tx("新标签"), "new tab")
	row(tx("主页"), "首页 起始页 home page")
	row(tx("搜索引擎"), "Google Bing DuckDuckGo Kagi search engine")
	row(tx("默认缩放"), "大小 zoom")
	row(tx("浏览器标识"), "User-Agent UA Safari identity")
	row(tx("后台标签省内存"), "休眠 内存 memory saver sleep")
	row(tx("链接"), "link")
	row(tx("点链接时用"), "打开链接 内置 系统 终端 聊天 open links")
	row(tx("点 localhost 链接时用"), "本机网址 localhost 127.0.0.1 端口 预览")
	row(tx("按住 Shift 用另一种浏览器"), "换一个打开 修饰键 快捷键 modifier click")
	row(tx("配置档"), "profile")
	row(tx("新标签的配置档"), "共享 隔离 工作区 profile isolated shared")
	row(tx("管理配置档"), "新建 删除 清除数据 cookie 登录 退出 profile clear data")
	row(tx("导入登录"), "Cookie 其他浏览器 Chrome Edge Safari Firefox 文件 import cookies login")
	row(tx("数据与权限"), "隐私 privacy")
	row(tx("下载位置"), "文件夹 download folder")
	row(tx("网站权限"), "相机 麦克风 位置 通知 撤销 permission camera microphone")
	row(tx("浏览历史"), "清除 历史记录 history clear")
	row("Agent", "agent")
	row(tx("让 Agent 使用浏览器"), "操作 开关 允许 agent browser use")
}
