package shell

import (
	"encoding/json"
	"fmt"
	"slices"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"

	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/host"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/sidecar"
)

func stateText(r host.Installed, st sidecar.Status, known bool) string {
	if r.Incomplete {
		return "安装未完成，请卸载后重装"
	}
	if r.Sidecar == "" {
		return "无后台进程"
	}
	if !known {
		return "未启动"
	}
	switch st.State {
	case sidecar.Starting:
		return "启动中"
	case sidecar.Running:
		return "运行中"
	case sidecar.Backoff:
		return fmt.Sprintf("崩溃后等待重启（第 %d 次）", st.Crashes)
	case sidecar.Crashed:
		return "崩溃次数过多，已停止"
	case sidecar.Stopped:
		return "已停止"
	}
	return string(st.State)
}

// stateColor is the dot beside stateText.
func stateMarkOf(r host.Installed, st sidecar.Status, known bool) mark {
	switch {
	case r.Incomplete:
		return markFail
	case r.Sidecar == "" || !known:
		return markRest
	}
	switch st.State {
	case sidecar.Running:
		return markDone
	case sidecar.Starting, sidecar.Backoff:
		return markRun
	case sidecar.Crashed:
		return markFail
	}
	return markRest
}

// speakerMark is a plugin's picture beside the name it goes by
// (pluginTitle): Index's, cropped round, for her assistant, else
// pluginMark.
func (s *Shell) speakerMark(c *ui.Context, name string, size float32) {
	if b := s.face(name); b != nil {
		avatar(c, b, size)
		return
	}
	s.pluginMark(c, name, size)
}

// pluginMark is a plugin's picture beside its package name: its avatar, or
// the puzzle-piece mark.
func (s *Shell) pluginMark(c *ui.Context, name string, size float32) {
	if b := s.avatars[name]; b != nil {
		avatar(c, b, size)
		return
	}
	if logo := marketLogos[name]; logo != nil {
		pluginLogoTile(c, logo, size)
		return
	}
	pluginTile(c, size)
}

// pluginTile is the puzzle-piece mark beside a plugin's name.
func pluginTile(c *ui.Context, size float32) { iconTile(c, icPuzzle, size) }

// iconTile is an icon on a tinted square.
func iconTile(c *ui.Context, ic *ui.SVG, size float32) {
	t := c.Theme()
	ui.Column(c).Size(size, size).Shrink(0).Radius(size / 4).Background(t.Accent.Alpha(0.12)).AlignItems(ui.Center).Justify(ui.Center).Children(func() {
		ui.Icon(c, ic).Size(size/2, size/2).TextColor(t.Accent)
	})
}

// errorNote is an error in a tinted box, selectable for copying.
func errorNote(c *ui.Context, text string) {
	t := c.Theme()
	ui.Text(c, text).FontSize(12.5).TextColor(t.Danger).Selectable().Padding(10, 14).Radius(8).Background(t.Danger.Alpha(0.08))
}

// openPlugins shows the installed plugins: the 插件 tab of the settings.
func (s *Shell) openPlugins() {
	s.page, s.prefs.tab = PageSettings, tabPlugins
}

// pluginSettings is the settings tab of the installed plugins, with the
// install card: of a picked file, or of what a plugin market asks to
// install or update (also on the market's own page).
func (s *Shell) pluginSettings(c *ui.Context, pal *palette) {
	if s.planErr != "" {
		errorNote(c, s.planErr)
	}
	if s.plan != nil {
		s.planCard(c, pal, s.plan)
	}
	if len(s.plugins) == 0 {
		emptyState(c, icPuzzle, c.Theme().Accent, "还没有安装插件", "可以在侧栏的「插件市场」里安装，或者从文件安装。", nil)
	} else {
		settingsGroup(c, pal, fmt.Sprintf("已安装 · %d", len(s.plugins)), func() {
			for _, r := range s.plugins {
				s.pluginRow(c, pal, r)
			}
		})
	}
	settingsGroup(c, pal, "从文件安装", func() {
		// The plugins run in the resident host this window shows: installed
		// here they would land in the window's own Alcove (ADR 0017 第 2 期).
		if s.hostID != "" {
			ui.Text(c, "这个窗口连着本机的常驻宿主，插件装在宿主上：停掉 alcove --host 后用窗口安装，再启动宿主。").FontSize(12.5).TextColor(c.Theme().TextMuted).Selectable()
			return
		}
		prefRow(c, pal, "插件包", "插件包是 .tgz 文件，旁边带同名 .sig 签名文件；安装前会列出插件要用到的能力。", func() {
			ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
				if flatButton(c, "从文件安装…").Disabled(s.planBusy).Clicked() && !s.planBusy {
					s.pickPlugin()
				}
				if s.planBusy {
					ui.Spinner(c)
				}
			})
		})
	})
}

