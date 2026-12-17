package shell

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/issues"
)

// PageIssues is the sidebar's Issue page.
const PageIssues = "issues"

var (
	icIssue   = icon(`<circle cx="12" cy="12" r="8.5"/><circle cx="12" cy="12" r="1.6" fill="currentColor"/>`)
	icExtLink = icon(`<path d="M14 5h5v5"/><path d="M10 14 19 5"/><path d="M19 13v5a1 1 0 0 1-1 1H6a1 1 0 0 1-1-1V6a1 1 0 0 1 1-1h5"/>`)
	icTag     = icon(`<path d="M20.5 13.4 13.4 20.5a2 2 0 0 1-2.8 0L3 13V4h9l8.5 8.5a2 2 0 0 1 0 .9z"/><circle cx="8" cy="8.5" r="1" fill="currentColor"/>`)
	icTable   = icon(`<rect x="3" y="4" width="18" height="16" rx="2"/><path d="M3 10h18M9 4v16"/>`)
)

// issuesUI holds all state for the Issue page (multi-provider issues and GitHub Projects).
type issuesUI struct {
	loaded        bool
	sources       []issues.SourceConfig
	detectedRepos []issues.DetectedRepo
	cliStatus     map[issues.Provider]issues.CLIStatus
	activeSource  string // SourceConfig.ID
	mode          string // "" or "issues" | "projects"

	// Source configuration panel
	manageSources bool
	sourceForm    *issueSourceForm

	// Issue list, filters, search, pagination
	filterState    string // "open", "closed", "all"
	filterAssignee string // "", "@me"
	filterLabel    string
	filterTarget   string
	searchDraft    string
	searchQuery    string
	page           int
	totalPages     int
	hasMore        bool
	cursorStack    []string
	nextCursor     string

	items      []issues.Issue
	loading    bool
	loadSeq    uint64
	err        string
	meta       issues.Metadata
	metaTarget string

	// Selected issue detail & edits
	selectedKey   string
	selectedRepo  string
	detail        *issues.Issue
	detailLoading bool
	detailSeq     uint64
	detailErr     string
	mutating      bool
	mutateErr     string
	commentDraft  string
	assigneeInput string
	labelInput    string
	launchWS      string

	// New issue composer
	createForm *issueCreateForm

	// GitHub Projects v2 state
	projects issuesProjectsUI
}

type issueSourceForm struct {
	id         string
	provider   issues.Provider
	label      string
	baseURL    string
	authMode   issues.AuthMode
	email      string
	jiraServer bool
	target     string
	token      string
	hasToken   bool
	busy       bool
	err        string
}

type issueCreateForm struct {
	target    string
	title     string
	body      string
	issueType string
	assignees string
	labels    string
	busy      bool
	err       string
}

// openIssuesPage switches to the Issue page and refreshes sources and active list.
func (s *Shell) openIssuesPage() {
	s.page = PageIssues
	if s.issues.filterState == "" {
		s.issues.filterState = "open"
	}
	if s.issues.page < 1 {
		s.issues.page = 1
	}
	s.loadIssueSources(true)
}

func (s *Shell) activeIssueSource() (issues.SourceConfig, bool) {
	for _, src := range s.issues.sources {
		if src.ID == s.issues.activeSource {
			return src, true
		}
	}
	return issues.SourceConfig{}, false
}

func (s *Shell) loadIssueSources(refreshItems bool) {
	if s.App == nil {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		srcs, err := s.App.IssueSources()
		repos := s.App.DetectWorkspaceIssueTargets(ctx)
		ghSt := s.App.ProbeIssueCLI(ctx, issues.ProviderGitHub, "")
		glSt := s.App.ProbeIssueCLI(ctx, issues.ProviderGitLab, "")
		s.post(func() {
			s.issues.loaded = true
			if err != nil {
				s.issues.err = err.Error()
			}
			s.issues.sources = srcs
			s.issues.detectedRepos = repos
			if s.issues.cliStatus == nil {
				s.issues.cliStatus = map[issues.Provider]issues.CLIStatus{}
			}
			s.issues.cliStatus[issues.ProviderGitHub] = ghSt
			s.issues.cliStatus[issues.ProviderGitLab] = glSt

			if _, ok := s.activeIssueSource(); !ok {
				if len(srcs) > 0 {
					s.selectIssueSource(srcs[0].ID)
					return
				}
				s.issues.activeSource = ""
				s.issues.items = nil
				s.issues.detail = nil
			} else if refreshItems {
				if s.issues.mode == "projects" {
					s.loadGitHubProjects()
				} else {
					s.loadIssuesList(false)
					s.loadIssueMetadata()
				}
			}
		})
	}()
}

func (s *Shell) selectIssueSource(sourceID string) {
	s.issues.activeSource = sourceID
	s.issues.err = ""
	s.issues.detail = nil
	s.issues.selectedKey = ""
	s.issues.selectedRepo = ""
	s.issues.detailErr = ""
	s.issues.mutateErr = ""
	s.issues.filterLabel = ""
	s.issues.filterTarget = ""
	s.issues.searchDraft = ""
	s.issues.searchQuery = ""
	s.issues.page = 1
	s.issues.totalPages = 1
	s.issues.hasMore = false
	s.issues.cursorStack = nil
	s.issues.nextCursor = ""
	s.issues.meta = issues.Metadata{}
	s.issues.metaTarget = ""
	s.issues.createForm = nil
	s.issues.projects = issuesProjectsUI{}
	if src, ok := s.activeIssueSource(); ok {
		s.issues.filterTarget = src.Target
		if src.Provider != issues.ProviderGitHub && s.issues.mode == "projects" {
			s.issues.mode = "issues"
		}
	}
	if s.issues.mode == "projects" {
		s.loadGitHubProjects()
	} else {
		s.loadIssuesList(false)
		s.loadIssueMetadata()
	}
}

func (s *Shell) loadIssuesList(resetPage bool) {
	if s.App == nil || s.issues.activeSource == "" {
		return
	}
	if resetPage {
		s.issues.page = 1
		s.issues.cursorStack = nil
		s.issues.nextCursor = ""
	}
	sourceID := s.issues.activeSource
	s.issues.loadSeq++
	seq := s.issues.loadSeq
	s.issues.loading = true
	s.issues.err = ""
	cursor := ""
	if s.issues.page > 1 && s.issues.page-2 < len(s.issues.cursorStack) {
		cursor = s.issues.cursorStack[s.issues.page-2]
	}
	filter := issues.ListFilter{
		Target:   s.issues.filterTarget,
		State:    s.issues.filterState,
		Assignee: s.issues.filterAssignee,
		Label:    s.issues.filterLabel,
		Query:    s.issues.searchQuery,
		Page:     s.issues.page,
		PerPage:  25,
		Cursor:   cursor,
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		res, err := s.App.ListIssues(ctx, sourceID, filter)
		s.post(func() {
			if seq != s.issues.loadSeq || s.issues.activeSource != sourceID {
				return
			}
			s.issues.loading = false
			if err != nil {
				s.issues.err = err.Error()
				return
			}
			s.issues.items = res.Items
			s.issues.page = res.Page
			if s.issues.page < 1 {
				s.issues.page = 1
			}
			s.issues.totalPages = res.TotalPages
			if s.issues.totalPages < s.issues.page {
				s.issues.totalPages = s.issues.page
			}
			s.issues.hasMore = res.HasMore
			s.issues.nextCursor = res.NextCursor
		})
	}()
}

