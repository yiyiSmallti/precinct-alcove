package shell

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/issues"
)

// PageIssues is the sidebar's Issue page.
const PageIssues = "issues"

// issuesUI is the Issue page: the trackers it reads, the list with its filters,
// the issue open beside it, and the GitHub Projects of a GitHub source.
type issuesUI struct {
	loaded     bool // the sources have been read once
	listed     bool // or only for the settings (listIssueSources)
	listErr    string
	sources    []issues.SourceConfig
	detected   []issues.DetectedRepo
	cliStatus  map[issues.Provider]issues.CLIStatus
	active     string // the SourceConfig.ID shown
	inProjects bool   // GitHub Projects is shown rather than the list

	manage bool // the sources are shown rather than the active one
	form   *issueSourceForm

	filter issueFilter
	// What is typed but not asked for yet; the list keeps to filter until
	// Enter, so turning a page never takes half a word along.
	targetDraft, queryDraft string

	page, totalPages int // totalPages is 0 when the service does not say
	hasMore          bool
	cursors          []string // where page i+2 starts
	items            []issues.Issue
	loading          bool
	err              string
	meta             issues.Metadata
	metaErr          string

	sel           issueRef // the issue open beside the list
	detail        *issues.Issue
	detailLoading bool
	detailErr     string
	detailMeta    issues.Metadata
	detailMetaErr string
	changeErr     string
	busy          map[issueRef]bool // a change to it is on its way
	comments      map[issueRef]*string

	openedFrom string             // the workspace the page was last opened from
	want       app.ProjectOptions // the project's issues, to show once the sources are read

	create  *issueCreateForm
	launch  *issueLaunch
	project *issuesProjectsUI

	pick      string // the key of the picker open, "" for none
	pickQuery string

	sourcesJob, probeJob, listJob, metaJob, detailJob, detailMetaJob, createMetaJob, launchJob, projectsJob, openJob, tableJob issueJob
}

type issueFilter struct {
	state    string // open, closed, all
	assignee string // "", "@me", or who, as the service takes it
	who      string // assignee as the window says it
	label    string
	target   string
	query    string
}

// issueRef is one issue of one source: what an answer that comes late is
// checked against before it is shown.
type issueRef struct{ source, target, key string }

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
	source     string
	target     string
	metaTarget string // the target meta, and what is picked from it, is of
	meta       issues.Metadata
	title      string
	body       string
	issueType  string // an issues.IssueTypeOption.ID, Jira's
	assignees  []issues.User
	labels     []string
	busy       bool
	err        string
}

// issueLaunch is a task about to be started from an issue: it waits for a
// workspace when none, or more than one, is the issue's own.
type issueLaunch struct {
	source       issues.SourceConfig
	issue        issues.Issue
	item         *issues.ProjectItem // set from a project
	projectTitle string
	ws           string
	busy         bool
	err          string
}

// issueJob is one kind of reading the page does in the background. Starting it
// again, or stopping it, cancels the one before, whose answer is then dropped.
type issueJob struct {
	cancel context.CancelFunc
	gen    int
}

func (j *issueJob) stop() {
	j.gen++
	if j.cancel != nil {
		j.cancel()
		j.cancel = nil
	}
}

// running reports whether an answer is still to come.
func (j *issueJob) running() bool { return j.cancel != nil }

// runIssueJob does work off the window's thread and then what it returns on it.
func (s *Shell) runIssueJob(j *issueJob, limit time.Duration, work func(ctx context.Context) func()) {
	j.stop()
	ctx, cancel := context.WithTimeout(context.Background(), limit)
	j.cancel = cancel
	gen := j.gen
	go func() {
		defer cancel()
		show := work(ctx)
		s.post(func() {
			if j.gen == gen {
				j.cancel = nil
				show()
			}
		})
	}()
}

// The time a reading, and a change, may take.
const (
	issueReadLimit  = 60 * time.Second
	issueWriteLimit = 45 * time.Second
)