func (s *Shell) planCard(c *ui.Context, pal *palette, plan *host.Plan) {
	t := c.Theme()
	p := plan.Package
	verb, title := "安装", "安装 "+displayName(p.Name)+" "+p.Version+"？"
	if r := plan.Replaces; r != nil {
		verb, title = "更新", "更新 "+displayName(p.Name)+" "+r.Version+" → "+p.Version+"？"
	}
	ui.Column(c).Gap(14).Padding(16, 18).Radius(10).Border(1, t.Accent.Alpha(0.45)).Background(pal.content).Children(func() {
		ui.Row(c).Gap(12).AlignItems(ui.Center).Children(func() {
			pluginTile(c, 36)
			ui.Column(c).Grow(1).MinWidth(0).Gap(3).Children(func() {
				ui.Text(c, title).FontSize(14).FontWeight(600)
				signed, col := "签名有效", pal.done
				if plan.SignedBy < 0 {
					signed, col = "未签名（只在开发模式下允许）", pal.waiting
				}
				if s.planFrom != "" {
					signed = "由「" + displayName(s.planFrom) + "」发起 · " + signed
				}
				ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
					dot(c, col)
					ui.Text(c, p.Name+" · "+signed).FontSize(11.5).TextColor(t.TextMuted)
				})
			})
		})
		if p.Description != "" {
			ui.Text(c, p.Description).FontSize(13)
		}
		if p.Alcove != nil && len(p.Alcove.Capabilities) > 0 {
			ui.Column(c).Gap(7).Padding(12, 14).Radius(8).Background(pal.code).Children(func() {
				ui.Text(c, "它会").FontSize(11.5).FontWeight(500).TextColor(t.TextMuted)
				for _, cp := range p.Alcove.Capabilities {
					capLine(c, cp)
				}
			})
		}
		for _, pr := range plan.Problems {
			errorNote(c, pr.Message)
		}
		ui.Row(c).Gap(8).Justify(ui.End).Children(func() {
			if flatButton(c, "取消").Disabled(s.planBusy).Clicked() && !s.planBusy {
				s.cancelPlan()
			}
			if primaryButton(c, verb, plan.OK() && !s.planBusy) {
				s.installPlan()
			}
		})
	})
}

// capLine is one thing a plugin may do, with a check mark.
func capLine(c *ui.Context, cp string) {
	ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
		ui.Icon(c, icCheck).Size(13, 13).TextColor(c.Theme().Accent)
		ui.Text(c, capName(cp)).FontSize(13)
	})
}

// pluginRow is one installed plugin in the list.
func (s *Shell) pluginRow(c *ui.Context, pal *palette, r host.Installed) {
	t := c.Theme()
	st, known := s.sidecars[r.Name]
	ui.Column(c).Key(r.Name).Padding(12, 16).Gap(8).BorderWidth(0, 0, 1, 0).BorderColor(pal.hairline).Children(func() {
		ui.Row(c).Gap(12).AlignItems(ui.Center).Children(func() {
			s.pluginMark(c, r.Name, 32)
			ui.Column(c).Grow(1).MinWidth(0).Gap(3).Children(func() {
				ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
					ui.Text(c, s.packageTitle(r.Name)).FontSize(13).FontWeight(500).SingleLine()
					tag(c, pal, r.Version)
				})
				ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
					stateMark(c, pal, stateMarkOf(r, st, known))
					ui.Text(c, stateText(r, st, known)+" · "+r.Name).FontSize(11.5).TextColor(t.TextMuted).SingleLine()
				})
			})
			if s.busy[r.Name] {
				ui.Spinner(c)
			}
			if flatButton(c, "打开").Clicked() {
				s.page = pagePlugin + r.Name
			}
			s.pluginActions(c, r, st, known)
		})
		if known && st.LastError != "" && st.State != sidecar.Running {
			ui.Text(c, st.LastError).FontSize(12).TextColor(t.Danger).Selectable().Padding(0, 0, 0, 44)
		}
	})
}

// pluginActions are the restart and uninstall buttons, the latter asking
// once more before it acts.
func (s *Shell) pluginActions(c *ui.Context, r host.Installed, st sidecar.Status, known bool) {
	busy := s.busy[r.Name]
	if r.Sidecar != "" && known && (st.State == sidecar.Crashed || st.State == sidecar.Stopped) {
		if flatButton(c, "重新启动").Disabled(busy).Clicked() && !busy {
			s.restart(r.Name)
		}
	}
	if s.confirm == r.Name {
		if flatButton(c, "不卸载").Clicked() {
			s.confirm = ""
		}
		if styledButton(c, "确认卸载", "danger").Clicked() {
			s.uninstall(r.Name)
		}
	} else if flatButton(c, "卸载").Disabled(busy).Clicked() && !busy {
		s.confirm = r.Name
	}
}

