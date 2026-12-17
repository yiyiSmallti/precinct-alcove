package shell

import (
	"context"
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/issues"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/permission"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/workspace"
	"github.com/yiyiSmallti/precinct-alcove/internal/mesh"
)

// projectSettingsUI is the project the 项目设置 part of the page is about, and
// what was read for it. Everything here is of that one project.
type projectSettingsUI struct {
	id        string // the one picked, "" for the one the window is in
	shown     string // the one drawn, whose drafts these are
	loadedFor string // the one read, "" to read again
	gen       int    // an answer of an earlier reading is dropped
	busy      bool
	err       string

	copies  app.WorktreeDefaults
	trust   app.ProjectTrust
	known   bool // copies and trust have been read
	mcp     []app.MCPServer
	sources []issues.SourceConfig

	drafts      map[string]*projectDraft
	confirmFull bool
	danger      dangerConfirm

	tints map[string]derived // by color, derive walks a long way
}

// projectDraft is a field typed in but not saved: from is the saved value it
// started at.
type projectDraft struct{ from, text string }

// projectIcons are the marks a project can have instead of its kind's.
var projectIcons = []struct {
	key, name string
	icon      *ui.SVG
}{
	{"code", "代码", icCode}, {"globe", "网页", icGlobe}, {"terminal", "命令行", icTerminal}, {"device", "设备", icDevice},
	{"table", "表格", icTable}, {"board", "看板", icBoard}, {"file", "文档", icFileText}, {"image", "图片", icImage},
	{"chat", "对话", icChat}, {"puzzle", "插件", icPuzzle}, {"bolt", "闪电", icBolt}, {"bulb", "灵感", icBulb}, {"sparkle", "星光", icSparkle},
}

// projectColors follow the institution presets, the same hues the rest of the
// window has.
var projectColors = append(slices.Clone(institutions[:4]), institution{"琥珀", "#A86A12"}, institution{"竹绿", "#3F7D3A"}, institution{"橘红", "#C2501F"})

func projectIcon(key string) *ui.SVG {
	for _, p := range projectIcons {
		if p.key == key {
			return p.icon
		}
	}
	return nil
}

// wsTint is the color of workspace id's mark: the project's own, fit for the
// paper it is on, else rest.
func (s *Shell) wsTint(c *ui.Context, id string, rest ui.Color) ui.Color {
	return s.tint(c, s.settings.Project(id).Color, rest)
}

func (s *Shell) tint(c *ui.Context, hex string, rest ui.Color) ui.Color {
	if _, ok := parseHex(hex); !ok {
		return rest
	}
	d, ok := s.project.tints[hex]
	if !ok {
		d = derive(hex)
		if s.project.tints == nil {
			s.project.tints = map[string]derived{}
		}
		s.project.tints[hex] = d
	}
	if c.Theme().Dark {
		return d.dark
	}
	return d.light
}

// projectPage is the end of the id of a browser page the user opens in
// workspace ws: the project's profile, "" for the shared one, also when the
// profile is gone.
func (s *Shell) projectPage(ws string) string {
	page := s.settings.Project(ws).BrowserPage
	if page == "" || s.factory == nil || s.isRemote() {
		return ""
	}
	if name, ok := strings.CutPrefix(page, "profile:"); ok && !slices.Contains(s.profileFor("").Profiles, name) {
		return ""
	}
	return ":" + page
}

// openProjectSettings shows workspace id's settings.
func (s *Shell) openProjectSettings(id string) {
	s.pickProject(id)
	s.jumpSetting(tabGitPage, "", "project:pick")
}

func (s *Shell) pickProject(id string) {
	s.project.id, s.project.loadedFor = id, ""
}

// leave has the page start at the project the window is then in, read anew.
func (p *projectSettingsUI) leave() { p.id, p.loadedFor = "", "" }

// show starts project id with nothing typed or asked.
func (p *projectSettingsUI) show(id string) {
	if p.shown == id {
		return
	}
	p.shown, p.loadedFor = id, ""
	p.known, p.mcp = false, nil
	p.drafts, p.confirmFull, p.err = nil, false, ""
	p.danger.close()
}