// openIssuesPage shows the page, with what it shows read again: the project's
// own issues when it is opened from another project than before.
func (s *Shell) openIssuesPage() {
	s.page = PageIssues
	if u := &s.issues; !s.isRemote() && u.openedFrom != s.curWS {
		u.openedFrom = s.curWS
		if u.create == nil {
			u.want = s.settings.Project(s.curWS)
		}
	}
	s.loadIssueSources(true)
}

func (s *Shell) activeIssueSource() (issues.SourceConfig, bool) {
	for _, src := range s.issues.sources {
		if src.ID == s.issues.active {
			return src, true
		}
	}
	return issues.SourceConfig{}, false
}

// loadIssueSources reads the sources, and after them what helps set one up: the
// repositories of the workspaces, and whether gh and glab are signed in.
func (s *Shell) loadIssueSources(refresh bool) {
	u := &s.issues
	if s.App == nil {
		return
	}
	s.runIssueJob(&u.sourcesJob, issueReadLimit, func(context.Context) func() {
		srcs, err := s.App.IssueSources()
		return func() {
			first := !u.loaded
			u.loaded = true
			if err != nil {
				u.err = tx("来源没读出来：") + err.Error()
				return
			}
			u.sources = srcs
			want := u.want
			u.want = app.ProjectOptions{}
			if slices.ContainsFunc(srcs, func(x issues.SourceConfig) bool { return x.ID == want.IssueSource }) {
				s.selectIssueSource(want.IssueSource)
				if want.IssueTarget != "" {
					s.setIssueTarget(want.IssueTarget)
				}
			} else if _, ok := s.activeIssueSource(); !ok {
				id := ""
				if len(srcs) > 0 {
					id = srcs[0].ID
				}
				s.selectIssueSource(id)
			} else if refresh || first {
				s.refreshIssues()
			}
		}
	})
	s.probeIssueSetup()
}

// probeIssueSetup looks for what a new source's form can fill in by itself.
func (s *Shell) probeIssueSetup() {
	u := &s.issues
	if s.App == nil {
		return
	}
	s.runIssueJob(&u.probeJob, issueReadLimit, func(ctx context.Context) func() {
		repos := s.App.DetectWorkspaceIssueTargets(ctx)
		st := map[issues.Provider]issues.CLIStatus{
			issues.ProviderGitHub: s.App.ProbeIssueCLI(ctx, issues.ProviderGitHub, ""),
			issues.ProviderGitLab: s.App.ProbeIssueCLI(ctx, issues.ProviderGitLab, ""),
		}
		return func() { u.detected, u.cliStatus = repos, st }
	})
}

// listIssueSources reads the sources for the settings page, nothing of what is
// in them. The Issue page still reads its own when it opens.
func (s *Shell) listIssueSources() {
	u := &s.issues
	if s.App == nil || u.loaded || u.listed || u.sourcesJob.running() {
		return
	}
	u.listed = true
	s.runIssueJob(&u.sourcesJob, issueReadLimit, func(context.Context) func() {
		srcs, err := s.App.IssueSources()
		return func() {
			if err != nil {
				u.listErr = tx(err.Error())
				return
			}
			u.sources = srcs
		}
	})
}

// refreshIssues reads again what the page shows of the active source.
func (s *Shell) refreshIssues() {
	if s.issues.inProjects {
		s.loadGitHubProjects()
		return
	}
	s.loadIssuesList(false)
	s.loadIssueMetadata()
}

// selectIssueSource shows source id from its start; "" shows none.
func (s *Shell) selectIssueSource(id string) {
	u := &s.issues
	for _, j := range []*issueJob{&u.listJob, &u.metaJob, &u.detailJob, &u.detailMetaJob, &u.createMetaJob, &u.launchJob, &u.projectsJob, &u.openJob, &u.tableJob} {
		j.stop()
	}
	u.active = id
	src, ok := s.activeIssueSource()
	u.filter = issueFilter{state: "open", target: src.Target}
	u.targetDraft, u.queryDraft = src.Target, ""
	u.page, u.totalPages, u.hasMore, u.cursors = 1, 0, false, nil
	u.items, u.loading, u.err = nil, false, ""
	u.meta, u.metaErr = issues.Metadata{}, ""
	s.closeIssueDetail()
	u.create, u.launch, u.pick = nil, nil, ""
	u.project = &issuesProjectsUI{}
	if src.Provider != issues.ProviderGitHub {
		u.inProjects = false
	}
	if ok {
		s.refreshIssues()
	}
}

