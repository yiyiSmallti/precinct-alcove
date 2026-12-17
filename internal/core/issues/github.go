package issues

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

// GitHubClient talks to GitHub REST v3 and GraphQL v4 (including GHE).
type GitHubClient struct {
	src    SourceConfig
	creds  Credentials
	hc     *http.Client
	runner CLIRunner
}

func (g *GitHubClient) apiBase() string {
	b := g.src.EffectiveBaseURL()
	if b == "" {
		return "https://api.github.com"
	}
	u, err := url.Parse(b)
	if err == nil && (strings.EqualFold(u.Hostname(), "github.com") || strings.EqualFold(u.Hostname(), "www.github.com")) {
		return "https://api.github.com"
	}
	return strings.TrimRight(b, "/")
}

func (g *GitHubClient) graphqlURL() string {
	base := g.apiBase()
	if strings.HasSuffix(base, "/graphql") {
		return base
	}
	if strings.HasSuffix(base, "/api/v3") {
		return strings.TrimSuffix(base, "/v3") + "/graphql"
	}
	return base + "/graphql"
}

func (g *GitHubClient) headers(ctx context.Context) (map[string]string, error) {
	tok, err := ResolveGHToken(ctx, g.creds, g.apiBase(), g.runner)
	if err != nil {
		return nil, err
	}
	return map[string]string{
		"Authorization":        "Bearer " + tok,
		"Accept":               "application/vnd.github+json",
		"X-GitHub-Api-Version": "2022-11-28",
	}, nil
}

func (g *GitHubClient) resolveTarget(override string) string {
	if t := strings.TrimSpace(override); t != "" {
		return t
	}
	return strings.TrimSpace(g.src.Target)
}

type ghUser struct {
	ID        int64  `json:"id"`
	Login     string `json:"login"`
	Name      string `json:"name"`
	AvatarURL string `json:"avatar_url"`
}

func (u ghUser) toUser() User {
	id := ""
	if u.ID != 0 {
		id = strconv.FormatInt(u.ID, 10)
	}
	return User{ID: id, Login: u.Login, Name: u.Name, Avatar: u.AvatarURL}
}

type ghLabel struct {
	ID    int64  `json:"id"`
	Name  string `json:"name"`
	Color string `json:"color"`
}

type ghIssue struct {
	ID            int64     `json:"id"`
	NodeID        string    `json:"node_id"`
	Number        int       `json:"number"`
	Title         string    `json:"title"`
	Body          string    `json:"body"`
	State         string    `json:"state"`
	HTMLURL       string    `json:"html_url"`
	RepositoryURL string    `json:"repository_url"`
	Comments      int       `json:"comments"`
	CreatedAt     string    `json:"created_at"`
	UpdatedAt     string    `json:"updated_at"`
	User          ghUser    `json:"user"`
	Assignees     []ghUser  `json:"assignees"`
	Labels        []ghLabel `json:"labels"`
	PullRequest   any       `json:"pull_request"`
}

type ghComment struct {
	ID        int64  `json:"id"`
	Body      string `json:"body"`
	HTMLURL   string `json:"html_url"`
	CreatedAt string `json:"created_at"`
	UpdatedAt string `json:"updated_at"`
	User      ghUser `json:"user"`
}

func (g *GitHubClient) mapIssue(raw ghIssue, fallbackRepo string) Issue {
	repo := fallbackRepo
	if repo == "" && raw.RepositoryURL != "" {
		if idx := strings.Index(raw.RepositoryURL, "/repos/"); idx >= 0 {
			repo = strings.Trim(raw.RepositoryURL[idx+len("/repos/"):], "/")
		}
	}
	assignees := make([]User, 0, len(raw.Assignees))
	for _, a := range raw.Assignees {
		assignees = append(assignees, a.toUser())
	}
	labels := make([]Label, 0, len(raw.Labels))
	for _, l := range raw.Labels {
		id := ""
		if l.ID != 0 {
			id = strconv.FormatInt(l.ID, 10)
		}
		labels = append(labels, Label{ID: id, Name: l.Name, Color: l.Color})
	}
	cat := "open"
	if strings.EqualFold(raw.State, "closed") {
		cat = "closed"
	}
	id := raw.NodeID
	if id == "" && raw.ID != 0 {
		id = strconv.FormatInt(raw.ID, 10)
	}
	return Issue{
		ID:            id,
		Key:           fmt.Sprintf("#%d", raw.Number),
		Number:        raw.Number,
		Provider:      ProviderGitHub,
		SourceID:      g.src.ID,
		Repo:          repo,
		Title:         raw.Title,
		Body:          raw.Body,
		State:         strings.ToLower(raw.State),
		StateCategory: cat,
		URL:           raw.HTMLURL,
		Author:        raw.User.toUser(),
		Assignees:     assignees,
		Labels:        labels,
		CommentsCount: raw.Comments,
		CreatedAt:     parseTime(raw.CreatedAt),
		UpdatedAt:     parseTime(raw.UpdatedAt),
		Transitions:   githubStateOptions(),
	}
}