// settingProjects are the workspaces with settings of their own: the user's,
// not the folders an organization shares.
func (s *Shell) settingProjects() []workspace.Workspace {
	var out []workspace.Workspace
	for _, w := range s.workspaces {
		if w.OwnerName() == workspace.Personal && w.ID != s.scratchID {
			out = append(out, w)
		}
	}
	if w := s.find(s.scratchID); w != nil && s.scratchID != "" {
		out = append(out, *w)
	}
	return out
}

// settingProject is the project the page shows: the one picked, else the one
// the window was in, else the first.
func (s *Shell) settingProject() (workspace.Workspace, bool) {
	all := s.settingProjects()
	for _, id := range []string{s.project.id, s.curWS} {
		if i := slices.IndexFunc(all, func(w workspace.Workspace) bool { return w.ID == id }); id != "" && i >= 0 {
			return all[i], true
		}
	}
	if len(all) == 0 {
		return workspace.Workspace{}, false
	}
	return all[0], true
}

// editProject changes the options of workspace id.
func (s *Shell) editProject(id string, edit func(*app.ProjectOptions)) {
	st := s.settings
	o := st.Project(id)
	edit(&o)
	st.SetProject(id, o)
	if !s.isRemote() {
		// The next click, before this one is on disk, starts from it.
		s.settings = st
	}
	s.saveSettings(st)
}

// projectRoot is the repository of project w, "" when copies of it cannot be
// made here.
func (s *Shell) projectRoot(w workspace.Workspace) string {
	if s.isRemote() || s.App == nil {
		return ""
	}
	if v := s.view(w.ID); v != nil && s.worktreeReason(v) == "" {
		return v.wtOptions.root
	}
	return ""
}

// loadProject reads what the project keeps outside the settings.
func (s *Shell) loadProject(w workspace.Workspace) {
	p := &s.project
	if s.App == nil || s.isRemote() || p.loadedFor == w.ID {
		return
	}
	p.loadedFor = w.ID
	p.gen++
	gen, root := p.gen, s.projectRoot(w)
	go func() {
		var copies app.WorktreeDefaults
		var trust app.ProjectTrust
		var err error
		if root != "" {
			if copies, err = s.App.WorktreeDefaults(root); err == nil {
				trust, err = s.App.ProjectTrust(root)
			}
		}
		servers, mcpErr := s.App.MCPServers(w.ID)
		sources, srcErr := s.App.IssueSources()
		if err == nil {
			err = mcpErr
		}
		if err == nil {
			err = srcErr
		}
		s.post(func() {
			if p.gen != gen {
				return
			}
			p.copies, p.trust, p.known, p.mcp, p.sources = copies, trust, root != "", servers, sources
			if err != nil {
				p.err = describe(err)
			}
		})
	}()
}

// changeProject runs a change kept outside the settings, then reads the
// project again.
func (s *Shell) changeProject(work func() error) {
	p := &s.project
	if p.busy {
		return
	}
	p.busy, p.err = true, ""
	go func() {
		err := work()
		s.post(func() {
			p.busy = false
			p.loadedFor = ""
			if err != nil {
				p.err = describe(err)
			}
		})
	}()
}

// editCopies changes the defaults of the repository's copies, which the
// composer's copy menu shows too.
func (s *Shell) editCopies(root string, edit func(*app.WorktreeDefaults)) {
	s.changeProject(func() error {
		err := s.App.EditWorktreeDefaults(root, edit)
		if def, e := s.App.WorktreeDefaults(root); err == nil && e == nil {
			s.post(func() {
				if w := s.find(s.project.shown); w != nil && s.projectRoot(*w) == root {
					s.project.copies = def
				}
				for _, v := range s.views {
					if v.wtOptions.root == root {
						v.wtOptions.auto, v.wtOptions.defaultBase = def.Auto, def.Base
					}
				}
			})
		}
		return err
	})
}

func (s *Shell) renameProject(w workspace.Workspace, name string) {
	named := func() {
		for i := range s.workspaces {
			if s.workspaces[i].ID == w.ID {
				s.workspaces[i].Name = name
			}
		}
		if v := s.views[w.ID]; v != nil {
			v.ws.Name = name
		}
	}
	if !s.isRemote() {
		s.changeProject(func() error {
			err := s.App.RenameWorkspace(w.ID, name)
			if err == nil {
				s.post(named)
			}
			return err
		})
		return
	}
	rc := s.remote.activeClient
	if rc == nil {
		return
	}
	s.changeProject(func() error {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		err := rc.Call(ctx, mesh.MethodWorkspaceRename, mesh.WorkspaceRenameRequest{ID: w.ID, Name: name}, nil)
		if err == nil {
			s.post(func() {
				if s.remote.activeClient == rc {
					named()
					s.refreshActiveRemote()
				}
			})
		}
		return err
	})
}

