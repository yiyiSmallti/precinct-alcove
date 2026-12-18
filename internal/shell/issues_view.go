package shell

import (
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/issues"
)

var (
	icIssue   = icon(`<circle cx="12" cy="12" r="8.5"/><circle cx="12" cy="12" r="1.6" fill="currentColor"/>`)
	icExtLink = icon(`<path d="M14 5h5v5"/><path d="M10 14 19 5"/><path d="M19 13v5a1 1 0 0 1-1 1H6a1 1 0 0 1-1-1V6a1 1 0 0 1 1-1h5"/>`)
	icTable   = icon(`<rect x="3" y="4" width="18" height="16" rx="2"/><path d="M3 10h18M9 4v16"/>`)
)

// issueDetailW is how wide the issue open beside the list is. A narrow window
// shows it in the list's place.
const issueDetailW float32 = 460

// issuesView is the Issue page.
func (s *Shell) issuesView(c *ui.Context, pal *palette) {
	u := &s.issues
	if !u.loaded && !u.sourcesJob.running() {
		s.loadIssueSources(false)
	}
	src, has := s.activeIssueSource()
	info, _ := issues.ProviderMeta(src.Provider)
	listing := has && !u.manage

	pageHeader(c, pal, head{
		mark:  func() { headIcon(c, icIssue) },
		title: "Issue",
		status: func() {
			if listing && u.filter.target != "" {
				headMeta(c, pal, u.filter.target)
			}
		},
		actions: func() {
			if listing && info.SupportsProjects {
				segmentTrack(c, pal, "issues:mode", func() {
					if segment(c, pal, "list", tx("Issue 列表"), tx("列表"), !u.inProjects) && u.inProjects {
						u.inProjects = false
						s.refreshIssues()
					}
					if segment(c, pal, "projects", "GitHub Projects", "Projects", u.inProjects) && !u.inProjects {
						u.inProjects, u.create = true, nil
						s.refreshIssues()
					}
				})
			}
			if listing && iconButton(c, pal, icReload, tx("刷新"), false).Clicked() {
				s.refreshIssues()
			}
			if len(u.sources) > 0 {
				label := tx("管理来源")
				if u.manage {
					label = tx("返回")
				}
				if button(c, btnSecondary, label).Clicked() {
					u.manage, u.form = !u.manage, nil
					s.danger.close()
				}
			}
			if listing && !u.inProjects && u.create == nil && button(c, btnPrimary, tx("新建 Issue")).Clicked() {
				s.newIssueForm()
			}
		},
	})

	switch {
	case u.manage:
		s.issueSourcesPage(c, pal)
		return
	case !has:
		s.issuesWelcome(c, pal)
		return
	}
	s.issueSourceBar(c, pal)
	s.issueLaunchBar(c, pal)
	switch {
	case u.inProjects:
		s.githubProjectsView(c, pal)
	case u.create != nil:
		s.issueCreatePage(c, pal, info)
	default:
		s.issueFilterBar(c, pal, info)
		ui.Row(c).Grow(1).MinHeight(0).MinWidth(0).AlignItems(ui.Stretch).Children(func() {
			narrow := narrowForm(c)
			if u.detail == nil || !narrow {
				ui.Column(c).Key("list").Grow(1).MinWidth(0).MinHeight(0).Children(func() { s.issueListPane(c, pal) })
			}
			if d := u.detail; d != nil {
				pane := ui.Column(c).Key("detail").MinHeight(0)
				if narrow {
					pane.Grow(1).MinWidth(0)
				} else {
					pane.Width(issueDetailW).Shrink(0).BorderWidth(0, 0, 0, 1).BorderColor(pal.hairline)
				}
				pane.Children(func() { s.issueDetailPane(c, pal, d) })
			}
		})
	}
}

// issueLoading is the middle of a pane that has nothing to show yet.
func issueLoading(c *ui.Context, text string) {
	ui.Column(c).Grow(1).AlignItems(ui.Center).Justify(ui.Center).Gap(8).Children(func() {
		ui.Spinner(c)
		ui.Text(c, text).FontSize(13).TextColor(c.Theme().TextMuted)
	})
}