func (s *Shell) loadIssueMetadata() {
	if s.App == nil || s.issues.activeSource == "" {
		return
	}
	sourceID := s.issues.activeSource
	target := strings.TrimSpace(s.issues.filterTarget)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		meta, err := s.App.IssueMetadata(ctx, sourceID, target)
		if err != nil {
			return
		}
		s.post(func() {
			if s.issues.activeSource != sourceID {
				return
			}
			s.issues.meta = meta
			s.issues.metaTarget = target
		})
	}()
}

func (s *Shell) openIssueDetail(iss issues.Issue) {
	if s.App == nil || s.issues.activeSource == "" {
		return
	}
	sourceID := s.issues.activeSource
	key := iss.Key
	if key == "" && iss.Number > 0 {
		key = fmt.Sprintf("#%d", iss.Number)
	}
	if key == "" {
		key = iss.ID
	}
	target := iss.Repo
	if target == "" {
		target = s.issues.filterTarget
	}
	copyIss := iss
	s.issues.selectedKey = key
	s.issues.selectedRepo = target
	s.issues.detail = &copyIss
	s.issues.detailErr = ""
	s.issues.mutateErr = ""
	s.issues.commentDraft = ""
	s.issues.assigneeInput = ""
	s.issues.labelInput = ""
	s.issues.launchWS = s.matchWorkspaceForIssue(target)
	s.issues.detailLoading = true
	s.issues.detailSeq++
	seq := s.issues.detailSeq

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
		defer cancel()
		full, err := s.App.GetIssue(ctx, sourceID, target, key)
		s.post(func() {
			if seq != s.issues.detailSeq || s.issues.activeSource != sourceID {
				return
			}
			s.issues.detailLoading = false
			if err != nil {
				s.issues.detailErr = err.Error()
				return
			}
			if full != nil {
				s.issues.detail = full
				s.syncIssueInList(*full)
			}
		})
	}()
}

func (s *Shell) syncIssueInList(updated issues.Issue) {
	for i := range s.issues.items {
		if (updated.Key != "" && s.issues.items[i].Key == updated.Key && s.issues.items[i].Repo == updated.Repo) ||
			(updated.ID != "" && s.issues.items[i].ID == updated.ID) {
			s.issues.items[i] = updated
			return
		}
	}
}

func (s *Shell) updateSelectedIssue(in issues.UpdateInput) {
	if s.App == nil || s.issues.activeSource == "" || s.issues.detail == nil || s.issues.mutating {
		return
	}
	sourceID := s.issues.activeSource
	target := s.issues.detail.Repo
	if target == "" {
		target = s.issues.selectedRepo
	}
	key := s.issues.detail.Key
	if key == "" {
		key = s.issues.detail.ID
	}
	s.issues.mutating = true
	s.issues.mutateErr = ""
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
		defer cancel()
		updated, err := s.App.UpdateIssue(ctx, sourceID, target, key, in)
		var refreshed *issues.Issue
		if err == nil {
			if full, gErr := s.App.GetIssue(ctx, sourceID, target, key); gErr == nil && full != nil {
				refreshed = full
			} else {
				refreshed = updated
			}
		}
		s.post(func() {
			s.issues.mutating = false
			if err != nil {
				s.issues.mutateErr = err.Error()
				return
			}
			if refreshed != nil {
				s.issues.detail = refreshed
				s.syncIssueInList(*refreshed)
			}
		})
	}()
}

func (s *Shell) submitIssueComment() {
	if s.App == nil || s.issues.activeSource == "" || s.issues.detail == nil || s.issues.mutating {
		return
	}
	body := strings.TrimSpace(s.issues.commentDraft)
	if body == "" {
		return
	}
	sourceID := s.issues.activeSource
	target := s.issues.detail.Repo
	if target == "" {
		target = s.issues.selectedRepo
	}
	key := s.issues.detail.Key
	if key == "" {
		key = s.issues.detail.ID
	}
	s.issues.mutating = true
	s.issues.mutateErr = ""
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
		defer cancel()
		cm, err := s.App.AddIssueComment(ctx, sourceID, target, key, body)
		s.post(func() {
			s.issues.mutating = false
			if err != nil {
				s.issues.mutateErr = err.Error()
				return
			}
			s.issues.commentDraft = ""
			if s.issues.detail != nil && cm != nil {
				s.issues.detail.Comments = append(s.issues.detail.Comments, *cm)
				s.issues.detail.CommentsCount = len(s.issues.detail.Comments)
				s.syncIssueInList(*s.issues.detail)
			}
		})
	}()
}

func (s *Shell) submitCreateIssue() {
	f := s.issues.createForm
	if f == nil || f.busy || s.App == nil || s.issues.activeSource == "" {
		return
	}
	if strings.TrimSpace(f.title) == "" {
		f.err = "请填写 Issue 标题"
		return
	}
	f.busy = true
	f.err = ""
	sourceID := s.issues.activeSource
	in := issues.CreateInput{
		Target:    strings.TrimSpace(f.target),
		Title:     strings.TrimSpace(f.title),
		Body:      f.body,
		IssueType: strings.TrimSpace(f.issueType),
		Assignees: splitCSV(f.assignees),
		Labels:    splitCSV(f.labels),
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
		defer cancel()
		created, err := s.App.CreateIssue(ctx, sourceID, in)
		s.post(func() {
			if s.issues.createForm != f {
				return
			}
			f.busy = false
			if err != nil {
				f.err = err.Error()
				return
			}
			s.issues.createForm = nil
			s.loadIssuesList(true)
			if created != nil {
				s.openIssueDetail(*created)
			}
		})
	}()
}

func (s *Shell) openNewSourceForm(p issues.Provider, auth issues.AuthMode) {
	if p == "" {
		p = issues.ProviderGitHub
	}
	info, _ := issues.ProviderMeta(p)
	if auth == "" {
		auth = issues.AuthToken
	}
	if auth == issues.AuthCLI && !info.SupportsCLI {
		auth = issues.AuthToken
	}
	baseURL := info.DefaultBaseURL
	if p == issues.ProviderJira {
		baseURL = ""
	}
	target := ""
	for _, d := range s.issues.detectedRepos {
		if d.Provider == p {
			target = d.Target
			if p != issues.ProviderGitHub && d.BaseURL != "" {
				baseURL = d.BaseURL
			}
			break
		}
	}
	s.issues.manageSources = true
	s.issues.sourceForm = &issueSourceForm{
		provider: p,
		baseURL:  baseURL,
		authMode: auth,
		target:   target,
	}
}

func (s *Shell) openEditSourceForm(src issues.SourceConfig) {
	hasTok := false
	if s.App != nil {
		hasTok = s.App.IssueSourceHasToken(src.ID)
	}
	s.issues.manageSources = true
	s.issues.sourceForm = &issueSourceForm{
		id:         src.ID,
		provider:   src.Provider,
		label:      src.Label,
		baseURL:    src.BaseURL,
		authMode:   src.EffectiveAuthMode(),
		email:      src.Email,
		jiraServer: src.JiraServer,
		target:     src.Target,
		hasToken:   hasTok,
	}
}

