package shell

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/host"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/sidecar"
)

func stateText(r host.Installed, st sidecar.Status, known bool) string {
	if r.Incomplete {
		return tx("安装未完成，请卸载后重装")
	}
	if r.Sidecar == "" {
		return tx("无后台进程")
	}
	if !known {
		return tx("未启动")
	}
	switch st.State {
	case sidecar.Starting:
		return tx("启动中")
	case sidecar.Running:
		return tx("运行中")
	case sidecar.Backoff:
		return fmt.Sprintf(tx("崩溃后等待重启（第 %d 次）"), st.Crashes)
	case sidecar.Crashed:
		return tx("崩溃次数过多，已停止")
	case sidecar.Stopped:
		return tx("已停止")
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
	if name != "" && name == s.assistantPlugin() {
		s.indexPicture(c, size)
		return
	}
	if b := s.face(name); b != nil {
		avatar(c, b, size)
		return
	}
	s.pluginMark(c, name, size)
}

// pluginMark is a plugin's own picture beside its package name: Index's
// face for her assistant (installed, or the first-party one in the market),
// whatever picture its package carries, so she has one mark everywhere; else
// its package avatar, its brand PNG (market CLI), a coding agent's one face,
// its first-party SVG mark, a CLI icon for -cli packages, or a tinted
// monogram.
func (s *Shell) pluginMark(c *ui.Context, name string, size float32) {
	if name != "" && (name == s.assistantPlugin() || name == dailySource) {
		s.indexPicture(c, size)
		return
	}
	if b := s.avatars[name]; b != nil {
		avatar(c, b, size)
		return
	}
	if logo := marketLogos[name]; logo != nil {
		pluginLogoTile(c, logo, size)
		return
	}
	if id := pluginAgentLogoID(name); id != "" {
		s.agentFace(c, id, size)
		return
	}
	if spec, ok := pluginBrandIcons[name]; ok {
		tintedIconTile(c, spec.svg, spec.col, size)
		return
	}
	if strings.HasSuffix(displayName(name), "-cli") {
		tintedIconTile(c, icMarkCLI, pluginColor(name), size)
		return
	}
	if name != "" {
		pluginMonogramTile(c, name, size)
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
	ui.Text(c, text).FontSize(12.5).TextColor(t.Danger).Selectable().Padding(8, 12).Radius(8).Background(t.Danger.Alpha(0.08))
}

// installedPlugins is what is really installed: a legacy failed install's
// record is not one, and it is not on any list.
func (s *Shell) installedPlugins() []host.Installed {
	out := make([]host.Installed, 0, len(s.plugins))
	for _, r := range s.plugins {
		if !r.Incomplete {
			out = append(out, r)
		}
	}
	return out
}

// openPlugins shows the unified 插件 page (installed and available plugins).
func (s *Shell) openPlugins() {
	s.page = PagePlugins
}

// installMarket installs the bundled market plugin: with nothing installed
// there is nothing to browse, so this is the page's one action. The window
// keeps a spinner and the page's words while it runs.
func (s *Shell) installMarket() {
	if s.planBusy {
		return
	}
	s.planBusy, s.planErr = true, ""
	go func() {
		_, err := s.App.ReinstallBundledPlugin(context.Background(), marketPlugin)
		s.reloadPlugins()
		s.post(func() {
			s.planBusy = false
			if err != nil {
				s.planErr = tx("插件市场没有装成：") + describeInstall(err)
			}
		})
	}()
}

// Use the same actionable update cards as the market, even before the
// plugins page has been opened. Install-only and incompatible cards do not count.
func (s *Shell) pluginUpdatesAvailable() bool {
	ct, ok := s.contribs[marketPlugin+"#market"]
	if !ok || ct.Type != "settings_page" {
		return false
	}
	for _, sec := range s.pluginForm(marketPlugin, ct).page.Sections {
		if sec.Display == "card" && marketButton(sec, "更新") {
			return true
		}
	}
	return false
}

// pluginsPageView is the unified 插件 page: installed plugins (status, open,
// restart, uninstall), available/updatable plugins from the market plugin,
// file install, and the market's index source settings.
func (s *Shell) pluginsPageView(c *ui.Context, pal *palette) {
	t := c.Theme()

	// Collect market sections when @precinct/dovetail's market page is registered.
	var (
		marketCT     *sidecar.Contribution
		marketForm   *settingsForm
		marketRows   []int
		updateCards  []int
		installCards []int
		compatCards  []int
		marketTotal  int
		marketBroken bool
	)
	if ct := s.settingsPage(marketPlugin, "market"); ct != nil {
		marketCT = ct
		marketForm = s.pluginForm(marketPlugin, *ct)
		var cards []int
		for i, sec := range marketForm.page.Sections {
			if sec.Display == "card" {
				cards = append(cards, i)
			} else {
				marketRows = append(marketRows, i)
			}
		}
		groups := marketGroups(marketPlugin, ct.ID, marketForm.page.Sections, cards)
		if len(groups) >= 4 {
			updateCards = groups[0].cards
			installCards = groups[1].cards
			compatCards = groups[3].cards
			for _, g := range groups {
				marketTotal += len(g.cards)
			}
		}
		marketBroken = marketIndexError(marketForm.page) || indexReadFailed(marketForm.err)
	}

	pageHeader(c, pal, head{mark: func() { headIcon(c, icPuzzle) }, title: tx("插件"), actions: func() {
		if s.planBusy || (marketForm != nil && marketForm.busy) {
			ui.Spinner(c)
		}
		s.pluginCheckButton(c, marketForm)
		if s.localExtensions() && button(c, btnSecondary, tx("来源与开发")).Clicked() {
			s.page = extensionTools
		}
		if usableButton(c, btnSecondary, tx("从文件安装…"), !s.planBusy).Clicked() && !s.planBusy {
			s.pickPlugin()
		}
	}})

	// Nothing installed and no market to browse: one empty state, not a
	// card per filter with a button each, centered in the empty sheet.
	// The way to install is the one in the title bar.
	if len(s.installedPlugins()) == 0 && marketCT == nil {
		ui.Column(c).Grow(1).MinHeight(0).AlignItems(ui.Center).Justify(ui.Center).Children(func() {
			body := tx("插件市场是 Alcove 自带的插件商店，装上它就能一键安装插件。")
			if _, ok := s.installed(marketPlugin); ok {
				body = tx("插件市场正在启动，或者暂时没有能装的插件。稍等一下，或者从文件装自己的插件包。")
				emptyState(c, tx("还没有装插件"), body, nil)
				return
			}
			emptyState(c, tx("先装插件市场"), body, func() {
				busy := s.planBusy
				if usableButton(c, btnPrimary, tx("安装插件市场"), !busy).Clicked() && !busy {
					s.installMarket()
				}
				if busy {
					ui.Spinner(c)
				}
			})
			if s.planErr != "" {
				ui.Column(c).MaxWidth(480).Children(func() { errorNote(c, s.planErr) })
			}
		})
		return
	}

	columnPage(c, pal, wideW, func() {
		ui.Row(c).Gap(12).AlignItems(ui.Center).Wrap().Children(func() {
			ui.Row(c).Key("plugin-filter").Gap(8).Shrink(0).FocusGroup(ui.Horizontal).Label(tx("插件筛选")).Children(func() {
				for i, label := range []string{tx("全部"), tx("已安装"), tx("未安装")} {
					if filterPill(c, pal, i, label, s.pluginFilter == i) {
						s.pluginFilter = i
					}
				}
			})
			parts := []string{fmt.Sprintf(tx("已安装 %d 个"), len(s.installedPlugins()))}
			if marketCT != nil {
				parts = append(parts, fmt.Sprintf(tx("未安装 %d 个"), len(installCards)+len(compatCards)))
				if len(updateCards) > 0 {
					parts = append(parts, fmt.Sprintf(tx("%d 个有更新"), len(updateCards)))
				}
			}
			ui.Text(c, strings.Join(parts, " · ")).FontSize(13).TextColor(t.TextMuted)
		})

		s.pluginCheckResult(c, marketForm, "", true)
		if s.planErr != "" {
			errorNote(c, s.planErr)
		}
		if marketCT != nil && marketBroken {
			s.marketIndexNotice(c, pal)
		}

		showInstalled := s.pluginFilter == 0 || s.pluginFilter == 1
		showAvailable := s.pluginFilter == 0 || s.pluginFilter == 2

		// The sections touch: each is closed by its own hairline.
		ui.Column(c).Children(func() {
			if showInstalled && marketCT != nil && len(updateCards) > 0 {
				s.marketCardGroup(c, pal, "mg:0", tx("有更新"), "", marketPlugin, marketCT.ID, marketForm, updateCards, marketBroken)
			}
			if showInstalled {
				s.installedSection(c, pal)
			}
			if !showAvailable {
				return
			}
			if marketCT == nil {
				s.marketUnavailableGroup(c, pal)
				return
			}
			if len(installCards) > 0 {
				s.marketCardGroup(c, pal, "mg:1", tx("未安装"), tx("安装和更新都会先请你确认它要的权限"), marketPlugin, marketCT.ID, marketForm, installCards, marketBroken)
			} else if !marketBroken {
				msg := tx("当前插件市场没有可安装的插件")
				if marketTotal > 0 {
					msg = tx("市场里的插件都已安装")
				}
				splitSection(c, pal, "plugins:available-empty", tx("未安装"), 0, func() { pluginNote(c, pal, msg, nil) })
			}
			if len(compatCards) > 0 {
				s.marketCardGroup(c, pal, "mg:3", tx("需要更新 Alcove"), tx("这些插件要新版 Alcove 才能装"), marketPlugin, marketCT.ID, marketForm, compatCards, marketBroken)
			}
		})

		// Where the market reads its plugins from, at the foot.
		if showAvailable && marketCT != nil {
			s.marketSourceGroup(c, pal, marketPlugin, marketCT.ID, marketForm, marketRows, false, marketBroken)
		}
	})
}

// pluginNote is the one line of a section with no plugin to list, and the way
// on from there.
func pluginNote(c *ui.Context, pal *palette, text string, action func()) {
	ui.Row(c).MinHeight(pal.boardRowH).Padding(4, 8).Gap(12).AlignItems(ui.Center).Children(func() {
		ui.Text(c, text).FontSize(13).LineHeight(1.5).TextColor(c.Theme().TextMuted).Grow(1).Basis(0).MinWidth(0)
		if action != nil {
			action()
		}
	})
}

// pluginEntry is one plugin in a section of the 插件 page, installed or not:
// its mark, its name in the serif, its package and version, a line on what it
// does, and its actions at the right end.
type pluginEntry struct {
	key, pkg, title string
	facts, about    string
	status          func() // before the facts: how it runs
	actions         func()
	foot            func() // under the rest: what went wrong, what is asked
	open            func() // nil for one with no page here yet
}

// pluginPairMin is the narrowest section two plugins stand side by side in:
// each needs its mark, its buttons and a name that can be read between them.
const pluginPairMin float32 = 680

// pluginEntries lays a section's plugins out in pairs, one under another
// where the page is narrow.
func (s *Shell) pluginEntries(c *ui.Context, pal *palette, list []pluginEntry) {
	grid := ui.Column(c)
	cols := 1
	if grid.LayoutBounds().W >= pluginPairMin {
		cols = 2
	}
	grid.Children(func() {
		for i := 0; i < len(list); i += cols {
			ui.Row(c).Key(i).Gap(24).AlignItems(ui.Stretch).Children(func() {
				for j := i; j < i+cols; j++ {
					ui.Column(c).Key(j).Grow(1).Basis(0).MinWidth(0).Children(func() {
						if j < len(list) {
							s.pluginEntryView(c, pal, list[j], i == 0)
						}
					})
				}
			})
		}
	})
}

func (s *Shell) pluginEntryView(c *ui.Context, pal *palette, e pluginEntry, first bool) {
	t := c.Theme()
	r := lineRow(c, pal, e.key, first).Padding(12, 8).Grow(1).AlignItems(ui.Start)
	if e.open != nil {
		r.Cursor(ui.CursorPointer).Focusable().Label(e.title)
	}
	r.Children(func() {
		s.pluginMark(c, e.pkg, 32)
		ui.Column(c).Grow(1).Basis(0).MinWidth(0).Gap(4).Children(func() {
			// The buttons share the name's line only, so what is under it has
			// the width of the row however many there are.
			ui.Row(c).MinHeight(btnS.h).Gap(8).AlignItems(ui.Center).Children(func() {
				heading(c, e.title, headingCard).SingleLine().Ellipsis("…").Grow(1).Basis(0).MinWidth(0).Tooltip(e.title)
				ui.Row(c).Gap(8).Shrink(0).AlignItems(ui.Center).Children(e.actions)
			})
			ui.Row(c).Gap(4).AlignItems(ui.Center).Children(func() {
				if e.status != nil {
					e.status()
				}
				ui.Text(c, e.facts).FontSize(11.5).FontFeatures("tnum").TextColor(pal.subtle).SingleLine().Ellipsis("…").Shrink(1).MinWidth(0).Tooltip(e.facts)
			})
			if e.about != "" {
				ui.Text(c, e.about).FontSize(12.5).LineHeight(1.5).TextColor(t.TextMuted).MaxLines(2).Ellipsis("…").Tooltip(e.about)
			}
			if e.foot != nil {
				e.foot()
			}
		})
	})
	if e.open != nil && r.Clicked() {
		e.open()
	}
}

// openPluginDetail shows a plugin's page as reached from the 插件 page.
func (s *Shell) openPluginDetail(name string) {
	s.pluginBackPage, s.pluginBackName = "", ""
	s.page = pagePlugin + name
}

// installedSection is what is installed here: how each runs, and the ways to
// open, start and uninstall it.
func (s *Shell) installedSection(c *ui.Context, pal *palette) {
	installed := s.installedPlugins()
	splitSection(c, pal, "plugins:installed", tx("已安装"), len(installed), func() {
		if len(installed) == 0 {
			// Nothing installed yet: a sentence on what will appear; the
			// install itself is the title bar's.
			pluginNote(c, pal, tx("还没有装插件。装一个，它的页面就在左边出现。"), func() {
				if _, ok := s.installed(marketPlugin); ok && smallButton(c, btnGhost, tx("打开插件市场")).Clicked() {
					s.page = pagePlugin + marketPlugin
				}
			})
			return
		}
		list := make([]pluginEntry, 0, len(installed))
		for _, r := range installed {
			list = append(list, s.installedEntry(c, pal, r))
		}
		s.pluginEntries(c, pal, list)
	})
}

// marketCardGroup is a section of the market's plugins: those to update, to
// install, or waiting for a newer Alcove.
func (s *Shell) marketCardGroup(c *ui.Context, pal *palette, key, title, about, plugin, id string, f *settingsForm, cards []int, broken bool) {
	splitSection(c, pal, key, title, len(cards), func() {
		if about != "" {
			pluginNote(c, pal, about, nil)
		}
		list := make([]pluginEntry, 0, len(cards))
		for _, i := range cards {
			sec := f.page.Sections[i]
			if broken {
				sec = withoutIndexError(sec)
			}
			list = append(list, s.marketEntry(c, plugin, id, f, sec, fmt.Sprint("card:", i)))
		}
		s.pluginEntries(c, pal, list)
	})
}

// marketEntry is a market card as a plugin of the list. The name is the one
// the interface calls the plugin by, unless the card carries its own.
func (s *Shell) marketEntry(c *ui.Context, plugin, id string, f *settingsForm, sec settingsSection, key string) pluginEntry {
	name := marketCardPackage(plugin, id, sec.Caption)
	e := pluginEntry{key: key, pkg: name, title: sec.Title, about: sec.Description,
		facts: strings.Join(strings.Split(strings.TrimSpace(sec.Caption), "\n"), " · ")}
	if name != "" && (sec.Title == "" || sec.Title == displayName(name)) {
		e.title = s.packageTitle(name)
	}
	if _, ok := s.installed(name); ok {
		e.open = func() { s.openPluginDetail(name) }
	}
	e.actions = func() {
		for _, fd := range sec.Fields {
			if fd.Type == "button" && f.values[fd.ID] != nil {
				// A row holds no main action: a list of 安装 is a list of
				// equals, and none of them is what the page is for.
				s.schemaButton(c, plugin, id, f, fd, btnS, false)
			}
		}
	}
	return e
}

// marketUnavailableGroup explains why uninstalled plugins from the market are
// not listed yet (market plugin starting, stopped/crashed, or not installed).
func (s *Shell) marketUnavailableGroup(c *ui.Context, pal *palette) {
	splitSection(c, pal, "plugins:market-unavailable", tx("未安装"), -1, func() {
		r, hasMarket := s.installed(marketPlugin)
		if !hasMarket {
			// No market: say what that means, and how to get plugins anyway
			// (the title bar's 从文件安装…).
			pluginNote(c, pal, tx("这台机器上还没有插件市场，所以这里看不到能装的插件。装市场就能在这里挑，自己的插件包用右上角的「从文件安装…」装上。"), nil)
			return
		}
		st, known := s.sidecars[r.Name]
		if known && (st.State == sidecar.Crashed || st.State == sidecar.Stopped) {
			pluginNote(c, pal, tx("插件市场未运行，启动后可浏览未安装的插件。"), func() {
				s.pluginRestart(c, r, st, known)
			})
			return
		}
		pluginNote(c, pal, tx("插件市场正在启动，稍后可浏览未安装的插件…"), nil)
	})
}

// planDialog shows a plugin install or update confirmation as a centered
// modal dialog over the window rather than pushing page content down.
func (s *Shell) planDialog(c *ui.Context, pal *palette) {
	plan := s.plan
	if plan == nil {
		return
	}
	t := c.Theme()
	p := plan.Package
	verb, title := tx("安装"), fmt.Sprintf(tx("安装 %s？"), s.packageTitle(p.Name))
	if r := plan.Replaces; r != nil {
		verb, title = tx("更新"), fmt.Sprintf(tx("更新 %s？"), s.packageTitle(p.Name))
	}
	// A bundled install may itself be waiting for this answer.
	canAnswer := !s.planBusy || s.planAnswer != nil
	open := true
	ui.DialogBase(c, &open, func(backdrop, panel ui.Element) {
		backdrop.Background(black.Alpha(0.28)).AlignItems(ui.Center).Justify(ui.Center).Padding(24)
		panel.Key("plan-dialog").Width(520).MaxWidthPercent(90).MaxHeightPercent(80).Radius(14).
			Background(pal.content).Border(1, pal.hairline).
			Shadow(0, 24, 60, -12, black.Alpha(0.3)).Clip().Label(title)
		ui.Row(c).Gap(12).Padding(16, 20, 12).AlignItems(ui.Center).Children(func() {
			s.pluginMark(c, p.Name, 36)
			ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
				heading(c, title, headingCard)
				signed, col := tx("签名有效"), pal.done
				if plan.SignedBy < 0 {
					signed, col = tx("未签名（只在开发模式下允许）"), pal.waiting
				}
				if s.planFrom != "" {
					signed = fmt.Sprintf(tx("由「%s」发起 · %s"), s.packageTitle(s.planFrom), signed)
				}
				ui.Row(c).Gap(4).AlignItems(ui.Center).Children(func() {
					dot(c, col)
					ui.Text(c, signed).FontSize(11.5).TextColor(t.TextMuted)
				})
			})
		})
		ui.Scroll(c).Shrink(1).MinHeight(0).Children(func() {
			ui.Column(c).Gap(12).Padding(0, 20, 16).Children(func() {
				s.extensionReview(c, plan)
				if p.Description != "" {
					ui.Text(c, p.Description).FontSize(13)
				}
				if p.Alcove != nil && len(p.Alcove.Capabilities) > 0 {
					well(c, pal).Gap(8).Padding(12, 12).Children(func() {
						ui.Text(c, tx("它会")).FontSize(11.5).FontWeight(500).TextColor(t.TextMuted)
						for _, cp := range p.Alcove.Capabilities {
							capLine(c, cp)
						}
					})
				}
				for _, pr := range plan.Problems {
					errorNote(c, pr.Message)
				}
			})
		})
		ui.Row(c).Gap(8).Padding(12, 20).Justify(ui.End).BorderWidth(1, 0, 0, 0).BorderColor(pal.hairline).Children(func() {
			if usableButton(c, btnSecondary, tx("取消"), canAnswer).Clicked() && canAnswer {
				s.cancelPlan()
			}
			if usableButton(c, btnPrimary, verb, plan.OK() && canAnswer).Clicked() {
				s.installPlan()
			}
		})
	})
	if !open && canAnswer && s.plan == plan {
		s.cancelPlan()
	}
}

