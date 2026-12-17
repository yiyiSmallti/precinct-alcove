package shell

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/issues"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/tasks"
)

// gitPrefs is the page's own state.
type gitPrefs struct {
	fields map[string]*gitField
	usage  []app.GitAPIUsage
	asked  time.Time // when usage was read, zero before
	asking bool
	err    string
	stop   spaceSheet // what turning the cleanup off says
}

// gitField is one text setting while it is typed: it is saved by its button
// or Enter, never letter by letter.
type gitField struct {
	text, saved, err string
	busy             bool
}

// editGit changes the page's settings, and has the open workspaces follow.
func (s *Shell) editGit(edit func(*app.GitOptions)) {
	edit(&s.settings.Git)
	s.saveSettings(s.settings)
	if s.isRemote() {
		return
	}
	for _, v := range s.views {
		if v.wtOptions.root != "" {
			s.loadProjectOptions(v, v.wtOptions.root)
		}
	}
}

func (s *Shell) gitToggle(c *ui.Context, pal *palette, label, hint string, on bool, set func(*app.GitOptions, bool)) {
	prefRow(c, pal, label, hint, func() {
		if toggle(c, &on).Label(label).Changed() {
			s.editGit(func(g *app.GitOptions) { set(g, on) })
		}
	})
}

// gitText is a text setting's field, with 保存 while it differs from saved.
// check, when set, runs off the window's thread and gives what is saved.
func (s *Shell) gitText(c *ui.Context, pal *palette, label, placeholder, saved string, check func(string) (string, error), set func(*app.GitOptions, string)) *gitField {
	p := &s.prefs.git
	f := p.fields[label]
	if f == nil {
		if p.fields == nil {
			p.fields = map[string]*gitField{}
		}
		f = &gitField{text: saved, saved: saved}
		p.fields[label] = f
	}
	if f.saved != saved {
		// Changed elsewhere: another device's settings, or 恢复默认.
		f.text, f.saved, f.err = saved, saved, ""
	}
	ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
		in := textField(c, pal, &f.text, btnM, !f.busy).Label(label).Placeholder(placeholder).Grow(1).MinWidth(0)
		dirty := strings.TrimSpace(f.text) != saved
		enter := in.Submitted()
		if dirty && smallUsableButton(c, btnPrimary, tx("保存"), !f.busy).Label(tx("保存")+" "+label).Clicked() || dirty && enter && !f.busy {
			text := strings.TrimSpace(f.text)
			f.err = ""
			save := func(text string) {
				f.text, f.saved = text, text
				s.editGit(func(g *app.GitOptions) { set(g, text) })
			}
			if check == nil {
				save(text)
				return
			}
			f.busy = true
			remote := s.remote.activeID
			go func() {
				text, err := check(text)
				s.post(func() {
					f.busy = false
					if s.remote.activeID != remote {
						return
					}
					if err != nil {
						f.err = describe(err)
						return
					}
					save(text)
				})
			}()
		}
	})
	if f.err != "" {
		ui.Text(c, f.err).FontSize(12).TextColor(c.Theme().Danger)
	}
	return f
}

// gitSettings draws the 工作区与 Git page.
func (s *Shell) gitSettings(c *ui.Context, pal *palette) {
	s.copySettings(c, pal)
	if !s.isRemote() {
		s.cleanupSettings(c, pal)
		s.sourceSettings(c, pal)
		s.pullRequestSettings(c, pal)
		s.issueSourceSettings(c, pal)
		s.gitUsageSettings(c, pal)
	}
	s.projectSettings(c, pal)
}