func (s *Shell) saveSourceForm() {
	f := s.issues.sourceForm
	if f == nil || f.busy || s.App == nil {
		return
	}
	f.busy = true
	f.err = ""
	cfg := issues.SourceConfig{
		ID:         f.id,
		Provider:   f.provider,
		Label:      strings.TrimSpace(f.label),
		BaseURL:    strings.TrimSpace(f.baseURL),
		AuthMode:   f.authMode,
		Email:      strings.TrimSpace(f.email),
		JiraServer: f.jiraServer,
		Target:     strings.TrimSpace(f.target),
	}
	tok := f.token
	go func() {
		saved, err := s.App.SaveIssueSource(cfg, tok)
		s.post(func() {
			if s.issues.sourceForm != f {
				return
			}
			f.busy = false
			if err != nil {
				f.err = err.Error()
				return
			}
			s.issues.sourceForm = nil
			s.issues.manageSources = false
			s.issues.activeSource = saved.ID
			s.loadIssueSources(false)
			s.selectIssueSource(saved.ID)
		})
	}()
}

func (s *Shell) deleteSourceByID(id string) {
	if s.App == nil {
		return
	}
	go func() {
		err := s.App.DeleteIssueSource(id)
		s.post(func() {
			if err != nil {
				s.issues.err = err.Error()
				return
			}
			if s.issues.activeSource == id {
				s.issues.activeSource = ""
			}
			s.loadIssueSources(true)
		})
	}()
}

func (s *Shell) matchWorkspaceForIssue(repo string) string {
	repo = strings.TrimSpace(repo)
	if repo != "" {
		for _, d := range s.issues.detectedRepos {
			if strings.EqualFold(d.Target, repo) {
				return d.WorkspaceID
			}
		}
	}
	if s.curProj != "" && s.find(s.curProj) != nil {
		return s.curProj
	}
	if s.curWS != "" && s.find(s.curWS) != nil {
		return s.curWS
	}
	for _, w := range s.workspaces {
		if w.ID != s.scratchID {
			return w.ID
		}
	}
	if s.scratchID != "" && s.find(s.scratchID) != nil {
		return s.scratchID
	}
	if len(s.workspaces) > 0 {
		return s.workspaces[0].ID
	}
	return ""
}

func (s *Shell) launchTaskFromIssue(iss issues.Issue, wsID string) {
	if wsID == "" {
		wsID = s.matchWorkspaceForIssue(iss.Repo)
	}
	v := s.view(wsID)
	if v == nil {
		s.notice = "请先添加一个工作区，再从 Issue 开任务。"
		return
	}
	prompt := issues.FormatTaskPrompt(iss)
	v.current = ""
	s.focus(v.ws.ID)
	s.send(v, nil, prompt)
}

func (s *Shell) launchTaskFromProjectItem(projectTitle string, item issues.ProjectItem, wsID string) {
	if wsID == "" {
		wsID = s.matchWorkspaceForIssue(item.Repo)
	}
	v := s.view(wsID)
	if v == nil {
		s.notice = "请先添加一个工作区，再从项目条目开任务。"
		return
	}
	prompt := issues.FormatProjectItemPrompt(projectTitle, item)
	v.current = ""
	s.focus(v.ws.ID)
	s.send(v, nil, prompt)
}

func splitCSV(raw string) []string {
	var out []string
	for _, part := range strings.Split(raw, ",") {
		if t := strings.TrimSpace(part); t != "" {
			out = append(out, t)
		}
	}
	return out
}

// issuesView renders the Issue page: header, source switcher, issue list/detail or GitHub Projects.
func (s *Shell) issuesView(c *ui.Context, pal *palette) {
	if !s.issues.loaded {
		s.loadIssueSources(true)
	}
	src, hasSrc := s.activeIssueSource()
	isProjects := hasSrc && src.Provider == issues.ProviderGitHub && s.issues.mode == "projects"

	pageHeader(c, pal, head{
		mark:  func() { headIcon(c, icIssue) },
		title: "Issue",
		status: func() {
			if hasSrc {
				tag(c, pal, issues.ProviderLabel(src.Provider))
				if t := strings.TrimSpace(s.issues.filterTarget); t != "" && !isProjects {
					headMeta(c, pal, t)
				}
			}
		},
		actions: func() {
			if hasSrc && src.Provider == issues.ProviderGitHub {
				ui.Row(c).Gap(4).Padding(2).Radius(radL).Background(pal.code).Children(func() {
					if segment(c, pal, "issues:mode:issues", "Issue 列表", "Issue", !isProjects) {
						s.issues.mode = "issues"
						s.loadIssuesList(false)
					}
					if segment(c, pal, "issues:mode:projects", "GitHub Projects", "Projects", isProjects) {
						s.issues.mode = "projects"
						s.loadGitHubProjects()
					}
				})
			}
			if hasSrc && !isProjects && !s.issues.manageSources {
				if button(c, btnPrimary, "新建 Issue").Clicked() {
					s.issues.createForm = &issueCreateForm{
						target: s.issues.filterTarget,
					}
					if src.Provider == issues.ProviderJira {
						s.issues.createForm.issueType = "Task"
					}
				}
			}
			srcBtnLabel := "来源设置"
			if s.issues.manageSources {
				srcBtnLabel = "返回列表"
			}
			if button(c, btnSecondary, srcBtnLabel).Clicked() {
				s.issues.manageSources = !s.issues.manageSources
				if !s.issues.manageSources {
					s.issues.sourceForm = nil
				}
			}
			if hasSrc && iconButton(c, pal, icReload, "刷新", false).Clicked() {
				if isProjects {
					s.loadGitHubProjects()
				} else {
					s.loadIssuesList(false)
					s.loadIssueMetadata()
				}
			}
		},
	})

	if s.issues.manageSources {
		s.issueSourcesPanel(c, pal)
		return
	}

	if len(s.issues.sources) == 0 {
		s.issuesEmptyOnboarding(c, pal)
		return
	}

	s.issueSourceBar(c, pal)

	if isProjects {
		s.githubProjectsView(c, pal, src)
		return
	}

	if s.issues.createForm != nil {
		s.issueCreatePanel(c, pal, src)
		return
	}

	s.issueFilterBar(c, pal, src)
	s.issueMainSplit(c, pal, src)
}