// capLine is one thing a plugin may do, with a check mark.
func capLine(c *ui.Context, cp string) {
	ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
		ui.Icon(c, icCheck).Size(13, 13).TextColor(c.Theme().Accent)
		ui.Text(c, capName(cp)).FontSize(13)
	})
}

// installedEntry is one installed plugin in the list.
func (s *Shell) installedEntry(c *ui.Context, pal *palette, r host.Installed) pluginEntry {
	t := c.Theme()
	st, known := s.sidecars[r.Name]
	facts := "· " + r.Name
	if r.Version != "" {
		facts += " · " + r.Version
	}
	return pluginEntry{
		key: r.Name, pkg: r.Name, title: s.packageTitle(r.Name), facts: facts, about: s.pluginAbout(r.Name),
		status: func() {
			stateMark(c, pal, stateMarkOf(r, st, known))
			ui.Text(c, stateText(r, st, known)).FontSize(11.5).TextColor(t.TextMuted).SingleLine().Shrink(0)
		},
		actions: func() {
			if s.busy[r.Name] {
				ui.Spinner(c)
			}
			if smallButton(c, btnGhost, tx("打开")).Clicked() {
				s.openPluginDetail(r.Name)
			}
			s.pluginRestart(c, r, st, known)
			s.pluginUninstall(c, r, btnGhost)
		},
		foot: func() {
			if known && st.LastError != "" && st.State != sidecar.Running {
				ui.Text(c, st.LastError).FontSize(12).TextColor(dangerInk(t)).Selectable()
			}
			if s.confirm == r.Name {
				if warn := s.orgUninstallWarning(r.Name); warn != "" {
					ui.Text(c, warn).FontSize(12).LineHeight(1.5).TextColor(dangerInk(t))
				}
			}
		},
		open: func() { s.openPluginDetail(r.Name) },
	}
}

