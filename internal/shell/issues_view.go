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

// issueSplitMin is the narrowest page with room for the issue open beside the
// list: a narrower one shows it in the list's place. issueColsMin is the
// narrowest list whose rows have room for columns.
const (
	issueSplitMin float32 = 720
	issueColsMin  float32 = 680
)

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
			if listing && !u.inProjects && u.create == nil {
				// The issue open has the page's main action.
				level := btnPrimary
				if u.detail != nil {
					level = btnSecondary
				}
				if button(c, level, tx("新建 Issue")).Clicked() {
					s.newIssueForm()
				}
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
	s.issueSourceBar(c, pal, info)
	s.issueLaunchBar(c, pal)
	switch {
	case u.inProjects:
		s.githubProjectsView(c, pal)
	case u.create != nil:
		s.issueCreatePage(c, pal, info)
	default:
		s.issueFilterBar(c, pal, info)
		ui.Row(c).Grow(1).MinHeight(0).MinWidth(0).AlignItems(ui.Stretch).Children(func() {
			w := s.sheetW(c)
			if u.detail == nil || w >= issueSplitMin {
				list := ui.Column(c).Key("list").MinWidth(0).MinHeight(0)
				if u.detail == nil {
					list.Grow(1)
				} else {
					w = listPaneW
					list.Width(listPaneW).Shrink(0).BorderWidth(0, 1, 0, 0).BorderColor(pal.hairline)
				}
				list.Children(func() { s.issueListPane(c, pal, w >= issueColsMin) })
			}
			if d := u.detail; d != nil {
				ui.Column(c).Key("detail").Grow(1).Basis(0).MinWidth(0).MinHeight(0).Children(func() { s.issueDetailPane(c, pal, d) })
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

// issueErrorBar says what went wrong above what is still shown, with retry
// when trying again can help.
func issueErrorBar(c *ui.Context, pal *palette, text string, retry func()) {
	t := c.Theme()
	ui.Row(c).Padding(8, 20).Gap(8).AlignItems(ui.Center).Background(t.Danger.Alpha(0.08)).Children(func() {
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
	emptyWords(c, tx("连接你的 Issue 平台"),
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

// issueSourceBar is the page's views, and whose issues they show.
func (s *Shell) issueSourceBar(c *ui.Context, pal *palette, info issues.ProviderInfo) {
	u := &s.issues
	ui.Row(c).Padding(8, 20).Gap(24).AlignItems(ui.Center).Shrink(0).Children(func() {
		if info.SupportsProjects {
			view := 0
			if u.inProjects {
				view = 1
			}
			if viewTabs(c, pal, "issues:mode", &view, tx("Issue 列表"), "GitHub Projects") {
				if u.inProjects = view == 1; u.inProjects {
					u.create = nil
				}
				s.refreshIssues()
			}
		}
		ui.ScrollHorizontal(c).Grow(1).Basis(0).MinWidth(0).Children(func() {
			ui.Row(c).Gap(4).AlignItems(ui.Center).Children(func() {
				for _, src := range u.sources {
					on := src.ID == u.active
					name := src.DisplayName()
					if src.Label != "" {
						name = issues.ProviderLabel(src.Provider) + " · " + name
					}
					if filterPill(c, pal, "src:"+src.ID, name, on) && !on {
						s.selectIssueSource(src.ID)
					}
				}
				if smallButton(c, btnGhost, tx("添加来源")).Clicked() {
					s.openNewSourceForm(issues.ProviderGitHub, issues.AuthToken)
				}
			})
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
	ui.Row(c).Margin(0, 0, 8).Padding(8, 20).Gap(8).AlignItems(ui.Center).Shrink(0).Background(pal.code).Children(func() {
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
	ui.Column(c).Padding(4, 20, 12).Gap(8).Shrink(0).BorderWidth(0, 0, 1, 0).BorderColor(pal.hairline).Children(func() {
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			in := textField(c.Key("target"), pal, &u.targetDraft, btnM, true).Width(220).Placeholder(info.TargetHint)
			in.Label(info.TargetLabel)
			if in.Submitted() {
				s.setIssueTarget(u.targetDraft)
			}
			if len(u.meta.Scopes) > 0 {
				opts := []pickOption{{id: "", text: tx("全部"), on: f.target == ""}}
				for _, sc := range u.meta.Scopes {
					opts = append(opts, pickOption{id: sc.Key, text: sc.Name, sub: sc.Key, on: strings.EqualFold(sc.Key, f.target)})
				}
				s.issueFilterPick(c, pal, "scope", tx("选择")+tx(info.TargetLabel), tx("选择"), false, opts, "", s.setIssueTarget)
			}
			q := textField(c.Key("query"), pal, &u.queryDraft, btnM, true).Grow(1).MinWidth(0).Placeholder(info.SearchHint)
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
			if button(c, btnSecondary, tx("搜索")).Clicked() {
				search()
			}
		})
		ui.Row(c).Gap(8).AlignItems(ui.Center).Wrap().Children(func() {
			for _, st := range []struct{ id, label string }{{"open", tx("进行中")}, {"closed", tx("已关闭")}, {"all", tx("全部")}} {
				if filterPill(c, pal, "state:"+st.id, st.label, f.state == st.id) && f.state != st.id {
					f.state = st.id
					s.loadIssuesList(true)
				}
			}
			ui.Box(c).Size(1, 16).Background(pal.hairline).Shrink(0)
			if filterPill(c, pal, "mine", tx("指派给我"), f.assignee == "@me") {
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
			s.issueFilterPick(c, pal, "assignee", tx("按负责人筛选"), who, f.who != "", append([]pickOption{{id: "", text: tx("不限"), on: f.assignee == ""}}, people...), tx("使用"), func(id string) {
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
			s.issueFilterPick(c, pal, "label", tx("按标签筛选"), label, f.label != "", append([]pickOption{{id: "", text: tx("不限"), on: f.label == ""}}, labels...), tx("使用"), func(id string) {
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

// issueListPane is the list, its rows in columns where cols says they fit.
func (s *Shell) issueListPane(c *ui.Context, pal *palette, cols bool) {
	u := &s.issues
	if u.err != "" {
		issueErrorBar(c, pal, u.err, func() { s.loadIssuesList(false) })
	}
	switch {
	case len(u.items) > 0:
		ui.Scroll(c).Key(fmt.Sprintf("page:%d", u.page)).Grow(1).MinHeight(0).Children(func() {
			ui.Column(c).Padding(0, 12, 12).Children(func() {
				for i, it := range u.items {
					s.issueRow(c, pal, it, s.refOf(it) == u.sel, i == 0, cols)
				}
			})
		})
	case u.loading:
		issueLoading(c, tx("正在加载 Issue…"))
	case u.err == "" && (u.hasMore || u.page > 1):
		emptyWords(c, tx("这一页没有符合条件的 Issue"), tx("可以翻到别的页看看。"), nil)
	case u.err == "":
		emptyWords(c, tx("没有符合条件的 Issue"), tx("可以换个筛选条件，或新建一条。"), nil)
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

// issueRow is an issue of the list: in columns where the list has the page to
// itself (cols), in two lines beside the one that is open.
func (s *Shell) issueRow(c *ui.Context, pal *palette, it issues.Issue, sel, first, cols bool) {
	key := issueKeyOf(it)
	row := lineRow(c, pal, "issue:"+it.Repo+":"+key, first).Cursor(ui.CursorPointer).Focusable().Label(key + " " + it.Title)
	if sel {
		row.Background(pal.selected)
	}
	launch := false
	small := func(text string) ui.Element {
		return ui.Text(c, text).FontSize(11.5).TextColor(pal.subtle).FontFeatures("tnum").SingleLine()
	}
	mark := func() {
		ink := pal.running
		if it.IsClosed() {
			ink = pal.done
		} else if it.StateCategory == "in_progress" {
			ink = pal.waiting
		}
		dot(c, ink)
	}
	tags := func(n int) {
		if st := it.StateLabel(); st != "" && !issueStateImplied(it, s.issues.filter.state) {
			tag(c, pal, st)
		}
		for _, lb := range it.Labels[:min(n, len(it.Labels))] {
			toneTag(c, pal, "accent", lb.Name)
		}
		if more := len(it.Labels) - n; more > 0 {
			small(fmt.Sprintf("+%d", more)).Shrink(0)
		}
	}
	var about []string
	if it.Repo != "" && !strings.EqualFold(it.Repo, s.issues.filter.target) {
		about = append(about, it.Repo)
	}
	if it.Priority != "" {
		about = append(about, tx("优先级 ")+it.Priority)
	}
	people := issuePeople(it.Assignees)
	comments, age := "", ""
	if it.CommentsCount > 0 {
		comments = txn("%d 条评论", it.CommentsCount)
	}
	if !it.UpdatedAt.IsZero() {
		age = issueAge(it.UpdatedAt)
	}
	start := func() {
		launch = smallButton(c, btnSecondary, tx("开任务")).Label(fmt.Sprintf(tx("从 %s 开任务"), key)).Shrink(0).Clicked()
	}
	if cols {
		row.Children(func() {
			mark()
			small(key).FontSize(12).Width(56).Shrink(0).Ellipsis("…").Tooltip(key)
			ui.Text(c, it.Title).FontSize(13.5).SingleLine().Ellipsis("…").Grow(1).Basis(0).MinWidth(0)
			ui.Row(c).Gap(4).AlignItems(ui.Center).Shrink(0).Children(func() {
				if len(about) > 0 {
					small(strings.Join(about, " · ")).Ellipsis("…").MaxWidth(160)
				}
				tags(2)
			})
			small(people).Width(80).Shrink(0).TextAlign(ui.End).Ellipsis("…").Tooltip(people)
			small(comments).Width(64).Shrink(0).TextAlign(ui.End).Ellipsis("…")
			small(age).Width(72).Shrink(0).TextAlign(ui.End)
			start()
		})
	} else {
		row.AlignItems(ui.Start).Children(func() {
			ui.Row(c).Height(20).Shrink(0).AlignItems(ui.Center).Children(mark)
			ui.Column(c).Grow(1).Basis(0).MinWidth(0).Gap(4).Children(func() {
				ui.Row(c).Gap(8).MinHeight(20).AlignItems(ui.Center).Children(func() {
					small(key).FontSize(12).Shrink(0)
					ui.Text(c, it.Title).FontSize(13.5).SingleLine().Ellipsis("…").Grow(1).Basis(0).MinWidth(0)
					small(age).Shrink(0)
				})
				ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
					ui.Row(c).Grow(1).Basis(0).MinWidth(0).Gap(4).Wrap().AlignItems(ui.Center).Children(func() {
						tags(2)
						rest := append([]string(nil), about...)
						for _, text := range []string{people, comments} {
							if text != "" {
								rest = append(rest, text)
							}
						}
						if len(rest) > 0 {
							small(strings.Join(rest, " · ")).Ellipsis("…").Shrink(1).MinWidth(0)
						}
					})
					start()
				})
			})
		})
	}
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