func (s *Shell) issuesEmptyOnboarding(c *ui.Context, pal *palette) {
	t := c.Theme()
	columnPage(c, pal, colW, func() {
		emptyState(c, icIssue, t.Accent, "连接你的 Issue 平台",
			"支持 GitHub、GitLab、Linear、Jira 与自托管代码托管平台的 Issue 浏览、筛选、评论、改状态，以及 GitHub Projects 表格与看板，并可一键从 Issue 开任务。",
			func() {
				ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
					if button(c, btnPrimary, "添加来源").Clicked() {
						s.openNewSourceForm(issues.ProviderGitHub, issues.AuthToken)
					}
					if st := s.issues.cliStatus[issues.ProviderGitHub]; st.LoggedIn {
						lbl := "使用 gh 登录接入 GitHub"
						if st.Account != "" {
							lbl = "用 gh（@" + st.Account + "）接入 GitHub"
						}
						if button(c, btnSecondary, lbl).Clicked() {
							s.openNewSourceForm(issues.ProviderGitHub, issues.AuthCLI)
						}
					}
					if st := s.issues.cliStatus[issues.ProviderGitLab]; st.LoggedIn {
						lbl := "使用 glab 登录接入 GitLab"
						if st.Account != "" {
							lbl = "用 glab（@" + st.Account + "）接入 GitLab"
						}
						if button(c, btnSecondary, lbl).Clicked() {
							s.openNewSourceForm(issues.ProviderGitLab, issues.AuthCLI)
						}
					}
				})
			})
	})
}

func (s *Shell) issueSourceBar(c *ui.Context, pal *palette) {
	ui.Row(c).Padding(8, 16).Gap(8).AlignItems(ui.Center).BorderWidth(0, 0, 1, 0).BorderColor(pal.hairline).Children(func() {
		ui.ScrollHorizontal(c).Grow(1).MinWidth(0).Children(func() {
			ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
				for _, src := range s.issues.sources {
					src := src
					active := src.ID == s.issues.activeSource
					chip := footChip(c, pal, "iss-src:"+src.ID, src.DisplayName(), active)
					chip.Children(func() {
						ui.Text(c, issues.ProviderLabel(src.Provider)).FontSize(11).TextColor(pal.subtle).SingleLine()
						ui.Text(c, src.DisplayName()).FontSize(12.5).FontWeight(500).SingleLine()
					})
					if chip.Clicked() && !active {
						s.selectIssueSource(src.ID)
					}
				}
			})
		})
		if smallButton(c, btnGhost, "+ 添加来源").Clicked() {
			s.openNewSourceForm(issues.ProviderGitHub, issues.AuthToken)
		}
	})
}

func (s *Shell) issueSourcesPanel(c *ui.Context, pal *palette) {
	t := c.Theme()
	columnPage(c, pal, colW, func() {
		ui.Row(c).AlignItems(ui.Center).Gap(8).Children(func() {
			serifTitle(c, "Issue 来源与凭据", titleOpening)
			ui.Spacer(c)
			if s.issues.sourceForm == nil {
				if button(c, btnPrimary, "添加来源").Clicked() {
					s.openNewSourceForm(issues.ProviderGitHub, issues.AuthToken)
				}
			}
		})
		ui.Text(c, "访问令牌仅保存在系统凭据存储中，不会明文写入配置文件。GitHub 与 GitLab 也可直接复用本机 gh / glab CLI 登录状态。").
			FontSize(12.5).TextColor(t.TextMuted).LineHeight(1.5)

		if f := s.issues.sourceForm; f != nil {
			s.issueSourceFormCard(c, pal, f)
		}

		if len(s.issues.sources) == 0 && s.issues.sourceForm == nil {
			cardBox(c, pal, cardPlain).Padding(24).AlignItems(ui.Center).Gap(8).Children(func() {
				ui.Text(c, "还没有配置任何 Issue 来源").FontSize(13.5).TextColor(t.TextMuted)
			})
		}

		for _, src := range s.issues.sources {
			src := src
			cardBox(c, pal, cardPlain).Key("src-card:"+src.ID).Padding(12, 16).Gap(8).Children(func() {
				ui.Row(c).AlignItems(ui.Center).Gap(8).Children(func() {
					tag(c, pal, issues.ProviderLabel(src.Provider))
					ui.Text(c, src.DisplayName()).FontSize(14).FontWeight(600).Grow(1).SingleLine()
					authDesc := "令牌认证"
					if src.EffectiveAuthMode() == issues.AuthCLI {
						if info, ok := issues.ProviderMeta(src.Provider); ok {
							authDesc = info.CLIName + " 登录"
						}
					}
					tag(c, pal, authDesc)
					if smallButton(c, btnSecondary, "编辑").Clicked() {
						s.openEditSourceForm(src)
					}
					delKey := "issue-src-del:" + src.ID
					delLabel := "删除"
					if s.danger.waiting(delKey) {
						delLabel = "确认删除"
					}
					if removalButton(c, delLabel).Clicked() {
						if s.danger.press(delKey) {
							s.deleteSourceByID(src.ID)
						}
					}
				})
				ui.Row(c).Gap(16).Children(func() {
					ui.Text(c, "地址："+src.EffectiveBaseURL()).FontSize(12).TextColor(t.TextMuted).SingleLine()
					if src.Target != "" {
						ui.Text(c, "默认目标："+src.Target).FontSize(12).TextColor(t.TextMuted).SingleLine()
					}
				})
			})
		}
	})
}