// pluginRestart is the way to start a plugin that is stopped or crashed,
// beside its state in a row or its page's title bar.
func (s *Shell) pluginRestart(c *ui.Context, r host.Installed, st sidecar.Status, known bool) {
	busy := s.busy[r.Name]
	if r.Sidecar != "" && known && (st.State == sidecar.Crashed || st.State == sidecar.Stopped) {
		if smallUsableButton(c, btnSecondary, tx("重新启动"), !busy).Clicked() && !busy {
			s.restart(r.Name)
		}
	}
}

// pluginUninstall is the one destructive action a plugin has, in 朱砂, and
// it asks once more in its own words before it acts.
func (s *Shell) pluginUninstall(c *ui.Context, r host.Installed, level btnLevel) {
	if r.Name == marketPlugin {
		return // see pluginDanger
	}
	busy := s.busy[r.Name]
	if s.confirm == r.Name {
		if smallButton(c, btnSecondary, tx("不卸载")).Clicked() {
			s.confirm = ""
		}
		if smallButton(c, btnDanger, tx("确认卸载")).Clicked() {
			s.uninstall(r.Name)
		}
		return
	}
	// In a row the way in is 朱砂 at the small rung, waiting for 确认卸载;
	// on the page's foot it is the level that place asks for.
	if level == btnGhost {
		if removalButtonIf(c, tx("卸载"), !busy).Clicked() && !busy {
			s.confirm = r.Name
		}
		return
	}
	if usableButton(c, level, tx("卸载"), !busy).Clicked() && !busy {
		s.confirm = r.Name
	}
}

// pluginView is one plugin's page: its state, what it is allowed to do,
// and its settings pages.
func (s *Shell) pluginView(c *ui.Context, pal *palette, name string) {
	r, ok := s.installed(name)
	if !ok {
		s.openPlugins()
		return
	}
	t := c.Theme()
	st, known := s.sidecars[name]
	var marketForm *settingsForm
	if ct := s.settingsPage(marketPlugin, "market"); ct != nil {
		marketForm = s.pluginForm(marketPlugin, *ct)
	}
	// The parent is where the page was opened from: 插件, or the page
	// that sent here.
	backLabel := tx("插件")
	if s.pluginBackPage != "" && s.pluginBackName != "" {
		backLabel = s.pluginBackName
	}
	back := crumb{label: backLabel, open: func() {
		if s.pluginBackPage != "" {
			s.page, s.prefs.tab = s.pluginBackPage, s.pluginBackTab
			s.pluginBackPage, s.pluginBackName = "", ""
		} else {
			s.openPlugins()
		}
	}}
	parents := []crumb{back}
	title := s.packageTitle(name)
	// A plugin the market lists sits under the market's own page, so the
	// detail reads 插件 › 插件市场 › <name> and not the same trail as the
	// list itself. The market's own detail ends on 详情: its name is the
	// page it stands for.
	if s.pluginBackPage == "" && marketForm != nil {
		if nav := s.marketNav(); nav != nil && (name == marketPlugin || marketHasCard(marketForm.page, name)) {
			nav := *nav
			parents = append(parents, crumb{label: tx("插件市场"), open: func() { s.page = nav.page }})
			if name == marketPlugin {
				title = tx("详情")
			}
		}
	}
	pageHeader(c, pal, head{mark: func() { s.pluginMark(c, name, headFace) }, parents: parents, title: title, actions: func() {
		if s.busy[name] {
			ui.Spinner(c)
		}
		s.pluginRestart(c, r, st, known)
	}})
	// The page's one reading column, as settings and a plugin's own pages
	// have: at a narrower one its few cards floated half-width in an empty
	// sheet.
	columnPage(c, pal, colW, func() {
		if r.Source != "" {
			ui.Text(c, fmt.Sprintf(tx("来源 · %s"), r.Source)).FontSize(12).Selectable()
		}
		s.extensionOptions(c, pal, r)
		// What the plugin is for comes first: its name and state, one line on
		// what it does, the pages it brings and what it may do. Its settings
		// wait below, or on the pages themselves.
		// The update the market offers, if any, and the build it brings:
		// the version line says it once (0.1.0 → 0.1.1), so the facts line
		// under the card (最新 … · 已安装 …) does not say it again.
		facts, offer := "", ""
		if marketForm != nil {
			facts, offer = pluginUpdateOffer(marketForm.page, name, s.pluginCheck != nil)
		}
		latest := ""
		if m := latestVersion.FindStringSubmatch(facts); offer != "" && m != nil && m[1] != r.Version {
			latest = m[1]
		}
		settingsGroup(c, pal, "", func() {
			ui.Row(c).Padding(12, 16).Gap(12).AlignItems(ui.Center).Children(func() {
				s.pluginMark(c, name, 36)
				ui.Column(c).Grow(1).MinWidth(0).Gap(4).Children(func() {
					ui.Row(c).Gap(8).Wrap().AlignItems(ui.Center).Children(func() {
						// The header's last crumb names the plugin; the card
						// names it again only where the crumb does not (the
						// market's own detail, which ends on 详情).
						if title != s.packageTitle(name) {
							heading(c, s.packageTitle(name), headingCard).SingleLine()
						}
						switch {
						case latest != "":
							ui.Text(c, fmt.Sprintf(tx("%s → %s 可更新"), r.Version, latest)).FontSize(12).FontFeatures("tnum").TextColor(t.TextMuted)
						case r.Version != "":
							ui.Text(c, r.Version).FontSize(12).FontFeatures("tnum").TextColor(pal.subtle)
						}
						ui.Row(c).Gap(4).AlignItems(ui.Center).Padding(0, 0, 0, 4).Children(func() {
							stateMark(c, pal, stateMarkOf(r, st, known))
							ui.Text(c, stateText(r, st, known)).FontSize(12.5).TextColor(t.TextMuted)
						})
					})
				})
				// The one update control sits beside the version it acts
				// on: 更新 while the market offers a newer build, 检查更新
				// while it does not say so.
				if offer != "" {
					enabled := !marketForm.busy && !s.planBusy && s.plan == nil && !s.busy[name]
					if usableButton(c, btnPrimary, tx("更新"), enabled).Clicked() && enabled {
						s.submit(marketPlugin, "market", marketForm, offer)
					}
				} else {
					s.pluginCheckButton(c, marketForm)
				}
			})
			if about := s.pluginAbout(name); about != "" {
				ui.Text(c, about).FontSize(13).LineHeight(1.6).TextColor(t.TextMuted).Selectable().Padding(0, 16, 12)
			}
			if latest == "" {
				s.pluginCheckResult(c, marketForm, name, false)
			}
			if known && st.State != sidecar.Running && (st.LastError != "" || st.Stderr != "") {
				ui.Column(c).Padding(12, 16).Gap(8).BorderWidth(1, 0, 0, 0).BorderColor(pal.hairline).Children(func() {
					if st.LastError != "" {
						ui.Text(c, st.LastError).FontSize(12).TextColor(t.Danger).Selectable()
					}
					if st.Stderr != "" {
						ui.Text(c, st.Stderr).FontSize(11.5).Font(pal.mono).TextColor(t.TextMuted).Selectable().Padding(8, 8).Radius(6).Background(pal.code)
					}
				})
			}
		})
		// The pages it brings: its conversation, its settings pages, its own
		// page (the market's, for the market).
		var links []pageLink
		if hasCap(r, "inbox") {
			links = append(links, pageLink{id: "inbox", title: tx("对话")})
		}
		for _, pg := range s.pageLinks(name) {
			// A page named like the plugin itself only says the title
			// again: the market's own page under 它的功能 read 插件市场.
			if pg.title == s.packageTitle(name) {
				continue
			}
			links = append(links, pg)
		}
		if len(links) > 0 {
			settingsGroup(c, pal, tx("它的功能"), func() {
				for _, pg := range links {
					ic := pageMark(pg.id, pg.title)
					if linkRow(c, pal, "page:"+pg.id, ic, pg.title) {
						if pg.id == "inbox" {
							s.page = pageInbox + name
						} else {
							s.page = pageView + name + "#" + pg.id
							s.pluginBackPage, s.pluginBackName = "", ""
						}
					}
				}
			})
		}
		// What it may do, in the open: installing a plugin is a promise about
		// what it can reach.
		if len(r.Capabilities) > 0 {
			settingsGroup(c, pal, tx("权限"), func() {
				ui.Column(c).Padding(12, 16).Gap(8).Children(func() {
					for _, cp := range r.Capabilities {
						capLine(c, cp)
					}
				})
			})
		}
		// The market's own work is the plugins it installed and keeps up to
		// date: they are listed with their builds, each a click from its
		// page, rather than an empty sheet under the permissions.
		if name == marketPlugin {
			s.marketInstalled(c, pal)
		}
		// Its settings come after that, where it has any of its own. The
		// market's page is the market: one click from 页面, not repeated here.
		if name != marketPlugin {
			for _, ct := range s.contributions(name, "settings_page") {
				if ct.ID == "inbox" {
					continue
				}
				page := s.pluginForm(name, ct).page
				if len(page.Sections) == 0 || pageTakesInput(page) {
					// A page that takes typing is that page's own work: 页面
					// links to it, and the overview does not hold a second
					// copy of its form. A page with nothing on it adds no
					// heading here either.
					continue
				}
				s.settingsPageView(c, pal, name, ct, false, true)
			}
		}
		s.pluginDanger(c, pal, r)
	})
}