func issueEmpty(c *ui.Context, ic *ui.SVG, title, body string, action func()) {
	ui.Column(c).Grow(1).AlignItems(ui.Center).Justify(ui.Center).Children(func() {
		emptyState(c, ic, c.Theme().Accent, title, body, action)
	})
}

// issueErrorBar says what went wrong above what is still shown, with retry
// when trying again can help.
func issueErrorBar(c *ui.Context, pal *palette, text string, retry func()) {
	t := c.Theme()
	ui.Row(c).Padding(8, 16).Gap(8).AlignItems(ui.Center).Background(t.Danger.Alpha(0.08)).Children(func() {
		ui.Icon(c, icAlert).Size(15, 15).TextColor(t.Danger).Shrink(0)
		ui.Text(c, text).FontSize(12.5).TextColor(t.Danger).Grow(1).MinWidth(0).Selectable()
		if retry != nil && smallButton(c, btnSecondary, tx("重试")).Clicked() {
			retry()
		}
	})
}

// openWebPage opens an address a service gave. Only a web page's is: anything
// else in its place would start some other program.
func openWebPage(c *ui.Context, raw string) {
	if isWebPage(raw) {
		c.OpenURL(raw)
	}
}

func isWebPage(raw string) bool {
	u, err := url.Parse(raw)
	return err == nil && (u.Scheme == "https" || u.Scheme == "http") && u.Host != ""
}

// issuesWelcome is the page before there is a source.
func (s *Shell) issuesWelcome(c *ui.Context, pal *palette) {
	u := &s.issues
	if !u.loaded {
		issueLoading(c, tx("正在读取来源…"))
		return
	}
	if u.err != "" {
		issueErrorBar(c, pal, u.err, func() { s.loadIssueSources(false) })
	}
	issueEmpty(c, icIssue, tx("连接你的 Issue 平台"),
		tx("查看、筛选和回复 GitHub、GitLab、Linear、Jira 等平台的 Issue，改状态、负责人和标签，并从 Issue 开任务。"),
		func() {
			ui.Row(c).Gap(8).Wrap().Justify(ui.Center).Children(func() {
				if button(c, btnPrimary, tx("添加来源")).Clicked() {
					s.openNewSourceForm(issues.ProviderGitHub, issues.AuthToken)
				}
				for _, p := range issues.Providers {
					if st := u.cliStatus[p.ID]; st.LoggedIn {
						label := fmt.Sprintf(tx("用 %s 的登录接入 %s"), p.CLIName, p.Name)
						if st.Account != "" {
							label = fmt.Sprintf(tx("用 %s（%s）接入 %s"), p.CLIName, st.Account, p.Name)
						}
						if button(c, btnSecondary, label).Clicked() {
							s.openNewSourceForm(p.ID, issues.AuthCLI)
						}
					}
				}
			})
		})
}

func (s *Shell) issueSourceBar(c *ui.Context, pal *palette) {
	u := &s.issues
	ui.ScrollHorizontal(c).Shrink(0).Children(func() {
		ui.Row(c).Padding(8, 16).Gap(4).AlignItems(ui.Center).Children(func() {
			for _, src := range u.sources {
				on := src.ID == u.active
				chip := footChip(c, pal, "src:"+src.ID, src.DisplayName(), on)
				chip.Children(func() {
					if src.Label != "" {
						ui.Text(c, issues.ProviderLabel(src.Provider)).FontSize(11).TextColor(pal.subtle).SingleLine()
					}
					ui.Text(c, src.DisplayName()).FontSize(12.5).FontWeight(500).SingleLine()
				})
				if chip.Clicked() && !on {
					s.selectIssueSource(src.ID)
				}
			}
			if smallButton(c, btnGhost, tx("添加来源")).Clicked() {
				s.openNewSourceForm(issues.ProviderGitHub, issues.AuthToken)
			}
		})
	})
}