func (s *Shell) issueSourceFormCard(c *ui.Context, pal *palette, f *issueSourceForm) {
	t := c.Theme()
	narrow := narrowForm(c)
	info, _ := issues.ProviderMeta(f.provider)
	title := "添加 Issue 来源"
	if f.id != "" {
		title = "编辑 Issue 来源"
	}

	cardBox(c, pal, cardPlain).Padding(16).Gap(12).Children(func() {
		ui.Text(c, title).FontSize(15).FontWeight(600)

		formField(c, "平台", "", narrow, func() {
			ui.Row(c).Gap(8).Wrap().Children(func() {
				for _, p := range issues.Providers {
					p := p
					active := f.provider == p.ID
					chip := footChip(c, pal, "prov:"+string(p.ID), p.Name, active)
					chip.Children(func() {
						ui.Text(c, p.Name).FontSize(12.5).FontWeight(500).SingleLine()
					})
					if chip.Clicked() && !active {
						f.provider = p.ID
						f.err = ""
						if p.ID == issues.ProviderJira {
							f.baseURL = ""
						} else {
							f.baseURL = p.DefaultBaseURL
						}
						if !p.SupportsCLI {
							f.authMode = issues.AuthToken
						}
					}
				}
			})
		})

		if info.SupportsCLI {
			cliSt := s.issues.cliStatus[f.provider]
			cliHint := fmt.Sprintf("检测 %s 登录状态", info.CLIName)
			if cliSt.LoggedIn {
				if cliSt.Account != "" {
					cliHint = fmt.Sprintf("%s 已登录（@%s）", info.CLIName, cliSt.Account)
				} else {
					cliHint = fmt.Sprintf("%s 已登录", info.CLIName)
				}
			} else if cliSt.Error != "" {
				cliHint = cliSt.Error
			}
			formField(c, "认证方式", cliHint, narrow, func() {
				ui.Row(c).Gap(8).Children(func() {
					c1 := footChip(c, pal, "auth:token", "填写访问令牌", f.authMode != issues.AuthCLI)
					c1.Children(func() { ui.Text(c, "填写访问令牌").FontSize(12.5) })
					if c1.Clicked() {
						f.authMode = issues.AuthToken
					}
					cliBtnText := fmt.Sprintf("使用 %s CLI 登录", info.CLIName)
					c2 := footChip(c, pal, "auth:cli", cliBtnText, f.authMode == issues.AuthCLI)
					c2.Children(func() { ui.Text(c, cliBtnText).FontSize(12.5) })
					if c2.Clicked() {
						f.authMode = issues.AuthCLI
					}
				})
			})
		}

		formField(c, "显示名称", "可选，留空自动命名", narrow, func() {
			textField(c, pal, &f.label, btnM, !f.busy).Placeholder("例如：团队主仓库").Grow(1)
		})

		formField(c, "服务地址", "自托管或企业版可修改", narrow, func() {
			ph := info.DefaultBaseURL
			if ph == "" {
				ph = "https://your-site.atlassian.net"
			}
			textField(c, pal, &f.baseURL, btnM, !f.busy).Placeholder(ph).Grow(1)
		})

		if info.SupportsServer {
			formField(c, "部署类型", "自建 Jira Server / DC 使用 REST v2 与个人令牌", narrow, func() {
				ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
					toggle(c, &f.jiraServer)
					if f.jiraServer {
						ui.Text(c, "Jira Server / Data Center").FontSize(13)
					} else {
						ui.Text(c, "Jira Cloud（Atlassian）").FontSize(13)
					}
				})
			})
		}

		if info.NeedsEmail && !f.jiraServer {
			formField(c, "账号邮箱", "Jira Cloud Basic 认证所需", narrow, func() {
				textField(c, pal, &f.email, btnM, !f.busy).Placeholder("you@company.com").Grow(1)
			})
		}

		if f.authMode != issues.AuthCLI {
			tokHint := "保存在系统凭据存储中"
			if f.hasToken {
				tokHint = "已保存令牌，留空则保持不变"
			}
			formField(c, "访问令牌", tokHint, narrow, func() {
				textField(c, pal, &f.token, btnM, !f.busy).Password().Placeholder("粘贴个人访问令牌（PAT / API Token）").Grow(1)
			})
		}

		formField(c, info.TargetLabel, info.TargetHint, narrow, func() {
			ui.Column(c).Gap(8).Grow(1).MinWidth(0).Children(func() {
				textField(c, pal, &f.target, btnM, !f.busy).Placeholder(info.TargetHint).Grow(1)
				var matching []issues.DetectedRepo
				for _, d := range s.issues.detectedRepos {
					if d.Provider == f.provider {
						matching = append(matching, d)
					}
				}
				if len(matching) > 0 {
					ui.Row(c).Gap(4).Wrap().AlignItems(ui.Center).Children(func() {
						ui.Text(c, "工作区检测到：").FontSize(11.5).TextColor(t.TextMuted)
						for _, d := range matching {
							d := d
							if smallButton(c, btnGhost, d.Target).Clicked() {
								f.target = d.Target
								if f.provider != issues.ProviderGitHub && d.BaseURL != "" {
									f.baseURL = d.BaseURL
								}
							}
						}
					})
				}
			})
		})

		if f.err != "" {
			ui.Text(c, f.err).FontSize(12.5).TextColor(t.Danger)
		}

		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			if usableButton(c, btnPrimary, "保存", !f.busy).Clicked() && !f.busy {
				s.saveSourceForm()
			}
			if usableButton(c, btnSecondary, "取消", !f.busy).Clicked() && !f.busy {
				s.issues.sourceForm = nil
				if len(s.issues.sources) == 0 {
					s.issues.manageSources = false
				}
			}
			if f.busy {
				ui.Spinner(c)
			}
		})
	})
}

func (s *Shell) issueFilterBar(c *ui.Context, pal *palette, src issues.SourceConfig) {
	t := c.Theme()
	info, _ := issues.ProviderMeta(src.Provider)

	ui.Column(c).Padding(8, 16).Gap(8).BorderWidth(0, 0, 1, 0).BorderColor(pal.hairline).Children(func() {
		ui.Row(c).Gap(8).AlignItems(ui.Center).Wrap().Children(func() {
			// State filter pills
			for _, st := range []struct{ id, label string }{
				{"open", "进行中"},
				{"closed", "已关闭"},
				{"all", "全部"},
			} {
				st := st
				on := s.issues.filterState == st.id
				chip := footChip(c, pal, "flt-st:"+st.id, st.label, on)
				chip.Children(func() { ui.Text(c, st.label).FontSize(12).SingleLine() })
				if chip.Clicked() && !on {
					s.issues.filterState = st.id
					s.loadIssuesList(true)
				}
			}

			// Assignee toggle (@me)
			mineOn := s.issues.filterAssignee == "@me"
			mineChip := footChip(c, pal, "flt-mine", "指派给我", mineOn)
			mineChip.Children(func() { ui.Text(c, "指派给我").FontSize(12).SingleLine() })
			if mineChip.Clicked() {
				if mineOn {
					s.issues.filterAssignee = ""
				} else {
					s.issues.filterAssignee = "@me"
				}
				s.loadIssuesList(true)
			}

			// Target scope input
			ui.Row(c).Gap(4).AlignItems(ui.Center).Children(func() {
				ui.Text(c, info.TargetLabel).FontSize(12).TextColor(t.TextMuted).SingleLine()
				tgtIn := textField(c, pal, &s.issues.filterTarget, btnS, true).Width(180).Placeholder(info.TargetLabel)
				if tgtIn.Submitted() {
					s.loadIssuesList(true)
					s.loadIssueMetadata()
				}
			})

			// Search box
			searchIn := textField(c, pal, &s.issues.searchDraft, btnS, true).Grow(1).MinWidth(180).Placeholder(info.SearchHint)
			if searchIn.Submitted() {
				s.issues.searchQuery = strings.TrimSpace(s.issues.searchDraft)
				s.loadIssuesList(true)
			}
			if smallButton(c, btnSecondary, "搜索").Clicked() {
				s.issues.searchQuery = strings.TrimSpace(s.issues.searchDraft)
				s.loadIssuesList(true)
			}
			if s.issues.searchQuery != "" || s.issues.filterLabel != "" || s.issues.filterAssignee != "" {
				if smallButton(c, btnGhost, "重置筛选").Clicked() {
					s.issues.searchDraft = ""
					s.issues.searchQuery = ""
					s.issues.filterLabel = ""
					s.issues.filterAssignee = ""
					s.issues.filterState = "open"
					s.loadIssuesList(true)
				}
			}
		})

		// Scope quick chips (Linear teams / Jira projects) and label filter chips
		if len(s.issues.meta.Scopes) > 0 || len(s.issues.meta.Labels) > 0 {
			ui.ScrollHorizontal(c).Children(func() {
				ui.Row(c).Gap(4).AlignItems(ui.Center).Children(func() {
					if len(s.issues.meta.Scopes) > 0 {
						ui.Text(c, "范围：").FontSize(11.5).TextColor(t.TextMuted).SingleLine()
						allChip := footChip(c, pal, "scope:all", "全部范围", s.issues.filterTarget == "")
						allChip.Children(func() { ui.Text(c, "全部").FontSize(11.5).SingleLine() })
						if allChip.Clicked() && s.issues.filterTarget != "" {
							s.issues.filterTarget = ""
							s.loadIssuesList(true)
							s.loadIssueMetadata()
						}
						for _, sc := range s.issues.meta.Scopes {
							sc := sc
							active := strings.EqualFold(s.issues.filterTarget, sc.Key)
							lbl := sc.Key
							if sc.Name != "" && !strings.EqualFold(sc.Name, sc.Key) {
								lbl = sc.Key + " · " + sc.Name
							}
							ch := footChip(c, pal, "scope:"+sc.ID, lbl, active)
							ch.Children(func() { ui.Text(c, lbl).FontSize(11.5).SingleLine() })
							if ch.Clicked() && !active {
								s.issues.filterTarget = sc.Key
								s.loadIssuesList(true)
								s.loadIssueMetadata()
							}
						}
					}
					if len(s.issues.meta.Labels) > 0 {
						ui.Text(c, "标签：").FontSize(11.5).TextColor(t.TextMuted).SingleLine()
						limit := len(s.issues.meta.Labels)
						if limit > 12 {
							limit = 12
						}
						for _, lb := range s.issues.meta.Labels[:limit] {
							lb := lb
							active := strings.EqualFold(s.issues.filterLabel, lb.Name)
							ch := footChip(c, pal, "flt-lb:"+lb.Name, lb.Name, active)
							ch.Children(func() { ui.Text(c, lb.Name).FontSize(11.5).SingleLine() })
							if ch.Clicked() {
								if active {
									s.issues.filterLabel = ""
								} else {
									s.issues.filterLabel = lb.Name
								}
								s.loadIssuesList(true)
							}
						}
					}
				})
			})
		}
	})
}

