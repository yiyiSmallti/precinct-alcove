package shell

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/yiyiSmallti/precinct-alcove/internal/mesh"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/host"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/pkg"
)

func describeContributions(x *pkg.Contributions) string {
	if x == nil {
		return ""
	}
	var lines []string
	for _, cmd := range x.Commands {
		line := fmt.Sprintf(tx("命令 · %s (%s) → %s %s"), cmd.Title, cmd.ID, cmd.Action, cmd.Target)
		if cmd.Text != "" {
			line += " · " + cmd.Text
		}
		lines = append(lines, line)
	}
	for _, b := range x.Keybindings {
		lines = append(lines, tx("快捷键 · ")+b.Key+" → "+b.Command)
	}
	for _, h := range x.Hooks {
		lines = append(lines, describeHook(h))
	}
	for _, v := range x.Panels {
		lines = append(lines, tx("面板 · ")+v.Title)
	}
	for _, v := range x.Pages {
		lines = append(lines, tx("网页（在窗口里显示插件自己的页面）· ")+v.Title)
	}
	for _, v := range x.Status {
		lines = append(lines, tx("状态栏 · ")+v.Text)
	}
	for _, v := range x.Editors {
		kind := tx("编辑器 · ")
		if v.Entry != "" {
			kind = tx("网页编辑器（读取并修改打开的文件）· ")
		}
		lines = append(lines, kind+v.Title+" · "+strings.Join(slices.Concat(v.Extensions, v.Filenames), ", "))
	}
	for _, v := range x.Syntaxes {
		lines = append(lines, tx("语法 · ")+v.Title)
	}
	for _, v := range x.Themes {
		lines = append(lines, tx("主题 · ")+v.Title)
	}
	for _, v := range x.Icons {
		lines = append(lines, tx("图标 · ")+v.Title)
	}
	for _, v := range x.Fonts {
		lines = append(lines, tx("字体 · ")+v.Family)
	}
	for _, v := range x.Languages {
		lines = append(lines, tx("语言 · ")+v.DisplayName)
	}
	return strings.Join(lines, "\n")
}

// hookReach says what a sidecar hook is given and may do, for the dialog
// the user agrees in.
var hookReach = map[string]string{
	"terminal.send":           "读取、改写或拒绝任务接口发往普通终端的文字",
	"workspace.create.before": "改名或拒绝新建工作区",
	"workspace.create.after":  "得知新建工作区的位置",
	"agent.launch.before":     "改写命令行、添加环境变量或拒绝启动终端 Agent",
	"agent.prompt.before":     "读取、改写或拒绝自动发给 Agent 的消息",
	"agent.tool.before":       "读取、改写或拒绝终端 Agent 的工具调用",
	"agent.tool.after":        "读取终端 Agent 的工具调用结果",
	"editor.save.before":      "读取、改写或拒绝保存的文本",
}

func describeHook(h pkg.Hook) string {
	if h.Command != "" {
		return tx("事件 · ") + h.Event + " → " + h.Command
	}
	line := tx("边车钩子 · ") + h.Event + " · " + tx(hookReach[h.Event])
	if h.OnError == "deny" {
		line += tx(" · 插件出错时拒绝操作")
	}
	return line
}

func (s *Shell) extensionReview(c *ui.Context, p *host.Plan) {
	if p.Source != "" {
		ui.Text(c, tx("来源 · ")+p.Source).Selectable()
	}
	if p.Package.Alcove == nil {
		return
	}
	a := p.Package.Alcove
	if p.NeedsReview() {
		ui.Text(c, tx("权限或插件动作已变化，更新即重新授权")).TextColor(c.Theme().Danger)
		if p.SourceChanged() {
			ui.Text(c, tx("来源已改变 · 原来源 ")+p.Replaces.Source).TextColor(c.Theme().Danger).Selectable()
		}
		ui.Text(c, tx("原权限 · ")+strings.Join(p.Replaces.Capabilities, tx("、"))).FontSize(12)
	}
	if a.Contributes != nil || p.NeedsReview() || p.Source != "" {
		ui.Text(c, fmt.Sprintf("%s@%s · SHA-256 %s", p.Package.Name, p.Package.Version, p.SHA256)).FontSize(12).Selectable()
		if len(a.Sidecar) > 0 || len(a.MCP) > 0 {
			ui.Text(c, tx("含本机可执行代码，确认信任来源后再安装")).TextColor(c.Theme().Danger)
		}
		if a.Contributes != nil || len(a.MCP) > 0 || len(a.Profiles) > 0 || len(a.SkillDirs) > 0 || len(a.Previews) > 0 {
			ui.Text(c, fmt.Sprintf(tx("启用范围 %s · 技能 %v · 预览 %v · MCP 服务 %d"), reviewScope(a), a.SkillDirs, a.Previews, len(a.MCP))).FontSize(12)
		}
		if summary := describeContributions(a.Contributes); summary != "" {
			ui.Text(c, summary).FontSize(12).Selectable()
		}
	}
}

