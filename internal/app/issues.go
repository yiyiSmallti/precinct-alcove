package app

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"path/filepath"
	"sync"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/issues"
	"github.com/yiyiSmallti/precinct-alcove/internal/termsess"
)

// FindGLab looks glab up; tests may point it at a stand-in.
var FindGLab = func(ctx context.Context) string { return termsess.Find(ctx, "glab") }

var userGLabCache struct {
	sync.Mutex
	path string
	at   time.Time
}

func userGLab(ctx context.Context) string {
	userGLabCache.Lock()
	defer userGLabCache.Unlock()
	if userGLabCache.at.IsZero() || time.Since(userGLabCache.at) > 5*time.Minute {
		userGLabCache.path, userGLabCache.at = FindGLab(ctx), time.Now()
	}
	return userGLabCache.path
}

// issuesState holds the App's issue store and optional test hooks.
type issuesState struct {
	issueStoreOnce  sync.Once
	issueStoreVal   *issues.Store
	issueHooksMu    sync.RWMutex
	issueHTTPClient *http.Client
	issueCLIRunner  issues.CLIRunner
}

func (a *App) issueStore() *issues.Store {
	a.issueStoreOnce.Do(func() {
		a.issueStoreVal = &issues.Store{
			Path:    filepath.Join(a.Layout.Root, "issues.json"),
			Secrets: a.Creds.Secrets,
		}
	})
	return a.issueStoreVal
}

// SetIssueTestHooks injects fake HTTP/CLI transports for automated tests.
func (a *App) SetIssueTestHooks(hc *http.Client, runner issues.CLIRunner) {
	a.issueHooksMu.Lock()
	a.issueHTTPClient = hc
	a.issueCLIRunner = runner
	a.issueHooksMu.Unlock()
}

func (a *App) issueClientOpts() issues.ClientOptions {
	a.issueHooksMu.RLock()
	defer a.issueHooksMu.RUnlock()
	return issues.ClientOptions{
		HTTPClient: a.issueHTTPClient,
		CLIRunner:  a.issueCLIRunner,
	}
}

// IssueSources returns all saved issue tracker sources.
func (a *App) IssueSources() ([]issues.SourceConfig, error) {
	return a.issueStore().List()
}

// IssueSourceHasToken reports whether a secret token is stored for source id.
func (a *App) IssueSourceHasToken(id string) bool {
	return a.issueStore().HasToken(id)
}

// SaveIssueSource creates or updates an issue source; token goes exclusively to SecretStore.
func (a *App) SaveIssueSource(cfg issues.SourceConfig, token string) (issues.SourceConfig, error) {
	return a.issueStore().Save(cfg, token)
}

// DeleteIssueSource deletes an issue source and its stored token.
func (a *App) DeleteIssueSource(id string) error {
	return a.issueStore().Delete(id)
}

// DetectWorkspaceIssueTargets scans local workspaces for git remotes matching GitHub/GitLab/Gitea.
func (a *App) DetectWorkspaceIssueTargets(ctx context.Context) []issues.DetectedRepo {
	wsList, err := a.Workspaces.All()
	if err != nil {
		return nil
	}
	var out []issues.DetectedRepo
	for _, w := range wsList {
		if w.Dir == "" {
			continue
		}
		prov, host, base, target, ok := issues.DetectGitRemote(ctx, w.Dir)
		if !ok {
			continue
		}
		out = append(out, issues.DetectedRepo{
			WorkspaceID:   w.ID,
			WorkspaceName: w.Name,
			Dir:           w.Dir,
			Provider:      prov,
			Host:          host,
			BaseURL:       base,
			Target:        target,
		})
	}
	return out
}

// ProbeIssueCLI checks whether gh or glab is installed and authenticated.
func (a *App) ProbeIssueCLI(ctx context.Context, provider issues.Provider, host string) issues.CLIStatus {
	var bin string
	switch provider {
	case issues.ProviderGitHub:
		bin = userGH(ctx)
	case issues.ProviderGitLab:
		bin = userGLab(ctx)
	}
	opts := a.issueClientOpts()
	return issues.ProbeCLI(ctx, provider, bin, host, opts.CLIRunner)
}

func (a *App) issueClient(ctx context.Context, sourceID string) (issues.Client, issues.SourceConfig, error) {
	src, ok, err := a.issueStore().Find(sourceID)
	if err != nil {
		return nil, issues.SourceConfig{}, err
	}
	if !ok {
		return nil, issues.SourceConfig{}, fmt.Errorf("未找到 Issue 来源：%s", sourceID)
	}
	creds, err := a.issueCredentials(ctx, src)
	if err != nil {
		return nil, issues.SourceConfig{}, err
	}
	client, err := issues.NewClient(src, creds, a.issueClientOpts())
	if err != nil {
		return nil, issues.SourceConfig{}, err
	}
	return client, src, nil
}

// issueCredentials are what src signs in with.
func (a *App) issueCredentials(ctx context.Context, src issues.SourceConfig) (issues.Credentials, error) {
	var err error
	creds := issues.Credentials{Email: src.Email, UseCLI: src.EffectiveAuthMode() == issues.AuthCLI}
	if !creds.UseCLI {
		if creds.Token, err = a.issueStore().Token(src.ID); err != nil {
			return creds, fmt.Errorf("读取令牌失败：%w", err)
		}
	}
	if creds.UseCLI {
		switch src.Provider {
		case issues.ProviderGitHub:
			creds.CLIPath = userGH(ctx)
		case issues.ProviderGitLab:
			creds.CLIPath = userGLab(ctx)
		}
	}
	if src.Provider == issues.ProviderGitea && creds.Token == "" {
		// git's credential for that host, as a checkout from it has it.
		for _, d := range a.DetectWorkspaceIssueTargets(ctx) {
			if d.SameHost(src) {
				creds.WorkDir = d.Dir
				break
			}
		}
	}
	return creds, nil
}