// loadIssuesList reads the page of the list the filters and s.issues.page say,
// the first one with fromStart.
func (s *Shell) loadIssuesList(fromStart bool) {
	u := &s.issues
	if s.App == nil || u.active == "" {
		return
	}
	if fromStart {
		u.page, u.totalPages, u.hasMore, u.cursors = 1, 0, false, nil
	}
	u.page = max(u.page, 1)
	u.loading, u.err = true, ""
	source, page := u.active, u.page
	f := issues.ListFilter{Target: u.filter.target, State: u.filter.state, Assignee: u.filter.assignee,
		Label: u.filter.label, Query: u.filter.query, Page: page}
	if i := page - 2; i >= 0 && i < len(u.cursors) {
		f.Cursor = u.cursors[i]
	}
	s.runIssueJob(&u.listJob, issueReadLimit, func(ctx context.Context) func() {
		res, err := s.App.ListIssues(ctx, source, f)
		return func() {
			u.loading = false
			if err != nil {
				u.err = tx(err.Error())
				return
			}
			u.items, u.totalPages, u.hasMore = res.Items, res.TotalPages, res.HasMore
			u.cursors = u.cursors[:min(len(u.cursors), page-1)]
			if res.NextCursor != "" && len(u.cursors) == page-1 {
				u.cursors = append(u.cursors, res.NextCursor)
			}
		}
	})
}

// turnIssuePage goes by one page.
func (s *Shell) turnIssuePage(by int) {
	s.issues.page = max(1, s.issues.page+by)
	s.issues.items = nil
	s.loadIssuesList(false)
}

// setIssueTarget changes whose issues the list shows: a repository, a project
// or a team. Who and which labels belong to it, so those filters go.
func (s *Shell) setIssueTarget(target string) {
	u := &s.issues
	target = strings.TrimSpace(target)
	u.targetDraft = target
	if target != u.filter.target {
		u.filter.target, u.filter.label = target, ""
		if u.filter.assignee != "@me" {
			u.filter.assignee, u.filter.who = "", ""
		}
		u.meta, u.metaErr = issues.Metadata{}, ""
	}
	s.loadIssuesList(true)
	s.loadIssueMetadata()
}

// issueMeta reads what target's issues can be given, into show.
func (s *Shell) issueMeta(j *issueJob, source, target string, show func(issues.Metadata, string)) {
	s.runIssueJob(j, issueReadLimit, func(ctx context.Context) func() {
		meta, err := s.App.IssueMetadata(ctx, source, target)
		note := meta.Note
		if err != nil {
			note = tx(err.Error())
		}
		return func() { show(meta, note) }
	})
}

func (s *Shell) loadIssueMetadata() {
	u := &s.issues
	if s.App == nil || u.active == "" {
		return
	}
	s.issueMeta(&u.metaJob, u.active, u.filter.target, func(m issues.Metadata, note string) { u.meta, u.metaErr = m, note })
}

func issueKeyOf(iss issues.Issue) string {
	switch {
	case iss.Key != "":
		return iss.Key
	case iss.Number > 0:
		return fmt.Sprintf("#%d", iss.Number)
	}
	return iss.ID
}

// refOf is iss in the active source.
func (s *Shell) refOf(iss issues.Issue) issueRef {
	target := iss.Repo
	if target == "" {
		target = s.issues.filter.target
	}
	return issueRef{s.issues.active, target, issueKeyOf(iss)}
}

func (s *Shell) closeIssueDetail() {
	u := &s.issues
	u.detailJob.stop()
	u.detailMetaJob.stop()
	u.sel, u.detail, u.detailLoading = issueRef{}, nil, false
	u.detailErr, u.changeErr, u.detailMetaErr = "", "", ""
	u.detailMeta = issues.Metadata{}
}