// projectDraft is the text typed for key, started again when the saved value
// is another and nothing was typed.
func (s *Shell) projectDraft(key, saved string) *projectDraft {
	p := &s.project
	d := p.drafts[key]
	if d == nil || d.from != saved && (d.text == d.from || d.text == saved) {
		d = &projectDraft{saved, saved}
		if p.drafts == nil {
			p.drafts = map[string]*projectDraft{}
		}
		p.drafts[key] = d
	}
	return d
}

// projectField is a line of text saved with Enter or the button that comes up
// once it differs from what is saved.
func (s *Shell) projectField(c *ui.Context, pal *palette, key, label, placeholder, saved string, save func(string)) {
	d := s.projectDraft(key, saved)
	ui.Row(c).Key("field:" + key).Gap(8).AlignItems(ui.Center).Grow(1).MinWidth(0).Children(func() {
		in := textField(c, pal, &d.text, btnM, true).Label(label).Placeholder(placeholder).Width(260).MinWidth(0).Shrink(1)
		text := strings.TrimSpace(d.text)
		if text == saved {
			return
		}
		if smallButton(c, btnSecondary, tx("保存")).Key("save:"+key).Clicked() || in.Submitted() {
			d.text = text
			save(text)
		}
	})
}

// projectScript is projectField for a script.
func (s *Shell) projectScript(c *ui.Context, pal *palette, key, label, saved string, save func(string)) {
	d := s.projectDraft(key, saved)
	ui.Column(c).Key("field:" + key).Gap(8).Grow(1).MinWidth(0).Children(func() {
		areaField(c, pal, &d.text, btnM, true).Lines(2, 10).Font(pal.mono).Label(label).Placeholder(tx("留空使用项目自带的脚本"))
		if d.text != saved {
			ui.Row(c).Gap(8).Children(func() {
				if smallButton(c, btnSecondary, tx("保存")).Key("save:" + key).Clicked() {
					save(d.text)
				}
				if smallButton(c, btnGhost, tx("还原")).Key("undo:" + key).Clicked() {
					d.text = saved
				}
			})
		}
	})
}

// projectPick is a drop-down over values named by labels.
func projectPick(c *ui.Context, label, cur string, values, labels []string, pick func(string)) {
	shown := ""
	if i := slices.Index(values, cur); i >= 0 {
		shown = labels[i]
	}
	if ui.Select(c, &shown, labels).Label(label).Width(260).Changed() {
		if i := slices.Index(labels, shown); i >= 0 {
			pick(values[i])
		}
	}
}

// projectLabels names projects, with the folder for those named alike.
func (s *Shell) projectLabels(all []workspace.Workspace) (ids, labels []string) {
	n := map[string]int{}
	for _, w := range all {
		n[s.wsName(w)]++
	}
	for _, w := range all {
		name := s.wsName(w)
		if n[name] > 1 {
			name += " · " + shortDir(w.Dir)
		}
		ids, labels = append(ids, w.ID), append(labels, name)
	}
	return ids, labels
}

