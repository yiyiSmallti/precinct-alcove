package shell

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/agents"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/host"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/sidecar"
	alrt "github.com/yiyiSmallti/precinct-alcove/internal/runtime"
	"github.com/yiyiSmallti/precinct-alcove/internal/termsess"
)

// The agent page (设置 › Agent): the coding agents installed on this
// computer as the login shell finds them, one-click install, update and
// uninstall of the common ones, and where each one runs in Alcove.

// agentsState is the agent page's state, and the detection the composer's
// agent menus use.
type agentsState struct {
	editor    *agentEditor
	report    *agents.Report
	detecting bool
	// detectAt is when the look began: the panel says how long it has been
	// going, and what a look that never answers leaves behind.
	detectAt    time.Time
	ticking     bool                // a repaint is scheduled while the look is going
	ops         map[string]*agentOp // by agent id
	autoTried   map[string]autoTry  // the last automatic update, by agent id
	autoTimer   bool                // the next look for updates is scheduled
	confirm     string              // the agent whose uninstall waits for a second click
	openRuntime map[string]bool     // runtime plugins whose settings are expanded inline, by plugin name
}

// agentOp is an install, update or uninstall under way or just ended.
type agentOp struct {
	verb    string // 安装, 更新, 卸载
	running bool
	log     []string
	err     string
}

// ensureAgents starts a detection when none was made yet.
func (s *Shell) ensureAgents() {
	if s.agents.report == nil && !s.agents.detecting && !s.isRemote() {
		s.detectAgents()
	}
}

// detectAgents looks the catalog's agents up again, in the background.
func (s *Shell) detectAgents() {
	if s.agents.detecting {
		return
	}
	s.agents.detecting, s.agents.detectAt = true, time.Now()
	appRef := s.App
	remote := s.isRemote()
	go func() {
		var prefs map[string]agents.Preferences
		if appRef != nil && !remote {
			prefs = appRef.AgentSettings().List()
		}
		r := agents.DetectWith(context.Background(), prefs)
		if appRef != nil && !remote {
			_, _ = appRef.SyncLocalAgentBots(r.InstalledAgents())
		}
		s.post(func() {
			s.agents.detecting = false
			s.agents.report = &r
			s.autoUpdateAgent()
		})
	}()
}

// detectTimeout is how long a look at this computer's executors may take
// before the page stops waiting quietly.
const detectTimeout = 15 * time.Second

// detectProgress is the line of a look at this computer's executors that is
// still going: how long it has been, and — after detectTimeout — that it did
// not answer, with the way to look again.
func (s *Shell) detectProgress(c *ui.Context, pal *palette) {
	t := c.Theme()
	st := &s.agents
	elapsed := time.Since(st.detectAt)
	if st.detectAt.IsZero() || elapsed < detectTimeout {
		ui.Row(c).Gap(4).AlignItems(ui.Center).Padding(0, 2).Children(func() {
			ui.Spinner(c).Size(10, 10).TextColor(t.TextMuted)
			line := tx("正在检测执行者…")
			if secs := int(elapsed.Seconds()); secs >= 2 {
				line += fmt.Sprintf(tx(" 已经 %d 秒"), secs)
			}
			ui.Text(c, line).FontSize(12).TextColor(t.TextMuted)
			if !st.ticking {
				st.ticking = true
				time.AfterFunc(time.Second, func() { s.post(func() { st.ticking = false }) })
			}
		})
		return
	}
	ui.Row(c).Gap(8).Wrap().AlignItems(ui.Center).Padding(0, 2).Children(func() {
		ui.Icon(c, icAlert).Size(12, 12).TextColor(t.Danger).Shrink(0)
		ui.Text(c, fmt.Sprintf(tx("看了 %d 秒还没有回应，可能有一个执行者卡住了。"), int(elapsed.Seconds()))).FontSize(12).TextColor(t.TextMuted).Grow(1).MinWidth(0)
		if usableButton(c, btnSecondary, tx("重新看一次"), true).Clicked() {
			s.agents.detecting = false
			st.detectAt = time.Time{}
			s.detectAgents()
		}
	})
}