// pluginView is one plugin's page: its state, what it is allowed to do,
// and its settings pages.
func (s *Shell) pluginView(c *ui.Context, pal *palette, name string) {
	r, ok := s.installed(name)
	if !ok {
		s.openPlugins()
		s.settingsView(c, pal)
		return
	}
	t := c.Theme()
	st, known := s.sidecars[name]
	topBar(c, pal, func() {
		// 设置 / 插件 / the plugin: the plugins are a tab of the settings.
		back := ui.Row(c).Cursor(ui.CursorPointer).Label("设置 › 插件")
		back.Children(func() {
			txt := ui.Text(c, "设置 › 插件").FontSize(14).TextColor(t.TextMuted)
			if back.Hovered() {
				txt.TextColor(t.Text)
			}
		})
		if back.Clicked() {
			s.openPlugins()
		}
		ui.Text(c, "/").FontSize(14).TextColor(pal.subtle)
		ui.Text(c, s.packageTitle(name)).FontSize(14).Bold().Grow(1).SingleLine()
		if s.busy[name] {
			ui.Spinner(c)
		}
		s.pluginActions(c, r, st, known)
	})
	ui.Scroll(c).Grow(1).Children(func() {
		ui.Column(c).Padding(28, 40, 40).Gap(16).MaxWidth(720).Children(func() {
			if s.plan != nil && s.planFrom != "" {
				s.planCard(c, pal, s.plan)
			}
			settingsGroup(c, pal, "概况", func() {
				ui.Row(c).Padding(14, 16).Gap(12).AlignItems(ui.Center).BorderWidth(0, 0, 1, 0).BorderColor(pal.hairline).Children(func() {
					s.pluginMark(c, name, 40)
					ui.Column(c).Grow(1).MinWidth(0).Gap(4).Children(func() {
						ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
							ui.Text(c, s.packageTitle(name)).FontSize(15).FontWeight(600).SingleLine()
							tag(c, pal, r.Version)
						})
						ui.Text(c, name).FontSize(11.5).TextColor(t.TextMuted).Selectable()
					})
				})
				prefRow(c, pal, "状态", "", func() {
					ui.Column(c).Gap(8).Grow(1).MinWidth(0).Padding(4, 0, 0).Children(func() {
						ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
							stateMark(c, pal, stateMarkOf(r, st, known))
							ui.Text(c, stateText(r, st, known)).FontSize(13)
						})
						if known && st.LastError != "" && st.State != sidecar.Running {
							ui.Text(c, st.LastError).FontSize(12).TextColor(t.Danger).Selectable()
						}
						if known && st.Stderr != "" && st.State != sidecar.Running {
							ui.Text(c, st.Stderr).FontSize(11.5).Font(pal.mono).TextColor(t.TextMuted).Selectable().Padding(8, 10).Radius(6).Background(pal.code)
						}
					})
				})
				if len(r.Capabilities) > 0 {
					prefRow(c, pal, "权限", "安装时你确认过的能力。", func() {
						ui.Column(c).Gap(7).Padding(4, 0, 0).Children(func() {
							for _, cp := range r.Capabilities {
								capLine(c, cp)
							}
						})
					})
				}
			})
			// A conversation plugin's pages open on their own, as from its
			// conversation's title bar; the others are drawn here.
			if links := s.pageLinks(name); hasCap(r, "inbox") && len(links) > 0 {
				settingsGroup(c, pal, "页面", func() {
					if linkRow(c, pal, "inbox", icChat, "对话") {
						s.page = pageInbox + name
					}
					for _, pg := range links {
						if linkRow(c, pal, "page:"+pg.id, icFile, pg.title) {
							s.page = pageView + name + "#" + pg.id
						}
					}
				})
				return
			}
			for _, ct := range s.contributions(name, "settings_page") {
				s.settingsPageView(c, pal, name, ct, false, true)
			}
		})
	})
}

// linkRow is a row of a settings group that opens a page.
func linkRow(c *ui.Context, pal *palette, key string, ic *ui.SVG, label string) bool {
	t := c.Theme()
	r := ui.Row(c).Key(key).Padding(12, 16).Gap(10).AlignItems(ui.Center).BorderWidth(0, 0, 1, 0).BorderColor(pal.hairline).Cursor(ui.CursorPointer).Focusable().Label(label).Transition(fade)
	if r.Hovered() {
		r.Background(pal.hover)
	}
	r.Children(func() {
		ui.Icon(c, ic).Size(15, 15).TextColor(t.TextMuted)
		ui.Text(c, label).FontSize(13).Grow(1)
		ui.Icon(c, icForward).Size(14, 14).TextColor(pal.subtle)
	})
	return r.Clicked()
}

// pluginPageView is one settings page of a plugin as a page of its own,
// opened from the plugin's sidebar item: the page's title on top, then the
// page, without the plugin's overview.
func (s *Shell) pluginPageView(c *ui.Context, pal *palette, name, id string) {
	r, ok := s.installed(name)
	ct := s.settingsPage(name, id)
	if !ok || ct == nil {
		s.pluginView(c, pal, name)
		return
	}
	t := c.Theme()
	f := s.pluginForm(name, *ct)
	title := f.page.Title
	if title == "" {
		title = displayName(r.Name)
	}
	topBar(c, pal, func() {
		// 日常助手 / 提醒与日程: the plugin's name leads back to its
		// conversation (or its page when it has none).
		s.speakerMark(c, name, 22)
		back := ui.Row(c).Cursor(ui.CursorPointer).Label(s.pluginTitle(name))
		back.Children(func() {
			txt := ui.Text(c, s.pluginTitle(name)).FontSize(14).TextColor(t.TextMuted).SingleLine()
			if back.Hovered() {
				txt.TextColor(t.Text)
			}
		})
		if back.Clicked() {
			s.page = pagePlugin + name
			if hasCap(r, "inbox") {
				s.page = pageInbox + name
			}
		}
		ui.Text(c, "/").FontSize(14).TextColor(pal.subtle)
		ui.Text(c, title).FontSize(14).Bold().SingleLine().Shrink(1).MinWidth(0)
		ui.Spacer(c)
		if f.busy || s.busy[name] {
			ui.Spinner(c)
		}
		var others []pageLink
		for _, pg := range s.pageLinks(name) {
			if pg.id != id {
				others = append(others, pg)
			}
		}
		s.pageLinkBar(c, pal, name, others, "插件详情")
	})
	// What the plugin (a market) asks to install or update waits on the
	// user over its page, not scrolled away above the button clicked. A
	// card asking for many capabilities scrolls in its own region, so its
	// buttons stay reachable in a short window.
	if s.plan != nil && s.planFrom == name {
		ui.Column(c).Key("plan").Shrink(0).MaxHeightPercent(70).Children(func() {
			ui.Scroll(c).Shrink(1).MinHeight(0).Children(func() {
				ui.Column(c).Padding(16, 40, 4).Children(func() {
					// The width of the page's column under it (760 less its padding).
					ui.Column(c).MaxWidth(680).Children(func() { s.planCard(c, pal, s.plan) })
				})
			})
		})
	}
	ui.Scroll(c).Grow(1).Children(func() {
		col := ui.Column(c).Padding(28, 40, 40).Gap(16).MaxWidth(760)
		if f.page.Layout == "wide" {
			col.Padding(24, 28, 36).FillWidth().MaxWidth(1440)
		}
		col.Children(func() {
			s.settingsPageView(c, pal, name, *ct, false, false)
		})
	})
}