// projectSettings draws the per-project settings, on the 工作区与 Git page.
func (s *Shell) projectSettings(c *ui.Context, pal *palette) {
	w, ok := s.settingProject()
	if !ok {
		return
	}
	s.project.show(w.ID)
	s.loadProject(w)
	t, p := c.Theme(), &s.project
	o := s.settings.Project(w.ID)
	edit := func(f func(*app.ProjectOptions)) { s.editProject(w.ID, f) }
	local, own := !s.isRemote(), w.ID != s.scratchID
	root := s.projectRoot(w)

	ui.Column(c).Key("project-settings").Gap(12).Children(func() {
		settingsGroup(c, pal, tx("项目设置"), func() {
			prefRowKey(c, pal, "project:pick", tx("项目"), tx("下面的设置只用于这个项目，没有改过的沿用整机设置"), func() {
				ids, labels := s.projectLabels(s.settingProjects())
				projectPick(c, tx("要设置的项目"), w.ID, ids, labels, s.pickProject)
			})
			if own {
				prefRowKey(c, pal, "project:name", tx("显示名称"), tx("只改 Alcove 里的名字，文件夹不改名"), func() {
					s.projectField(c, pal, "name", tx("项目的显示名称"), "", w.Name, func(name string) {
						if name != "" {
							s.renameProject(w, name)
						}
					})
				})
			}
			prefRowKey(c, pal, "project:icon", tx("图标"), "", func() { s.projectIconPick(c, pal, o, edit) })
			prefRowKey(c, pal, "project:color", tx("图标颜色"), "", func() {
				ui.Row(c).Gap(4).AlignItems(ui.Center).Wrap().Children(func() {
					if swatch(c, pal, "project-color-none", tx("默认颜色"), t.TextMuted, o.Color == "") {
						edit(func(o *app.ProjectOptions) { o.Color = "" })
					}
					for _, in := range projectColors {
						if swatch(c, pal, "project-color-"+in.hex, tx(in.name), s.tint(c, in.hex, t.TextMuted), o.Color == in.hex) {
							edit(func(o *app.ProjectOptions) { o.Color = in.hex })
						}
					}
				})
			})
			if root == "" || !s.isSectionOpen("project:copies", false) {
				p.failure(c)
			}
		})

		s.collapsibleGroup(c, pal, "project:tasks", tx("这个项目的新任务"), tx("执行者、权限和关联的 Issue"), false, func() {
			s.projectTaskRows(c, pal, o, edit)
		})
		if root != "" {
			s.collapsibleGroup(c, pal, "project:copies", tx("这个项目的独立副本"), tx("基线、分支前缀、脚本和清理"), false, func() {
				s.projectCopyRows(c, pal, root, o, edit)
			})
		}
		s.collapsibleGroup(c, pal, "project:commits", tx("这个项目的提交"), tx("提交作者和 Git 钩子"), false, func() {
			s.projectCommitRows(c, pal, o, edit)
		})
		if local {
			s.collapsibleGroup(c, pal, "project:tools", tx("这个项目的格式化和浏览器"), tx("保存时格式化、格式化命令和浏览器配置档"), false, func() {
				s.projectToolRows(c, pal, o, edit)
			})
			s.collapsibleGroup(c, pal, "project:mcp", tx("这个项目的 MCP 服务"), tx("这个项目的任务能用哪些服务"), false, func() {
				s.projectMCPRows(c, pal, w)
			})
			s.collapsibleGroup(c, pal, "project:secrets", tx("这个项目的密钥"), tx("注入任务和终端的环境变量"), false, func() {
				s.projSecrets.wsIDFor(w.ID)
				s.maybeLoadProjectSecrets()
				s.projectSecretList(c, pal, w.ID)
			})
		}
		if own {
			settingsGroup(c, pal, "", func() {
				prefRowKey(c, pal, "project:remove", tx("从 Alcove 移除"), tx("任务记录和这里的设置会一起删掉，磁盘上的项目文件夹不动"), func() {
					ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
						label, asked := tx("移除项目…"), p.danger.waiting("remove")
						if asked {
							label = tx("确认移除这个项目")
						}
						if removalButton(c, label).Key("project-remove").Clicked() && p.danger.press("remove") {
							if v := s.view(w.ID); v != nil {
								s.pickProject("")
								s.removeWorkspaceUndoable(v)
							}
						}
						if asked && smallButton(c, btnGhost, tx("取消")).Key("project-remove-cancel").Clicked() {
							p.danger.close()
						}
					})
				})
			})
		}
	})
}

// failure says what went wrong with the last reading or change.
func (p *projectSettingsUI) failure(c *ui.Context) {
	if p.err != "" {
		ui.Text(c, p.err).FontSize(12).TextColor(c.Theme().Danger).Padding(8, 16).Selectable()
	}
}

// wsIDFor has the secrets shown be workspace id's.
func (u *projectSecretsUI) wsIDFor(id string) {
	if u.wsID != id {
		*u = projectSecretsUI{wsID: id, loading: u.loading}
	}
}