// sessionAgents are the agents a new terminal session can run here: the
// installed ones on this device; Claude Code and Codex on its resident
// host (a remote window that shows it), the ones the host launches
// (app.hostterm), which says itself when one is missing.
func (s *Shell) sessionAgents() []agents.Agent {
	if !s.isRemote() {
		return s.installedAgents()
	}
	a, _ := agents.Get(termsess.Claude)
	b, _ := agents.Get(termsess.Codex)
	return []agents.Agent{a, b}
}

// installedAgents are the agents a terminal session can run on this
// device, in catalog order: those the latest detection found, and Claude
// Code and Codex before the first detection ends (the session itself says
// when its command is missing).
func (s *Shell) installedAgents() []agents.Agent {
	if s.agents.report == nil {
		s.ensureAgents()
		a, _ := agents.Get(termsess.Claude)
		b, _ := agents.Get(termsess.Codex)
		return []agents.Agent{a, b}
	}
	var out []agents.Agent
	for _, st := range s.agents.report.Installed() {
		out = append(out, st.Agent)
	}
	return out
}

// agentsAndRuntimesSettings is the unified Agent settings tab: the
// default runtime, then one list of agents where each row says both
// whether its command is installed here and whether it runs as an Alcove
// runtime, then running runtimes and task defaults, collapsed.
func (s *Shell) agentsAndRuntimesSettings(c *ui.Context, pal *palette) {
	s.primaryRuntimeSettings(c, pal)
	s.agentSettings(c, pal)
	s.allAgentsSettings(c, pal)
	s.runtimeAdvancedSettings(c, pal)
	s.gitActionSettings(c, pal)
}

// runtimeKindOf is the runtime kind a catalog agent runs as.
func runtimeKindOf(agentID string) string {
	if agentID == termsess.Claude {
		return "claude-code"
	}
	return agentID
}

// runtimePlugin is the installed plugin that provides runtime kind.
func (s *Shell) runtimePlugin(kind string) (host.Installed, bool) {
	r, ok := s.installed("@precinct/" + kind)
	if !ok || r.Incomplete || !hasCap(r, "runtime_provider") {
		return host.Installed{}, false
	}
	return r, true
}

// readyRuntimesFor returns the ready runtimes of kind or its modes (e.g.
// codex, codex-native).
func (s *Shell) readyRuntimesFor(kind string) []alrt.ProviderInfo {
	var out []alrt.ProviderInfo
	for _, r := range s.runtimeList() {
		if r.Ready && (r.Kind == kind || strings.HasPrefix(r.Kind, kind+"-")) {
			out = append(out, r)
		}
	}
	return out
}

// runtimeKindReady reports whether kind, or one of its modes (codex-native),
// is a ready runtime.
func (s *Shell) runtimeKindReady(kind string) bool {
	return len(s.readyRuntimesFor(kind)) > 0
}

// pendingRuntimePlugins are the installed runtime plugins whose runtime is
// not ready yet, by title, for the default runtime's hint.
func (s *Shell) pendingRuntimePlugins() []string {
	var out []string
	for _, r := range s.plugins {
		kind := displayName(r.Name)
		if _, ok := s.runtimePlugin(kind); ok && !s.runtimeKindReady(kind) {
			out = append(out, s.runtimeTitle(kind))
		}
	}
	return out
}

// Keep the plugin row until the detection report supplies its agent row.
func (s *Shell) pluginOnlyRuntimes() []host.Installed {
	var out []host.Installed
	for _, r := range s.plugins {
		kind := displayName(r.Name)
		if _, ok := s.runtimePlugin(kind); !ok {
			continue
		}
		known := false
		for _, a := range s.agents.report.Agents {
			if runtimeKindOf(a.ID) == kind {
				known = true
				break
			}
		}
		if !known {
			out = append(out, r)
		}
	}
	return out
}