// issueLaunchBar is the task being started from an issue: which workspace it
// goes to, when that is the user's to say, and what went wrong.
func (s *Shell) issueLaunchBar(c *ui.Context, pal *palette) {
	l := s.issues.launch
	if l == nil {
		return
	}
	t := c.Theme()
	name := strings.TrimSpace(issueKeyOf(l.issue) + " " + l.issue.Title)
	if l.item != nil && l.issue.Number == 0 {
		name = l.issue.Title
	}
	ui.Row(c).Margin(0, 0, 8).Padding(8, 16).Gap(8).AlignItems(ui.Center).Shrink(0).Background(pal.code).Children(func() {
		if l.busy {
			ui.Spinner(c)
		}
		ui.Text(c, tx("开任务：")+name).FontSize(12.5).FontWeight(600).SingleLine().Ellipsis("…").MinWidth(0)
		switch {
		case l.busy:
			ui.Text(c, tx("正在读取完整内容…")).FontSize(12.5).TextColor(t.TextMuted).SingleLine().Shrink(0)
		case l.err != "":
			ui.Text(c, l.err).FontSize(12.5).TextColor(t.Danger).Selectable()
		case len(s.workspaces) == 0:
			ui.Text(c, tx("还没有工作区，请先添加一个")).FontSize(12.5).TextColor(t.TextMuted)
		default:
			ui.Text(c, tx("没有唯一对应的工作区，请选一个")).FontSize(12.5).TextColor(t.TextMuted)
		}
		ui.Spacer(c)
		if !l.busy {
			if len(s.workspaces) > 0 {
				s.issueWorkspacePicker(c, pal, "launch", tx("选择工作区"), l.ws, func(id string) {
					l.ws = id
					s.runIssueTask(l)
				})
			}
			if l.err != "" && l.ws != "" && smallButton(c, btnSecondary, tx("重试")).Clicked() {
				s.runIssueTask(l)
			}
		}
		if smallButton(c, btnGhost, tx("取消")).Clicked() {
			s.issues.launchJob.stop()
			s.issues.launch = nil
		}
	})
}

// issueWorkspacePicker chooses one of the window's workspaces.
func (s *Shell) issueWorkspacePicker(c *ui.Context, pal *palette, key, text, on string, pick func(id string)) {
	opts := make([]pickOption, 0, len(s.workspaces))
	for _, w := range s.workspaces {
		opts = append(opts, pickOption{id: w.ID, text: s.wsName(w), on: w.ID == on})
	}
	s.issuePicker(c, pal, key, text, text, false, true, opts, "", pick)
}

