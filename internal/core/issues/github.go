package issues

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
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

func (g *GitHubClient) apiBase() string { return githubAPIBase(g.src.EffectiveBaseURL()) }

// githubAPIBase is the REST root of the GitHub at base, which people write as
// the site's address as often as the API's: github.com and ghe.com tenants
// answer at an api. host, a GitHub Enterprise Server under /api/v3.
func githubAPIBase(base string) string {
	base = strings.TrimRight(strings.TrimSpace(base), "/")
	u, err := url.Parse(base)
	if err != nil || u.Host == "" {
		return "https://api.github.com"
	}
	host := strings.ToLower(u.Host)
	switch {
	case host == "github.com" || host == "www.github.com" || host == "api.github.com":
		return "https://api.github.com"
	case strings.HasSuffix(host, ".ghe.com"):
		return "https://api." + strings.TrimPrefix(host, "api.")
	case strings.Trim(u.Path, "/") == "" || strings.Trim(u.Path, "/") == "api":
		return u.Scheme + "://" + host + "/api/v3"
	}
	return base
}

func (g *GitHubClient) graphqlURL() string {
	base := g.apiBase()
	if server, ok := strings.CutSuffix(base, "/v3"); ok {
		return server + "/graphql"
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

func (c ghComment) toComment() Comment {
	return Comment{
		ID:        strconv.FormatInt(c.ID, 10),
		Author:    c.User.toUser(),
		Body:      c.Body,
		URL:       c.HTMLURL,
		CreatedAt: parseTime(c.CreatedAt),
		UpdatedAt: parseTime(c.UpdatedAt),
	}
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

// issueNumberQuery is the number a search for "#42" names.
func issueNumberQuery(q string) (int, bool) {
	rest, ok := strings.CutPrefix(strings.TrimSpace(q), "#")
	if !ok {
		return 0, false
	}
	n, err := strconv.Atoi(rest)
	return n, err == nil && n > 0
}

// oneIssue is the list a search for an issue's number gives: that issue, or
// nothing when there is none.
func oneIssue(iss *Issue, err error) (ListResult, error) {
	res := ListResult{Page: 1, TotalPages: 1}
	var ae *APIError
	if errors.As(err, &ae) && (ae.StatusCode == http.StatusNotFound || ae.StatusCode == http.StatusGone) {
		return res, nil
	}
	if err != nil {
		return ListResult{}, err
	}
	if iss != nil {
		res.Items = []Issue{*iss}
	}
	return res, nil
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
	if target != "" && !hasRepo {
		return ListResult{}, fmt.Errorf("仓库要写成 owner/repo，现在是「%s」", target)
	}
	if n, ok := issueNumberQuery(f.Query); ok && hasRepo {
		iss, isPR, err := g.readIssue(ctx, hdrs, owner, repo, n)
		if isPR {
			iss = nil
		}
		return oneIssue(iss, err)
	}
	if f.Query != "" || !hasRepo || f.Assignee == "@me" {
		return g.searchIssues(ctx, hdrs, owner, repo, hasRepo, f)
	}
	return g.repoIssues(ctx, hdrs, owner, repo, f)
}

const (
	ghRawPage = 100
	// ghScanPages is how many raw pages one page of issues may read through.
	ghScanPages = 10
)

// repoIssues is one page of a repository's issues. GitHub lists pull requests
// among them, so a page is filled by reading on past those, and the cursor is
// where to go on: "<raw page>:<position in it>". A repository with nothing but
// pull requests for ghScanPages gives a page with no issues and more to come.
func (g *GitHubClient) repoIssues(ctx context.Context, hdrs map[string]string, owner, repo string, f ListFilter) (ListResult, error) {
	page, at, skip := 1, 0, 0
	if f.Cursor != "" {
		if _, err := fmt.Sscanf(f.Cursor, "%d:%d", &page, &at); err != nil || page < 1 || at < 0 {
			return ListResult{}, fmt.Errorf("分页位置无效：%q", f.Cursor)
		}
	} else {
		skip = (f.Page - 1) * f.PerPage
	}
	q := url.Values{}
	q.Set("state", f.State)
	q.Set("sort", "updated")
	q.Set("direction", "desc")
	q.Set("per_page", strconv.Itoa(ghRawPage))
	if f.Label != "" {
		q.Set("labels", f.Label)
	}
	if f.Assignee != "" {
		q.Set("assignee", f.Assignee)
	}
	res := ListResult{Page: f.Page}
	for scanned := 0; ; scanned++ {
		if scanned == ghScanPages {
			res.HasMore, res.NextCursor = true, fmt.Sprintf("%d:0", page)
			return res, nil
		}
		q.Set("page", strconv.Itoa(page))
		var raw []ghIssue
		endpoint := fmt.Sprintf("%s/repos/%s/%s/issues?%s", g.apiBase(), url.PathEscape(owner), url.PathEscape(repo), q.Encode())
		hdr, err := doJSON(ctx, g.hc, ProviderGitHub, http.MethodGet, endpoint, hdrs, nil, &raw)
		if err != nil {
			return ListResult{}, err
		}
		for i := at; i < len(raw); i++ {
			if raw[i].PullRequest != nil {
				continue
			}
			if skip > 0 {
				skip--
				continue
			}
			if len(res.Items) == f.PerPage {
				res.HasMore, res.NextCursor = true, fmt.Sprintf("%d:%d", page, i)
				return res, nil
			}
			res.Items = append(res.Items, g.mapIssue(raw[i], owner+"/"+repo))
		}
		if !ghMore(hdr, len(raw)) {
			return res, nil
		}
		page, at = page+1, 0
	}
}

// ghMore reports whether a page of ghRawPage has another after it: what the
// Link header says, or a full page when there is none.
func ghMore(hdr http.Header, n int) bool {
	if link := hdr.Get("Link"); link != "" {
		return strings.Contains(link, `rel="next"`)
	}
	return n >= ghRawPage
}

// ghAll reads every page of the list at endpoint.
func ghAll[T any](ctx context.Context, g *GitHubClient, hdrs map[string]string, endpoint string) ([]T, bool, error) {
	return allPages(func(page int) ([]T, bool, error) {
		var raw []T
		hdr, err := doJSON(ctx, g.hc, ProviderGitHub, http.MethodGet, fmt.Sprintf("%s?per_page=%d&page=%d", endpoint, ghRawPage, page), hdrs, nil, &raw)
		return raw, err == nil && ghMore(hdr, len(raw)), err
	})
}

// ghScoped is a search that already says whose issues it means.
var ghScoped = regexp.MustCompile(`(?i)(^|\s)(repo|org|user|involves|author|assignee|mentions|commenter|team|project):`)

// ghSearchMax is as many results as GitHub's search pages through.
const ghSearchMax = 1000

func (g *GitHubClient) searchIssues(ctx context.Context, hdrs map[string]string, owner, repo string, hasRepo bool, f ListFilter) (ListResult, error) {
	parts := []string{"is:issue"}
	if hasRepo {
		parts = append(parts, fmt.Sprintf("repo:%s/%s", owner, repo))
	}
	if f.State != "all" {
		parts = append(parts, "is:"+f.State)
	}
	if f.Assignee != "" {
		parts = append(parts, "assignee:"+f.Assignee)
	}
	if f.Label != "" {
		parts = append(parts, `label:"`+strings.ReplaceAll(f.Label, `"`, `\"`)+`"`)
	}
	if f.Query != "" {
		parts = append(parts, f.Query)
	}
	if !hasRepo && f.Assignee == "" && !ghScoped.MatchString(f.Query) {
		// Without this a search runs over everyone's public repositories.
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
	if _, err := doJSON(ctx, g.hc, ProviderGitHub, http.MethodGet, endpoint, hdrs, nil, &resp); err != nil {
		return ListResult{}, err
	}
	fallback := ""
	if hasRepo {
		fallback = owner + "/" + repo
	}
	items := make([]Issue, 0, len(resp.Items))
	for _, it := range resp.Items {
		if it.PullRequest == nil {
			items = append(items, g.mapIssue(it, fallback))
		}
	}
	totalPages := max(1, (min(resp.TotalCount, ghSearchMax)+f.PerPage-1)/f.PerPage)
	return ListResult{Items: items, Page: f.Page, TotalPages: totalPages, HasMore: f.Page < totalPages}, nil
}

// readIssue reads one issue without its comments, and whether the number is a
// pull request's.
func (g *GitHubClient) readIssue(ctx context.Context, hdrs map[string]string, owner, repo string, num int) (*Issue, bool, error) {
	var raw ghIssue
	endpoint := fmt.Sprintf("%s/repos/%s/%s/issues/%d", g.apiBase(), url.PathEscape(owner), url.PathEscape(repo), num)
	if _, err := doJSON(ctx, g.hc, ProviderGitHub, http.MethodGet, endpoint, hdrs, nil, &raw); err != nil {
		return nil, false, err
	}
	iss := g.mapIssue(raw, owner+"/"+repo)
	return &iss, raw.PullRequest != nil, nil
}

// GetIssue fetches issue details and all of its comments.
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
	iss, _, err := g.readIssue(ctx, hdrs, owner, repo, num)
	if err != nil {
		return nil, err
	}
	raw, cut, err := ghAll[ghComment](ctx, g, hdrs, fmt.Sprintf("%s/repos/%s/%s/issues/%d/comments", g.apiBase(), url.PathEscape(owner), url.PathEscape(repo), num))
	iss.Comments = make([]Comment, 0, len(raw))
	for _, c := range raw {
		iss.Comments = append(iss.Comments, c.toComment())
	}
	iss.CommentsCount = max(iss.CommentsCount, len(iss.Comments))
	iss.CommentsNote = commentsNote(len(raw), cut, err)
	return iss, nil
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
	c := created.toComment()
	return &c, nil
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
	base := fmt.Sprintf("%s/repos/%s/%s", g.apiBase(), url.PathEscape(owner), url.PathEscape(repo))
	labels, _, errL := ghAll[ghLabel](ctx, g, hdrs, base+"/labels")
	for _, l := range labels {
		meta.Labels = append(meta.Labels, Label{ID: strconv.FormatInt(l.ID, 10), Name: l.Name, Color: l.Color})
	}
	users, _, errU := ghAll[ghUser](ctx, g, hdrs, base+"/assignees")
	for _, u := range users {
		meta.Assignees = append(meta.Assignees, u.toUser())
	}
	meta.Note = metaNote(errL, errU)
	return meta, nil
}

// metaNote is what Metadata says when a part of it could not be read.
func metaNote(labels, users error) string {
	var parts []string
	if labels != nil {
		parts = append(parts, "标签没读出来："+labels.Error())
	}
	if users != nil {
		parts = append(parts, "可指派的人没读出来："+users.Error())
	}
	return strings.Join(parts, "；")
}