func (s *Shell) agentSettings(c *ui.Context, pal *palette) {
	t := c.Theme()
	if s.isRemote() {
		ui.Text(c, tx("Agent 管理只管这台电脑上装的 Agent。先切回本机。")).FontSize(12.5).TextColor(t.TextMuted).Padding(0, 2)
		return
	}
	s.ensureAgents()
	st := &s.agents
	if st.report == nil {
		if st.detecting {
			// A look at this computer's executors is going on: the list it
			// will fill stands there waiting, so nothing floats loose
			// between two cards.
			ui.Column(c).Gap(8).Children(func() {
				ui.Row(c).Gap(8).AlignItems(ui.Center).Padding(0, 2).Children(func() {
					ui.Text(c, tx("已安装的执行者")).FontSize(13).Bold().Shrink(0)
					ui.Spacer(c)
					s.detectProgress(c, pal)
				})
				cardBox(c, pal, cardPlain).Children(func() {
					for i := range 2 {
						ui.Row(c).Key(i).Padding(12, 16).Height(56).Gap(12).AlignItems(ui.Center).
							BorderWidth(0, 0, 1, 0).BorderColor(pal.hairline).Children(func() {
							ui.Box(c).Size(32, 32).Radius(8).Background(pal.hover)
							ui.Column(c).Gap(4).Grow(1).MinWidth(0).Children(func() {
								ui.Box(c).Width(120).Height(9).Radius(4).Background(pal.hover)
								ui.Box(c).Width(72).Height(9).Radius(4).Background(pal.hover)
							})
						})
					}
				})
			})
		}
		return
	}
	// An agent is listed as installed when its command is here or a
	// runtime plugin runs it.
	var installed, others []agents.Status
	otherBusy := false
	for _, a := range st.report.Agents {
		_, hasPlugin := s.runtimePlugin(runtimeKindOf(a.ID))
		if a.Installed() || hasPlugin {
			installed = append(installed, a)
		} else {
			others = append(others, a)
			if op := st.ops[a.ID]; op != nil && (op.running || op.err != "") {
				otherBusy = true
			}
		}
	}
	extra := s.pluginOnlyRuntimes()
	ui.Column(c).Gap(8).Children(func() {
		ui.Row(c).Gap(8).AlignItems(ui.Center).Padding(0, 2).Children(func() {
			ui.Text(c, fmt.Sprintf(tx("已安装的执行者 · %d"), 1+len(installed)+len(extra))).FontSize(13).Bold()
			ui.Spacer(c)
			if st.detecting {
				s.detectProgress(c, pal)
			}
			if smallUsableButton(c, btnSecondary, tx("重新检测"), !st.detecting).Clicked() {
				s.detectAgents()
			}
		})
		cardBox(c, pal, cardPlain).Clip().Children(func() {
			ui.Column(c).Margin(0, 0, 0, 0).Children(func() {
				s.indexRuntimeRow(c, pal)
				for _, a := range installed {
					s.agentRow(c, pal, a)
				}
				for _, r := range extra {
					s.runtimeOnlyRow(c, pal, r)
				}
			})
		})
	})
	if len(others) > 0 {
		s.collapsibleGroup(c, pal, "agents:installable", tx("可以安装"), fmt.Sprintf(tx("%d 个可选"), len(others)), otherBusy, func() {
			for _, a := range others {
				s.agentRow(c, pal, a)
			}
		})
	}
	s.statusHookSettings(c, pal)
}