// reviewScope names the workspaces the package takes part in. One without
// profiles only adds data to the window, which every workspace shows.
func reviewScope(a *pkg.Alcove) string {
	if len(a.Profiles) == 0 && a.Contributes != nil {
		return tx("界面扩展对所有工作区生效")
	}
	if len(a.Profiles) == 0 {
		return tx("未声明")
	}
	return strings.Join(a.Profiles, tx("、"))
}

func (s *Shell) prepareSource(path string, git bool) {
	if s.planBusy || !s.localExtensions() || s.App == nil {
		return
	}
	s.planBusy, s.planErr = true, ""
	hostID := s.hostID
	go func() {
		req := mesh.PluginPrepareRequest{Path: path, Source: "folder"}
		if git {
			req.Source = "git"
		}
		// The resident host, where there is one, fetches and checks the
		// package against its own plugins: it is the one that installs it.
		var plan *host.Plan
		var token string
		var err error
		if hostID != "" {
			plan, token, err = s.hostPrepare(req)
		} else {
			plan, err = s.App.PreparePluginSource(context.Background(), req)
		}
		s.post(func() {
			s.planBusy = false
			if err != nil {
				s.planErr = describeInstall(err)
				s.extensionLog(s.planErr)
				return
			}
			waiting := s.plan != nil
			if waiting || !s.localExtensions() || s.hostID != hostID {
				if hostID != "" {
					s.discardHostPlan(hostID, token)
				} else {
					s.App.DiscardPlugin(plan)
				}
				return
			}
			s.plan, s.planSource, s.planHost, s.planToken = plan, path, hostID, token
		})
	}()
}

func (s *Shell) pickExtensionDir(dev bool) {
	if s.PickFolder == nil {
		return
	}
	go func() {
		path, err := s.PickFolder()
		s.post(func() {
			if err != nil {
				s.planErr = describe(err)
				return
			}
			if path == "" {
				return
			}
			if dev {
				s.watchDevelopment(path)
			} else {
				s.prepareSource(path, false)
			}
		})
	}()
}

func (s *Shell) extensionToolsView(c *ui.Context, pal *palette) {
	if !s.localExtensions() {
		s.openPlugins()
		return
	}
	pageHeader(c, pal, head{title: tx("来源与开发"), parents: []crumb{{label: tx("插件"), open: s.openPlugins}}})
	columnPage(c, pal, colW, func() {
		if s.planErr != "" {
			errorNote(c, s.planErr)
		}
		ui.Column(c).Children(func() {
			splitSection(c, pal, "signed", tx("安装已签名插件"), -1, func() { s.signedSources(c, pal) })
			splitSection(c, pal, "developer", tx("本机开发者模式"), -1, func() { s.developerTools(c, pal) })
			if len(s.ext.log) == 0 {
				return
			}
			splitSection(c, pal, "log", tx("开发日志"), -1, func() {
				ui.Column(c).Padding(8, 0).Gap(4).Children(func() {
					for i := len(s.ext.log) - 1; i >= 0; i-- {
						ui.Text(c, s.ext.log[i]).FontSize(12).LineHeight(1.5).TextColor(c.Theme().TextMuted).Selectable()
					}
				})
			})
		})
	})
}