// ListIssues lists or searches issues from sourceID.
func (a *App) ListIssues(ctx context.Context, sourceID string, filter issues.ListFilter) (issues.ListResult, error) {
	c, _, err := a.issueClient(ctx, sourceID)
	if err != nil {
		return issues.ListResult{}, err
	}
	return c.ListIssues(ctx, filter)
}

// GetIssue fetches full details and comments for an issue.
func (a *App) GetIssue(ctx context.Context, sourceID, target, key string) (*issues.Issue, error) {
	c, _, err := a.issueClient(ctx, sourceID)
	if err != nil {
		return nil, err
	}
	return c.GetIssue(ctx, target, key)
}

// CreateIssue creates a new issue in sourceID. An issue comes back together
// with an error when it was created but not with everything asked for; creating
// it again would then make a second one.
func (a *App) CreateIssue(ctx context.Context, sourceID string, in issues.CreateInput) (*issues.Issue, error) {
	c, _, err := a.issueClient(ctx, sourceID)
	if err != nil {
		return nil, err
	}
	created, err := c.CreateIssue(ctx, in)
	if err != nil {
		return nil, err
	}
	if lost := issues.Missing(*created, in.Assignees, in.Labels); lost != "" {
		return created, errors.New(lost)
	}
	return created, nil
}

// UpdateIssue edits state, assignees, labels, title, or body on an issue. As
// with CreateIssue, the issue comes back with an error when a part of the
// change did not take.
func (a *App) UpdateIssue(ctx context.Context, sourceID, target, key string, in issues.UpdateInput) (*issues.Issue, error) {
	c, _, err := a.issueClient(ctx, sourceID)
	if err != nil {
		return nil, err
	}
	updated, err := c.UpdateIssue(ctx, target, key, in)
	if err != nil {
		return nil, err
	}
	people, labels := in.AddAssignees, in.AddLabels
	if in.Assignees != nil {
		people = *in.Assignees
	}
	if in.Labels != nil {
		labels = *in.Labels
	}
	if lost := issues.Missing(*updated, people, labels); lost != "" {
		return updated, errors.New(lost)
	}
	return updated, nil
}

// AddIssueComment adds a comment to an issue.
func (a *App) AddIssueComment(ctx context.Context, sourceID, target, key, body string) (*issues.Comment, error) {
	c, _, err := a.issueClient(ctx, sourceID)
	if err != nil {
		return nil, err
	}
	return c.AddComment(ctx, target, key, body)
}

// IssueMetadata loads available states, labels, assignees, and scopes for sourceID.
func (a *App) IssueMetadata(ctx context.Context, sourceID, target string) (issues.Metadata, error) {
	c, _, err := a.issueClient(ctx, sourceID)
	if err != nil {
		return issues.Metadata{}, err
	}
	return c.ListMetadata(ctx, target)
}

func (a *App) gitHubProjects(ctx context.Context, sourceID string) (issues.GitHubProjectsClient, error) {
	c, _, err := a.issueClient(ctx, sourceID)
	if err != nil {
		return nil, err
	}
	pc, ok := c.(issues.GitHubProjectsClient)
	if !ok {
		return nil, errors.New("当前来源不支持 GitHub Projects")
	}
	return pc, nil
}

// ListGitHubProjects discovers GitHub Projects v2 for a GitHub source. What was
// found comes back even with an error, which says which part could not be read.
func (a *App) ListGitHubProjects(ctx context.Context, sourceID, owner, repo string) ([]issues.ProjectSummary, error) {
	pc, err := a.gitHubProjects(ctx, sourceID)
	if err != nil {
		return nil, err
	}
	return pc.ListProjects(ctx, owner, repo)
}

// ResolveGitHubProject finds the project ref names: its address or owner/number.
func (a *App) ResolveGitHubProject(ctx context.Context, sourceID, ref string) (issues.ProjectSummary, int, error) {
	pc, err := a.gitHubProjects(ctx, sourceID)
	if err != nil {
		return issues.ProjectSummary{}, 0, err
	}
	return pc.ResolveProject(ctx, ref)
}

// GetGitHubProjectTable loads a GitHub Project v2's views, fields, and items.
func (a *App) GetGitHubProjectTable(ctx context.Context, sourceID, projectID string, viewNumber int) (*issues.ProjectTable, error) {
	pc, err := a.gitHubProjects(ctx, sourceID)
	if err != nil {
		return nil, err
	}
	return pc.GetProjectTable(ctx, projectID, viewNumber)
}

// UpdateGitHubProjectField updates or clears a field value on a GitHub Project v2 item.
func (a *App) UpdateGitHubProjectField(ctx context.Context, sourceID, projectID, itemID, fieldID string, value *issues.ProjectFieldMutation) error {
	pc, err := a.gitHubProjects(ctx, sourceID)
	if err != nil {
		return err
	}
	return pc.UpdateProjectItemField(ctx, projectID, itemID, fieldID, value)
}