// indexRuntimeRow is Index in the list of executors, first and marked 内置:
// the one 新任务默认用 offers above is in the list it is picked from.
func (s *Shell) indexRuntimeRow(c *ui.Context, pal *palette) {
	ui.Row(c).Key("agent:index").Padding(12, 16).Gap(12).AlignItems(ui.Center).BorderWidth(0, 0, 1, 0).BorderColor(pal.hairline).Children(func() {
		s.indexPicture(c, 32)
		ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
			ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
				ui.Text(c, s.agentName()).FontSize(13.5).FontWeight(600)
				tag(c, pal, tx("内置"))
			})
			status(c, pal, markDone, tx("随 Alcove 安装和更新"))
		})
	})
}

// runtimeOnlyRow is a runtime plugin with no agent in the catalog.
func (s *Shell) runtimeOnlyRow(c *ui.Context, pal *palette, r host.Installed) {
	kind := displayName(r.Name)
	ui.Column(c).Key("rtplugin:"+r.Name).Padding(12, 16).Gap(8).BorderWidth(0, 0, 1, 0).BorderColor(pal.hairline).Children(func() {
		ui.Row(c).Gap(12).AlignItems(ui.Center).Children(func() {
			s.pluginMark(c, r.Name, 32)
			ui.Row(c).Grow(1).MinWidth(0).Gap(8).AlignItems(ui.Center).Children(func() {
				ui.Text(c, s.runtimeTitle(kind)).FontSize(13.5).FontWeight(600)
				tag(c, pal, tx("运行时"))
			})
		})
		s.runtimeLine(c, pal, kind)
	})
}

// runtimeInstallAction finds the 「安装运行时」 button inside a runtime
// plugin's settings_page contributions, so the agent row can offer a direct
// one-click install button without expanding the full settings form.
func (s *Shell) runtimeInstallAction(plugin string, pages []sidecar.Contribution) (pageID, btnID string, form *settingsForm, ok bool) {
	for _, ct := range pages {
		f := s.pluginForm(plugin, ct)
		for _, sec := range f.page.Sections {
			for _, fd := range sec.Fields {
				if fd.Type != "button" || fd.ID == "" {
					continue
				}
				label := strings.TrimSpace(fd.Label)
				if label == "安装运行时" {
					return ct.ID, fd.ID, f, true
				}
				switch strings.ToLower(fd.ID) {
				case "install", "install_managed", "install-managed", "install_runtime", "install-runtime":
					if strings.Contains(label, "安装") {
						return ct.ID, fd.ID, f, true
					}
				}
			}
		}
	}
	return "", "", nil, false
}

// runtimePageStatus reads live install progress or failure from a runtime
// plugin's settings_page contributions (e.g. managed-runtime's 「操作状态」
// section, which updates asynchronously after onUiAction returns).
func runtimePageStatus(pages []sidecar.Contribution) (busy bool, progress, errMsg string) {
	for _, ct := range pages {
		var page settingsPage
		if json.Unmarshal(ct.Raw, &page) != nil {
			continue
		}
		for _, sec := range page.Sections {
			desc := strings.TrimSpace(sec.Description)
			if desc == "" {
				continue
			}
			title := strings.TrimSpace(sec.Title)
			if title == "操作状态" {
				if strings.HasPrefix(desc, "正在") {
					return true, desc, ""
				}
				if strings.HasPrefix(desc, "操作失败") || strings.Contains(desc, "失败") || strings.Contains(desc, "异常") {
					return false, "", desc
				}
			} else if strings.HasPrefix(desc, "正在下载") || strings.HasPrefix(desc, "正在安装") || strings.HasPrefix(desc, "正在更新") {
				return true, desc, ""
			}
		}
	}
	return false, "", ""
}