func (s *Shell) issueMainSplit(c *ui.Context, pal *palette, src issues.SourceConfig) {
	ui.Row(c).Grow(1).MinHeight(0).MinWidth(0).Children(func() {
		// Left pane: issue list
		listCol := ui.Column(c).Grow(1).MinWidth(0).MinHeight(0)
		if s.issues.detail != nil {
			listCol.BorderWidth(0, 1, 0, 0).BorderColor(pal.hairline)
		}
		listCol.Children(func() {
			s.issueListPane(c, pal, src)
		})

		// Right pane: selected issue detail
		if d := s.issues.detail; d != nil {
			ui.Column(c).Width(460).Shrink(0).MinHeight(0).Children(func() {
				s.issueDetailPane(c, pal, src, d)
			})
		}
	})
}

func (s *Shell) issueListPane(c *ui.Context, pal *palette, src issues.SourceConfig) {
	t := c.Theme()
	if s.issues.err != "" {
		ui.Row(c).Padding(12, 16).Gap(8).AlignItems(ui.Center).Background(t.Danger.Alpha(0.08)).BorderWidth(0, 0, 1, 0).BorderColor(t.Danger.Alpha(0.16)).Children(func() {
			ui.Icon(c, icAlert).Size(15, 15).TextColor(t.Danger)
			ui.Text(c, s.issues.err).FontSize(12.5).TextColor(t.Danger).Grow(1).Selectable()
			if smallButton(c, btnSecondary, "重试").Clicked() {
				s.loadIssuesList(false)
			}
		})
	}
	if s.issues.loading && len(s.issues.items) == 0 {
		ui.Column(c).Grow(1).AlignItems(ui.Center).Justify(ui.Center).Gap(8).Children(func() {
			ui.Spinner(c)
			ui.Text(c, "正在加载 Issue…").FontSize(13).TextColor(t.TextMuted)
		})
		return
	}
	if !s.issues.loading && len(s.issues.items) == 0 && s.issues.err == "" {
		ui.Column(c).Grow(1).AlignItems(ui.Center).Justify(ui.Center).Children(func() {
			emptyState(c, icIssue, t.Accent, "没有符合条件的 Issue",
				"可以调整筛选条件、切换目标仓库/项目，或新建一条 Issue。",
				func() {
					if button(c, btnPrimary, "新建 Issue").Clicked() {
						s.issues.createForm = &issueCreateForm{target: s.issues.filterTarget}
					}
				})
		})
		return
	}

	ui.Scroll(c).Grow(1).MinHeight(0).Children(func() {
		ui.Column(c).Padding(8, 12).Gap(4).Children(func() {
			for _, it := range s.issues.items {
				it := it
				sel := s.issues.detail != nil && s.issues.selectedKey == it.Key && (s.issues.selectedRepo == it.Repo || it.Repo == "")
				s.issueRowView(c, pal, it, sel)
			}
		})
	})

	// Pagination footer
	if s.issues.page > 1 || s.issues.hasMore || s.issues.totalPages > 1 {
		ui.Row(c).Padding(8, 16).Gap(8).AlignItems(ui.Center).BorderWidth(1, 0, 0, 0).BorderColor(pal.hairline).Children(func() {
			canPrev := s.issues.page > 1 && !s.issues.loading
			if smallUsableButton(c, btnSecondary, "上一页", canPrev).Clicked() && canPrev {
				s.issues.page--
				s.loadIssuesList(false)
			}
			ui.Text(c, fmt.Sprintf("第 %d / %d 页", s.issues.page, max(s.issues.totalPages, s.issues.page))).
				FontSize(12).TextColor(t.TextMuted).FontFeatures("tnum")
			canNext := s.issues.hasMore && !s.issues.loading
			if smallUsableButton(c, btnSecondary, "下一页", canNext).Clicked() && canNext {
				if s.issues.nextCursor != "" {
					if len(s.issues.cursorStack) < s.issues.page {
						s.issues.cursorStack = append(s.issues.cursorStack, s.issues.nextCursor)
					} else {
						s.issues.cursorStack[s.issues.page-1] = s.issues.nextCursor
					}
				}
				s.issues.page++
				s.loadIssuesList(false)
			}
			ui.Spacer(c)
			if s.issues.loading {
				ui.Spinner(c)
			}
		})
	}
}

func (s *Shell) issueRowView(c *ui.Context, pal *palette, it issues.Issue, sel bool) {
	t := c.Theme()
	rowKey := fmt.Sprintf("iss:%s:%s:%s", it.SourceID, it.Repo, it.Key)
	row := ui.Row(c).Key(rowKey).Padding(8, 12).Gap(8).AlignItems(ui.Start).Radius(radL).
		Cursor(ui.CursorPointer).Focusable().Label(it.Key + " " + it.Title).Transition(fade)
	switch {
	case sel:
		row.Background(pal.selected)
	case row.Hovered():
		row.Background(pal.hover)
	}
	launchClicked := false
	row.Children(func() {
		// State indicator dot
		stateCol := pal.running
		if it.IsClosed() {
			stateCol = pal.done
		} else if it.StateCategory == "in_progress" {
			stateCol = pal.waiting
		}
		ui.Box(c).Size(8, 8).Radius(radS).Background(stateCol).Margin(4, 0, 0, 0).Shrink(0)

		ui.Column(c).Grow(1).MinWidth(0).Gap(4).Children(func() {
			ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
				ui.Text(c, it.Key).FontSize(12).TextColor(pal.subtle).FontFeatures("tnum").Shrink(0).SingleLine()
				titleEl := ui.Text(c, it.Title).FontSize(13.5).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
				if sel {
					titleEl.FontWeight(600)
				}
			})
			ui.Row(c).Gap(8).AlignItems(ui.Center).Wrap().Children(func() {
				if it.State != "" {
					tag(c, pal, it.State)
				}
				if it.Repo != "" {
					ui.Text(c, it.Repo).FontSize(11.5).TextColor(pal.subtle).SingleLine()
				}
				for i, lb := range it.Labels {
					if i >= 3 {
						break
					}
					toneTag(c, pal, "accent", lb.Name)
				}
				if len(it.Assignees) > 0 {
					ui.Text(c, "负责人："+it.Assignees[0].Display()).FontSize(11.5).TextColor(t.TextMuted).SingleLine()
				}
				if it.CommentsCount > 0 {
					ui.Text(c, fmt.Sprintf("%d 条评论", it.CommentsCount)).FontSize(11.5).TextColor(pal.subtle).SingleLine()
				}
				if !it.UpdatedAt.IsZero() {
					ui.Text(c, formatIssueAge(it.UpdatedAt)).FontSize(11.5).TextColor(pal.subtle).SingleLine()
				}
			})
		})

		if smallButton(c, btnSecondary, "开任务").Clicked() {
			launchClicked = true
		}
	})
	if launchClicked {
		s.launchTaskFromIssue(it, "")
		return
	}
	if row.Clicked() {
		s.openIssueDetail(it)
	}
}