// settingsPage is the plugin's settings_page contribution id, nil if it has
// none by that id.
func (s *Shell) settingsPage(plugin, id string) *sidecar.Contribution {
	for _, ct := range s.contributions(plugin, "settings_page") {
		if ct.ID == id {
			return &ct
		}
	}
	return nil
}

// settingsPageView draws a plugin's declarative settings page as the
// settings page draws its own: a box, titled when titled, one block per
// section, fields as label-and-control rows, and the page's 保存 at its
// foot. Card sections follow the box as a grid of small cards. Narrow (the
// side panel) puts labels above their controls, buttons under the text and
// cards one under another.
func (s *Shell) settingsPageView(c *ui.Context, pal *palette, plugin string, ct sidecar.Contribution, narrow, titled bool) {
	t := c.Theme()
	f := s.pluginForm(plugin, ct)
	title := ""
	if titled {
		title = f.page.Title
		if title == "" {
			title = "设置"
		}
	}
	if f.page.flow() {
		s.flowPageView(c, pal, plugin, ct, f, narrow, title)
		return
	}
	editable := false
	var rows, cards []int
	for i, sec := range f.page.Sections {
		if sec.Display == "card" {
			cards = append(cards, i)
		} else {
			rows = append(rows, i)
		}
		for _, fd := range sec.Fields {
			if fd.Type != "button" {
				editable = true
			}
		}
	}
	if f.page.Submit != nil && !*f.page.Submit {
		editable = false
	}
	footer := editable || f.err != ""
	// The market lists its plugins by what can be done with them, its
	// address at the foot: set once, seldom looked at again.
	groups := marketGroups(plugin, ct.ID, f.page.Sections, cards)
	ui.Column(c).Key(ct.ID).Gap(16).Children(func() {
		if groups != nil {
			s.marketView(c, pal, plugin, ct.ID, f, groups, rows, narrow)
			return
		}
		if len(rows) > 0 || footer {
			settingsGroup(c, pal, title, func() {
				for _, i := range rows {
					ui.Column(c).Key(i).Children(func() {
						s.sectionView(c, pal, plugin, ct.ID, f, f.page.Sections[i], narrow)
					})
				}
				if !footer {
					return
				}
				ui.Row(c).Padding(12, 16).Gap(8).AlignItems(ui.Center).BorderWidth(0, 0, 1, 0).BorderColor(pal.hairline).Children(func() {
					switch {
					case f.err != "":
						ui.Text(c, f.err).FontSize(12.5).TextColor(t.Danger).Selectable().Grow(1).MinWidth(0)
					case f.status != "" && !f.dirty:
						ui.Text(c, f.status).FontSize(12.5).TextColor(t.TextMuted).Grow(1).MinWidth(0)
					default:
						ui.Spacer(c)
					}
					if f.busy {
						ui.Spinner(c)
					}
					if editable && primaryButton(c, "保存", !f.busy) {
						s.submit(plugin, ct.ID, f, "submit")
					}
				})
			})
		} else if title != "" {
			ui.Text(c, title).FontSize(13).Bold().Padding(0, 2)
		}
		if len(cards) == 0 {
			return
		}
		grid := ui.Row(c).Gap(12).Wrap().AlignItems(ui.Stretch)
		if narrow {
			grid = ui.Column(c).Gap(10)
		}
		grid.Children(func() {
			for _, i := range cards {
				s.sectionCard(c, pal, plugin, ct.ID, f, f.page.Sections[i], i, narrow)
			}
		})
	})
}