// runtimeLine is the runtime half of an agent row: ready, or why not and
// where to set it up. When the plugin has declarative settings pages, they
// expand inline right under the row so the user never leaves 设置 › Agent.
func (s *Shell) runtimeLine(c *ui.Context, pal *palette, kind string) {
	t := c.Theme()
	r, ok := s.runtimePlugin(kind)
	if !ok {
		return
	}
	ready := s.readyRuntimesFor(kind)
	pages := s.contributions(r.Name, "settings_page")
	defKind := s.settings.RuntimeFor("")
	isDefault := false
	for _, rt := range ready {
		if rt.Kind == defKind {
			isDefault = true
			break
		}
	}
	installPageID, installBtnID, installForm, hasInstall := s.runtimeInstallAction(r.Name, pages)
	pageBusy, pageProgress, pageErr := runtimePageStatus(pages)
	installing := (hasInstall && installForm.busy) || pageBusy
	errMsg := ""
	if hasInstall && installForm.err != "" {
		errMsg = installForm.err
	} else if pageErr != "" {
		errMsg = pageErr
	}
	expanded := len(pages) > 0 && s.agents.openRuntime[r.Name]
	ui.Row(c).Padding(0, 0, 0, 44).Gap(8).AlignItems(ui.Center).Children(func() {
		if len(ready) > 0 {
			status(c, pal, markDone, tx("运行时已就绪"))
			if isDefault {
				tag(c, pal, tx("默认"))
			} else if len(ready) > 1 {
				ui.Text(c, tx("可在上方选作默认运行时")).FontSize(11.5).TextColor(t.TextMuted)
			}
		} else if installing {
			status(c, pal, markRun, tx("正在安装运行时"))
			if pageProgress != "" {
				ui.Text(c, pageProgress).FontSize(11.5).TextColor(t.TextMuted).Grow(1).MinWidth(0)
			}
		} else if errMsg != "" {
			status(c, pal, markFail, tx("安装失败"))
			if hasInstall {
				ui.Text(c, tx("可重试安装，或展开设置改为复用本机命令")).FontSize(11.5).TextColor(t.TextMuted).Grow(1).MinWidth(0)
			}
		} else {
			status(c, pal, markRest, tx("运行时未就绪"))
			msg := tx("在运行时设置里安装，或改为复用本机命令")
			if hasInstall {
				msg = tx("点击安装运行时，或展开设置改为复用本机命令")
			} else if len(pages) > 0 {
				msg = tx("展开设置以安装，或改为复用本机命令")
			}
			ui.Text(c, msg).FontSize(11.5).TextColor(t.TextMuted).Grow(1).MinWidth(0)
		}
		ui.Spacer(c)
		if len(ready) == 0 && hasInstall && !installing {
			if smallUsableButton(c, btnPrimary, tx("安装运行时"), true).Label(tx("安装 ") + s.runtimeTitle(kind) + tx(" 运行时")).Clicked() {
				s.submitWithTimeout(r.Name, installPageID, installForm, installBtnID, runtimeInstallTimeout)
			}
		}
		if len(ready) == 1 && !isDefault {
			if smallUsableButton(c, btnSecondary, tx("设为默认"), true).Label(tx("将 ") + s.runtimeTitle(ready[0].Kind) + tx(" 设为默认运行时")).Clicked() {
				st := s.settings
				st.DefaultRuntime = ready[0].Kind
				s.saveSettings(st)
			}
		}
		btnLabel := tx("运行时设置")
		if expanded {
			btnLabel = tx("收起设置")
		}
		if smallUsableButton(c, btnSecondary, btnLabel, true).Label(s.runtimeTitle(kind) + tx(" 运行时设置")).Clicked() {
			if len(pages) > 0 {
				if s.agents.openRuntime == nil {
					s.agents.openRuntime = map[string]bool{}
				}
				s.agents.openRuntime[r.Name] = !expanded
			} else {
				s.openPluginFrom(r.Name, PageSettings, tabAgents, "Agent")
			}
		}
	})
	if len(ready) == 0 && !installing && errMsg != "" && !expanded {
		ui.Column(c).Padding(0, 0, 0, 44).Children(func() {
			ui.Text(c, errMsg).FontSize(11.5).TextColor(t.Danger).Selectable()
		})
	}
	if expanded {
		ui.Column(c).Key("rtinline:"+r.Name).Padding(4, 0, 4, 44).Gap(8).Children(func() {
			for _, ct := range pages {
				s.settingsPageView(c, pal, r.Name, ct, false, len(pages) > 1)
			}
			ui.Row(c).AlignItems(ui.Center).Children(func() {
				ui.Spacer(c)
				if smallUsableButton(c, btnGhost, tx("插件详情…"), true).Label(s.runtimeTitle(kind) + tx(" 插件详情")).Clicked() {
					s.openPluginFrom(r.Name, PageSettings, tabAgents, "Agent")
				}
			})
		})
	}
}