func (s *Shell) issueFilterBar(c *ui.Context, pal *palette, info issues.ProviderInfo) {
	u := &s.issues
	f := &u.filter
	t := c.Theme()
	ui.Column(c).Padding(0, 16, 8).Gap(8).Shrink(0).BorderWidth(0, 0, 1, 0).BorderColor(pal.hairline).Children(func() {
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			in := textField(c.Key("target"), pal, &u.targetDraft, btnS, true).Width(220).Placeholder(info.TargetHint)
			in.Label(info.TargetLabel)
			if in.Submitted() {
				s.setIssueTarget(u.targetDraft)
			}
			if len(u.meta.Scopes) > 0 {
				opts := []pickOption{{id: "", text: tx("全部"), on: f.target == ""}}
				for _, sc := range u.meta.Scopes {
					opts = append(opts, pickOption{id: sc.Key, text: sc.Name, sub: sc.Key, on: strings.EqualFold(sc.Key, f.target)})
				}
				s.issuePicker(c, pal, "scope", tx("选择")+tx(info.TargetLabel), tx("选择"), false, true, opts, "", s.setIssueTarget)
			}
			q := textField(c.Key("query"), pal, &u.queryDraft, btnS, true).Grow(1).MinWidth(0).Placeholder(info.SearchHint)
			q.Label(tx("搜索 Issue"))
			search := func() {
				f.query = strings.TrimSpace(u.queryDraft)
				if target := strings.TrimSpace(u.targetDraft); target != f.target {
					s.setIssueTarget(target)
					return
				}
				s.loadIssuesList(true)
			}
			if q.Submitted() {
				search()
			}
			if smallButton(c, btnSecondary, tx("搜索")).Clicked() {
				search()
			}
		})
		ui.Row(c).Gap(8).AlignItems(ui.Center).Wrap().Children(func() {
			segmentTrack(c, pal, "issues:state", func() {
				for _, st := range []struct{ id, label string }{{"open", tx("进行中")}, {"closed", tx("已关闭")}, {"all", tx("全部")}} {
					if segment(c, pal, st.id, st.label, st.label, f.state == st.id) && f.state != st.id {
						f.state = st.id
						s.loadIssuesList(true)
					}
				}
			})
			mine := chipButton(c, pal, "mine", tx("指派给我"), f.assignee == "@me")
			mine.Children(func() { ui.Text(c, tx("指派给我")).FontSize(12).SingleLine() })
			if mine.Clicked() {
				f.who = ""
				if f.assignee == "@me" {
					f.assignee = ""
				} else {
					f.assignee = "@me"
				}
				s.loadIssuesList(true)
			}
			who := tx("负责人")
			if f.who != "" {
				who += tx("：") + f.who
			}
			people := userOptions(u.meta.Assignees, func(p issues.User) bool { return p.Handle() == f.assignee })
			s.issuePicker(c, pal, "assignee", tx("按负责人筛选"), who, f.who != "", true, append([]pickOption{{id: "", text: tx("不限"), on: f.assignee == ""}}, people...), tx("使用"), func(id string) {
				f.assignee, f.who = id, id
				for _, p := range u.meta.Assignees {
					if p.Handle() == id {
						f.who = p.Display()
					}
				}
				s.loadIssuesList(true)
			})
			label := tx("标签")
			if f.label != "" {
				label += tx("：") + f.label
			}
			labels := labelOptions(u.meta.Labels, func(n string) bool { return strings.EqualFold(n, f.label) })
			s.issuePicker(c, pal, "label", tx("按标签筛选"), label, f.label != "", true, append([]pickOption{{id: "", text: tx("不限"), on: f.label == ""}}, labels...), tx("使用"), func(id string) {
				f.label = id
				s.loadIssuesList(true)
			})
			if f.query != "" || f.label != "" || f.assignee != "" || f.state != "open" {
				if smallButton(c, btnGhost, tx("清除筛选")).Clicked() {
					*f = issueFilter{state: "open", target: f.target}
					u.queryDraft = ""
					s.loadIssuesList(true)
				}
			}
			if u.metaErr != "" {
				ui.Text(c, u.metaErr).FontSize(11.5).TextColor(t.TextMuted).Selectable()
			}
		})
	})
}

func (s *Shell) issueListPane(c *ui.Context, pal *palette) {
	u := &s.issues
	if u.err != "" {
		issueErrorBar(c, pal, u.err, func() { s.loadIssuesList(false) })
	}
	switch {
	case len(u.items) > 0:
		ui.Scroll(c).Key(fmt.Sprintf("page:%d", u.page)).Grow(1).MinHeight(0).Children(func() {
			ui.Column(c).Padding(8, 12).Gap(4).Children(func() {
				for _, it := range u.items {
					s.issueRow(c, pal, it, s.refOf(it) == u.sel)
				}
			})
		})
	case u.loading:
		issueLoading(c, tx("正在加载 Issue…"))
	case u.err == "" && (u.hasMore || u.page > 1):
		issueEmpty(c, icIssue, tx("这一页没有符合条件的 Issue"), tx("可以翻到别的页看看。"), nil)
	case u.err == "":
		issueEmpty(c, icIssue, tx("没有符合条件的 Issue"), tx("可以换个筛选条件，或新建一条。"), nil)
	default:
		ui.Spacer(c)
	}
	if u.page > 1 || u.hasMore {
		ui.Row(c).Padding(8, 16).Gap(8).AlignItems(ui.Center).Shrink(0).BorderWidth(1, 0, 0, 0).BorderColor(pal.hairline).Children(func() {
			prev, next := u.page > 1 && !u.loading, u.hasMore && !u.loading
			if smallUsableButton(c, btnSecondary, tx("上一页"), prev).Clicked() && prev {
				s.turnIssuePage(-1)
			}
			at := fmt.Sprintf(tx("第 %d 页"), u.page)
			if u.totalPages > 0 {
				at = fmt.Sprintf(tx("第 %d / %d 页"), u.page, max(u.totalPages, u.page))
			}
			ui.Text(c, at).FontSize(12).TextColor(c.Theme().TextMuted).FontFeatures("tnum")
			if smallUsableButton(c, btnSecondary, tx("下一页"), next).Clicked() && next {
				s.turnIssuePage(1)
			}
			if u.loading {
				ui.Spinner(c)
			}
		})
	}
}