func githubStateOptions() []StateOption {
	return []StateOption{
		{ID: "open", Name: "进行中", Category: "open"},
		{ID: "closed", Name: "已关闭", Category: "closed"},
	}
}

// ListIssues lists or searches GitHub issues.
func (g *GitHubClient) ListIssues(ctx context.Context, filter ListFilter) (ListResult, error) {
	f := filter.Normalized()
	hdrs, err := g.headers(ctx)
	if err != nil {
		return ListResult{}, err
	}
	target := g.resolveTarget(f.Target)
	owner, repo, hasRepo := splitOwnerRepo(target)

	// Use GitHub Search API when a query is provided, when filtering by @me, or when no single repo is pinned.
	if f.Query != "" || !hasRepo || f.Assignee == "@me" {
		return g.searchIssues(ctx, hdrs, owner, repo, hasRepo, f)
	}

	q := url.Values{}
	q.Set("state", f.State)
	q.Set("sort", "updated")
	q.Set("direction", "desc")
	q.Set("per_page", strconv.Itoa(f.PerPage))
	q.Set("page", strconv.Itoa(f.Page))
	if f.Label != "" {
		q.Set("labels", f.Label)
	}
	if f.Assignee != "" {
		q.Set("assignee", f.Assignee)
	}
	endpoint := fmt.Sprintf("%s/repos/%s/%s/issues?%s", g.apiBase(), url.PathEscape(owner), url.PathEscape(repo), q.Encode())
	var raw []ghIssue
	respHdr, err := doJSON(ctx, g.hc, ProviderGitHub, http.MethodGet, endpoint, hdrs, nil, &raw)
	if err != nil {
		return ListResult{}, err
	}
	items := make([]Issue, 0, len(raw))
	for _, it := range raw {
		if it.PullRequest != nil {
			continue // GitHub REST /issues includes PRs; exclude them.
		}
		items = append(items, g.mapIssue(it, owner+"/"+repo))
	}
	totalPages, hasMore := parseGitHubLinkPagination(respHdr.Get("Link"), f.Page, len(raw) >= f.PerPage)
	return ListResult{Items: items, Page: f.Page, TotalPages: totalPages, HasMore: hasMore}, nil
}

func (g *GitHubClient) searchIssues(ctx context.Context, hdrs map[string]string, owner, repo string, hasRepo bool, f ListFilter) (ListResult, error) {
	parts := []string{"is:issue"}
	if hasRepo {
		parts = append(parts, fmt.Sprintf("repo:%s/%s", owner, repo))
	}
	switch f.State {
	case "open", "closed":
		parts = append(parts, "is:"+f.State)
	}
	if f.Assignee == "@me" {
		parts = append(parts, "assignee:@me")
	} else if f.Assignee != "" {
		parts = append(parts, "assignee:"+f.Assignee)
	}
	if f.Label != "" {
		parts = append(parts, fmt.Sprintf("label:%q", f.Label))
	}
	if f.Query != "" {
		parts = append(parts, f.Query)
	} else if !hasRepo && f.Assignee == "" {
		parts = append(parts, "involves:@me")
	}
	q := url.Values{}
	q.Set("q", strings.Join(parts, " "))
	q.Set("sort", "updated")
	q.Set("order", "desc")
	q.Set("per_page", strconv.Itoa(f.PerPage))
	q.Set("page", strconv.Itoa(f.Page))
	endpoint := fmt.Sprintf("%s/search/issues?%s", g.apiBase(), q.Encode())
	var resp struct {
		TotalCount int       `json:"total_count"`
		Items      []ghIssue `json:"items"`
	}
	respHdr, err := doJSON(ctx, g.hc, ProviderGitHub, http.MethodGet, endpoint, hdrs, nil, &resp)
	if err != nil {
		return ListResult{}, err
	}
	fallback := ""
	if hasRepo {
		fallback = owner + "/" + repo
	}
	items := make([]Issue, 0, len(resp.Items))
	for _, it := range resp.Items {
		if it.PullRequest != nil {
			continue
		}
		items = append(items, g.mapIssue(it, fallback))
	}
	totalPages := 1
	if resp.TotalCount > 0 {
		totalPages = (resp.TotalCount + f.PerPage - 1) / f.PerPage
	}
	lp, hasMore := parseGitHubLinkPagination(respHdr.Get("Link"), f.Page, f.Page < totalPages)
	if lp > totalPages {
		totalPages = lp
	}
	return ListResult{Items: items, Page: f.Page, TotalPages: totalPages, HasMore: hasMore}, nil
}