// toolNote is what a section of 来源与开发 needs known before its buttons are
// pressed.
func toolNote(c *ui.Context, text string) {
	ui.Text(c, text).FontSize(13).LineHeight(1.5).TextColor(c.Theme().TextMuted)
}

// signedSources are the ways to install a signed plugin that is not in the
// market: a folder here, or a public Git repository.
func (s *Shell) signedSources(c *ui.Context, pal *palette) {
	ui.Column(c).Padding(8, 0).Gap(12).Children(func() {
		toolNote(c, tx("目录或仓库根目录需包含 plugin.tgz 和 plugin.tgz.sig，或源码与 alcove.sig。仅访问公开 HTTPS 仓库。"))
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			textField(c, pal, &s.ext.git, btnM, !s.planBusy).Placeholder(tx("https://…/插件.git")).Label(tx("Git 地址")).Grow(1).MinWidth(0)
			if usableButton(c, btnSecondary, tx("检查 Git 来源"), !s.planBusy && s.ext.git != "").Clicked() {
				s.prepareSource(strings.TrimSpace(s.ext.git), true)
			}
		})
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			if usableButton(c, btnSecondary, tx("选择本地文件夹…"), !s.planBusy && s.PickFolder != nil).Clicked() {
				s.pickExtensionDir(false)
			}
			if s.planBusy {
				ui.Spinner(c)
			}
		})
	})
}

// devUnload keys the question 关闭并卸载开发插件 asks before it acts.
const devUnload = "dev-unload"

// developerTools turn developer mode on and off and hold the plugin being
// written: what it asks for, and what it added once agreed to.
func (s *Shell) developerTools(c *ui.Context, pal *palette) {
	ui.Column(c).Padding(8, 0).Gap(12).Children(func() {
		toolNote(c, tx("仅当前窗口有效。加载未签名的声明式插件后，会自动重读 package.json。命令、快捷键、事件、面板或编辑器变化时暂停，重新同意后生效。带边车或网页编辑器的插件要签名后安装。"))
		if !s.ext.developer {
			ui.Row(c).Children(func() {
				if button(c, btnSecondary, tx("开启开发者模式")).Clicked() {
					s.ext.developer = true
					s.extensionLog(tx("已开启本机开发者模式"))
				}
			})
			return
		}
		ui.Row(c).Gap(8).Wrap().AlignItems(ui.Center).Children(func() {
			if usableButton(c, btnSecondary, tx("加载开发目录…"), s.PickFolder != nil).Clicked() {
				s.pickExtensionDir(true)
			}
			if s.danger.waiting(devUnload) {
				if button(c, btnSecondary, tx("不卸载")).Clicked() {
					s.danger.close()
				}
				if button(c, btnDanger, tx("确认卸载")).Clicked() && s.danger.press(devUnload) {
					s.ext.developer = false
					s.stopDevelopment()
					s.extensionLog(tx("已关闭开发者模式"))
				}
			} else if button(c, btnSecondary, tx("关闭并卸载开发插件")).Clicked() {
				s.danger.press(devUnload)
			}
		})
		w := s.ext.watch
		if w == nil {
			return
		}
		ui.Text(c, tx("未签名 · ")+w.dir).FontSize(13).Selectable()
		if w.problem != "" {
			errorNote(c, w.problem)
		}
		if p := w.pending; p != nil {
			heading(c, tx("请求加载 ")+p.Name+"@"+p.Version+" · "+p.Revision[:10], headingCard)
			ui.Text(c, describeContributions(p.Contributions)).FontSize(13).LineHeight(1.5).Selectable()
			ui.Row(c).Gap(8).Children(func() {
				if button(c, btnPrimary, tx("同意并加载")).Clicked() {
					w.active, w.pending = p, nil
					s.extensionLog(p.Name + tx(" · 已同意并加载"))
				}
				if button(c, btnSecondary, tx("拒绝")).Clicked() {
					s.stopDevelopment()
				}
			})
		} else if p := w.active; p != nil {
			ui.Text(c, p.Name+"@"+p.Version+tx(" · 已加载 · ")+p.Revision[:10]).FontSize(13)
			s.extensionOptions(c, pal, host.Installed{Name: p.Name, SignedBy: -1, Contributes: p.Contributions})
		}
	})
}