// marketView is the market's page: a line of how many plugins there are
// and how many have updates, the cards under a heading per group, then
// where the market reads its plugins from.
func (s *Shell) marketView(c *ui.Context, pal *palette, plugin, id string, f *settingsForm, groups []marketGroup, rows []int, narrow bool) {
	t := c.Theme()
	total := 0
	for _, g := range groups {
		total += len(g.cards)
	}
	if total > 0 {
		about := fmt.Sprintf("%d 个插件", total)
		if n := len(groups[0].cards); n > 0 {
			about += fmt.Sprintf(" · %d 个有更新", n)
		}
		if n := len(groups[2].cards); n > 0 {
			about += fmt.Sprintf(" · 已安装 %d 个", n)
		}
		ui.Text(c, about+"。安装和更新都会先请你确认它要的权限。").FontSize(13).TextColor(t.TextMuted).Padding(0, 2)
	}
	for gi, g := range groups {
		if len(g.cards) == 0 {
			continue
		}
		ui.Column(c).Key(fmt.Sprint("mg:", gi)).Gap(10).Padding(4, 0, 0).Children(func() {
			ui.Row(c).Gap(8).AlignItems(ui.Baseline).Padding(0, 2).Children(func() {
				ui.Text(c, g.title).FontSize(14).FontWeight(600)
				ui.Text(c, fmt.Sprint(len(g.cards))).FontSize(12).FontFeatures("tnum").TextColor(t.TextMuted)
				if g.about != "" {
					ui.Text(c, g.about).FontSize(12).TextColor(pal.subtle)
				}
			})
			grid := ui.Row(c).Gap(12).Wrap().AlignItems(ui.Stretch)
			if narrow {
				grid = ui.Column(c).Gap(10)
			}
			grid.Children(func() {
				for _, i := range g.cards {
					s.sectionCard(c, pal, plugin, id, f, f.page.Sections[i], i, narrow)
				}
			})
		})
	}
	if len(rows) == 0 {
		return
	}
	ui.Column(c).Key("source").Padding(8, 0, 0).Children(func() {
		settingsGroup(c, pal, "插件从哪里来", func() {
			for _, i := range rows {
				ui.Column(c).Key(i).Children(func() {
					s.sectionView(c, pal, plugin, id, f, f.page.Sections[i], narrow)
				})
			}
			if f.err != "" {
				ui.Row(c).Padding(12, 16).BorderWidth(0, 0, 1, 0).BorderColor(pal.hairline).Children(func() {
					ui.Text(c, f.err).FontSize(12.5).TextColor(t.Danger).Selectable()
				})
			}
		})
	})
}

// sectionCard is a card section: a small card with its icon, title,
// caption and a few lines of description, its buttons at the foot.
func (s *Shell) sectionCard(c *ui.Context, pal *palette, plugin, id string, f *settingsForm, sec settingsSection, key int, narrow bool) {
	t := c.Theme()
	card := ui.Column(c).Key(key).Gap(10).Padding(14).Radius(10).Border(1, pal.hairline).Background(pal.content)
	if !narrow {
		card.Width(216).MinHeight(150)
	}
	card.Children(func() {
		ui.Row(c).Gap(10).AlignItems(ui.Center).Children(func() {
			if logo := marketCardLogo(plugin, id, sec.Caption); logo != nil {
				pluginLogoTile(c, logo, 32)
			} else if ic := navIcons[sec.Icon]; ic != nil {
				iconTile(c, ic, 32)
			}
			ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
				ui.Text(c, sec.Title).FontSize(13.5).FontWeight(600).SingleLine().Ellipsis("…")
				if sec.Caption != "" {
					ui.Text(c, sec.Caption).FontSize(11).TextColor(pal.subtle)
				}
			})
		})
		if sec.Description != "" {
			ui.Text(c, sec.Description).FontSize(12).TextColor(t.TextMuted).MaxLines(3).Ellipsis("…")
		}
		ui.Spacer(c)
		ui.Row(c).Gap(8).Wrap().Children(func() {
			for _, fd := range sec.Fields {
				if fd.Type != "button" || f.values[fd.ID] == nil {
					continue
				}
				label := fd.Label
				if label == "" {
					label = fd.ID
				}
				if styledButton(c, label, fd.Style).Key(fd.ID).Disabled(f.busy).Clicked() && !f.busy {
					s.submit(plugin, id, f, fd.ID)
				}
			}
		})
	})
}

// sectionView is one section of a settings page. A section of only
// buttons is a single row, its text on the left and its buttons on the
// right, so lists of items (a market's plugins) read as a list.
func (s *Shell) sectionView(c *ui.Context, pal *palette, plugin, id string, f *settingsForm, sec settingsSection, narrow bool) {
	t := c.Theme()
	var inputs, buttons []settingsField
	for _, fd := range sec.Fields {
		if f.values[fd.ID] == nil {
			continue
		}
		switch fd.Type {
		case "button":
			buttons = append(buttons, fd)
		case "text", "textarea", "secretRef", "toggle", "select":
			inputs = append(inputs, fd)
		}
	}
	header := func() {
		// On a flow page each section is a box of its own, titled as one.
		size, weight := float32(13), 500
		if f.page.flow() {
			size, weight = 14, 600
		}
		if sec.Title != "" {
			ui.Row(c).Gap(8).Wrap().AlignItems(ui.Center).Children(func() {
				ui.Text(c, sec.Title).FontSize(size).FontWeight(weight)
				chips(c, pal, sec.Chips)
			})
		}
		if sec.Description != "" {
			ui.Text(c, sec.Description).FontSize(12).TextColor(t.TextMuted).Selectable()
		}
	}
	buttonRow := func() {
		for _, fd := range buttons {
			label := fd.Label
			if label == "" {
				label = fd.ID
			}
			if styledButton(c, label, fd.Style).Key(fd.ID).Disabled(f.busy).Clicked() && !f.busy {
				s.submit(plugin, id, f, fd.ID)
			}
		}
	}
	box := ui.Column(c).Padding(14, 16).Gap(12).BorderWidth(0, 0, 1, 0).BorderColor(pal.hairline)
	if narrow {
		box.Padding(12, 12).Gap(10)
	}
	if len(inputs) == 0 && !narrow {
		box.Children(func() {
			ui.Row(c).Gap(16).AlignItems(ui.Center).Children(func() {
				ui.Column(c).Grow(1).MinWidth(0).Gap(4).Children(header)
				ui.Row(c).Gap(8).Shrink(0).Children(buttonRow)
			})
		})
		return
	}
	box.Children(func() {
		if sec.Title != "" || sec.Description != "" {
			ui.Column(c).Gap(4).Children(header)
		}
		// One input besides switches shares its line with the section's
		// buttons: an address and 刷新, a time and 保存.
		var lone *settingsField
		for i, fd := range inputs {
			if fd.Type == "toggle" {
				continue
			}
			if lone != nil {
				lone = nil
				break
			}
			lone = &inputs[i]
		}
		inline := !narrow && lone != nil && lone.Type != "textarea" && len(buttons) > 0 && len(buttons) <= 2
		for _, fd := range inputs {
			var trailing func()
			if inline && fd.ID == lone.ID {
				trailing = buttonRow
			}
			if s.fieldView(c, pal, f, fd, narrow, trailing) && fd.Action != "" && !f.busy {
				s.submit(plugin, id, f, fd.Action)
			}
		}
		if len(buttons) > 0 && !inline {
			r := ui.Row(c).Gap(8).Wrap()
			if !narrow {
				r.Justify(ui.End)
			}
			r.Children(buttonRow)
		}
	})
}