// openIssueDetail shows iss beside the list: what the list knows of it at once,
// the rest and its comments as they come.
func (s *Shell) openIssueDetail(iss issues.Issue) {
	u := &s.issues
	if s.App == nil || u.active == "" {
		return
	}
	s.closeIssueDetail()
	ref := s.refOf(iss)
	u.sel, u.detail = ref, &iss
	s.reloadIssueDetail()
	s.issueMeta(&u.detailMetaJob, ref.source, ref.target, func(m issues.Metadata, note string) { u.detailMeta, u.detailMetaErr = m, note })
}

func (s *Shell) reloadIssueDetail() {
	u := &s.issues
	ref := u.sel
	u.detailLoading, u.detailErr = true, ""
	s.runIssueJob(&u.detailJob, issueReadLimit, func(ctx context.Context) func() {
		full, err := s.App.GetIssue(ctx, ref.source, ref.target, ref.key)
		return func() {
			u.detailLoading = false
			if err != nil {
				u.detailErr = tx(err.Error())
				return
			}
			u.detail = full
			s.syncIssueInList(ref, *full)
		}
	})
}

// syncIssueInList shows what is now known of an issue in its row.
func (s *Shell) syncIssueInList(ref issueRef, iss issues.Issue) {
	for i, it := range s.issues.items {
		if s.refOf(it) == ref {
			s.issues.items[i] = iss
		}
	}
}

// changeIssue changes the issue open beside the list and shows it as it then
// is. The change goes on when another issue is opened meanwhile; only its
// answer is not shown there.
func (s *Shell) changeIssue(in issues.UpdateInput) {
	s.writeIssue(func(ctx context.Context, ref issueRef) error {
		_, err := s.App.UpdateIssue(ctx, ref.source, ref.target, ref.key, in)
		return err
	}, nil)
}

// postIssueComment posts what is typed under the issue open beside the list.
// The words stay in the box until the service has them.
func (s *Shell) postIssueComment() {
	box := s.issueComment(s.issues.sel)
	body := strings.TrimSpace(*box)
	if body == "" {
		return
	}
	s.writeIssue(func(ctx context.Context, ref issueRef) error {
		_, err := s.App.AddIssueComment(ctx, ref.source, ref.target, ref.key, body)
		return err
	}, func() {
		if strings.TrimSpace(*box) == body {
			setDraft(box, "")
		}
	})
}

// issueComment is the comment being written for ref.
func (s *Shell) issueComment(ref issueRef) *string {
	if s.issues.comments == nil {
		s.issues.comments = map[issueRef]*string{}
	}
	if s.issues.comments[ref] == nil {
		s.issues.comments[ref] = new(string)
	}
	return s.issues.comments[ref]
}

func (s *Shell) writeIssue(write func(ctx context.Context, ref issueRef) error, done func()) {
	u := &s.issues
	ref := u.sel
	if s.App == nil || u.detail == nil || u.busy[ref] {
		return
	}
	if u.busy == nil {
		u.busy = map[issueRef]bool{}
	}
	u.busy[ref] = true
	u.changeErr = ""
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), issueWriteLimit)
		defer cancel()
		err := write(ctx, ref)
		s.post(func() {
			delete(u.busy, ref)
			if err == nil && done != nil {
				done()
			}
			if u.sel != ref {
				if err != nil {
					s.notice = fmt.Sprintf(tx("%s 没有改成：%s"), ref.key, err.Error())
				}
				return
			}
			if err != nil {
				u.changeErr = tx(err.Error())
			}
			s.reloadIssueDetail()
		})
	}()
}

// newIssueForm opens the form for an issue of the active source.
func (s *Shell) newIssueForm() {
	s.issues.create = &issueCreateForm{source: s.issues.active, target: s.issues.filter.target, metaTarget: s.issues.filter.target}
	s.loadCreateMeta()
}

// loadCreateMeta reads what an issue of the form's target can be given, again
// when the target changes: people, labels and types are its own.
func (s *Shell) loadCreateMeta() {
	f := s.issues.create
	if f == nil || s.App == nil {
		return
	}
	f.target, f.err = strings.TrimSpace(f.target), ""
	if f.target != f.metaTarget {
		f.metaTarget, f.meta = f.target, issues.Metadata{}
		f.assignees, f.labels, f.issueType = nil, nil, ""
	}
	s.issueMeta(&s.issues.createMetaJob, f.source, f.target, func(m issues.Metadata, note string) {
		f.meta = m
		if note != "" {
			f.err = note
		}
	})
}