func (s *Shell) issueDetailPane(c *ui.Context, pal *palette, src issues.SourceConfig, d *issues.Issue) {
	t := c.Theme()

	// Detail header
	ui.Row(c).Padding(12, 16).Gap(8).AlignItems(ui.Center).BorderWidth(0, 0, 1, 0).BorderColor(pal.hairline).Children(func() {
		ui.Text(c, d.Key).FontSize(13).FontWeight(600).TextColor(pal.link).FontFeatures("tnum").Shrink(0)
		if d.State != "" {
			tone := "accent"
			if d.IsClosed() {
				tone = "done"
			}
			toneTag(c, pal, tone, d.State)
		}
		ui.Spacer(c)
		if d.URL != "" {
			if iconButton(c, pal, icExtLink, "在浏览器打开", false).Clicked() {
				_ = mygo.Shell.OpenExternal(d.URL)
			}
		}
		if iconButton(c, pal, icClose, "关闭详情", false).Clicked() {
			s.issues.detail = nil
			s.issues.selectedKey = ""
			return
		}
	})

	ui.Scroll(c).Grow(1).MinHeight(0).Children(func() {
		ui.Column(c).Padding(16).Gap(16).Children(func() {
			ui.Text(c, d.Title).FontSize(16).FontWeight(600).LineHeight(1.4).Selectable()

			// One-click launch task bar with workspace picker
			cardBox(c, pal, cardPlain).Padding(12).Gap(8).Children(func() {
				ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
					if button(c, btnPrimary, "一键从 Issue 开任务").Clicked() {
						s.launchTaskFromIssue(*d, s.issues.launchWS)
					}
					if s.issues.detailLoading || s.issues.mutating {
						ui.Spinner(c)
					}
				})
				if len(s.workspaces) > 0 {
					ui.Row(c).Gap(4).Wrap().AlignItems(ui.Center).Children(func() {
						ui.Text(c, "目标工作区：").FontSize(11.5).TextColor(t.TextMuted)
						for _, w := range s.workspaces {
							w := w
							active := s.issues.launchWS == w.ID
							name := s.wsName(w)
							ch := footChip(c, pal, "launch-ws:"+w.ID, name, active)
							ch.Children(func() { ui.Text(c, name).FontSize(11.5).SingleLine() })
							if ch.Clicked() {
								s.issues.launchWS = w.ID
							}
						}
					})
				}
			})

			if s.issues.detailErr != "" {
				ui.Text(c, "加载详情失败："+s.issues.detailErr).FontSize(12).TextColor(t.Danger)
			}
			if s.issues.mutateErr != "" {
				ui.Text(c, "更新失败："+s.issues.mutateErr).FontSize(12).TextColor(t.Danger)
			}

			// State / Transition editor
			transitions := d.Transitions
			if len(transitions) == 0 {
				transitions = s.issues.meta.States
			}
			if len(transitions) > 0 {
				ui.Column(c).Gap(4).Children(func() {
					ui.Text(c, "状态").FontSize(12).FontWeight(600).TextColor(t.TextMuted)
					ui.Row(c).Gap(4).Wrap().Children(func() {
						for _, st := range transitions {
							st := st
							cur := (d.StateID != "" && st.ID == d.StateID) ||
								strings.EqualFold(d.State, st.ID) ||
								strings.EqualFold(d.State, st.Name)
							ch := footChip(c, pal, "set-st:"+st.ID, st.Name, cur)
							ch.Children(func() { ui.Text(c, st.Name).FontSize(12).SingleLine() })
							if ch.Clicked() && !cur && !s.issues.mutating {
								id := st.ID
								switch src.Provider {
								case issues.ProviderLinear:
									s.updateSelectedIssue(issues.UpdateInput{StateID: &id})
								case issues.ProviderJira:
									s.updateSelectedIssue(issues.UpdateInput{TransitionID: &id})
								default:
									s.updateSelectedIssue(issues.UpdateInput{State: &id})
								}
							}
						}
					})
				})
			}

			// Assignees editor
			ui.Column(c).Gap(8).Children(func() {
				ui.Text(c, "负责人").FontSize(12).FontWeight(600).TextColor(t.TextMuted)
				ui.Row(c).Gap(4).Wrap().AlignItems(ui.Center).Children(func() {
					if len(d.Assignees) == 0 {
						ui.Text(c, "未指派").FontSize(12).TextColor(pal.subtle)
					}
					for _, a := range d.Assignees {
						a := a
						lbl := a.Display() + " ×"
						if smallUsableButton(c, btnSecondary, lbl, !s.issues.mutating).Clicked() && !s.issues.mutating {
							s.updateSelectedIssue(issues.UpdateInput{RemoveAssignees: []string{a.Handle()}})
						}
					}
				})
				ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
					in := textField(c, pal, &s.issues.assigneeInput, btnS, !s.issues.mutating).Grow(1).Placeholder("输入用户名或账号 ID 添加负责人")
					add := func() {
						v := strings.TrimSpace(s.issues.assigneeInput)
						if v != "" && !s.issues.mutating {
							s.issues.assigneeInput = ""
							s.updateSelectedIssue(issues.UpdateInput{AddAssignees: []string{v}})
						}
					}
					if in.Submitted() {
						add()
					}
					if smallUsableButton(c, btnSecondary, "添加负责人", !s.issues.mutating && strings.TrimSpace(s.issues.assigneeInput) != "").Clicked() {
						add()
					}
				})
				if len(s.issues.meta.Assignees) > 0 {
					ui.Row(c).Gap(4).Wrap().Children(func() {
						limit := min(len(s.issues.meta.Assignees), 8)
						for _, u := range s.issues.meta.Assignees[:limit] {
							u := u
							if hasAssignee(d.Assignees, u) {
								continue
							}
							if smallUsableButton(c, btnGhost, "+ "+u.Display(), !s.issues.mutating).Clicked() && !s.issues.mutating {
								s.updateSelectedIssue(issues.UpdateInput{AddAssignees: []string{u.Handle()}})
							}
						}
					})
				}
			})

			// Labels editor
			ui.Column(c).Gap(8).Children(func() {
				ui.Text(c, "标签").FontSize(12).FontWeight(600).TextColor(t.TextMuted)
				ui.Row(c).Gap(4).Wrap().AlignItems(ui.Center).Children(func() {
					if len(d.Labels) == 0 {
						ui.Text(c, "无标签").FontSize(12).TextColor(pal.subtle)
					}
					for _, lb := range d.Labels {
						lb := lb
						if smallUsableButton(c, btnSecondary, lb.Name+" ×", !s.issues.mutating).Clicked() && !s.issues.mutating {
							s.updateSelectedIssue(issues.UpdateInput{RemoveLabels: []string{lb.Name}})
						}
					}
				})
				ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
					in := textField(c, pal, &s.issues.labelInput, btnS, !s.issues.mutating).Grow(1).Placeholder("输入标签名添加")
					add := func() {
						v := strings.TrimSpace(s.issues.labelInput)
						if v != "" && !s.issues.mutating {
							s.issues.labelInput = ""
							s.updateSelectedIssue(issues.UpdateInput{AddLabels: []string{v}})
						}
					}
					if in.Submitted() {
						add()
					}
					if smallUsableButton(c, btnSecondary, "添加标签", !s.issues.mutating && strings.TrimSpace(s.issues.labelInput) != "").Clicked() {
						add()
					}
				})
				if len(s.issues.meta.Labels) > 0 {
					ui.Row(c).Gap(4).Wrap().Children(func() {
						limit := min(len(s.issues.meta.Labels), 10)
						for _, lb := range s.issues.meta.Labels[:limit] {
							lb := lb
							if hasLabel(d.Labels, lb.Name) {
								continue
							}
							if smallUsableButton(c, btnGhost, "+ "+lb.Name, !s.issues.mutating).Clicked() && !s.issues.mutating {
								s.updateSelectedIssue(issues.UpdateInput{AddLabels: []string{lb.Name}})
							}
						}
					})
				}
			})

			// Description
			ui.Column(c).Gap(8).Children(func() {
				ui.Text(c, "描述").FontSize(12).FontWeight(600).TextColor(t.TextMuted)
				cardBox(c, pal, cardPlain).Padding(12).Children(func() {
					if strings.TrimSpace(d.Body) == "" {
						ui.Text(c, "暂无描述").FontSize(13).TextColor(pal.subtle)
					} else {
						markdown.View(c, d.Body, pal.md)
					}
				})
			})

			// Comments timeline + composer
			ui.Column(c).Gap(8).Children(func() {
				ui.Text(c, fmt.Sprintf("评论（%d）", len(d.Comments))).FontSize(12).FontWeight(600).TextColor(t.TextMuted)
				for _, cm := range d.Comments {
					cm := cm
					cardBox(c, pal, cardPlain).Key("cm:" + cm.ID).Padding(12).Gap(4).Children(func() {
						ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
							author := cm.Author.Display()
							if author == "" {
								author = "用户"
							}
							ui.Text(c, author).FontSize(12.5).FontWeight(600)
							ui.Spacer(c)
							if !cm.CreatedAt.IsZero() {
								ui.Text(c, formatIssueAge(cm.CreatedAt)).FontSize(11.5).TextColor(pal.subtle)
							}
						})
						markdown.View(c, cm.Body, pal.md)
					})
				}
				areaField(c, pal, &s.issues.commentDraft, btnM, !s.issues.mutating).Placeholder("写下评论…").MinHeight(72)
				ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
					canPost := !s.issues.mutating && strings.TrimSpace(s.issues.commentDraft) != ""
					if usableButton(c, btnPrimary, "发表评论", canPost).Clicked() && canPost {
						s.submitIssueComment()
					}
				})
			})
		})
	})
}