// fieldView is one input field: its label and help on the left, the
// control on the right; a textarea takes the full width under its label.
// trailing, if any, draws after the control on its line. It reports an
// edit.
func (s *Shell) fieldView(c *ui.Context, pal *palette, f *settingsForm, fd settingsField, narrow bool, trailing func()) bool {
	t := c.Theme()
	v := f.values[fd.ID]
	label := fd.Label
	if label == "" {
		label = fd.ID
	}
	changed := false
	stacked := narrow || fd.Type == "textarea"
	var row ui.Element
	if stacked {
		row = ui.Column(c).Key(fd.ID).Gap(6)
	} else {
		row = ui.Row(c).Key(fd.ID).Gap(24).AlignItems(ui.Start)
	}
	row.Children(func() {
		lc := ui.Column(c).Gap(3)
		if !stacked {
			lc.Width(160).Shrink(0).Padding(7, 0, 0)
		}
		lc.Children(func() {
			ui.Text(c, label).FontSize(13)
			if fd.Help != "" {
				ui.Text(c, fd.Help).FontSize(11.5).TextColor(t.TextMuted)
			}
		})
		ui.Row(c).Grow(1).MinWidth(0).Gap(8).Children(func() {
			defer func() {
				if trailing != nil {
					trailing()
				}
			}()
			switch fd.Type {
			case "text":
				changed = ui.TextInput(c, &v.text).Placeholder(fd.Placeholder).Disabled(f.busy).Grow(1).Changed()
			case "textarea":
				lines := 8
				if narrow || f.page.flow() {
					lines = 4
				}
				changed = ui.TextArea(c, &v.text).Placeholder(fd.Placeholder).Label(label).Disabled(f.busy).Lines(lines, 24).Grow(1).Changed()
			case "secretRef":
				ph := "输入后保存，只存在系统凭据库里"
				if v.hasRef {
					ph = "已保存；输入新值可替换"
				}
				changed = ui.TextInput(c, &v.text).Password().Placeholder(ph).Disabled(f.busy).Grow(1).Changed()
			case "toggle":
				ui.Row(c).Grow(1).Justify(ui.End).Padding(4, 0, 0).Children(func() {
					changed = toggle(c, &v.on).Label(label).Disabled(f.busy).Changed()
				})
			case "select":
				sel := ui.Select(c, &v.text, optionLabels(fd.Options)).Disabled(f.busy)
				if narrow {
					sel.Grow(1)
				} else {
					sel.Width(260)
				}
				changed = sel.Changed()
			}
		})
	})
	if changed {
		f.dirty, f.status = true, ""
	}
	return changed
}