func (s *Shell) agentRow(c *ui.Context, pal *palette, a agents.Status) {
	t := c.Theme()
	st := &s.agents
	op := st.ops[a.ID]
	busy := op != nil && op.running
	anyBusy := false
	for _, o := range st.ops {
		anyBusy = anyBusy || o.running
	}
	row := ui.Column(c).Key("agent:"+a.ID).Padding(12, 16).Gap(8).BorderWidth(0, 0, 1, 0).BorderColor(pal.hairline)
	revealSetting(c, pal, row, "agent:"+a.ID)
	row.Children(func() {
		ui.Row(c).Gap(12).AlignItems(ui.Center).Children(func() {
			s.agentFace(c, a.ID, 32)
			ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
				ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
					ui.Text(c, tx(a.Title)).FontSize(13.5).FontWeight(600)
					tag(c, pal, a.Vendor)
					if a.Pref.Disabled {
						tag(c, pal, "已停用")
					} else if _, ok := a.ACP(); ok {
						tag(c, pal, "原生对话")
					}
				})
				if !a.Installed() && !a.Supported() {
					ui.Text(c, tx("当前系统不支持一键安装")).FontSize(11.5).TextColor(t.TextMuted)
				}
				if a.Installed() {
					status(c, pal, markDone, agentVersionLine(a))
				}
			})
			if smallButton(c, btnGhost, tx("启动设置")).Label(fmt.Sprintf(tx("%s 启动设置"), a.Title)).Clicked() {
				if st.editor != nil && st.editor.id == a.ID {
					st.editor = nil
				} else {
					s.editAgent(a.Agent)
				}
			}
			switch {
			case busy:
				status(c, pal, markRun, tx("正在")+tx(op.verb))
			case !a.Installed() && !a.Supported():
				if smallButton(c, btnSecondary, tx("安装说明")).Clicked() {
					go openURL(a.Home)
				}
			case !a.Installed():
				b := smallUsableButton(c, btnSecondary, tx("安装"), !(anyBusy || !a.Supported() || !a.HasManager)).Label(tx("安装 ") + a.Title)
				if !a.HasManager && a.Supported() {
					b.Tooltip(tx("登录 shell 的 PATH 里没有 ") + a.Needs())
				}
				if b.Clicked() && !anyBusy {
					s.agentOp(a, "安装", a.InstallCommand())
				}
			default:
				// Already the newest the registry offers: nothing to update.
				if a.Managed && (a.Latest == "" || a.Outdated()) {
					label := tx("更新")
					if a.Outdated() {
						label = tx("更新到 ") + a.Latest
					}
					if smallUsableButton(c, btnSecondary, label, !anyBusy).Label(tx("更新 ")+a.Title).Clicked() && !anyBusy {
						s.agentOp(a, "更新", a.InstallCommand())
					}
				}
				if a.Managed {
					label := tx("卸载")
					b := removalButtonIf(c, label, !anyBusy)
					if st.confirm == a.ID {
						label = tx("确认卸载")
						b = smallUsableButton(c, btnDanger, label, !anyBusy)
					}
					if b.Label(label+" "+a.Title).Clicked() && !anyBusy {
						if st.confirm != a.ID {
							st.confirm = a.ID
						} else {
							st.confirm = ""
							s.agentOp(a, "卸载", a.UninstallCommand())
						}
					}
				}
			}
		})
		s.agentPreferences(c, pal, a)
		s.runtimeLine(c, pal, runtimeKindOf(a.ID))
		// What goes under the row lines up with its text, past the logo.
		ui.Column(c).Padding(0, 0, 0, 44).Gap(4).Children(func() {
			if !a.Installed() && a.Supported() && !a.HasManager {
				ui.Text(c, tx("需要先装 ")+a.Needs()).FontSize(11.5).TextColor(t.TextMuted)
			}
			// An install or update that went through says so, with the
			// version it left; else a click seems to do nothing.
			if op != nil && !op.running && op.err == "" && op.verb != "卸载" && a.Installed() && !st.detecting {
				msg := fmt.Sprintf(tx("%s完成"), tx(op.verb))
				if a.Version != "" {
					msg += tx("，当前版本 ") + a.Version
				}
				ui.Text(c, msg).FontSize(11.5).TextColor(t.Success)
			}
			if op != nil && (op.running || op.err != "") {
				if op.err != "" {
					ui.Text(c, fmt.Sprintf(tx("%s失败："), tx(op.verb))+op.err).FontSize(11.5).TextColor(t.Danger).Selectable()
				}
				if len(op.log) > 0 {
					codeBox(c, pal, strings.Join(op.log, "\n"), true)
				}
			}
		})
	})
}