func (s *Shell) submitCreateIssue() {
	u := &s.issues
	f := u.create
	if f == nil || f.busy || s.App == nil {
		return
	}
	if strings.TrimSpace(f.title) == "" {
		f.err = tx("请填写标题")
		return
	}
	if strings.TrimSpace(f.target) != f.metaTarget {
		picked := len(f.assignees)+len(f.labels) > 0 || f.issueType != ""
		s.loadCreateMeta()
		if picked {
			f.err = tx("换了位置，之前选的负责人、标签和类型已清空，请重新选择后再创建")
			return
		}
	}
	f.busy, f.err = true, ""
	in := issues.CreateInput{Target: strings.TrimSpace(f.target), Title: strings.TrimSpace(f.title), Body: f.body, IssueType: f.issueType, Labels: f.labels}
	for _, a := range f.assignees {
		in.Assignees = append(in.Assignees, a.Handle())
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), issueWriteLimit)
		defer cancel()
		created, err := s.App.CreateIssue(ctx, f.source, in)
		s.post(func() {
			f.busy = false
			if created == nil {
				f.err = tx(err.Error())
				if u.create != f {
					s.notice = fmt.Sprintf(tx("「%s」没有建成：%s"), in.Title, f.err)
				}
				return
			}
			if u.create != f || u.active != f.source {
				return
			}
			u.create = nil
			s.loadIssuesList(true)
			s.openIssueDetail(*created)
			if err != nil {
				u.changeErr = tx("已经建好，但") + err.Error()
			}
		})
	}()
}

func (s *Shell) openNewSourceForm(p issues.Provider, auth issues.AuthMode) {
	f := &issueSourceForm{authMode: auth}
	s.setFormProvider(f, p)
	s.issues.manage, s.issues.form = true, f
}

// setFormProvider starts the form over for platform p, with the repository of
// a workspace on it filled in when there is one.
func (s *Shell) setFormProvider(f *issueSourceForm, p issues.Provider) {
	info, _ := issues.ProviderMeta(p)
	f.provider, f.err, f.target, f.token, f.jiraServer = p, "", "", "", false
	f.baseURL = info.DefaultBaseURL
	if p == issues.ProviderJira {
		f.baseURL = ""
	}
	if !info.SupportsCLI || f.authMode == "" {
		f.authMode = issues.AuthToken
	}
	for _, d := range s.issues.detected {
		if d.Provider == p {
			f.target, f.baseURL = d.Target, d.BaseURL
			break
		}
	}
}

func (s *Shell) openEditSourceForm(src issues.SourceConfig) {
	u := &s.issues
	f := &issueSourceForm{id: src.ID, provider: src.Provider, label: src.Label, baseURL: src.BaseURL, authMode: src.EffectiveAuthMode(),
		email: src.Email, jiraServer: src.JiraServer, target: src.Target}
	u.manage, u.form = true, f
	if s.App == nil {
		return
	}
	go func() {
		has := s.App.IssueSourceHasToken(src.ID) // the keychain may take its time
		s.post(func() { f.hasToken = has })
	}()
}

func (s *Shell) saveSourceForm() {
	u := &s.issues
	f := u.form
	if f == nil || f.busy || s.App == nil {
		return
	}
	f.busy, f.err = true, ""
	cfg := issues.SourceConfig{ID: f.id, Provider: f.provider, Label: f.label, BaseURL: f.baseURL, AuthMode: f.authMode, Target: f.target}
	if f.provider == issues.ProviderJira {
		if cfg.JiraServer = f.jiraServer; !f.jiraServer {
			cfg.Email = f.email
		}
	}
	token := f.token
	go func() {
		saved, err := s.App.SaveIssueSource(cfg, token)
		var all []issues.SourceConfig
		if err == nil {
			all, err = s.App.IssueSources()
		}
		s.post(func() {
			f.busy = false
			if saved.ID != "" {
				f.id = saved.ID // saving again changes it rather than adding another
			}
			if err != nil {
				f.err = tx(err.Error())
				return
			}
			u.sources = all
			if u.form == f {
				u.form, u.manage = nil, false
				s.selectIssueSource(saved.ID)
			}
		})
	}()
}