// copySettings is 独立副本: where new worktrees go and what they start from.
// Tasks started from another device never get one, so only what the device
// itself makes them with (automations, orchestration) shows there.
func (s *Shell) copySettings(c *ui.Context, pal *palette) {
	g := s.settings.Git
	settingsGroup(c, pal, tx("独立副本"), func() {
		prefRow(c, pal, tx("存放位置"), tx("只影响之后新建的副本，已有的留在原处"), func() {
			ui.Column(c).Gap(4).Grow(1).MinWidth(0).Children(func() {
				var check func(string) (string, error)
				if !s.isRemote() && s.App != nil {
					check = s.App.CheckWorktreeDir
				}
				f := s.gitText(c, pal, tx("存放位置"), tx("留空放在 Alcove 的数据目录"), g.WorktreeDir, check, func(g *app.GitOptions, v string) { g.WorktreeDir = v })
				ui.Row(c).Gap(8).Children(func() {
					if !s.isRemote() && s.PickFolder != nil && smallUsableButton(c, btnSecondary, tx("选择文件夹…"), !f.busy).Clicked() {
						pick := s.PickFolder
						go func() {
							dir, err := pick()
							s.post(func() {
								if err != nil {
									f.err = describe(err)
								} else if dir != "" {
									f.text, f.err = dir, ""
								}
							})
						}()
					}
					if g.WorktreeDir != "" && smallButton(c, btnGhost, tx("恢复默认位置")).Clicked() {
						s.editGit(func(g *app.GitOptions) { g.WorktreeDir = "" })
					}
				})
			})
		})
		s.gitToggle(c, pal, tx("按项目分文件夹"), tx("每个仓库的副本放进各自的文件夹"), g.ByProject, func(g *app.GitOptions, on bool) { g.ByProject = on })
		s.gitToggle(c, pal, tx("新建前更新主分支"), tx("先取回远端，把本地主分支快进到最新。有未提交改动、有未推送提交、正在使用或连不上远端时跳过"), g.UpdateMain, func(g *app.GitOptions, on bool) { g.UpdateMain = on })
		if s.isRemote() {
			return
		}
		s.gitToggle(c, pal, tx("新任务自动创建副本"), tx("单独设置过的项目不受影响，下面几项也一样"), !g.NoAutoCopy, func(g *app.GitOptions, on bool) { g.NoAutoCopy = !on })
		prefRow(c, pal, tx("默认基线"), tx("新副本从这里开始，仓库里没有时用当前提交"), func() {
			ui.Column(c).Gap(4).Grow(1).MinWidth(0).Children(func() {
				s.gitText(c, pal, tx("默认基线"), tx("例如 origin/main，留空用当前提交"), g.Base, nil, func(g *app.GitOptions, v string) { g.Base = v })
			})
		})
		prefRow(c, pal, tx("分支前缀"), tx("手填的分支名不加前缀"), func() {
			ui.Column(c).Gap(8).Grow(1).MinWidth(0).Children(func() {
				ids := []string{app.PrefixAlcove, app.PrefixUser, app.PrefixCustom, app.PrefixNone}
				ui.Row(c).Children(func() {
					if at := pickOf(ids, g.PrefixBy); segmentPick(c, pal, "git-prefix", tx("分支前缀"), &at, "alcove/", tx("Git 用户名"), tx("自定义"), tx("不加")) {
						s.editGit(func(g *app.GitOptions) { g.PrefixBy = ids[at] })
					}
				})
				if g.PrefixBy == app.PrefixCustom {
					s.gitText(c, pal, tx("自定义前缀"), tx("例如 team/"), g.Prefix, nil, func(g *app.GitOptions, v string) { g.Prefix = v })
				}
			})
		})
		prefRow(c, pal, tx("稀疏检出"), tx("只检出这些目录，仓库里没有的会忽略"), func() {
			ui.Column(c).Gap(4).Grow(1).MinWidth(0).Children(func() {
				s.gitText(c, pal, tx("稀疏检出"), tx("相对目录，用逗号分隔，留空完整检出"), g.Sparse, nil, func(g *app.GitOptions, v string) { g.Sparse = v })
			})
		})
		s.gitToggle(c, pal, tx("按工作内容给分支取名"), tx("创建副本时用任务内容代替编号。设了后台活用的模型时，会把任务开头发给它取英文短名"), g.NameBranches, func(g *app.GitOptions, on bool) { g.NameBranches = on })
		if g.NameBranches {
			prefRow(c, pal, tx("Jira 编号大小写"), tx("从 Jira Issue 开始的任务，分支名里的编号怎么写"), func() {
				at := 0
				if g.JiraUpper {
					at = 1
				}
				if segmentPick(c, pal, "git-jira", tx("Jira 编号大小写"), &at, "proj-123", "PROJ-123") {
					s.editGit(func(g *app.GitOptions) { g.JiraUpper = at == 1 })
				}
			})
		}
	})
}