func (s *Shell) projectIconPick(c *ui.Context, pal *palette, o app.ProjectOptions, edit func(func(*app.ProjectOptions))) {
	t := c.Theme()
	tint := s.tint(c, o.Color, t.Text)
	ui.Row(c).Gap(4).Wrap().Children(func() {
		one := func(key, name string, ic *ui.SVG) {
			b := ui.Row(c).Key("project-icon-"+key).Size(28, 28).Radius(8).AlignItems(ui.Center).Justify(ui.Center).
				Cursor(ui.CursorPointer).Focusable().Label(name).Tooltip(name)
			ink := t.TextMuted
			switch {
			case o.Icon == key:
				b.Background(pal.selected)
				ink = tint
			case b.Hovered():
				b.Background(pal.hover)
			}
			b.Children(func() { ui.Icon(c, ic).Size(16, 16).TextColor(ink) })
			if b.Clicked() && o.Icon != key {
				edit(func(o *app.ProjectOptions) { o.Icon = key })
			}
		}
		one("", tx("默认图标"), icFolder)
		for _, p := range projectIcons {
			one(p.key, tx(p.name), p.icon)
		}
	})
}

func (s *Shell) projectTaskRows(c *ui.Context, pal *palette, o app.ProjectOptions, edit func(func(*app.ProjectOptions))) {
	t, p := c.Theme(), &s.project
	prefRowKey(c, pal, "project:runtime", tx("执行者"), tx("在这个项目里新建任务时默认用它，自动化另有自己的设置"), func() {
		opts, pick := s.defaultRuntimeOptions(o.Runtime, tx("跟随整机设置"))
		s.runtimeChooser(c, pal, tx("这个项目的执行者"), opts, pick, func(kind string) {
			edit(func(o *app.ProjectOptions) { o.Runtime = kind })
		})
	})
	prefRowKey(c, pal, "project:permission", tx("权限"), tx("插件和 Agent 在这个项目里发起的任务，不会超过这一档"), func() {
		ui.Column(c).Gap(8).Grow(1).MinWidth(0).Children(func() {
			tiers := []string{"", permission.ReadOnly, permission.Ask, permission.AcceptEdits, permission.Plan, permission.Workspace, permission.Full}
			labels := []string{tx("跟随整机设置")}
			for _, tier := range tiers[1:] {
				labels = append(labels, tx(permission.Labels[tier]))
			}
			projectPick(c, tx("这个项目的权限"), o.Permission, tiers, labels, func(tier string) {
				p.confirmFull = tier == permission.Full
				if !p.confirmFull {
					edit(func(o *app.ProjectOptions) { o.Permission = tier })
				}
			})
			if p.confirmFull {
				ui.Text(c, tx("这个项目的新任务默认「完全放行」？之后新建的任务")+tx(permission.Hints[permission.Full])).FontSize(12).TextColor(t.Danger)
				ui.Row(c).Gap(8).Children(func() {
					if smallButton(c, btnDanger, tx("确认放行")).Key("project-full").Clicked() {
						p.confirmFull = false
						edit(func(o *app.ProjectOptions) { o.Permission = permission.Full })
					}
					if smallButton(c, btnSecondary, tx("取消")).Key("project-full-cancel").Clicked() {
						p.confirmFull = false
					}
				})
			} else if o.Permission != "" {
				ui.Text(c, tx(permission.Hints[o.Permission])).FontSize(12).TextColor(pal.subtle)
			}
		})
	})
	if s.isRemote() {
		return
	}
	prefRowKey(c, pal, "project:issues", tx("关联的 Issue"), tx("从这些 Issue 开始的任务会进这个项目，在项目里打开 Issue 页也先显示它们"), func() {
		ui.Column(c).Gap(8).Grow(1).MinWidth(0).Children(func() {
			ids, labels := []string{""}, []string{tx("不关联")}
			for _, src := range p.sources {
				name := src.DisplayName()
				if slices.Contains(labels, name) {
					name += " · " + src.ID
				}
				ids, labels = append(ids, src.ID), append(labels, name)
			}
			if o.IssueSource != "" && !slices.Contains(ids, o.IssueSource) {
				ids, labels = append(ids, o.IssueSource), append(labels, tx("已删除的来源"))
			}
			projectPick(c, tx("Issue 来源"), o.IssueSource, ids, labels, func(id string) {
				edit(func(o *app.ProjectOptions) { o.IssueSource, o.IssueTarget = id, "" })
			})
			if o.IssueSource != "" {
				s.projectField(c, pal, "issues:"+o.IssueSource, tx("仓库、团队或 Jira 项目键"), tx("如 owner/repo 或 KEY，留空为整个来源"), o.IssueTarget, func(target string) {
					edit(func(o *app.ProjectOptions) { o.IssueTarget = target })
				})
			} else if len(p.sources) == 0 {
				ui.Text(c, tx("先在 Issue 页添加一个来源")).FontSize(12).TextColor(pal.subtle)
			}
		})
	})
}