// marketInstalled is 插件市场's detail's list of the plugins installed on
// this machine besides it: each one's mark, name and build, opening its
// page.
func (s *Shell) marketInstalled(c *ui.Context, pal *palette) {
	t := c.Theme()
	var list []host.Installed
	for _, r := range s.installedPlugins() {
		if r.Name != marketPlugin {
			list = append(list, r)
		}
	}
	if len(list) == 0 {
		return
	}
	settingsGroup(c, pal, fmt.Sprintf(tx("已安装的插件 %d"), len(list)), func() {
		for i, r := range list {
			name := s.packageTitle(r.Name)
			row := ui.Row(c).Key("installed:"+r.Name).Padding(8, 16).Gap(8).AlignItems(ui.Center).Cursor(ui.CursorPointer).Focusable().Label(name).Transition(fade)
			if i < len(list)-1 {
				row.BorderWidth(0, 0, 1, 0).BorderColor(pal.hairline)
			}
			if row.Hovered() {
				row.Background(pal.hover)
			}
			row.Children(func() {
				s.pluginMark(c, r.Name, 18)
				ui.Text(c, name).FontSize(13).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
				if r.Version != "" {
					ui.Text(c, r.Version).FontSize(12).FontFeatures("tnum").TextColor(t.TextMuted).Shrink(0)
				}
				ui.Icon(c, icForward).Size(14, 14).TextColor(pal.subtle)
			})
			if row.Clicked() {
				s.page = pagePlugin + r.Name
			}
		}
	})
}

// pluginAbout is one line on what a plugin is for: the description its
// market card gives it, when the market lists it.
func (s *Shell) pluginAbout(name string) string {
	ct := s.settingsPage(marketPlugin, "market")
	if ct == nil {
		return ""
	}
	f := s.pluginForm(marketPlugin, *ct)
	for _, sec := range f.page.Sections {
		if sec.Display != "card" || marketCardPackage(marketPlugin, ct.ID, sec.Caption) != name {
			continue
		}
		if d := strings.Join(strings.Fields(sec.Description), " "); d != "" {
			return d
		}
	}
	return ""
}

// pageTakesInput reports whether a page holds fields the user fills in, as
// against lists and buttons: such a page is the page's own work, and a
// plugin's overview links to it instead of embedding it.
func pageTakesInput(p settingsPage) bool {
	for _, sec := range p.Sections {
		for _, fd := range sec.Fields {
			switch fd.Type {
			case "text", "textarea", "select", "toggle", "secretRef":
				return true
			}
		}
	}
	return false
}

// pluginDanger is the foot of a plugin's page: the one destructive thing it
// offers, kept apart from everything else, in 朱砂, asking once more.
//
// The plugin market has none: every other install comes through it, and
// a page offering to remove it would offer to take that away.
func (s *Shell) pluginDanger(c *ui.Context, pal *palette, r host.Installed) {
	if r.Name == marketPlugin {
		return
	}
	t := c.Theme()
	ui.Column(c).Key("danger").Padding(16, 0, 0).Children(func() {
		settingsGroup(c, pal, tx("卸载"), func() {
			ui.Row(c).Padding(12, 16).Gap(12).Wrap().AlignItems(ui.Center).Children(func() {
				ui.Column(c).Grow(1).Basis(320).MinWidth(0).Gap(2).Children(func() {
					ui.Text(c, tx("卸载这个插件")).FontSize(13).TextColor(t.Danger)
					ui.Text(c, tx("它的页面、设置和数据都会从这台机器上删掉。")).FontSize(12).TextColor(t.TextMuted)
					if warn := s.orgUninstallWarning(r.Name); warn != "" {
						ui.Text(c, warn).FontSize(12).TextColor(t.Danger)
					}
				})
				s.pluginUninstall(c, r, btnDanger)
			})
		})
	})
}

// orgUninstallWarning is what uninstalling the organization plugin leaves
// behind, said before it is confirmed: the membership stays, and every
// organization workspace it owns no longer opens. "" for other plugins.
func (s *Shell) orgUninstallWarning(name string) string {
	if name != app.CloisterOwner {
		return ""
	}
	var names []string
	for _, w := range s.workspaces {
		if w.OwnerName() == app.CloisterOwner {
			names = append(names, s.wsName(w))
		}
	}
	if len(names) == 0 {
		return tx("卸载前请先在组织设置里退出组织。")
	}
	return fmt.Sprintf(tx("卸载前请先在组织设置里退出组织；卸载后这些组织工作区将无法打开：%s"), strings.Join(names, tx("、")))
}