// pickOf is where id is among ids, the first when it is none of them.
func pickOf(ids []string, id string) int {
	for i, v := range ids {
		if v == id {
			return i
		}
	}
	return 0
}

// cleanupSettings is 自动清理. Turning it on deletes files later, so that is
// done only in the dialog that says what goes and asks for it.
func (s *Shell) cleanupSettings(c *ui.Context, pal *palette) {
	if s.App == nil {
		return
	}
	settingsGroup(c, pal, tx("副本清理"), func() {
		r := s.space.options.SpaceRules
		prefRow(c, pal, tx("自动清理"), tx("开启后每小时检查一次，删除符合规则的副本和任务"), func() {
			ui.Column(c).Gap(8).Grow(1).MinWidth(0).Children(func() {
				ui.Text(c, spaceRulesSummary(r)).FontSize(13)
				if s.space.lastRun != "" {
					ui.Text(c, s.space.lastRun).FontSize(12).TextColor(pal.subtle)
				}
				ui.Row(c).Gap(8).Children(func() {
					if smallUsableButton(c, btnSecondary, tx("设置规则…"), !s.space.saving).Clicked() {
						s.openSpace(spaceRules, tasks.Ref{})
					}
					if r.Enabled() && smallUsableButton(c, btnGhost, tx("停用自动清理"), !s.space.saving).Clicked() {
						o := s.space.options
						o.SpaceRules = app.SpaceRules{}
						s.saveSpaceOptions(&s.prefs.git.stop, o, func() {})
					}
				})
				if msg := s.prefs.git.stop.msg; msg != "" {
					ui.Text(c, msg).FontSize(12).TextColor(c.Theme().Danger)
				}
			})
		})
		prefRow(c, pal, tx("占用空间"), tx("查看每个副本的大小，手动选择要清理的"), func() {
			if smallButton(c, btnSecondary, tx("查看副本…")).Clicked() {
				s.openSpace(spaceDisk, tasks.Ref{})
			}
		})
	})
}

func spaceRulesSummary(r app.SpaceRules) string {
	var on []string
	if r.Merged {
		on = append(on, tx("已合并的副本"))
	}
	if r.UnchangedDays > 0 {
		on = append(on, fmt.Sprintf(tx("没有新提交且 %d 天没动的副本"), r.UnchangedDays))
	}
	if r.InactiveDays > 0 {
		on = append(on, fmt.Sprintf(tx("%d 天没动的副本"), r.InactiveDays))
	}
	if len(on) == 0 {
		return tx("已关闭")
	}
	return tx("已开启") + " · " + strings.Join(on, " · ")
}

// sourceSettings is 源代码管理: how the panel lists changes, and what a task's
// are shown against.
func (s *Shell) sourceSettings(c *ui.Context, pal *palette) {
	g := s.settings.Git
	choose := func(key, label, hint string, on bool, off, yes string, set func(*app.GitOptions, bool)) {
		prefRow(c, pal, label, hint, func() {
			at := 0
			if on {
				at = 1
			}
			if segmentPick(c, pal, key, label, &at, off, yes) {
				s.editGit(func(g *app.GitOptions) { set(g, at == 1) })
			}
		})
	}
	settingsGroup(c, pal, tx("源代码管理"), func() {
		choose("git-order", tx("分组顺序"), "", g.WorkFirst, tx("已暂存在前"), tx("未暂存在前"), func(g *app.GitOptions, on bool) { g.WorkFirst = on })
		choose("git-files", tx("文件显示"), "", g.FlatFiles, tx("树形"), tx("列表"), func(g *app.GitOptions, on bool) { g.FlatFiles = on })
		choose("git-compare", tx("任务改动的对比对象"), tx("选上游时只看还没推送的改动，分支没推送过仍用基线"), g.CompareUpstream, tx("任务基线"), tx("上游分支"), func(g *app.GitOptions, on bool) { g.CompareUpstream = on })
		if s.App != nil {
			prefRow(c, pal, tx("Git AI 动作"), tx("提交信息、PR 说明等由谁写、怎么写"), func() {
				if smallButton(c, btnSecondary, tx("到执行者页设置")).Clicked() {
					s.jumpSetting(tabAgents, "", tx("Git AI 动作"))
				}
			})
		}
	})
}