func parseGitHubLinkPagination(link string, curPage int, fallbackHasMore bool) (totalPages int, hasMore bool) {
	totalPages = curPage
	hasMore = fallbackHasMore
	if strings.TrimSpace(link) == "" {
		if hasMore {
			totalPages = curPage + 1
		}
		return totalPages, hasMore
	}
	hasMore = false
	for _, seg := range strings.Split(link, ",") {
		seg = strings.TrimSpace(seg)
		if strings.Contains(seg, `rel="next"`) {
			hasMore = true
			if totalPages < curPage+1 {
				totalPages = curPage + 1
			}
		}
		if strings.Contains(seg, `rel="last"`) {
			if start := strings.IndexByte(seg, '<'); start >= 0 {
				if end := strings.IndexByte(seg[start+1:], '>'); end > 0 {
					if u, err := url.Parse(seg[start+1 : start+1+end]); err == nil {
						if p, err := strconv.Atoi(u.Query().Get("page")); err == nil && p > totalPages {
							totalPages = p
						}
					}
				}
			}
		}
	}
	return totalPages, hasMore
}

// GetIssue fetches issue details and its comments.
func (g *GitHubClient) GetIssue(ctx context.Context, target, key string) (*Issue, error) {
	owner, repo, ok := splitOwnerRepo(g.resolveTarget(target))
	if !ok {
		return nil, errors.New("请指定 GitHub 仓库（owner/repo）")
	}
	num, err := parseIssueNumber(key)
	if err != nil {
		return nil, err
	}
	hdrs, err := g.headers(ctx)
	if err != nil {
		return nil, err
	}
	base := fmt.Sprintf("%s/repos/%s/%s/issues/%d", g.apiBase(), url.PathEscape(owner), url.PathEscape(repo), num)
	var raw ghIssue
	if _, err := doJSON(ctx, g.hc, ProviderGitHub, http.MethodGet, base, hdrs, nil, &raw); err != nil {
		return nil, err
	}
	iss := g.mapIssue(raw, owner+"/"+repo)

	var rawComments []ghComment
	if _, err := doJSON(ctx, g.hc, ProviderGitHub, http.MethodGet, base+"/comments?per_page=100", hdrs, nil, &rawComments); err == nil {
		iss.Comments = make([]Comment, 0, len(rawComments))
		for _, c := range rawComments {
			iss.Comments = append(iss.Comments, Comment{
				ID:        strconv.FormatInt(c.ID, 10),
				Author:    c.User.toUser(),
				Body:      c.Body,
				URL:       c.HTMLURL,
				CreatedAt: parseTime(c.CreatedAt),
				UpdatedAt: parseTime(c.UpdatedAt),
			})
		}
		iss.CommentsCount = len(iss.Comments)
	}
	return &iss, nil
}

// CreateIssue creates a new GitHub issue.
func (g *GitHubClient) CreateIssue(ctx context.Context, in CreateInput) (*Issue, error) {
	owner, repo, ok := splitOwnerRepo(g.resolveTarget(in.Target))
	if !ok {
		return nil, errors.New("创建 GitHub Issue 需要指定仓库（owner/repo）")
	}
	title := strings.TrimSpace(in.Title)
	if title == "" {
		return nil, errors.New("标题不能为空")
	}
	hdrs, err := g.headers(ctx)
	if err != nil {
		return nil, err
	}
	payload := map[string]any{"title": title}
	if strings.TrimSpace(in.Body) != "" {
		payload["body"] = in.Body
	}
	if len(in.Assignees) > 0 {
		payload["assignees"] = in.Assignees
	}
	if len(in.Labels) > 0 {
		payload["labels"] = in.Labels
	}
	endpoint := fmt.Sprintf("%s/repos/%s/%s/issues", g.apiBase(), url.PathEscape(owner), url.PathEscape(repo))
	var created ghIssue
	if _, err := doJSON(ctx, g.hc, ProviderGitHub, http.MethodPost, endpoint, hdrs, payload, &created); err != nil {
		return nil, err
	}
	iss := g.mapIssue(created, owner+"/"+repo)
	return &iss, nil
}

