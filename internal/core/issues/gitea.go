package issues

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

// GiteaClient talks to Gitea / Forgejo REST API v1.
type GiteaClient struct {
	src   SourceConfig
	creds Credentials
	hc    *http.Client
}

func (g *GiteaClient) apiBase() string {
	b := strings.TrimRight(g.src.EffectiveBaseURL(), "/")
	if b == "" {
		b = "https://gitea.com"
	}
	if strings.HasSuffix(b, "/api/v1") {
		return b
	}
	return b + "/api/v1"
}

func (g *GiteaClient) headers(ctx context.Context) map[string]string {
	if tok := strings.TrimSpace(g.creds.Token); tok != "" {
		return map[string]string{"Authorization": "token " + tok}
	}
	// Fallback to git credential helper when working against an organization Gitea host.
	if g.creds.WorkDir != "" {
		if user, pass := gitCredentialForURL(ctx, g.creds.WorkDir, g.src.EffectiveBaseURL()); pass != "" {
			return map[string]string{
				"Authorization": "Basic " + base64.StdEncoding.EncodeToString([]byte(user+":"+pass)),
			}
		}
	}
	return nil
}

func gitCredentialForURL(ctx context.Context, dir, rawURL string) (string, string) {
	u, err := url.Parse(rawURL)
	if err != nil || u.Host == "" {
		return "", ""
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", "-C", dir, "credential", "fill")
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0", "GIT_ASKPASS=", "SSH_ASKPASS=", "GCM_INTERACTIVE=never")
	cmd.Stdin = strings.NewReader(fmt.Sprintf("protocol=%s\nhost=%s\n\n", u.Scheme, u.Host))
	out, err := cmd.Output()
	if err != nil {
		return "", ""
	}
	var user, pass string
	for _, line := range strings.Split(string(out), "\n") {
		k, v, _ := strings.Cut(line, "=")
		switch k {
		case "username":
			user = v
		case "password":
			pass = v
		}
	}
	return user, pass
}

func (g *GiteaClient) resolveTarget(override string) string {
	if t := strings.TrimSpace(override); t != "" {
		return t
	}
	return strings.TrimSpace(g.src.Target)
}

type gtUser struct {
	ID        int64  `json:"id"`
	Login     string `json:"login"`
	FullName  string `json:"full_name"`
	Email     string `json:"email"`
	AvatarURL string `json:"avatar_url"`
}

func (u gtUser) toUser() User {
	id := ""
	if u.ID != 0 {
		id = strconv.FormatInt(u.ID, 10)
	}
	name := u.FullName
	if name == "" {
		name = u.Login
	}
	return User{ID: id, Login: u.Login, Name: name, Email: u.Email, Avatar: u.AvatarURL}
}

type gtLabel struct {
	ID    int64  `json:"id"`
	Name  string `json:"name"`
	Color string `json:"color"`
}

type gtIssue struct {
	ID          int64     `json:"id"`
	Number      int       `json:"number"`
	Title       string    `json:"title"`
	Body        string    `json:"body"`
	State       string    `json:"state"`
	HTMLURL     string    `json:"html_url"`
	Comments    int       `json:"comments"`
	CreatedAt   string    `json:"created_at"`
	UpdatedAt   string    `json:"updated_at"`
	User        gtUser    `json:"user"`
	Assignees   []gtUser  `json:"assignees"`
	Labels      []gtLabel `json:"labels"`
	PullRequest any       `json:"pull_request"`
	Repository  *struct {
		FullName string `json:"full_name"`
	} `json:"repository"`
}

type gtComment struct {
	ID        int64  `json:"id"`
	Body      string `json:"body"`
	HTMLURL   string `json:"html_url"`
	CreatedAt string `json:"created_at"`
	UpdatedAt string `json:"updated_at"`
	User      gtUser `json:"user"`
}

func giteaStateOptions() []StateOption {
	return []StateOption{
		{ID: "open", Name: "进行中", Category: "open"},
		{ID: "closed", Name: "已关闭", Category: "closed"},
	}
}

func (g *GiteaClient) mapIssue(raw gtIssue, fallbackRepo string) Issue {
	repo := fallbackRepo
	if raw.Repository != nil && raw.Repository.FullName != "" {
		repo = raw.Repository.FullName
	}
	assignees := make([]User, 0, len(raw.Assignees))
	for _, a := range raw.Assignees {
		assignees = append(assignees, a.toUser())
	}
	labels := make([]Label, 0, len(raw.Labels))
	for _, l := range raw.Labels {
		labels = append(labels, Label{ID: strconv.FormatInt(l.ID, 10), Name: l.Name, Color: strings.TrimPrefix(l.Color, "#")})
	}
	cat := "open"
	if strings.EqualFold(raw.State, "closed") {
		cat = "closed"
	}
	return Issue{
		ID:            strconv.FormatInt(raw.ID, 10),
		Key:           fmt.Sprintf("#%d", raw.Number),
		Number:        raw.Number,
		Provider:      ProviderGitea,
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
		Transitions:   giteaStateOptions(),
	}
}

// ListIssues lists or searches Gitea issues.
func (g *GiteaClient) ListIssues(ctx context.Context, filter ListFilter) (ListResult, error) {
	f := filter.Normalized()
	hdrs := g.headers(ctx)
	target := g.resolveTarget(f.Target)
	owner, repo, hasRepo := splitOwnerRepo(target)

	q := url.Values{}
	q.Set("type", "issues")
	q.Set("state", f.State)
	q.Set("page", strconv.Itoa(f.Page))
	q.Set("limit", strconv.Itoa(f.PerPage))
	if f.Label != "" {
		q.Set("labels", f.Label)
	}
	if f.Query != "" {
		q.Set("q", f.Query)
	}
	if f.Assignee == "@me" {
		q.Set("assigned", "true")
	} else if f.Assignee != "" {
		q.Set("assigned_by", f.Assignee)
	}

	var endpoint string
	if hasRepo {
		endpoint = fmt.Sprintf("%s/repos/%s/%s/issues?%s", g.apiBase(), url.PathEscape(owner), url.PathEscape(repo), q.Encode())
	} else {
		endpoint = fmt.Sprintf("%s/repos/issues/search?%s", g.apiBase(), q.Encode())
	}
	var raw []gtIssue
	respHdr, err := doJSON(ctx, g.hc, ProviderGitea, http.MethodGet, endpoint, hdrs, nil, &raw)
	if err != nil {
		return ListResult{}, err
	}
	fallback := ""
	if hasRepo {
		fallback = owner + "/" + repo
	}
	items := make([]Issue, 0, len(raw))
	for _, it := range raw {
		if it.PullRequest != nil {
			continue
		}
		items = append(items, g.mapIssue(it, fallback))
	}
	totalPages := f.Page
	hasMore := len(raw) >= f.PerPage
	if tc, err := strconv.Atoi(strings.TrimSpace(respHdr.Get("X-Total-Count"))); err == nil && tc > 0 {
		totalPages = (tc + f.PerPage - 1) / f.PerPage
		hasMore = f.Page < totalPages
	} else if hasMore {
		totalPages = f.Page + 1
	}
	return ListResult{Items: items, Page: f.Page, TotalPages: totalPages, HasMore: hasMore}, nil
}

// GetIssue fetches a Gitea issue and its comments.
func (g *GiteaClient) GetIssue(ctx context.Context, target, key string) (*Issue, error) {
	owner, repo, ok := splitOwnerRepo(g.resolveTarget(target))
	if !ok {
		return nil, errors.New("请指定仓库（owner/repo）")
	}
	num, err := parseIssueNumber(key)
	if err != nil {
		return nil, err
	}
	hdrs := g.headers(ctx)
	base := fmt.Sprintf("%s/repos/%s/%s/issues/%d", g.apiBase(), url.PathEscape(owner), url.PathEscape(repo), num)
	var raw gtIssue
	if _, err := doJSON(ctx, g.hc, ProviderGitea, http.MethodGet, base, hdrs, nil, &raw); err != nil {
		return nil, err
	}
	iss := g.mapIssue(raw, owner+"/"+repo)
	var comments []gtComment
	if _, err := doJSON(ctx, g.hc, ProviderGitea, http.MethodGet, base+"/comments", hdrs, nil, &comments); err == nil {
		for _, c := range comments {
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

func (g *GiteaClient) resolveLabelIDs(ctx context.Context, hdrs map[string]string, owner, repo string, names []string) []int64 {
	if len(names) == 0 {
		return []int64{}
	}
	var all []gtLabel
	_, _ = doJSON(ctx, g.hc, ProviderGitea, http.MethodGet,
		fmt.Sprintf("%s/repos/%s/%s/labels?limit=100", g.apiBase(), url.PathEscape(owner), url.PathEscape(repo)), hdrs, nil, &all)
	ids := make([]int64, 0, len(names))
	for _, n := range names {
		n = strings.TrimSpace(n)
		if n == "" {
			continue
		}
		if id, err := strconv.ParseInt(n, 10, 64); err == nil {
			ids = append(ids, id)
			continue
		}
		for _, lb := range all {
			if strings.EqualFold(lb.Name, n) {
				ids = append(ids, lb.ID)
				break
			}
		}
	}
	return ids
}

// CreateIssue creates a Gitea issue.
func (g *GiteaClient) CreateIssue(ctx context.Context, in CreateInput) (*Issue, error) {
	owner, repo, ok := splitOwnerRepo(g.resolveTarget(in.Target))
	if !ok {
		return nil, errors.New("创建 Issue 需要指定仓库（owner/repo）")
	}
	title := strings.TrimSpace(in.Title)
	if title == "" {
		return nil, errors.New("标题不能为空")
	}
	hdrs := g.headers(ctx)
	payload := map[string]any{"title": title}
	if strings.TrimSpace(in.Body) != "" {
		payload["body"] = in.Body
	}
	if len(in.Assignees) > 0 {
		payload["assignees"] = in.Assignees
	}
	if len(in.Labels) > 0 {
		if ids := g.resolveLabelIDs(ctx, hdrs, owner, repo, in.Labels); len(ids) > 0 {
			payload["labels"] = ids
		}
	}
	endpoint := fmt.Sprintf("%s/repos/%s/%s/issues", g.apiBase(), url.PathEscape(owner), url.PathEscape(repo))
	var created gtIssue
	if _, err := doJSON(ctx, g.hc, ProviderGitea, http.MethodPost, endpoint, hdrs, payload, &created); err != nil {
		return nil, err
	}
	iss := g.mapIssue(created, owner+"/"+repo)
	return &iss, nil
}

// UpdateIssue updates title, body, state, assignees, and labels on a Gitea issue.
func (g *GiteaClient) UpdateIssue(ctx context.Context, target, key string, in UpdateInput) (*Issue, error) {
	owner, repo, ok := splitOwnerRepo(g.resolveTarget(target))
	if !ok {
		return nil, errors.New("请指定仓库（owner/repo）")
	}
	num, err := parseIssueNumber(key)
	if err != nil {
		return nil, err
	}
	hdrs := g.headers(ctx)
	endpoint := fmt.Sprintf("%s/repos/%s/%s/issues/%d", g.apiBase(), url.PathEscape(owner), url.PathEscape(repo), num)

	needCurrent := (in.Assignees == nil && (len(in.AddAssignees) > 0 || len(in.RemoveAssignees) > 0)) ||
		(in.Labels == nil && (len(in.AddLabels) > 0 || len(in.RemoveLabels) > 0))
	var cur gtIssue
	if needCurrent {
		if _, err := doJSON(ctx, g.hc, ProviderGitea, http.MethodGet, endpoint, hdrs, nil, &cur); err != nil {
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
	var updated gtIssue
	if len(payload) > 0 {
		if _, err := doJSON(ctx, g.hc, ProviderGitea, http.MethodPatch, endpoint, hdrs, payload, &updated); err != nil {
			return nil, err
		}
	}
	if in.Labels != nil || len(in.AddLabels) > 0 || len(in.RemoveLabels) > 0 {
		existing := make([]string, 0, len(cur.Labels))
		for _, l := range cur.Labels {
			existing = append(existing, l.Name)
		}
		next := applyStringListDelta(existing, in.Labels, in.AddLabels, in.RemoveLabels)
		ids := g.resolveLabelIDs(ctx, hdrs, owner, repo, next)
		if _, err := doJSON(ctx, g.hc, ProviderGitea, http.MethodPut, endpoint+"/labels", hdrs, map[string]any{"labels": ids}, nil); err != nil {
			return nil, err
		}
		if _, err := doJSON(ctx, g.hc, ProviderGitea, http.MethodGet, endpoint, hdrs, nil, &updated); err != nil {
			return nil, err
		}
	}
	iss := g.mapIssue(updated, owner+"/"+repo)
	return &iss, nil
}

// AddComment posts a comment on a Gitea issue.
func (g *GiteaClient) AddComment(ctx context.Context, target, key, body string) (*Comment, error) {
	owner, repo, ok := splitOwnerRepo(g.resolveTarget(target))
	if !ok {
		return nil, errors.New("请指定仓库（owner/repo）")
	}
	num, err := parseIssueNumber(key)
	if err != nil {
		return nil, err
	}
	body = strings.TrimSpace(body)
	if body == "" {
		return nil, errors.New("评论内容不能为空")
	}
	hdrs := g.headers(ctx)
	endpoint := fmt.Sprintf("%s/repos/%s/%s/issues/%d/comments", g.apiBase(), url.PathEscape(owner), url.PathEscape(repo), num)
	var created gtComment
	if _, err := doJSON(ctx, g.hc, ProviderGitea, http.MethodPost, endpoint, hdrs, map[string]string{"body": body}, &created); err != nil {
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

// ListMetadata fetches Gitea repository labels and assignable users.
func (g *GiteaClient) ListMetadata(ctx context.Context, target string) (Metadata, error) {
	meta := Metadata{States: giteaStateOptions()}
	owner, repo, ok := splitOwnerRepo(g.resolveTarget(target))
	if !ok {
		return meta, nil
	}
	hdrs := g.headers(ctx)
	var labels []gtLabel
	if _, err := doJSON(ctx, g.hc, ProviderGitea, http.MethodGet,
		fmt.Sprintf("%s/repos/%s/%s/labels?limit=100", g.apiBase(), url.PathEscape(owner), url.PathEscape(repo)), hdrs, nil, &labels); err == nil {
		for _, l := range labels {
			meta.Labels = append(meta.Labels, Label{ID: strconv.FormatInt(l.ID, 10), Name: l.Name, Color: strings.TrimPrefix(l.Color, "#")})
		}
	}
	var users []gtUser
	if _, err := doJSON(ctx, g.hc, ProviderGitea, http.MethodGet,
		fmt.Sprintf("%s/repos/%s/%s/assignees", g.apiBase(), url.PathEscape(owner), url.PathEscape(repo)), hdrs, nil, &users); err == nil {
		for _, u := range users {
			meta.Assignees = append(meta.Assignees, u.toUser())
		}
	}
	return meta, nil
}