func (s *Shell) projectCopyRows(c *ui.Context, pal *palette, root string, o app.ProjectOptions, edit func(func(*app.ProjectOptions))) {
	t, p := c.Theme(), &s.project
	d := app.DefaultWorktreeDefaults()
	if p.known {
		d = p.copies
	}
	ready := p.known && !p.busy
	flip := func(key, label, hint string, on bool, set func(*app.WorktreeDefaults, bool)) {
		prefRowKey(c, pal, key, label, hint, func() {
			if toggle(c, &on).Label(label).Disabled(!ready).Changed() {
				s.editCopies(root, func(d *app.WorktreeDefaults) { set(d, on) })
			}
		})
	}
	flip("project:auto", tx("新任务自动创建副本"), "", d.Auto, func(d *app.WorktreeDefaults, on bool) { d.Auto = on })
	prefRowKey(c, pal, "project:base", tx("默认基线"), tx("新副本从哪个分支或提交开始"), func() {
		s.projectField(c, pal, "base", tx("这个项目的默认基线"), tx("留空使用当前提交"), d.Base, func(base string) {
			s.editCopies(root, func(d *app.WorktreeDefaults) { d.Base = base })
		})
	})
	flip("project:gituser", tx("用 Git 用户名作分支前缀"), "", d.GitUser, func(d *app.WorktreeDefaults, on bool) { d.GitUser = on })
	prefRowKey(c, pal, "project:prefix", tx("分支前缀"), "", func() {
		if d.GitUser {
			ui.Text(c, tx("正在用 Git 用户名")).FontSize(12).TextColor(pal.subtle)
			return
		}
		s.projectField(c, pal, "prefix", tx("这个项目的分支前缀"), tx("如 team/，留空不加"), d.Prefix, func(prefix string) {
			s.editCopies(root, func(d *app.WorktreeDefaults) { d.Prefix = prefix })
		})
	})
	flip("project:config", tx("使用项目配置"), tx("创建副本时运行脚本，共享和复制项目指定的文件夹"), !d.SkipSetup, func(d *app.WorktreeDefaults, on bool) { d.SkipSetup = !on })
	prefRowKey(c, pal, "project:setup", tx("创建脚本"), tx("新副本建好后运行，代替项目自带的"), func() {
		s.projectScript(c, pal, "setup", tx("这个项目的创建脚本"), d.Setup, func(text string) {
			s.editCopies(root, func(d *app.WorktreeDefaults) { d.Setup = text })
		})
	})
	prefRowKey(c, pal, "project:archive", tx("归档脚本"), tx("删除副本前运行，代替项目自带的"), func() {
		s.projectScript(c, pal, "archive", tx("这个项目的归档脚本"), d.Archive, func(text string) {
			s.editCopies(root, func(d *app.WorktreeDefaults) { d.Archive = text })
		})
	})
	prefRowKey(c, pal, "project:trust", tx("信任项目配置"), tx("脚本会在这台电脑上执行命令，内容变了会重新问你"), func() {
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			text := ""
			switch {
			case !p.known:
				text = tx("正在读取…")
			case p.trust.None:
				text = tx("没有要确认的配置")
			case p.trust.Review != nil:
				text = tx("还没有信任")
			default:
				text = tx("已信任")
			}
			ui.Text(c, text).FontSize(12.5).TextColor(t.TextMuted)
			if review := p.trust.Review; ready && review != nil {
				if smallButton(c, btnSecondary, tx("查看并信任")).Key("project-trust").Clicked() {
					s.changeProject(func() error { return s.askCopyTrust(context.Background(), review) })
				}
			} else if ready && !p.trust.None && p.err == "" {
				if smallButton(c, btnSecondary, tx("撤销信任")).Key("project-distrust").Clicked() {
					s.changeProject(func() error { return s.App.DistrustProject(root) })
				}
			}
		})
	})
	p.failure(c)
	prefRowKey(c, pal, "project:keep", tx("不自动清理副本"), tx("自动清理会跳过这个项目，仍可以手动清理"), func() {
		on := o.KeepCopies
		if toggle(c, &on).Label(tx("不自动清理副本")).Changed() {
			edit(func(o *app.ProjectOptions) { o.KeepCopies = on })
		}
	})
}