// UpdateIssue updates title, body, state, assignees, or labels on a GitHub issue.
func (g *GitHubClient) UpdateIssue(ctx context.Context, target, key string, in UpdateInput) (*Issue, error) {
	owner, repo, ok := splitOwnerRepo(g.resolveTarget(target))
	if !ok {
		return nil, errors.New("请指定 GitHub 仓库（owner/repo）")
	}
	num, err := parseIssueNumber(key)
	if err != nil {
		return nil, err
	}
	hdrs, err := g.headers(ctx)
	if err != nil {
		return nil, err
	}
	endpoint := fmt.Sprintf("%s/repos/%s/%s/issues/%d", g.apiBase(), url.PathEscape(owner), url.PathEscape(repo), num)

	needCurrent := (in.Assignees == nil && (len(in.AddAssignees) > 0 || len(in.RemoveAssignees) > 0)) ||
		(in.Labels == nil && (len(in.AddLabels) > 0 || len(in.RemoveLabels) > 0))
	var cur ghIssue
	if needCurrent {
		if _, err := doJSON(ctx, g.hc, ProviderGitHub, http.MethodGet, endpoint, hdrs, nil, &cur); err != nil {
			return nil, err
		}
	}

	payload := map[string]any{}
	if in.Title != nil {
		payload["title"] = *in.Title
	}
	if in.Body != nil {
		payload["body"] = *in.Body
	}
	if in.State != nil {
		st := strings.ToLower(strings.TrimSpace(*in.State))
		if st == "closed" {
			payload["state"] = "closed"
		} else {
			payload["state"] = "open"
		}
	}
	if in.Assignees != nil || len(in.AddAssignees) > 0 || len(in.RemoveAssignees) > 0 {
		existing := make([]string, 0, len(cur.Assignees))
		for _, a := range cur.Assignees {
			existing = append(existing, a.Login)
		}
		payload["assignees"] = applyStringListDelta(existing, in.Assignees, in.AddAssignees, in.RemoveAssignees)
	}
	if in.Labels != nil || len(in.AddLabels) > 0 || len(in.RemoveLabels) > 0 {
		existing := make([]string, 0, len(cur.Labels))
		for _, l := range cur.Labels {
			existing = append(existing, l.Name)
		}
		payload["labels"] = applyStringListDelta(existing, in.Labels, in.AddLabels, in.RemoveLabels)
	}
	var updated ghIssue
	if _, err := doJSON(ctx, g.hc, ProviderGitHub, http.MethodPatch, endpoint, hdrs, payload, &updated); err != nil {
		return nil, err
	}
	iss := g.mapIssue(updated, owner+"/"+repo)
	return &iss, nil
}

// AddComment posts a comment on a GitHub issue.
func (g *GitHubClient) AddComment(ctx context.Context, target, key, body string) (*Comment, error) {
	owner, repo, ok := splitOwnerRepo(g.resolveTarget(target))
	if !ok {
		return nil, errors.New("请指定 GitHub 仓库（owner/repo）")
	}
	num, err := parseIssueNumber(key)
	if err != nil {
		return nil, err
	}
	body = strings.TrimSpace(body)
	if body == "" {
		return nil, errors.New("评论内容不能为空")
	}
	hdrs, err := g.headers(ctx)
	if err != nil {
		return nil, err
	}
	endpoint := fmt.Sprintf("%s/repos/%s/%s/issues/%d/comments", g.apiBase(), url.PathEscape(owner), url.PathEscape(repo), num)
	var created ghComment
	if _, err := doJSON(ctx, g.hc, ProviderGitHub, http.MethodPost, endpoint, hdrs, map[string]string{"body": body}, &created); err != nil {
		return nil, err
	}
	return &Comment{
		ID:        strconv.FormatInt(created.ID, 10),
		Author:    created.User.toUser(),
		Body:      created.Body,
		URL:       created.HTMLURL,
		CreatedAt: parseTime(created.CreatedAt),
		UpdatedAt: parseTime(created.UpdatedAt),
	}, nil
}

// ListMetadata fetches repository labels, assignable users, and states.
func (g *GitHubClient) ListMetadata(ctx context.Context, target string) (Metadata, error) {
	meta := Metadata{States: githubStateOptions()}
	owner, repo, ok := splitOwnerRepo(g.resolveTarget(target))
	if !ok {
		return meta, nil
	}
	hdrs, err := g.headers(ctx)
	if err != nil {
		return meta, err
	}
	var rawLabels []ghLabel
	labelsURL := fmt.Sprintf("%s/repos/%s/%s/labels?per_page=100", g.apiBase(), url.PathEscape(owner), url.PathEscape(repo))
	if _, err := doJSON(ctx, g.hc, ProviderGitHub, http.MethodGet, labelsURL, hdrs, nil, &rawLabels); err == nil {
		for _, l := range rawLabels {
			meta.Labels = append(meta.Labels, Label{ID: strconv.FormatInt(l.ID, 10), Name: l.Name, Color: l.Color})
		}
	}
	var rawUsers []ghUser
	assigneesURL := fmt.Sprintf("%s/repos/%s/%s/assignees?per_page=100", g.apiBase(), url.PathEscape(owner), url.PathEscape(repo))
	if _, err := doJSON(ctx, g.hc, ProviderGitHub, http.MethodGet, assigneesURL, hdrs, nil, &rawUsers); err == nil {
		for _, u := range rawUsers {
			meta.Assignees = append(meta.Assignees, u.toUser())
		}
	}
	return meta, nil
}