// linkRow is a row of a settings group that opens a page.
func linkRow(c *ui.Context, pal *palette, key string, ic *ui.SVG, label string) bool {
	t := c.Theme()
	r := ui.Row(c).Key(key).Padding(8, 16).Gap(8).AlignItems(ui.Center).BorderWidth(0, 0, 1, 0).BorderColor(pal.hairline).Cursor(ui.CursorPointer).Focusable().Label(label).Transition(fade)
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
	f := s.pluginForm(name, *ct)
	title := f.page.Title
	if title == "" {
		title = s.packageTitle(r.Name)
	}
	// 日常助手 / 提醒与日程: the plugin's name leads back to its
	// conversation (or its page when it has none).
	backLabel, backPage := s.pluginTitle(name), pagePlugin+name
	if name == marketPlugin {
		// The market is reached from 插件, not from a package people
		// have no name for.
		backLabel, backPage = tx("插件"), PagePlugins
	}
	back := crumb{label: backLabel, open: func() {
		s.page = backPage
		if name != marketPlugin && hasCap(r, "inbox") {
			s.page = pageInbox + name
		}
	}}
	// The name is the thing the page is about: an issue's or a project's
	// own name, else the page's.
	leaf := title
	if hero := pageHeroTitle(f.page); hero != "" {
		leaf = hero
	}
	pageHeader(c, pal, head{mark: func() { s.speakerMark(c, name, headFace) }, parents: []crumb{back}, title: leaf, actions: func() {
		if f.busy || s.busy[name] {
			ui.Spinner(c)
		}
		if menus := menuSections(f.page); len(menus) > 0 {
			// The page's changes that are not its main business (改派、关闭)
			// wait behind ⋯ in the header.
			more := iconButton(c, pal, icMore, tx("更多操作"), s.flowMenu)
			ui.PopoverBase(c, more, &s.flowMenu, func(panel ui.Element) {
				floatSurface(c, pal, panel.AttachTo(more, ui.AnchorBottomRight, ui.AnchorTopRight).Margin(4, 0, 0, 0).Width(360).Padding(4)).
					Children(func() {
						ui.Column(c).Gap(4).Padding(4, 8).Children(func() {
							for _, sec := range menus {
								ui.Column(c).Key(sec.Title).Children(func() {
									// sectionView says the section's title itself.
									s.sectionView(c, pal, name, id, f, sec, true)
								})
							}
						})
					})
			})
		}
		if name == marketPlugin && id == "market" {
			s.pluginCheckButton(c, f)
			s.marketSourceGear(c, pal, name, id, f)
			return
		}
		s.pageLinkBar(c, pal, name, s.pageLinks(name), id, tx("插件详情"))
	}})
	// A page of its own reads at the plugin's measure, centered on the
	// sheet; a page the plugin asks to be wide keeps the whole width.
	if f.page.Layout == "wide" {
		fadingPage(c, pal, func() {
			ui.Column(c).Padding(pagePadTop, 28, pagePadFoot).Gap(16).FillWidth().MaxWidth(wideW).Children(func() {
				s.settingsPageView(c, pal, name, *ct, false, false)
			})
		})
		return
	}
	columnPage(c, pal, colW, func() {
		s.settingsPageView(c, pal, name, *ct, false, false)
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
	// One place has one main action: a page with its own 保存 keeps it, and
	// the first section button that asks for 主要 takes it otherwise.
	f.mainUsed = f.page.hasSave()
	title := ""
	if titled {
		title = f.page.Title
		if title == "" {
			title = tx("设置")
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
			s.marketOwnView(c, pal, plugin, ct.ID, f)
			return
		}
		if len(rows) > 0 || footer {
			groupTitle := title
			if groupTitle != "" && len(rows) > 0 && f.page.Sections[rows[0]].Title == groupTitle {
				groupTitle = ""
			}
			settingsGroup(c, pal, groupTitle, func() {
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
					if editable && usableButton(c, btnPrimary, tx("保存"), !f.busy).Clicked() {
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
			grid = ui.Column(c).Gap(8)
		}
		grid.Children(func() {
			for _, i := range cards {
				s.sectionCard(c, pal, plugin, ct.ID, f, f.page.Sections[i], i, narrow)
			}
		})
	})
}

// marketOwnView is the market plugin's own page: the plugins it can install
// and update, each with what it is for and its button; where the index comes
// from waits behind the page's gear.
func (s *Shell) marketOwnView(c *ui.Context, pal *palette, plugin, id string, f *settingsForm) {
	t := c.Theme()
	s.pluginCheckResult(c, f, "", true)
	broken := marketIndexError(f.page) || indexReadFailed(f.err)
	if broken {
		s.marketIndexNotice(c, pal)
	}
	cards := marketCards(f.page)
	groups := marketGroups(plugin, id, f.page.Sections, cards)
	total, updates := 0, 0
	for _, g := range groups {
		total += len(g.cards)
	}
	if len(groups) > 0 {
		updates = len(groups[0].cards)
	}
	about := txn("%d 个插件可以装", total-updates)
	if total == 0 {
		about = tx("市场里还没有可装的插件")
	} else if updates > 0 {
		about = fmt.Sprintf(tx("%d 个可以装 · %d 个有更新"), total-updates, updates)
	}
	ui.Text(c, about+tx("。安装和更新都会先请你确认它要的权限。")).FontSize(13).TextColor(t.TextMuted).Padding(0, 2)
	// A reading that failed says why here, not behind the gear: the reason
	// is what the user has to act on, the address is not.
	switch {
	case f.err != "" && !(broken && indexReadFailed(f.err)):
		errorNote(c, f.err)
	case !broken:
		if reason := marketReadError(f.page); reason != "" {
			errorNote(c, reason)
		}
	}
	ui.Column(c).Children(func() {
		for gi, g := range groups {
			// 已安装 is the host's own list on 插件; a card there has no action.
			if gi == 2 || len(g.cards) == 0 {
				continue
			}
			s.marketCardGroup(c, pal, fmt.Sprint("mg:", gi), g.title, g.about, plugin, id, f, g.cards, broken)
		}
	})
	if total == 0 && !broken {
		emptyState(c, tx("市场里还没有插件"), tx("插件市场读的是插件索引；索引里上了新插件，这里就能装。"), nil)
	}
}

// marketSourceGear is the market page's one gear: where its list comes from.
// The address is set once and read when something is wrong, so it waits
// behind this instead of taking a group of the page.
func (s *Shell) marketSourceGear(c *ui.Context, pal *palette, plugin, id string, f *settingsForm) {
	var rows []int
	for i, sec := range f.page.Sections {
		if sec.Display != "card" {
			rows = append(rows, i)
		}
	}
	broken := marketIndexError(f.page) || indexReadFailed(f.err)
	gear := iconButton(c, pal, icGear, tx("插件来源"), s.marketSrc)
	ui.PopoverBase(c, gear, &s.marketSrc, func(panel ui.Element) {
		floatSurface(c, pal, panel.AttachTo(gear, ui.AnchorBottomRight, ui.AnchorTopRight).Margin(4, 0, 0, 0).Width(420).Padding(4)).
			Children(func() {
				s.marketSourceGroup(c, pal, plugin, id, f, rows, true, broken)
			})
	})
}

// marketCards are the market page's card sections, in page order.
func marketCards(p settingsPage) []int {
	var cards []int
	for i, sec := range p.Sections {
		if sec.Display == "card" {
			cards = append(cards, i)
		}
	}
	return cards
}

// marketHasCard reports whether the market page carries a card for the
// plugin: a detail under it reads 插件 › 插件市场 › <name>.
func marketHasCard(p settingsPage, name string) bool {
	for _, i := range marketCards(p) {
		if marketCardPackage(marketPlugin, "market", p.Sections[i].Caption) == name {
			return true
		}
	}
	return false
}

// marketSourceGroup is where the market reads its plugins from: its address
// and when it last read it.
func (s *Shell) marketSourceGroup(c *ui.Context, pal *palette, plugin, id string, f *settingsForm, rows []int, narrow, broken bool) {
	t := c.Theme()
	if len(rows) == 0 {
		return
	}
	ui.Column(c).Key("source").Padding(8, 0, 0).Children(func() {
		settingsGroup(c, pal, tx("插件从哪里来"), func() {
			for _, i := range rows {
				sec := f.page.Sections[i]
				if broken {
					sec = withoutIndexError(sec)
				}
				ui.Column(c).Key(i).Children(func() {
					s.sectionView(c, pal, plugin, id, f, sec, narrow)
				})
			}
			if f.err != "" && !(broken && indexReadFailed(f.err)) {
				ui.Row(c).Padding(12, 16).BorderWidth(0, 0, 1, 0).BorderColor(pal.hairline).Children(func() {
					ui.Text(c, f.err).FontSize(12.5).TextColor(t.Danger).Selectable()
				})
			}
		})
	})
}

// sectionCard is a card section: a small card as tall as what it says, its
// icon, title and caption on one line with its action at the end, and its
// description in one line under them. The page has one filled button: the
// first card's main action takes it, the rest stand as secondary.
func (s *Shell) sectionCard(c *ui.Context, pal *palette, plugin, id string, f *settingsForm, sec settingsSection, key int, narrow bool) {
	t := c.Theme()
	card := cardBox(c, pal, cardPlain).Key(key).Gap(8).Padding(12)
	if !narrow {
		// Cards fill the row they are on: a wide page holds more of them,
		// a narrow one fewer, and none leaves a gap at the end.
		card.Grow(1).Basis(216).MaxWidth(360)
	}
	card.Children(func() {
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			if ic := navIcons[sec.Icon]; ic != nil {
				iconTile(c, ic, 32)
			}
			ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
				heading(c, sec.Title, headingCard).SingleLine().Ellipsis("…")
				if sec.Caption != "" {
					ui.Text(c, sec.Caption).FontSize(11).TextColor(pal.subtle).SingleLine().Ellipsis("…")
				}
			})
			ui.Row(c).Gap(8).Shrink(0).AlignItems(ui.Center).Children(func() {
				for _, fd := range sec.Fields {
					if fd.Type == "button" && f.values[fd.ID] != nil {
						s.schemaButton(c, plugin, id, f, fd, btnS, true)
					}
				}
			})
		})
		if sec.Description != "" {
			ui.Text(c, sec.Description).FontSize(12).TextColor(t.TextMuted).SingleLine().Ellipsis("…").Tooltip(sec.Description)
		}
	})
}

// rowStatus is a row's state as a line icon: 逾期 a clock in the danger
// color, as late reads everywhere else. The plugin's data says the state, the
// host draws it. A done row needs nothing here: its filled circle at the
// start already says it.
func rowStatus(c *ui.Context, pal *palette, status string) {
	if status != "overdue" {
		return
	}
	ui.Icon(c, icClock).Size(13, 13).TextColor(dangerInk(c.Theme())).Shrink(0).Tooltip(tx("已逾期"))
}

// rowCheck is a row's own tick: the circle at its start that sends the
// button, filled for an item the section says is done.
func (s *Shell) rowCheck(c *ui.Context, pal *palette, plugin, id string, f *settingsForm, fd settingsField, done bool) {
	t := c.Theme()
	label := fd.Label
	if label == "" {
		label = tx("完成")
	}
	// design-value: 勾选圈: 半径是边长的一半
	b := ui.Row(c).Size(18, 18).Shrink(0).Radius(9).AlignItems(ui.Center).Justify(ui.Center).
		Cursor(ui.CursorPointer).Focusable().Label(label).Tooltip(label).Transition(fade)
	switch {
	case done:
		b.Background(t.Accent)
	case b.Hovered():
		b.Border(1.5, t.Accent)
	default:
		b.Border(1.5, pal.subtle)
	}
	b.Children(func() {
		if done {
			ui.Icon(c, icCheck).Size(11, 11).TextColor(t.AccentText)
		}
	})
	if b.Clicked() && !f.busy {
		s.submit(plugin, id, f, fd.ID)
	}
}

var icTrash = icon(`<path d="M3 6h18"/><path d="M19 6v14a2 2 0 0 1-2 2H7a2 2 0 0 1-2-2V6"/><path d="M8 6V4a2 2 0 0 1 2-2h4a2 2 0 0 1 2 2v2"/>`)

// rowDanger is what takes a row away (删除): a quiet icon at the row's end
// instead of a word standing in every row in red. The second press, in the row, is the red
// one; and the row goes back if asked before the undo notice ends.
func (s *Shell) rowDanger(c *ui.Context, pal *palette, plugin, id string, f *settingsForm, sec settingsSection, danger []settingsField) {
	if len(danger) == 0 {
		return
	}
	var aimed *settingsField
	for i := range danger {
		if f.confirm == danger[i].ID {
			aimed = &danger[i]
		}
	}
	if aimed != nil {
		ui.Text(c, tx("删除后还能撤销")).FontSize(12).TextColor(pal.subtle).Shrink(0)
		if smallButton(c, btnGhost, tx("取消")).Clicked() {
			f.confirm = ""
		}
		if smallButton(c, btnDanger, fmt.Sprintf(tx("确认%s"), aimed.Label)).Clicked() {
			s.removeRow(plugin, id, f, sec, *aimed)
		}
		return
	}
	// One way to take the row away is a bin at the row's end, in the
	// quiet ink of icons until the second press; several wait in a ⋯.
	if len(danger) == 1 {
		if iconButton(c, pal, icTrash, danger[0].Label, false).Clicked() {
			f.confirm = danger[0].ID
		}
		return
	}
	iconButton(c, pal, icMore, tx("这一行的更多操作"), false).PopoverMenuButton(func(mn *ui.Menu) {
		for _, fd := range danger {
			if mn.Item(fd.Label).Chosen() {
				f.confirm = fd.ID
			}
		}
	})
}