func (s *Shell) projectCommitRows(c *ui.Context, pal *palette, o app.ProjectOptions, edit func(func(*app.ProjectOptions))) {
	prefRowKey(c, pal, "project:author", tx("提交作者"), tx("用于这个项目里的提交，包括新开的任务和终端。留空沿用 Git 的设置"), func() {
		name, email := s.projectDraft("author-name", o.AuthorName), s.projectDraft("author-email", o.AuthorEmail)
		ui.Column(c).Gap(8).Grow(1).MinWidth(0).Children(func() {
			textField(c, pal, &name.text, btnM, true).Label(tx("作者姓名")).Placeholder(tx("姓名")).Width(260)
			textField(c, pal, &email.text, btnM, true).Label(tx("作者邮箱")).Placeholder("name@example.com").Width(260)
			n, e := strings.TrimSpace(name.text), strings.TrimSpace(email.text)
			if n == o.AuthorName && e == o.AuthorEmail {
				return
			}
			if err := app.CheckCommitAuthor(n, e); err != nil {
				ui.Text(c, tx(err.Error())).FontSize(12).TextColor(pal.subtle)
				return
			}
			if smallButton(c, btnSecondary, tx("保存")).Key("save:author").Clicked() {
				name.text, email.text = n, e
				edit(func(o *app.ProjectOptions) { o.AuthorName, o.AuthorEmail = n, e })
			}
		})
	})
	prefRowKey(c, pal, "project:hooks", tx("运行 Git 钩子"), tx("关掉后，在 Alcove 里提交、合并和推送不运行项目的钩子。任务和终端里的 Git 命令不受影响"), func() {
		on := !o.SkipHooks
		if toggle(c, &on).Label(tx("运行 Git 钩子")).Changed() {
			edit(func(o *app.ProjectOptions) { o.SkipHooks = !on })
		}
	})
}

func (s *Shell) projectToolRows(c *ui.Context, pal *palette, o app.ProjectOptions, edit func(func(*app.ProjectOptions))) {
	prefRowKey(c, pal, "project:format", tx("保存时格式化"), "", func() {
		values := []string{"", "on", "off"}
		cur := max(slices.Index(values, o.FormatOnSave), 0)
		if segmentPick(c, pal, "project-format", tx("保存时格式化"), &cur, tx("跟随整机"), tx("格式化"), tx("不格式化")) {
			edit(func(o *app.ProjectOptions) { o.FormatOnSave = values[cur] })
		}
	})
	prefRowKey(c, pal, "project:formatter", tx("格式化命令"), tx("代替整机设置里的命令，留空沿用"), func() {
		hint := s.settings.Editor.FormatCommand
		if hint == "" {
			hint = tx("按文件类型自动选择")
		}
		s.projectField(c, pal, "formatter", tx("这个项目的格式化命令"), hint, o.FormatCommand, func(cmd string) {
			edit(func(o *app.ProjectOptions) { o.FormatCommand = cmd })
		})
	})
	if s.factory == nil {
		return // one browser session for everything: nothing to choose
	}
	prefRowKey(c, pal, "project:browser", tx("浏览器配置档"), tx("你在这个项目里新开的网页用它的登录状态，Agent 打开的网页仍用共享配置档"), func() {
		values, labels := []string{"", "workspace"}, []string{tx("共享配置档"), tx("项目独立配置档")}
		for _, name := range s.profileFor("").Profiles {
			values, labels = append(values, "profile:"+name), append(labels, name)
		}
		projectPick(c, tx("这个项目的浏览器配置档"), o.BrowserPage, values, labels, func(page string) {
			edit(func(o *app.ProjectOptions) { o.BrowserPage = page })
		})
	})
}