// agentVersionLine is an installed agent's version and the newest one its
// package manager offers; a version it cannot read goes unsaid.
func agentVersionLine(a agents.Status) string {
	cur := tx("已安装")
	if a.Version != "" {
		cur = tx("当前 ") + a.Version
	}
	switch {
	case a.Latest == "":
		return cur
	case a.Version != "" && !a.Outdated():
		return cur + tx(" · 已是最新")
	}
	return cur + tx(" · 最新 ") + a.Latest
}

// agentOp runs an install, update or uninstall of a, keeping the last
// lines of its output, and detects again when it ends.
func (s *Shell) agentOp(a agents.Status, verb, command string) {
	if command == "" {
		return
	}
	st := &s.agents
	if st.ops == nil {
		st.ops = map[string]*agentOp{}
	}
	op := &agentOp{verb: verb, running: true, log: []string{"$ " + command}}
	st.ops[a.ID] = op
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
		defer cancel()
		err := agents.Run(ctx, command, func(line string) {
			line = strings.TrimRight(line, "\r")
			if strings.TrimSpace(line) == "" {
				return
			}
			s.post(func() {
				op.log = append(op.log, clip(line, 300))
				if len(op.log) > 12 {
					op.log = op.log[len(op.log)-12:]
				}
			})
		})
		s.post(func() {
			op.running = false
			if err != nil {
				op.err = describe(err)
			}
			s.detectAgents()
		})
	}()
}

// agentDestinations are where a task can go on, for 切换 Agent 继续 and
// the new task's runtime menu: the ready runtimes, then the installed
// agents in terminal sessions (this device only), as composer kinds.
func (s *Shell) agentDestinations() []rtOption {
	var out []rtOption
	for _, r := range s.readyRuntimes() {
		out = append(out, rtOption{kind: r.Kind, label: s.runtimeTitle(r.Kind)})
	}
	if !s.isRemote() || s.showsHost() {
		for _, a := range s.installedAgents() {
			out = append(out, rtOption{kind: draftTerminal + a.ID, label: s.runtimeTitle(draftTerminal + a.ID)})
		}
	}
	return out
}

// destTitle is what a destination kind is called, the runtime's title or
// the agent's.
func (s *Shell) destTitle(kind string) string {
	if p, ok := strings.CutPrefix(kind, draftTerminal); ok {
		return termsess.Title(p)
	}
	return s.runtimeTitle(alrt.NormalizeKind(kind))
}