func (s *Shell) pullRequestSettings(c *ui.Context, pal *palette) {
	g := s.settings.Git
	settingsGroup(c, pal, tx("拉取请求"), func() {
		prefRow(c, pal, tx("自动刷新"), tx("较少时间隔是标准的五倍。关闭后只在打开和手动刷新时读取，也不再把状态变化写入对话"), func() {
			ids := []string{app.PRRefreshDefault, app.PRRefreshLess, app.PRRefreshOff}
			if at := pickOf(ids, g.PRRefresh); segmentPick(c, pal, "git-pr-refresh", tx("自动刷新"), &at, tx("标准"), tx("较少"), tx("关闭")) {
				s.editGit(func(g *app.GitOptions) { g.PRRefresh = ids[at] })
			}
		})
		s.gitToggle(c, pal, tx("默认创建为草稿"), tx("在 PR 工作台新建时仍可更改"), g.PRDraft, func(g *app.GitOptions, on bool) { g.PRDraft = on })
		s.gitToggle(c, pal, tx("填入仓库的说明模板"), tx("新建时用仓库自带的 PR 模板作为说明的开头"), g.PRTemplate, func(g *app.GitOptions, on bool) { g.PRTemplate = on })
	})
}

// issueSourceSettings is the Issue page's sources, the same ones.
func (s *Shell) issueSourceSettings(c *ui.Context, pal *palette) {
	if s.App == nil {
		return
	}
	s.listIssueSources()
	u := &s.issues
	if u.form != nil {
		s.issueSourceFormCard(c, pal, u.form)
		return
	}
	u.manage = false
	settingsGroup(c, pal, tx("Issue 来源"), func() {
		if u.listErr != "" {
			ui.Text(c, u.listErr).FontSize(12).TextColor(c.Theme().Danger).Padding(8, 16)
		}
		for _, src := range u.sources {
			ui.Row(c).Key("git-source:"+src.ID).Padding(pal.rowPadV, 16).Gap(8).AlignItems(ui.Center).BorderWidth(0, 0, 1, 0).BorderColor(pal.hairline).Children(func() {
				tag(c, pal, issues.ProviderLabel(src.Provider))
				ui.Text(c, src.DisplayName()).FontSize(13).Grow(1).MinWidth(0).SingleLine().Ellipsis("…").Tooltip(src.EffectiveBaseURL())
				if smallButton(c, btnSecondary, tx("编辑")).Label(tx("编辑") + " " + src.DisplayName()).Clicked() {
					s.probeIssueSetup()
					s.openEditSourceForm(src)
				}
				key, label := "issue-source:"+src.ID, tx("移除")
				if s.danger.waiting(key) {
					label = tx("确认移除")
				}
				if removalButton(c, label).Label(label+" "+src.DisplayName()).Clicked() && s.danger.press(key) {
					s.deleteIssueSource(src.ID)
				}
			})
		}
		prefRow(c, pal, tx("添加来源"), tx("可以连接 GitHub、GitLab、Gitea、Jira 和 Linear"), func() { // ui-word: 平台名
			if smallButton(c, btnSecondary, tx("添加…")).Clicked() {
				s.probeIssueSetup()
				s.openNewSourceForm(issues.ProviderGitHub, issues.AuthToken)
			}
		})
	})
}