func (s *Shell) deleteIssueSource(id string) {
	if s.App == nil {
		return
	}
	go func() {
		err := s.App.DeleteIssueSource(id)
		s.post(func() {
			if err != nil {
				s.notice = tx("来源没有删掉：") + err.Error()
				return
			}
			if s.issues.form != nil && s.issues.form.id == id {
				s.issues.form = nil
			}
			s.loadIssueSources(false)
		})
	}()
}

// startIssueTask begins a task from an issue, or from a project's item: in the
// one workspace that is a checkout of its repository, or in the one the user
// then picks when there is none or more than one.
func (s *Shell) startIssueTask(iss issues.Issue, item *issues.ProjectItem, projectTitle, ws string) {
	src, ok := s.activeIssueSource()
	if !ok {
		return
	}
	l := &issueLaunch{source: src, issue: iss, item: item, projectTitle: projectTitle, ws: ws}
	s.issues.launchJob.stop()
	s.issues.launch = l
	if l.ws == "" {
		l.ws = s.issueWorkspace(src, iss.Repo)
	}
	if l.ws != "" {
		s.runIssueTask(l)
	}
}

// issueWorkspace is the workspace whose issues repo's are (项目设置), else the
// one that is a checkout of repo; "" unless it is the only one.
func (s *Shell) issueWorkspace(src issues.SourceConfig, repo string) string {
	target := repo
	if target == "" {
		target = s.issues.filter.target
	}
	var exact, whole []string
	for id, o := range s.ownSettings().Projects {
		switch {
		case o.IssueSource != src.ID || s.find(id) == nil:
		case o.IssueTarget == "":
			whole = append(whole, id)
		case strings.EqualFold(o.IssueTarget, target):
			exact = append(exact, id)
		}
	}
	if len(exact) == 0 {
		exact = whole
	}
	if len(exact) > 0 {
		if len(exact) == 1 {
			return exact[0]
		}
		return ""
	}
	ids := slices.DeleteFunc(issues.MatchWorkspaces(s.issues.detected, src, repo), func(id string) bool { return s.find(id) == nil })
	if len(ids) == 1 {
		return ids[0]
	}
	return ""
}

// runIssueTask reads the whole issue and puts it into a new task of l's
// workspace, for the user to look over and send. What others wrote on a tracker
// never starts an agent by itself.
func (s *Shell) runIssueTask(l *issueLaunch) {
	if s.App == nil || l.busy {
		return
	}
	l.busy, l.err = true, ""
	ref := issueRef{l.source.ID, l.issue.Repo, issueKeyOf(l.issue)}
	if ref.target == "" {
		ref.target = s.issues.filter.target
	}
	draft := l.item != nil && l.issue.Number == 0
	s.runIssueJob(&s.issues.launchJob, issueReadLimit, func(ctx context.Context) func() {
		var full *issues.Issue
		var err error
		if !draft {
			full, err = s.App.GetIssue(ctx, ref.source, ref.target, ref.key)
		}
		return func() {
			l.busy = false
			if err != nil {
				l.err = tx(err.Error())
				return
			}
			prompt := ""
			if l.item != nil {
				prompt = issues.FormatProjectItemPrompt(l.projectTitle, *l.item, full)
			} else {
				prompt = issues.FormatTaskPrompt(*full)
			}
			v := s.view(l.ws)
			if v == nil {
				l.ws, l.err = "", tx("这个工作区已经不在了，请另选一个")
				return
			}
			s.issues.launch = nil
			if typed := strings.TrimSpace(v.draft); typed != "" && !strings.Contains(typed, prompt) {
				prompt = typed + "\n\n" + prompt
			}
			s.newTask(l.ws)
			setDraft(&v.draft, prompt)
		}
	})
}