func (s *Shell) issueCreatePanel(c *ui.Context, pal *palette, src issues.SourceConfig) {
	t := c.Theme()
	f := s.issues.createForm
	narrow := narrowForm(c)
	info, _ := issues.ProviderMeta(src.Provider)

	columnPage(c, pal, colW, func() {
		cardBox(c, pal, cardPlain).Padding(16).Gap(12).Children(func() {
			ui.Text(c, "新建 "+issues.ProviderLabel(src.Provider)+" Issue").FontSize(16).FontWeight(600)

			formField(c, info.TargetLabel, info.TargetHint, narrow, func() {
				textField(c, pal, &f.target, btnM, !f.busy).Placeholder(info.TargetHint).Grow(1)
			})
			if src.Provider == issues.ProviderJira {
				formField(c, "类型", "例如 Task / Bug / Story", narrow, func() {
					textField(c, pal, &f.issueType, btnM, !f.busy).Placeholder("Task").Grow(1)
				})
			}
			formField(c, "标题", "", narrow, func() {
				textField(c, pal, &f.title, btnM, !f.busy).Placeholder("简洁描述问题或需求").Grow(1)
			})
			formField(c, "描述", "支持 Markdown", narrow, func() {
				areaField(c, pal, &f.body, btnM, !f.busy).Placeholder("背景、复现步骤或验收标准…").Grow(1).MinHeight(120)
			})
			formField(c, "负责人", "多个用逗号分隔（可选）", narrow, func() {
				textField(c, pal, &f.assignees, btnM, !f.busy).Placeholder("用户名或账号 ID").Grow(1)
			})
			formField(c, "标签", "多个用逗号分隔（可选）", narrow, func() {
				textField(c, pal, &f.labels, btnM, !f.busy).Placeholder("bug, enhancement").Grow(1)
			})

			if f.err != "" {
				ui.Text(c, f.err).FontSize(12.5).TextColor(t.Danger)
			}
			ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
				if usableButton(c, btnPrimary, "创建 Issue", !f.busy).Clicked() && !f.busy {
					s.submitCreateIssue()
				}
				if usableButton(c, btnSecondary, "取消", !f.busy).Clicked() && !f.busy {
					s.issues.createForm = nil
				}
				if f.busy {
					ui.Spinner(c)
				}
			})
		})
	})
}

func hasAssignee(list []issues.User, target issues.User) bool {
	for _, u := range list {
		if (u.ID != "" && u.ID == target.ID) || (u.Login != "" && strings.EqualFold(u.Login, target.Login)) {
			return true
		}
	}
	return false
}

func hasLabel(list []issues.Label, name string) bool {
	for _, lb := range list {
		if strings.EqualFold(lb.Name, name) {
			return true
		}
	}
	return false
}

func formatIssueAge(ts time.Time) string {
	d := time.Since(ts)
	switch {
	case d < time.Minute:
		return "刚刚"
	case d < time.Hour:
		return fmt.Sprintf("%d 分钟前", int(d.Minutes()))
	case d < 24*time.Hour:
		return fmt.Sprintf("%d 小时前", int(d.Hours()))
	case d < 30*24*time.Hour:
		return fmt.Sprintf("%d 天前", int(d.Hours()/24))
	default:
		return ts.Format("2006-01-02")
	}
}