func (s *Shell) projectMCPRows(c *ui.Context, pal *palette, w workspace.Workspace) {
	p := &s.project
	if len(p.mcp) == 0 {
		ui.Text(c, tx("还没有 MCP 服务，可以在插件页添加")).FontSize(12.5).TextColor(c.Theme().TextMuted).Padding(12, 16)
		return
	}
	for i, v := range p.mcp {
		hint := ""
		if v.Plugin != "" {
			hint = tx("来自插件 ") + s.packageTitle(v.Plugin)
		}
		// One row a server: they are found through the group, not by name.
		formField(c, v.Name, hint, narrowForm(c), func() {
			on := v.Enabled
			if toggle(c, &on).Label(v.Name).Changed() {
				p.mcp = slices.Clone(p.mcp)
				p.mcp[i].Enabled = on
				s.changeProject(func() error { return s.App.SetMCPServerEnabled(v.Plugin, v.Name, w.ID, on) })
				s.mcp.loaded = false
			}
		}).Key("project-mcp:"+v.Plugin+":"+v.Name).Padding(pal.rowPadV, 16).BorderWidth(0, 0, 1, 0).BorderColor(pal.hairline)
	}
}

// projectSettingRows indexes what projectSettings draws.
func (s *Shell) projectSettingRows(add settingIndex) {
	w, ok := s.settingProject()
	if !ok {
		return
	}
	local, own := !s.isRemote(), w.ID != s.scratchID
	add("", "项目设置", tx("项目设置"), "项目 仓库 project repository settings")
	add("", "project:pick", tx("项目"), "项目设置 选择项目 project")
	if own {
		add("", "project:name", tx("显示名称"), "项目设置 重命名 名称 rename project name")
	}
	add("", "project:icon", tx("图标"), "项目设置 图标 project icon")
	add("", "project:color", tx("图标颜色"), "项目设置 颜色 标记 project color")

	fold := "project:tasks"
	add(fold, fold, tx("这个项目的新任务"), "项目设置 默认 执行者 权限 project task agent")
	add(fold, "project:runtime", tx("执行者"), "项目设置 默认 Agent project runtime agent")
	add(fold, "project:permission", tx("权限"), "项目设置 默认权限 project permission")
	if local {
		add(fold, "project:issues", tx("关联的 Issue"), "项目设置 Jira GitHub GitLab Linear 项目 团队 tracker")
	}
	if s.projectRoot(w) != "" {
		fold = "project:copies"
		add(fold, fold, tx("这个项目的独立副本"), "项目设置 工作树 副本 worktree")                // ui-word: 搜索词
		add(fold, "project:auto", tx("新任务自动创建副本"), "项目设置 工作树 隔离 worktree auto") // ui-word: 搜索词
		add(fold, "project:base", tx("默认基线"), "项目设置 分支 base branch ref")
		add(fold, "project:gituser", tx("用 Git 用户名作分支前缀"), "项目设置 分支 branch prefix username")
		add(fold, "project:prefix", tx("分支前缀"), "项目设置 分支 branch prefix")
		add(fold, "project:config", tx("使用项目配置"), "项目设置 共享目录 复制规则 跳过脚本 project config")
		add(fold, "project:setup", tx("创建脚本"), "项目设置 安装 初始化 setup script hook")
		add(fold, "project:archive", tx("归档脚本"), "项目设置 删除 清理 archive script hook")
		add(fold, "project:trust", tx("信任项目配置"), "项目设置 脚本 确认 trust script")
		add(fold, "project:keep", tx("不自动清理副本"), "项目设置 空间 例外 cleanup space keep")
	}
	fold = "project:commits"
	add(fold, fold, tx("这个项目的提交"), "项目设置 Git 提交 commit")
	add(fold, "project:author", tx("提交作者"), "项目设置 姓名 邮箱 git author name email")
	add(fold, "project:hooks", tx("运行 Git 钩子"), "项目设置 git hooks pre-commit")
	if local {
		fold = "project:tools"
		add(fold, fold, tx("这个项目的格式化和浏览器"), "项目设置 格式化 浏览器 format browser")
		add(fold, "project:format", tx("保存时格式化"), "项目设置 编辑器 format on save")
		add(fold, "project:formatter", tx("格式化命令"), "项目设置 编辑器 format command prettier")
		if s.factory != nil {
			add(fold, "project:browser", tx("浏览器配置档"), "项目设置 登录 cookie browser profile")
		}
		add("project:mcp", "project:mcp", tx("这个项目的 MCP 服务"), "项目设置 工具 mcp server")
		add("project:secrets", "project:secrets", tx("这个项目的密钥"), "项目设置 环境变量 secret env")
	}
	if own {
		add("", "project:remove", tx("从 Alcove 移除"), "项目设置 删除 移除 工作区 remove project")
	}
}