// inboxView is a plugin's conversation view, laid out as a task's: the
// messages in a centered column, what waits on the user and the message box
// pinned at the foot.
func (s *Shell) inboxView(c *ui.Context, pal *palette, name string) {
	t := c.Theme()
	r, ok := s.installed(name)
	if !ok {
		s.openPlugins()
		s.settingsView(c, pal)
		return
	}
	ch := s.chat(name)
	s.markRead(name)
	st, known := s.sidecars[name]
	topBar(c, pal, func() {
		s.speakerMark(c, name, 22)
		ui.Text(c, s.pluginTitle(name)).FontSize(14).Bold().SingleLine().Shrink(1).MinWidth(0)
		ui.Spacer(c)
		if !known || st.State != sidecar.Running {
			status(c, pal, stateMarkOf(r, st, known), stateText(r, st, known))
			ui.Box(c).Width(8)
		}
		// The plugin's own pages (reminders, memory…) are a click away.
		s.pageLinkBar(c, pal, name, s.pageLinks(name), "插件设置")
	})
	intro := s.inboxIntro(name)
	ui.Scroll(c).Grow(1).Children(func() {
		ui.Column(c).Padding(28, 32, 32).AlignItems(ui.Center).Children(func() {
			ui.Column(c).Width(720).MaxWidthPercent(100).Gap(16).Children(func() {
				for _, ct := range s.contributions(name, "card") {
					s.cardView(c, pal, name, s.contribCard(name, ct), "c:"+ct.ID)
				}
				if len(ch.entries) == 0 {
					s.introView(c, pal, name, intro, ch)
				}
				for i, e := range ch.entries {
					switch {
					case e.out != nil:
						s.outgoingView(c, pal, name, e.out, i)
					case e.item.Kind == "card":
						s.cardView(c, pal, name, e.item, i)
					default:
						ui.Column(c).Key(i).Children(func() {
							markdown.View(c, e.item.Text, pal.md)
						})
					}
				}
				if !ch.waiting.IsZero() && time.Since(ch.waiting) < replyWait {
					ui.Row(c).Key("waiting").Gap(8).AlignItems(ui.Center).Children(func() {
						ui.Spinner(c).Size(13, 13).TextColor(pal.running)
						ui.Text(c, s.pluginTitle(name)+" 正在处理…").FontSize(13).TextColor(t.TextMuted)
					})
				}
			})
		})
	})
	ui.Column(c).Padding(0, 32, 20).AlignItems(ui.Center).Children(func() {
		ui.Column(c).Width(720).MaxWidthPercent(100).Gap(10).Children(func() {
			for i, ask := range s.asksOf(name) {
				s.askCard(c, pal, ask, fmt.Sprint("ask:", i, ask.req.ID))
			}
			if intro != nil && len(intro.Suggestions) > 0 && len(ch.entries) > 0 {
				// The intro's examples stay at hand once the conversation started.
				ui.Row(c).Key("chips").Gap(6).Wrap().Children(func() {
					for i, sg := range intro.Suggestions {
						chip := ui.Row(c).Key(i).Padding(4, 11).Radius(13).Border(1, t.Border).Background(pal.content).Cursor(ui.CursorPointer).Focusable().Label(sg.Text).Tooltip(sg.Text).Transition(fade)
						if chip.Hovered() {
							chip.Background(pal.hover)
						}
						chip.Children(func() { ui.Text(c, sg.Label).FontSize(12).TextColor(t.TextMuted).SingleLine() })
						if chip.Clicked() {
							ch.input = sg.Text
						}
					}
				})
			}
			// The assistant reads files: they go with the next message.
			var controls func()
			if s.PickFiles != nil && name == s.assistantPlugin() {
				controls = func() {
					if iconButton(c, pal, icClip, "添加附件", false).Clicked() {
						s.attachFiles(name)
					}
					drop := -1
					for i, f := range ch.attached {
						if fileChip(c, pal, f.Name, i, true) {
							drop = i
						}
					}
					if drop >= 0 {
						ch.attached = slices.Delete(ch.attached, drop, drop+1)
					}
				}
			}
			messageBox(c, pal, &ch.input, "给"+s.pluginTitle(name)+"发消息…", 1, false, func(text string) {
				s.sendInbox(name, ch, text)
			}, nil, controls)
		})
	})
}

// pageLink is one of a plugin's settings pages, by its title.
type pageLink struct{ id, title string }

// pageLinks are the plugin's titled settings pages.
func (s *Shell) pageLinks(plugin string) []pageLink {
	var out []pageLink
	for _, ct := range s.contributions(plugin, "settings_page") {
		var pg struct {
			Title string `json:"title"`
		}
		if json.Unmarshal(ct.Raw, &pg) == nil && pg.Title != "" {
			out = append(out, pageLink{ct.ID, pg.Title})
		}
	}
	return out
}

// maxHeaderLinks is how many page links a header shows.
const maxHeaderLinks = 4

// pageLinkBar shows links to a plugin's pages and a way to its settings
// (labelled settings); past maxHeaderLinks the rest go under 更多 with it.
func (s *Shell) pageLinkBar(c *ui.Context, pal *palette, name string, links []pageLink, settings string) {
	shown := links
	if len(links) > maxHeaderLinks {
		shown = links[:maxHeaderLinks-1]
	}
	for _, pg := range shown {
		if quietButton(c, pal, pg.title).Key("page:" + pg.id).Clicked() {
			s.page = pageView + name + "#" + pg.id
		}
	}
	if len(shown) == len(links) {
		if iconButton(c, pal, icGear, settings, false).Clicked() {
			s.page = pagePlugin + name
		}
		return
	}
	iconButton(c, pal, icMore, "更多页面", false).PopoverMenuButton(func(m *ui.Menu) {
		for _, pg := range links[len(shown):] {
			if m.Item(pg.title).Chosen() {
				s.page = pageView + name + "#" + pg.id
			}
		}
		m.Separator()
		if m.Item(settings).Chosen() {
			s.page = pagePlugin + name
		}
	})
}

// quietButton is a text button of a title bar: muted, tinted on hover.
func quietButton(c *ui.Context, pal *palette, label string) ui.Element {
	t := c.Theme()
	b := ui.Row(c).Height(28).Padding(0, 10).AlignItems(ui.Center).Radius(6).Cursor(ui.CursorPointer).Focusable().Label(label).Transition(fade)
	col := t.TextMuted
	if b.Hovered() {
		b.Background(pal.hover)
		col = t.Text
	}
	b.Children(func() { ui.Text(c, label).FontSize(13).TextColor(col).SingleLine() })
	return b
}

// inboxIntroSpec is an inbox_intro contribution: what a plugin's empty
// conversation view says, and examples that fill the input.
type inboxIntroSpec struct {
	Title       string `json:"title"`
	Body        string `json:"body"`
	Suggestions []struct {
		Label string `json:"label"`
		Text  string `json:"text"`
	} `json:"suggestions"`
}