// gitUsageSettings is 接口用量, read when asked: GitLab counts the asking too.
func (s *Shell) gitUsageSettings(c *ui.Context, pal *palette) {
	if s.App == nil {
		return
	}
	p := &s.prefs.git
	settingsGroup(c, pal, tx("接口用量"), func() {
		prefRow(c, pal, tx("GitHub 与 GitLab"), tx("代码平台限制每小时的请求次数，用完后 PR 和 Issue 暂时读不出来"), func() {
			ui.Column(c).Gap(8).Grow(1).MinWidth(0).Children(func() {
				ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
					label := tx("读取用量")
					if !p.asked.IsZero() {
						label = tx("重新读取")
					}
					if smallUsableButton(c, btnSecondary, label, !p.asking).Clicked() {
						s.readGitUsage()
					}
					if p.asking {
						ui.Spinner(c).Size(13, 13)
					} else if !p.asked.IsZero() {
						ui.Text(c, tx("读取于 ")+p.asked.Format("15:04")).FontSize(12).TextColor(pal.subtle)
					}
				})
				if p.err != "" {
					ui.Text(c, p.err).FontSize(12).TextColor(c.Theme().Danger)
				}
				if !p.asked.IsZero() && len(p.usage) == 0 && p.err == "" {
					ui.Text(c, tx("没有 GitHub 或 GitLab 的登录")).FontSize(12).TextColor(pal.subtle)
				}
				for _, u := range p.usage {
					ui.Column(c).Gap(2).Children(func() {
						ui.Text(c, issues.ProviderLabel(u.Provider)+" · "+u.Name).FontSize(13)
						if u.Err != nil {
							ui.Text(c, describe(u.Err)).FontSize(12).TextColor(pal.subtle)
						}
						for _, l := range u.Limits {
							col := pal.subtle
							if l.Used*10 >= l.Limit*9 {
								col = c.Theme().Danger
							}
							ui.Text(c, gitLimitLine(l)).FontSize(12).TextColor(col)
						}
					})
				}
			})
		})
	})
}

func gitLimitLine(l issues.RateLimit) string {
	line := fmt.Sprintf(tx("%s 已用 %d / %d"), l.Name, l.Used, l.Limit)
	if !l.Reset.IsZero() {
		line += " · " + fmt.Sprintf(tx("%s 重置"), l.Reset.Local().Format("15:04"))
	}
	return line
}

func (s *Shell) readGitUsage() {
	p := &s.prefs.git
	p.asking, p.err = true, ""
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), issueReadLimit)
		defer cancel()
		usage, err := s.App.GitAPIUsage(ctx)
		s.post(func() {
			p.asking, p.asked, p.usage = false, time.Now(), usage
			if err != nil {
				p.err = describe(err)
			}
		})
	}()
}

// gitSettingRows indexes what gitSettings draws.
func (s *Shell) gitSettingRows(add settingIndex) {
	row := func(title, keywords string) { add("", title, title, keywords) }
	row(tx("存放位置"), "独立副本 工作树 目录 文件夹 worktree directory folder location")           // ui-word: 搜索词
	row(tx("按项目分文件夹"), "独立副本 工作树 目录 worktree nest project folder")                  // ui-word: 搜索词
	row(tx("新建前更新主分支"), "独立副本 工作树 main master 拉取 快进 fetch fast-forward up to date") // ui-word: 搜索词
	if s.isRemote() {
		return
	}
	row(tx("新任务自动创建副本"), "独立副本 工作树 worktree automatic") // ui-word: 搜索词
	row(tx("默认基线"), "独立副本 分支 base ref origin/main")
	row(tx("分支前缀"), "独立副本 Git 用户名 自定义 branch prefix username")
	row(tx("稀疏检出"), "独立副本 目录 sparse checkout")
	row(tx("按工作内容给分支取名"), "独立副本 自动 改名 重命名 auto rename branch name")
	if s.settings.Git.NameBranches {
		row(tx("Jira 编号大小写"), "分支 Issue jira key case")
	}
	if s.App != nil {
		row(tx("自动清理"), "副本 清理 删除 空间 规则 cleanup worktree automatic") // ui-word: 搜索词
		row(tx("占用空间"), "副本 清理 磁盘 大小 disk space cleanup")
	}
	row(tx("分组顺序"), "源代码管理 暂存 未暂存 staged changes order source control")
	row(tx("文件显示"), "源代码管理 树形 列表 tree list source control")
	row(tx("任务改动的对比对象"), "源代码管理 上游 基线 diff compare upstream base")
	if s.App != nil {
		row(tx("Git AI 动作"), "提交信息 PR 说明 commit message pull request prompt")
	}
	row(tx("自动刷新"), "拉取请求 PR 检查 间隔 pull request refresh interval")
	row(tx("默认创建为草稿"), "拉取请求 PR draft pull request")
	row(tx("填入仓库的说明模板"), "拉取请求 PR 模板 template pull request")
	if s.App != nil {
		if s.issues.form == nil {
			row(tx("添加来源"), "Issue 来源 GitHub GitLab Gitea Jira Linear tracker source") // ui-word: 搜索词
		}
		row(tx("GitHub 与 GitLab"), "接口用量 限额 API rate limit usage")
	}
}