// issueStateImplied reports whether the list's state filter already says what
// its state tag would: a platform with only open and closed adds nothing to
// a list of one of them, while a status of its own (Jira, Linear) does.
func issueStateImplied(it issues.Issue, filter string) bool {
	switch it.Provider {
	case issues.ProviderGitHub, issues.ProviderGitLab, issues.ProviderGitea:
		return it.IsClosed() && filter == "closed" || !it.IsClosed() && filter == "open"
	}
	return false
}

func (s *Shell) issueRow(c *ui.Context, pal *palette, it issues.Issue, sel bool) {
	key := issueKeyOf(it)
	row := ui.Row(c).Key("issue:"+it.Repo+":"+key).Padding(8, 12).Gap(8).AlignItems(ui.Start).Radius(radL).
		Cursor(ui.CursorPointer).Focusable().Label(key + " " + it.Title).Transition(fade)
	switch {
	case sel:
		row.Background(pal.selected)
	case row.Hovered():
		row.Background(pal.hover)
	}
	launch := false
	row.Children(func() {
		dot := pal.running
		if it.IsClosed() {
			dot = pal.done
		} else if it.StateCategory == "in_progress" {
			dot = pal.waiting
		}
		ui.Box(c).Size(8, 8).Radius(radS).Background(dot).Margin(4, 0, 0, 0).Shrink(0)
		ui.Column(c).Grow(1).MinWidth(0).Gap(4).Children(func() {
			ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
				ui.Text(c, key).FontSize(12).TextColor(pal.subtle).FontFeatures("tnum").Shrink(0).SingleLine()
				ui.Text(c, it.Title).FontSize(13.5).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
			})
			ui.Row(c).Gap(8).AlignItems(ui.Center).Wrap().Children(func() {
				if st := it.StateLabel(); st != "" && !issueStateImplied(it, s.issues.filter.state) {
					tag(c, pal, st)
				}
				small := func(text string) {
					ui.Text(c, text).FontSize(11.5).TextColor(pal.subtle).SingleLine()
				}
				if it.Repo != "" && !strings.EqualFold(it.Repo, s.issues.filter.target) {
					small(it.Repo)
				}
				for _, lb := range it.Labels[:min(3, len(it.Labels))] {
					toneTag(c, pal, "accent", lb.Name)
				}
				if n := len(it.Labels) - 3; n > 0 {
					small(fmt.Sprintf("+%d", n))
				}
				if it.Priority != "" {
					small(tx("优先级 ") + it.Priority)
				}
				if len(it.Assignees) > 0 {
					small(issuePeople(it.Assignees))
				}
				if it.CommentsCount > 0 {
					small(txn("%d 条评论", it.CommentsCount))
				}
				if !it.UpdatedAt.IsZero() {
					small(issueAge(it.UpdatedAt))
				}
			})
		})
		launch = smallButton(c, btnSecondary, tx("开任务")).Label(fmt.Sprintf(tx("从 %s 开任务"), key)).Clicked()
	})
	switch {
	case launch:
		s.startIssueTask(it, nil, "", "")
	case row.Clicked():
		s.openIssueDetail(it)
	}
}

func issuePeople(users []issues.User) string {
	names := make([]string, 0, len(users))
	for _, u := range users {
		names = append(names, u.Display())
	}
	return strings.Join(names, tx("、"))
}

func issueAge(ts time.Time) string {
	d := time.Since(ts)
	switch {
	case d < time.Minute:
		return tx("刚刚")
	case d < time.Hour:
		return txn("%d 分钟前", int(d.Minutes()))
	case d < 24*time.Hour:
		return txn("%d 小时前", int(d.Hours()))
	case d < 30*24*time.Hour:
		return txn("%d 天前", int(d.Hours()/24))
	}
	return ts.Local().Format("2006-01-02")
}