// inboxIntro is the plugin's first inbox_intro contribution, nil if none.
func (s *Shell) inboxIntro(plugin string) *inboxIntroSpec {
	for _, ct := range s.contributions(plugin, "inbox_intro") {
		var in inboxIntroSpec
		if json.Unmarshal(ct.Raw, &in) == nil {
			return &in
		}
	}
	return nil
}

// introView is an empty conversation view: the plugin's introduction and
// its examples, each filling the input.
func (s *Shell) introView(c *ui.Context, pal *palette, name string, in *inboxIntroSpec, ch *chat) {
	t := c.Theme()
	ui.Column(c).Key("intro").Padding(32, 0, 8).Gap(12).Children(func() {
		s.speakerMark(c, name, 44)
		if in == nil {
			ui.Text(c, "在下面输入，消息会交给 "+s.pluginTitle(name)+"。").FontSize(14).TextColor(t.TextMuted)
			return
		}
		title := in.Title
		if title == "" {
			title = s.pluginTitle(name)
		}
		ui.Text(c, title).FontSize(22).FontWeight(650).Padding(4, 0, 0)
		if in.Body != "" {
			ui.Column(c).Children(func() { markdown.View(c, in.Body, pal.md) })
		}
		if len(in.Suggestions) == 0 {
			return
		}
		ui.Text(c, "试试这样说").FontSize(11.5).FontWeight(500).TextColor(t.TextMuted).Padding(8, 0, 0)
		ui.Row(c).Gap(10).Wrap().Children(func() {
			for i, sg := range in.Suggestions {
				card := ui.Column(c).Key(i).Width(355).MaxWidthPercent(100).Gap(4).Padding(12, 14).Radius(12).Border(1, t.Border).Background(pal.content).Cursor(ui.CursorPointer).Focusable().Label(sg.Label).Transition(fade)
				if card.Hovered() {
					card.Border(1, t.Accent.Alpha(0.45)).Background(pal.hover)
				}
				card.Children(func() {
					ui.Text(c, sg.Label).FontSize(13).FontWeight(600).SingleLine()
					ui.Text(c, sg.Text).FontSize(12.5).TextColor(t.TextMuted).MaxLines(2).Ellipsis("…")
				})
				if card.Clicked() {
					ch.input = sg.Text
				}
			}
		})
	})
}

func (s *Shell) outgoingView(c *ui.Context, pal *palette, plugin string, o *outgoing, key int) {
	t := c.Theme()
	ui.Column(c).Key(key).Gap(4).AlignItems(ui.End).Children(func() {
		ui.Text(c, o.text).FontSize(14).Selectable().Padding(10, 15).Radius(18).Background(pal.userMsg).MaxWidth(540)
		if len(o.files) > 0 {
			ui.Row(c).Gap(6).Wrap().Justify(ui.End).MaxWidth(540).Children(func() {
				for i, f := range o.files {
					fileChip(c, pal, f.Name, i, false)
				}
			})
		}
		switch o.state {
		case outSending:
			ui.Text(c, "发送中…").FontSize(12).TextColor(t.TextMuted)
		case outFailed:
			ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
				ui.Text(c, "未送达").FontSize(12).TextColor(t.Danger)
				if flatButton(c, "重发").Clicked() {
					s.deliver(plugin, o)
				}
			})
		}
	})
}

// fileChip is an attached file's name, with a button to drop it when
// removable; it reports that button's click.
func fileChip(c *ui.Context, pal *palette, name string, key int, removable bool) bool {
	t := c.Theme()
	removed := false
	ui.Row(c).Key(key).Gap(5).Padding(3, 8).Radius(10).Border(1, t.Border).Background(pal.content).AlignItems(ui.Center).MinWidth(0).Shrink(1).Children(func() {
		ui.Icon(c, icFile).Size(12, 12).TextColor(t.TextMuted)
		ui.Text(c, name).FontSize(12).TextColor(t.TextMuted).SingleLine().Shrink(1).MinWidth(0).MaxWidth(180).Tooltip(name)
		if removable && smallIconButton(c, pal, icX, "移除 "+name).Clicked() {
			removed = true
		}
	})
	return removed
}

func (s *Shell) cardView(c *ui.Context, pal *palette, plugin string, it *inboxItem, key any) {
	t := c.Theme()
	ui.Column(c).Key(key).Gap(8).Padding(14, 16).Radius(12).Border(1, t.Border).Background(pal.content).Children(func() {
		if it.Card.Title != "" {
			ui.Text(c, it.Card.Title).FontSize(13.5).Bold()
		}
		if it.Card.Body != "" {
			markdown.View(c, it.Card.Body, pal.md)
		}
		if len(it.Card.Actions) > 0 {
			ui.Row(c).Gap(8).Padding(4, 0, 0).AlignItems(ui.Center).Children(func() {
				for _, a := range it.Card.Actions {
					if styledButton(c, a.Label, a.Style).Key(a.ID).Disabled(it.busy != "").Clicked() && it.busy == "" {
						s.cardAction(plugin, it, a.ID)
					}
				}
				if it.busy != "" {
					ui.Spinner(c)
				}
			})
		}
		if it.err != "" {
			ui.Text(c, it.err).FontSize(12.5).TextColor(t.Danger)
		}
	})
}

// styledButton is a button in one of the schema's styles.
func styledButton(c *ui.Context, label, style string) ui.Element {
	switch style {
	case "primary":
		return ui.PrimaryButton(c, label)
	case "danger":
		return dangerButton(c, label)
	}
	return flatButton(c, label)
}