// removeRow takes a row off the page at once and sends its removal when the
// undo notice ends; 撤销 puts it back and nothing is sent.
func (s *Shell) removeRow(plugin, id string, f *settingsForm, sec settingsSection, fd settingsField) {
	f.confirm = ""
	if f.gone == nil {
		f.gone = map[string]bool{}
	}
	f.gone[fd.ID] = true
	what := sec.Title
	if what == "" {
		what = fd.Label
	}
	s.offerUndo(fmt.Sprintf(tx("已删除「%s」"), what), func() {
		f.gone[fd.ID] = false
	}, func() {
		s.submit(plugin, id, f, fd.ID)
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
	for _, fd := range sec.Fields {
		if f.gone[fd.ID] {
			return
		}
	}
	header := func() {
		// A row says its own state in its words, not only in an icon: late
		// is danger and says so in the date, the title kept in the ink of
		// the others; done is struck through and
		// quiet, so an open item and a finished one do not weigh the same.
		titleInk, dateInk := t.Text, t.TextMuted
		switch sec.Status {
		case "overdue":
			dateInk = dangerInk(t)
		case "done":
			titleInk, dateInk = pal.subtle, pal.subtle
		}
		if sec.Title != "" {
			ui.Row(c).Gap(8).Wrap().AlignItems(ui.Center).Children(func() {
				if sec.Status != "" {
					rowStatus(c, pal, sec.Status)
				}
				// On a flow page each section is a box of its own, titled as
				// one, as a card's heading; elsewhere a section is a row.
				var title ui.Element
				if f.page.flow() {
					title = heading(c, sec.Title, headingCard)
				} else {
					title = ui.Text(c, sec.Title).FontSize(13).FontWeight(500)
				}
				title.TextColor(titleInk)
				if sec.Status == "done" {
					// The line in the muted ink over the faint title, so it
					// reads as crossed out and not as part of the glyphs.
					title.Strikethrough().DecorationColor(t.TextMuted).DecorationThickness(1.5)
				}
				chips(c, pal, sec.Chips)
			})
		}
		if sec.Description != "" {
			ui.Text(c, sec.Description).FontSize(12).TextColor(dateInk).Selectable()
		}
	}
	buttonRow := func() {
		for _, fd := range buttons {
			s.schemaButton(c, plugin, id, f, fd, btnS, true)
		}
	}
	if sec.Collapsible {
		openKey := sec.Title
		if openKey == "" {
			openKey = "collapsible"
		}
		if f.open == nil {
			f.open = map[string]bool{}
		}
		expanded := f.open[openKey]
		toggleLabel := sec.Title
		if toggleLabel == "" {
			toggleLabel = tx("更多选项")
		}
		hdr := ui.Row(c).Key("fold:"+openKey).Padding(12, 16).Gap(8).AlignItems(ui.Center).Cursor(ui.CursorPointer).Focusable().Label(toggleLabel).Transition(fade)
		if narrow {
			hdr.Padding(12, 12)
		}
		if !expanded {
			hdr.BorderWidth(0, 0, 1, 0).BorderColor(pal.hairline)
		}
		if hdr.Hovered() {
			hdr.Background(pal.hover)
		}
		hdr.Children(func() {
			rot := float32(-90)
			if expanded {
				rot = 0
			}
			ui.Icon(c, icChevron).Size(12, 12).TextColor(t.TextMuted).Rotate(rot).Shrink(0)
			ui.Text(c, toggleLabel).FontSize(12.5).TextColor(t.TextMuted).Grow(1).MinWidth(0)
		})
		if hdr.Clicked() {
			f.open[openKey] = !expanded
		}
		if !expanded {
			return
		}
	}
	top, side, gap := float32(12), float32(16), float32(12)
	if narrow {
		side, gap = 12, 8
	}
	if sec.Collapsible {
		top = 4
	}
	box := ui.Column(c).Padding(top, side, 12).Gap(gap).BorderWidth(0, 0, 1, 0).BorderColor(pal.hairline)
	if steps := formSteps(sec.Fields, f); steps != nil {
		box.Children(func() {
			if sec.Collapsible {
				if sec.Description != "" {
					ui.Text(c, sec.Description).FontSize(12).TextColor(t.TextMuted).Selectable()
				}
			} else if sec.Title != "" || sec.Description != "" {
				ui.Column(c).Gap(4).Children(header)
			}
			for _, st := range steps {
				s.formStepView(c, pal, plugin, id, f, st, narrow)
			}
		})
		return
	}
	if len(inputs) == 0 && !narrow {
		box.Children(func() {
			row := ui.Row(c).Gap(16).AlignItems(ui.Center)
			row.Children(func() {
				// The item's own tick, at its start; what leaves the item
				// (删除) at its end, out of the way of what acts on it.
				var checks, acts, danger []settingsField
				for _, fd := range buttons {
					switch {
					case fd.Display == "check":
						checks = append(checks, fd)
					case buttonStyle(fd.Style, fd.Label) == "danger":
						danger = append(danger, fd)
					default:
						acts = append(acts, fd)
					}
				}
				for _, fd := range checks {
					s.rowCheck(c, pal, plugin, id, f, fd, sec.Status == "done")
				}
				ui.Column(c).Grow(1).MinWidth(0).Gap(4).Children(header)
				ui.Row(c).Gap(8).Shrink(0).AlignItems(ui.Center).Children(func() {
					for _, fd := range acts {
						s.schemaButton(c, plugin, id, f, fd, btnS, true)
					}
					s.rowDanger(c, pal, plugin, id, f, sec, danger)
				})
			})
		})
		return
	}
	box.Children(func() {
		if !sec.Collapsible && (sec.Title != "" || sec.Description != "") {
			ui.Column(c).Gap(4).Children(header)
		} else if sec.Collapsible && sec.Description != "" {
			ui.Text(c, sec.Description).FontSize(12).TextColor(t.TextMuted).Selectable()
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
		// A section titled after its one field (项目名称) says the word in
		// its title already: the field keeps it for a screen reader, not on
		// the screen.
		// So does one that names what its one field adds (添加待办 over
		// 待办): the field and its button fill the line under the title.
		titled := len(inputs) == 1 && (inputs[0].Label == sec.Title || inline && inputs[0].Label != "" && strings.Contains(sec.Title, inputs[0].Label))
		for _, fd := range inputs {
			var trailing func()
			if inline && fd.ID == lone.ID {
				trailing = buttonRow
			}
			if s.fieldView(c, pal, f, fd, narrow, trailing, !titled) && fd.Action != "" && !f.busy {
				s.submit(plugin, id, f, fd.Action)
			}
		}
		if len(buttons) > 0 && !inline {
			// What removes or refuses stands apart at the start; the rest
			// end at the right edge with the main action last.
			ui.Row(c).Gap(8).Wrap().AlignItems(ui.Center).Children(func() {
				for _, fd := range buttons {
					if buttonStyle(fd.Style, fd.Label) == "danger" {
						s.schemaButton(c, plugin, id, f, fd, btnS, true)
					}
				}
				ui.Spacer(c)
				for _, fd := range buttons {
					if buttonStyle(fd.Style, fd.Label) != "danger" {
						s.schemaButton(c, plugin, id, f, fd, btnS, true)
					}
				}
			})
		}
	})
}

// formStep is a row of a section drawn in the order it was declared: an input
// with the button that acts on it, or (input nil) buttons by themselves.
type formStep struct {
	input   *settingsField
	buttons []settingsField
}

// formSteps splits a section's fields into rows in their declared order; nil
// where the section needs none and keeps its buttons together. It needs them
// when buttons stand between inputs (each folder's use and its 转为组织用途:
// gathered at the end, nobody can tell which is whose), and when a button
// carries words of its own, which a button in a heap has no place for.
func formSteps(fields []settingsField, f *settingsForm) []formStep {
	inputs, between, worded, pressed := 0, false, false, false
	for _, fd := range fields {
		switch {
		case f.values[fd.ID] == nil:
		case fd.Display == "check":
			return nil // a list's row, not a form
		case fd.Type == "button":
			pressed, worded = true, worded || fd.Help != ""
		default:
			inputs++
			between = between || pressed
		}
	}
	if !between && !worded {
		return nil
	}
	var rows []formStep
	for i, fd := range fields {
		if f.values[fd.ID] == nil {
			continue
		}
		if fd.Type != "button" {
			rows = append(rows, formStep{input: &fields[i]})
			continue
		}
		if n := len(rows); n > 0 {
			last := &rows[n-1]
			switch {
			case last.input != nil:
				// Right after an input it is that input's, unless it is the
				// whole section's (退出组织 under the address and the name).
				own := between || inputs == 1 && buttonStyle(fd.Style, fd.Label) != "danger"
				if own && len(last.buttons) == 0 && last.input.Type != "textarea" && last.input.Type != "toggle" {
					last.buttons = []settingsField{fd}
					continue
				}
			case fd.Help == "" && last.buttons[0].Help == "":
				last.buttons = append(last.buttons, fd)
				continue
			}
		}
		rows = append(rows, formStep{buttons: []settingsField{fd}})
	}
	return rows
}

// formStepView draws one row of formSteps: what a button says about itself
// stands beside it, or under its input.
func (s *Shell) formStepView(c *ui.Context, pal *palette, plugin, id string, f *settingsForm, st formStep, narrow bool) {
	t := c.Theme()
	help, asking := "", false
	for _, fd := range st.buttons {
		help = fd.Help
		asking = asking || f.confirm == fd.ID
	}
	buttons := func() {
		if asking && smallButton(c, btnGhost, tx("取消")).Clicked() {
			f.confirm = ""
		}
		for _, fd := range st.buttons {
			s.schemaButton(c, plugin, id, f, fd, btnS, true)
		}
	}
	words := func() ui.Element {
		e := ui.Text(c, help).FontSize(12).LineHeight(1.5).TextColor(t.TextMuted).Selectable()
		if asking {
			e.TextColor(dangerInk(t))
		}
		return e
	}
	if st.input == nil {
		row := ui.Row(c).Key("step:" + st.buttons[0].ID).Gap(16).AlignItems(ui.Center)
		if narrow {
			row = ui.Column(c).Key("step:" + st.buttons[0].ID).Gap(8)
		}
		row.Children(func() {
			if help != "" {
				words().Grow(1).MinWidth(0)
			} else if !narrow {
				ui.Spacer(c)
			}
			ui.Row(c).Gap(8).Wrap().AlignItems(ui.Center).Children(buttons)
		})
		return
	}
	fd := *st.input
	var trailing func()
	if len(st.buttons) > 0 {
		trailing = buttons
		if fd.Help == "" && !asking {
			fd.Help, help = help, ""
		}
	}
	if s.fieldView(c, pal, f, fd, narrow, trailing, true) && fd.Action != "" && !f.busy {
		s.submit(plugin, id, f, fd.Action)
	}
	// What cannot be taken back is said in full before the second press.
	if asking && help != "" {
		words()
	}
}

// fieldView is one input field: its label and help on the left, the
// control on the right; a textarea takes the full width under its label.
// trailing, if any, draws after the control on its line. It reports an
// edit.
func (s *Shell) fieldView(c *ui.Context, pal *palette, f *settingsForm, fd settingsField, narrow bool, trailing func(), showLabel bool) bool {
	v := f.values[fd.ID]
	label := fd.Label
	if label == "" {
		label = fd.ID
	}
	changed := false
	// A form's row is the window's row (formField): the name in the column
	// its form keeps, the control right after it; a textarea and a narrow
	// window stack the two. A section titled after its one field says the
	// name in the title, so the row leaves the column out.
	shown := label
	if !showLabel {
		shown = ""
	}
	// With no name to show (the section's title says it), the control
	// takes the full width rather than starting after an empty column.
	formField(c, shown, fd.Help, narrow || fd.Type == "textarea" || shown == "" && fd.Help == "", func() {
		ui.Row(c).Grow(1).MinWidth(0).Gap(8).Children(func() {
			defer func() {
				if trailing != nil {
					trailing()
				}
			}()
			switch fd.Type {
			case "text":
				changed = textField(c, pal, &v.text, btnM, !f.busy).Placeholder(fd.Placeholder).Grow(1).Changed()
			case "textarea":
				lines := 8
				if narrow || f.page.flow() {
					lines = 4
				}
				changed = areaField(c, pal, &v.text, btnM, !f.busy).Placeholder(fd.Placeholder).Label(label).Lines(lines, 24).Grow(1).Changed()
			case "secretRef":
				ph := tx("输入后保存，只存在系统凭据库里")
				if v.hasRef {
					ph = tx("已保存；输入新值可替换")
				}
				changed = textField(c, pal, &v.text, btnM, !f.busy).Password().Placeholder(ph).Grow(1).Changed()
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
	}).Key(fd.ID)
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
		return
	}
	ch := s.chat(name)
	if ch.visit.start() == 0 {
		s.markRead(name)
	}
	st, known := s.sidecars[name]
	// Her page carries the one name she goes by everywhere: her own.
	title := s.pluginTitle(name)
	h := head{mark: func() { s.speakerMark(c, name, headFace) }, title: title, actions: func() {
		ch.reader.buttons(c, pal)
		// The plugin's own pages (reminders, memory…) are a click away.
		s.pageLinkBar(c, pal, name, s.pageLinks(name), "", tx("插件设置"))
	}}
	if !known || st.State != sidecar.Running {
		h.status = func() { status(c, pal, stateMarkOf(r, st, known), stateText(r, st, known)) }
	}
	// Keep the reading position for this visit, independent of the
	// collaboration panel. Re-entering Index starts a new visit.
	var scroll *ui.ScrollState
	if name == s.assistantPlugin() {
		visit := ui.Box(c).Key("inbox-visit:"+name).Absolute().Size(1, 0)
		scroll = ui.Local(visit, "scroll", func() ui.ScrollState { return ui.ScrollState{} })
	}
	var index app.Contact
	var indexChat *botChat
	if name == dailySource && name == s.assistantPlugin() && s.App != nil && !s.isRemote() {
		index = s.indexContact()
		index.Home = s.App.Identity.ID
		indexChat = s.botChatState(botPage(index.Home, index.ID))
	}
	intro := s.inboxIntro(name)
	messages := func() {
		if ch.visit.toggle(c, &ch.reader, ch.unread) {
			ch.toLatest = true
		}
		ch.reader.bar(c, pal, true, ch.lines)
		start := ch.visit.indexStart(&ch.reader)
		body := func() {
			ui.Column(c).Padding(pagePadTop, 32, pagePadFoot).AlignItems(ui.Center).Children(func() {
				ui.Column(c).Width(pal.chatW()).MaxWidthPercent(100).Gap(16).Children(func() {
					if start > 0 && ch.visit.history && smallButton(c, btnGhost, tx("加载更早的消息")).AlignSelf(ui.Center).Clicked() {
						ch.visit.earlier += 100
					}
					for _, ct := range s.contributions(name, "card") {
						s.cardView(c, pal, name, s.contribCard(name, ct), "c:"+ct.ID)
					}
					if len(ch.entries) == start {
						s.introView(c, pal, name, intro, ch)
					}
					// The steps of her turns stand between the messages, as
					// on any bot's page.
					groups := s.inboxSteps(name, ch, start)
					drawSteps := func(slot int) {
						for len(groups) > 0 && groups[0].slot <= slot {
							s.botSteps(c, pal, &groups[0])
							groups = groups[1:]
						}
					}
					for offset, e := range ch.entries[start:] {
						drawSteps(offset)
						i := start + offset
						switch {
						case e.out != nil:
							s.outgoingView(c, pal, name, e.out, i)
						case e.item.Kind == "card":
							s.cardView(c, pal, name, e.item, i)
						default:
							ch.reader.mark(c, ui.Column(c).Key(i), "in:"+e.item.ID).Children(func() {
								if ch.reader.markdownHit(c, "in:"+e.item.ID, pal.reply) {
									return
								}
								at, _ := time.Parse(time.RFC3339, e.item.TS)
								if !s.dispatchReceipt(c, pal, name, e.item.ID, e.item.Text, at) {
									ch.reader.capture(markdown.View(c, e.item.Text, pal.reply))
								}
							})
						}
					}
					drawSteps(len(ch.entries) - start)
					if len(ch.entries) > start && !ch.waiting.IsZero() && time.Since(ch.waiting) < replyWait && !s.inboxStepping(name) {
						ui.Row(c).Key("waiting").Gap(8).AlignItems(ui.Center).Children(func() {
							ui.Spinner(c).Size(13, 13).TextColor(pal.running)
							ui.Text(c, fmt.Sprintf(tx("%s 正在处理…"), s.pluginTitle(name))).FontSize(13).TextColor(t.TextMuted)
						})
					}
				})
			})
		}
		if scroll == nil {
			fadingPage(c, pal, body)
			return
		}
		if ch.toLatest || scroll.Y >= scroll.MaxY {
			scroll.Y = math.MaxFloat32
			ch.toLatest = false
		}
		scrollFading(c, pal, scroll, body)
	}
	composer := func() {
		for i, ask := range s.asksOf(name) {
			s.askCard(c, pal, ask, fmt.Sprint("ask:", i, ask.req.ID), true)
		}
		if intro != nil && len(intro.Suggestions) > 0 && len(ch.entries) > ch.visit.start() {
			// The intro's examples stay at hand once the conversation started.
			ui.Row(c).Key("chips").Gap(4).Wrap().Children(func() {
				for i, sg := range intro.Suggestions {
					chip := chipButton(c, pal, i, sg.Text, false).Tooltip(sg.Text)
					chip.Children(func() { ui.Text(c, sg.Label).FontSize(12).TextColor(t.TextMuted).SingleLine() })
					if chip.Clicked() {
						setDraft(&ch.input, sg.Text)
					}
				}
			})
		}
		// The assistant reads files: they go with the next message.
		var lead func(composerFit)
		var files composerFiles
		if name == s.assistantPlugin() {
			files = s.imageFiles(func() int { return len(ch.attached) }, maxAttached, func(path string, size int64) {
				ch.addFile(sidecar.InboxFile{Path: path, Name: filepath.Base(path), Size: size})
			})
			lead = func(composerFit) {
				b := composerSquare(c, pal, icPlus, tx("加到这条消息"))
				b.PopoverMenuButton(func(mn *ui.Menu) {
					visualMenu(mn, &ch.input)
					if s.PickFiles != nil && mn.Item(tx("添加附件…")).Chosen() {
						s.attachFiles(name)
					}
				})
				drop := -1
				for i, f := range ch.attached {
					if s.fileChip(c, pal, f, i, true) {
						drop = i
					}
				}
				if drop >= 0 {
					s.releaseImage(ch.attached[drop].Path)
					ch.attached = slices.Delete(ch.attached, drop, drop+1)
				}
			}
		}
		// The executor remains fixed; personal Index can pick its own model.
		if name == s.assistantPlugin() {
			plus := lead
			lead = func(fit composerFit) {
				plus(fit)
				lockedRun(c, pal, fit, s.pluginTitle(name),
					fmt.Sprintf(tx("「%s」按自己的设定跑，运行时和权限都在插件的设定里"), s.pluginTitle(name)),
					func() { s.speakerMark(c, name, 16) })
			}
		}
		var trail func(composerFit)
		if indexChat != nil {
			if indexChat.err != "" {
				ui.Text(c, indexChat.err).FontSize(12.5).TextColor(t.Danger)
			}
			if s.picksModel(index) {
				trail = func(fit composerFit) { s.botModelChip(c, pal, index, indexChat, fit) }
			}
		}
		ch.reader.quoteBar(c, pal, &ch.input)
		composerCard(c, pal, composerSpec{
			input: &ch.input, draft: "plugin:" + name, placeholder: fmt.Sprintf(tx("发给 %s…"), s.pluginTitle(name)), lines: 1,
			send: func(text string) { s.sendInbox(name, ch, text) }, lead: lead, trail: trail, files: files,
			busy:    indexChat != nil && indexChat.picking,
			suggest: s.inboxSuggestion(name, ch),
			editor:  s.chatEditor(nil, nil, &ch.editor, ch.lines),
		})
	}
	if indexChat != nil {
		for _, e := range ch.entries {
			if e.item == nil || e.item.Kind == "card" {
				continue
			}
			if run, ok := strings.CutPrefix(e.item.ID, "task-started-"); ok && run != "" {
				index.DispatchRuns = append(index.DispatchRuns, run)
			}
		}
		s.botLayout(c, pal, index, indexChat, h, messages, composer)
		return
	}
	pageHeader(c, pal, h)
	messages()
	ui.Column(c).Padding(0, 32, 20).AlignItems(ui.Center).Children(func() {
		ui.Column(c).Width(pal.chatW()).MaxWidthPercent(100).Gap(8).Children(composer)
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

// pageMark is the mark a page link carries: what the page is for, one icon
// per kind rather than the same sheet of paper seven times.
func pageMark(id, title string) *ui.SVG {
	switch {
	case id == "inbox":
		return icChat
	case id == "market":
		return icPuzzle
	case strings.Contains(id+title, "todo"), strings.Contains(title, "待办"):
		return icCheck
	case strings.Contains(id+title, "remind"), strings.Contains(title, "提醒"), strings.Contains(title, "日程"):
		return icClock
	case strings.Contains(id+title, "memory"), strings.Contains(title, "记忆"):
		return icBulb
	case strings.Contains(id+title, "persona"), strings.Contains(title, "人设"), strings.Contains(title, "风格"):
		return icPerson
	case strings.Contains(id+title, "skill"), strings.Contains(title, "技能"):
		return icBolt
	case strings.Contains(id+title, "channel"), strings.Contains(title, "消息"), strings.Contains(title, "通道"):
		return icGlobe
	case strings.Contains(id+title, "set"), strings.Contains(title, "设置"):
		return icGear
	}
	return icFile
}

// maxHeaderLinks is how many page links a header shows.
const maxHeaderLinks = 4

// pageLinkBar shows links to a plugin's pages and a way to its settings
// (labelled settings); past maxHeaderLinks the rest go under 更多 with it.
func (s *Shell) pageLinkBar(c *ui.Context, pal *palette, name string, links []pageLink, current, settings string) {
	shown := links
	if len(links) > maxHeaderLinks {
		shown = links[:maxHeaderLinks-1]
	}
	// The plugin's pages are tabs, the window's one kind (segmentTrack, as
	// 看板's 待处理 / 任务): the page open is the one selected, so the set
	// stays the same from page to page.
	// One page is a link, not a set of tabs.
	if len(shown) == 1 && shown[0].id != current {
		if button(c, btnGhost, shown[0].title).Key("page:" + shown[0].id).Clicked() {
			s.page = pageView + name + "#" + shown[0].id
		}
	} else if len(shown) > 1 {
		segmentTrack(c, pal, "page-links:"+name, func() {
			for _, pg := range shown {
				if segment(c, pal, "page:"+pg.id, pg.title, pg.title, pg.id == current) && pg.id != current {
					s.page = pageView + name + "#" + pg.id
				}
			}
		})
	}
	if len(shown) == len(links) {
		if iconButton(c, pal, icGear, settings, false).Clicked() {
			s.page = pagePlugin + name
		}
		return
	}
	iconButton(c, pal, icMore, tx("更多页面"), false).PopoverMenuButton(func(m *ui.Menu) {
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
	ui.Column(c).Key("intro").Padding(32, 0, 8).Gap(8).Children(func() {
		s.speakerMark(c, name, 44)
		if in == nil {
			openingBody(c, fmt.Sprintf(tx("在下面输入，消息会交给 %s。"), s.pluginTitle(name)))
			return
		}
		title := in.Title
		if title == "" {
			title = s.pluginTitle(name)
		}
		openingTitle(c, title)
		if in.Body != "" {
			// design-value: the plugin's intro is a paragraph's measure, not a page column
			ui.Column(c).MaxWidth(560).Children(func() { markdown.View(c, in.Body, pal.md) })
		}
		if len(in.Suggestions) == 0 {
			return
		}
		ui.Text(c, tx("试试这样说")).FontSize(11.5).FontWeight(500).TextColor(t.TextMuted).Padding(8, 0, 0)
		ui.Row(c).Gap(8).Wrap().Children(func() {
			for i, sg := range in.Suggestions {
				card := cardBox(c, pal, cardClick).Key(i).Width(355).MaxWidthPercent(100).Gap(4).Padding(12, 12).Label(sg.Label)
				if card.Hovered() {
					card.Border(1, t.Accent.Alpha(0.45)).Background(pal.hover)
				}
				card.Children(func() {
					ui.Text(c, sg.Label).FontSize(13).FontWeight(600).SingleLine()
					ui.Text(c, sg.Text).FontSize(12.5).TextColor(t.TextMuted).MaxLines(2).Ellipsis("…")
				})
				if card.Clicked() {
					setDraft(&ch.input, sg.Text)
				}
			}
		})
	})
}

func (s *Shell) outgoingView(c *ui.Context, pal *palette, plugin string, o *outgoing, key int) {
	t := c.Theme()
	reader := &s.chat(plugin).reader
	bubble := reader.mark(c, ui.Column(c).Key(key).Gap(4).AlignItems(ui.End).Selectable(), "out:"+o.id)
	reader.capture(bubble)
	bubble.Children(func() {
		if o.text != "" && !reader.showHit(c, "out:"+o.id) {
			// design-value: 气泡: 圆角按气泡的高度取
			chatText(c, pal, o.text, true).Padding(8, 16).Radius(14).Background(pal.userMsg).MaxWidth(540)
		}
		if len(o.files) > 0 {
			ui.Row(c).Gap(4).Wrap().Justify(ui.End).MaxWidth(540).Children(func() {
				for i, f := range o.files {
					if !s.inboxPicture(c, plugin, o, i) {
						s.fileChip(c, pal, f, i, false)
					}
				}
			})
		}
		switch o.state {
		case outSending:
			ui.Text(c, tx("发送中…")).FontSize(12).TextColor(t.TextMuted)
		case outFailed:
			ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
				ui.Text(c, tx("未送达")).FontSize(12).TextColor(t.Danger)
				if smallButton(c, btnSecondary, tx("重发")).Clicked() {
					s.deliver(plugin, o)
				}
			})
		}
	})
}

// Daily retains a copy after the clipboard draft is released, numbering
// multi-file inputs from one. Prefer the sent copy over a changed original.
func (s *Shell) inboxPicture(c *ui.Context, plugin string, o *outgoing, i int) bool {
	f := o.files[i]
	if !isImagePath(f.Name) {
		return false
	}
	single := len(o.files) == 1
	if plugin == dailySource && o.state == outDelivered && s.App != nil && filepath.IsLocal(o.id) {
		name := filepath.Base(f.Name)
		if !single {
			name = fmt.Sprintf("%d-%s", i+1, name)
		}
		path := filepath.Join(s.App.Layout.Root, "bot", "attachments", o.id, name)
		if s.attachmentPicture(c, "", path, f.Name, single) {
			return true
		}
	}
	return s.attachmentPicture(c, "", f.Path, f.Name, single)
}

// fileChip is an attached file's name, with a button to drop it when
// removable; it reports that button's click.
func (s *Shell) fileChip(c *ui.Context, pal *palette, file sidecar.InboxFile, key int, removable bool) bool {
	name := file.Name
	t := c.Theme()
	removed := false
	chipButton(c, pal, key, name, false).MinWidth(0).Shrink(1).Padding(2, 8).Children(func() {
		if removable {
			s.fileThumb(c, pal, file.Path, 22)
		} else {
			fileTypeIcon(c, pal, name, 12)
		}
		ui.Text(c, name).FontSize(12).TextColor(t.TextMuted).SingleLine().Shrink(1).MinWidth(0).MaxWidth(180).Tooltip(name)
		if removable && smallIconButton(c, pal, icX, fmt.Sprintf(tx("移除 %s"), name)).Clicked() {
			removed = true
		}
	})
	return removed
}

func (s *Shell) cardView(c *ui.Context, pal *palette, plugin string, it *inboxItem, key any) {
	t := c.Theme()
	box := cardBox(c, pal, cardPlain).Key(key).Gap(8).Padding(12, 16)
	if ch := s.chats[plugin]; ch != nil {
		ch.reader.mark(c, box, "in:"+it.ID)
	}
	box.Children(func() {
		ch := s.chats[plugin]
		hit := ch != nil && ch.reader.showHit(c, "in:"+it.ID)
		if !hit && it.Card.Title != "" {
			ui.Row(c).Gap(4).AlignItems(ui.Center).Children(func() {
				if it.Card.reminder() {
					// The way to put it off is the card's own: the clock it
					// shows is drawn here, from no picture in its words.
					ui.Icon(c, icClock).Size(13, 13).TextColor(pal.subtle).Shrink(0)
				}
				ui.Text(c, it.Card.Title).FontSize(13.5).Bold()
			})
		}
		if !hit && it.Card.Body != "" {
			markdown.View(c, it.Card.Body, pal.md)
		}
		if len(it.Card.Actions) > 0 {
			ui.Row(c).Gap(8).Padding(4, 0, 0).AlignItems(ui.Center).Children(func() {
				for _, a := range it.Card.Actions {
					if cardButton(c, a.Style, a.Label, it.busy == "").Key(a.ID).Clicked() && it.busy == "" {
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
