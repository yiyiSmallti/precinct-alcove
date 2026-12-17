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

// GitLabClient talks to GitLab REST API v4.
type GitLabClient struct {
	src    SourceConfig
	creds  Credentials
	hc     *http.Client
	runner CLIRunner
}

func (g *GitLabClient) apiBase() string {
	b := strings.TrimRight(g.src.EffectiveBaseURL(), "/")
	if b == "" {
		b = "https://gitlab.com"
	}
	if strings.HasSuffix(b, "/api/v4") {
		return b
	}
	return b + "/api/v4"
}

func (g *GitLabClient) headers(ctx context.Context) (map[string]string, error) {
	tok, err := ResolveGLabToken(ctx, g.creds, g.src.EffectiveBaseURL(), g.runner)
	if err != nil {
		return nil, err
	}
	return map[string]string{
		"PRIVATE-TOKEN": tok,
	}, nil
}

func (g *GitLabClient) resolveTarget(override string) string {
	if t := strings.TrimSpace(override); t != "" {
		return strings.Trim(t, "/")
	}
	return strings.Trim(strings.TrimSpace(g.src.Target), "/")
}

type glUser struct {
	ID        int64  `json:"id"`
	Username  string `json:"username"`
	Name      string `json:"name"`
	AvatarURL string `json:"avatar_url"`
}

func (u glUser) toUser() User {
	id := ""
	if u.ID != 0 {
		id = strconv.FormatInt(u.ID, 10)
	}
	return User{ID: id, Login: u.Username, Name: u.Name, Avatar: u.AvatarURL}
}

type glIssue struct {
	ID             int64    `json:"id"`
	IID            int      `json:"iid"`
	ProjectID      int64    `json:"project_id"`
	Title          string   `json:"title"`
	Description    string   `json:"description"`
	State          string   `json:"state"` // opened, closed
	WebURL         string   `json:"web_url"`
	Labels         []string `json:"labels"`
	Author         glUser   `json:"author"`
	Assignees      []glUser `json:"assignees"`
	UserNotesCount int      `json:"user_notes_count"`
	CreatedAt      string   `json:"created_at"`
	UpdatedAt      string   `json:"updated_at"`
	References     struct {
		Full string `json:"full"`
	} `json:"references"`
}

type glNote struct {
	ID        int64  `json:"id"`
	Body      string `json:"body"`
	System    bool   `json:"system"`
	Author    glUser `json:"author"`
	CreatedAt string `json:"created_at"`
	UpdatedAt string `json:"updated_at"`
}

type glLabel struct {
	ID    int64  `json:"id"`
	Name  string `json:"name"`
	Color string `json:"color"`
}

func gitlabStateOptions() []StateOption {
	return []StateOption{
		{ID: "opened", Name: "进行中", Category: "open"},
		{ID: "closed", Name: "已关闭", Category: "closed"},
	}
}

func (g *GitLabClient) mapIssue(raw glIssue, fallbackRepo string) Issue {
	repo := fallbackRepo
	if repo == "" && raw.References.Full != "" {
		if idx := strings.LastIndexByte(raw.References.Full, '#'); idx > 0 {
			repo = raw.References.Full[:idx]
		}
	}
	if repo == "" && raw.ProjectID != 0 {
		repo = strconv.FormatInt(raw.ProjectID, 10)
	}
	assignees := make([]User, 0, len(raw.Assignees))
	for _, a := range raw.Assignees {
		assignees = append(assignees, a.toUser())
	}
	labels := make([]Label, 0, len(raw.Labels))
	for _, l := range raw.Labels {
		labels = append(labels, Label{Name: l})
	}
	cat := "open"
	if strings.EqualFold(raw.State, "closed") {
		cat = "closed"
	}
	return Issue{
		ID:            strconv.FormatInt(raw.ID, 10),
		Key:           fmt.Sprintf("#%d", raw.IID),
		Number:        raw.IID,
		Provider:      ProviderGitLab,
		SourceID:      g.src.ID,
		Repo:          repo,
		Title:         raw.Title,
		Body:          raw.Description,
		State:         strings.ToLower(raw.State),
		StateCategory: cat,
		URL:           raw.WebURL,
		Author:        raw.Author.toUser(),
		Assignees:     assignees,
		Labels:        labels,
		CommentsCount: raw.UserNotesCount,
		CreatedAt:     parseTime(raw.CreatedAt),
		UpdatedAt:     parseTime(raw.UpdatedAt),
		Transitions:   gitlabStateOptions(),
	}
}

// ListIssues lists or searches GitLab issues for a project or across accessible projects.
func (g *GitLabClient) ListIssues(ctx context.Context, filter ListFilter) (ListResult, error) {
	f := filter.Normalized()
	hdrs, err := g.headers(ctx)
	if err != nil {
		return ListResult{}, err
	}
	target := g.resolveTarget(f.Target)
	q := url.Values{}
	q.Set("page", strconv.Itoa(f.Page))
	q.Set("per_page", strconv.Itoa(f.PerPage))
	q.Set("order_by", "updated_at")
	q.Set("sort", "desc")
	switch f.State {
	case "open", "opened":
		q.Set("state", "opened")
	case "closed":
		q.Set("state", "closed")
	}
	if f.Assignee == "@me" {
		q.Set("scope", "assigned_to_me")
	} else if f.Assignee != "" {
		q.Set("assignee_username", f.Assignee)
	}
	if f.Label != "" {
		q.Set("labels", f.Label)
	}
	if f.Query != "" {
		// Mirror Orca's GitLab behavior: #N maps to iids[] rather than text search.
		if strings.HasPrefix(f.Query, "#") {
			if n, err := parseIssueNumber(f.Query); err == nil {
				q.Add("iids[]", strconv.Itoa(n))
			} else {
				q.Set("search", f.Query)
			}
		} else {
			q.Set("search", f.Query)
		}
	}
	var endpoint string
	if target != "" {
		endpoint = fmt.Sprintf("%s/projects/%s/issues?%s", g.apiBase(), url.PathEscape(target), q.Encode())
	} else {
		if q.Get("scope") == "" {
			q.Set("scope", "all")
		}
		endpoint = fmt.Sprintf("%s/issues?%s", g.apiBase(), q.Encode())
	}
	var raw []glIssue
	respHdr, err := doJSON(ctx, g.hc, ProviderGitLab, http.MethodGet, endpoint, hdrs, nil, &raw)
	if err != nil {
		return ListResult{}, err
	}
	items := make([]Issue, 0, len(raw))
	for _, it := range raw {
		items = append(items, g.mapIssue(it, target))
	}
	totalPages := f.Page
	hasMore := len(raw) >= f.PerPage
	if tp, err := strconv.Atoi(strings.TrimSpace(respHdr.Get("X-Total-Pages"))); err == nil && tp >= 1 {
		totalPages = tp
		hasMore = f.Page < totalPages
	} else if hasMore {
		totalPages = f.Page + 1
	}
	return ListResult{Items: items, Page: f.Page, TotalPages: totalPages, HasMore: hasMore}, nil
}

// GetIssue fetches one GitLab issue and its comments (excluding system notes).
func (g *GitLabClient) GetIssue(ctx context.Context, target, key string) (*Issue, error) {
	proj := g.resolveTarget(target)
	if proj == "" {
		return nil, errors.New("请指定 GitLab 项目路径（group/project）")
	}
	iid, err := parseIssueNumber(key)
	if err != nil {
		return nil, err
	}
	hdrs, err := g.headers(ctx)
	if err != nil {
		return nil, err
	}
	base := fmt.Sprintf("%s/projects/%s/issues/%d", g.apiBase(), url.PathEscape(proj), iid)
	var raw glIssue
	if _, err := doJSON(ctx, g.hc, ProviderGitLab, http.MethodGet, base, hdrs, nil, &raw); err != nil {
		return nil, err
	}
	iss := g.mapIssue(raw, proj)
	var notes []glNote
	if _, err := doJSON(ctx, g.hc, ProviderGitLab, http.MethodGet, base+"/notes?sort=asc&per_page=100", hdrs, nil, &notes); err == nil {
		iss.Comments = make([]Comment, 0, len(notes))
		for _, n := range notes {
			if n.System {
				continue
			}
			noteURL := ""
			if iss.URL != "" {
				noteURL = fmt.Sprintf("%s#note_%d", iss.URL, n.ID)
			}
			iss.Comments = append(iss.Comments, Comment{
				ID:        strconv.FormatInt(n.ID, 10),
				Author:    n.Author.toUser(),
				Body:      n.Body,
				URL:       noteURL,
				CreatedAt: parseTime(n.CreatedAt),
				UpdatedAt: parseTime(n.UpdatedAt),
			})
		}
		iss.CommentsCount = len(iss.Comments)
	}
	return &iss, nil
}

func (g *GitLabClient) resolveAssigneeIDs(ctx context.Context, hdrs map[string]string, proj string, handles []string) []int64 {
	if len(handles) == 0 {
		return []int64{}
	}
	// Resolve numeric IDs directly; look up usernames via project members.
	var members []glUser
	membersLoaded := false
	ids := make([]int64, 0, len(handles))
	for _, h := range handles {
		h = strings.TrimSpace(strings.TrimPrefix(h, "@"))
		if h == "" {
			continue
		}
		if id, err := strconv.ParseInt(h, 10, 64); err == nil {
			ids = append(ids, id)
			continue
		}
		if !membersLoaded {
			membersLoaded = true
			endpoint := fmt.Sprintf("%s/projects/%s/members/all?per_page=100", g.apiBase(), url.PathEscape(proj))
			_, _ = doJSON(ctx, g.hc, ProviderGitLab, http.MethodGet, endpoint, hdrs, nil, &members)
		}
		matched := false
		for _, m := range members {
			if strings.EqualFold(m.Username, h) || strings.EqualFold(m.Name, h) {
				ids = append(ids, m.ID)
				matched = true
				break
			}
		}
		if !matched {
			// Fallback to global user search by username.
			var users []glUser
			if _, err := doJSON(ctx, g.hc, ProviderGitLab, http.MethodGet, g.apiBase()+"/users?username="+url.QueryEscape(h), hdrs, nil, &users); err == nil && len(users) > 0 {
				ids = append(ids, users[0].ID)
			}
		}
	}
	return ids
}

// CreateIssue creates a GitLab issue.
func (g *GitLabClient) CreateIssue(ctx context.Context, in CreateInput) (*Issue, error) {
	proj := g.resolveTarget(in.Target)
	if proj == "" {
		return nil, errors.New("创建 GitLab Issue 需要指定项目路径（group/project）")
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
		payload["description"] = in.Body
	}
	if len(in.Labels) > 0 {
		payload["labels"] = strings.Join(in.Labels, ",")
	}
	if len(in.Assignees) > 0 {
		if ids := g.resolveAssigneeIDs(ctx, hdrs, proj, in.Assignees); len(ids) > 0 {
			payload["assignee_ids"] = ids
		}
	}
	endpoint := fmt.Sprintf("%s/projects/%s/issues", g.apiBase(), url.PathEscape(proj))
	var created glIssue
	if _, err := doJSON(ctx, g.hc, ProviderGitLab, http.MethodPost, endpoint, hdrs, payload, &created); err != nil {
		return nil, err
	}
	iss := g.mapIssue(created, proj)
	return &iss, nil
}

// UpdateIssue updates title, description, state, assignees, or labels on a GitLab issue.
func (g *GitLabClient) UpdateIssue(ctx context.Context, target, key string, in UpdateInput) (*Issue, error) {
	proj := g.resolveTarget(target)
	if proj == "" {
		return nil, errors.New("请指定 GitLab 项目路径（group/project）")
	}
	iid, err := parseIssueNumber(key)
	if err != nil {
		return nil, err
	}
	hdrs, err := g.headers(ctx)
	if err != nil {
		return nil, err
	}
	endpoint := fmt.Sprintf("%s/projects/%s/issues/%d", g.apiBase(), url.PathEscape(proj), iid)

	payload := map[string]any{}
	if in.Title != nil {
		payload["title"] = *in.Title
	}
	if in.Body != nil {
		payload["description"] = *in.Body
	}
	if in.State != nil {
		switch strings.ToLower(strings.TrimSpace(*in.State)) {
		case "closed", "close":
			payload["state_event"] = "close"
		default:
			payload["state_event"] = "reopen"
		}
	}
	if in.Labels != nil {
		payload["labels"] = strings.Join(*in.Labels, ",")
	} else {
		if len(in.AddLabels) > 0 {
			payload["add_labels"] = strings.Join(in.AddLabels, ",")
		}
		if len(in.RemoveLabels) > 0 {
			payload["remove_labels"] = strings.Join(in.RemoveLabels, ",")
		}
	}
	if in.Assignees != nil || len(in.AddAssignees) > 0 || len(in.RemoveAssignees) > 0 {
		var curHandles []string
		if in.Assignees == nil {
			var cur glIssue
			if _, err := doJSON(ctx, g.hc, ProviderGitLab, http.MethodGet, endpoint, hdrs, nil, &cur); err != nil {
				return nil, err
			}
			for _, a := range cur.Assignees {
				curHandles = append(curHandles, a.Username)
			}
		}
		next := applyStringListDelta(curHandles, in.Assignees, in.AddAssignees, in.RemoveAssignees)
		payload["assignee_ids"] = g.resolveAssigneeIDs(ctx, hdrs, proj, next)
	}
	var updated glIssue
	if _, err := doJSON(ctx, g.hc, ProviderGitLab, http.MethodPut, endpoint, hdrs, payload, &updated); err != nil {
		return nil, err
	}
	iss := g.mapIssue(updated, proj)
	return &iss, nil
}

// AddComment posts a note on a GitLab issue.
func (g *GitLabClient) AddComment(ctx context.Context, target, key, body string) (*Comment, error) {
	proj := g.resolveTarget(target)
	if proj == "" {
		return nil, errors.New("请指定 GitLab 项目路径（group/project）")
	}
	iid, err := parseIssueNumber(key)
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
	endpoint := fmt.Sprintf("%s/projects/%s/issues/%d/notes", g.apiBase(), url.PathEscape(proj), iid)
	var created glNote
	if _, err := doJSON(ctx, g.hc, ProviderGitLab, http.MethodPost, endpoint, hdrs, map[string]string{"body": body}, &created); err != nil {
		return nil, err
	}
	return &Comment{
		ID:        strconv.FormatInt(created.ID, 10),
		Author:    created.Author.toUser(),
		Body:      created.Body,
		CreatedAt: parseTime(created.CreatedAt),
		UpdatedAt: parseTime(created.UpdatedAt),
	}, nil
}

// ListMetadata fetches GitLab project labels and members.
func (g *GitLabClient) ListMetadata(ctx context.Context, target string) (Metadata, error) {
	meta := Metadata{States: gitlabStateOptions()}
	proj := g.resolveTarget(target)
	if proj == "" {
		return meta, nil
	}
	hdrs, err := g.headers(ctx)
	if err != nil {
		return meta, err
	}
	var labels []glLabel
	if _, err := doJSON(ctx, g.hc, ProviderGitLab, http.MethodGet,
		fmt.Sprintf("%s/projects/%s/labels?per_page=100", g.apiBase(), url.PathEscape(proj)), hdrs, nil, &labels); err == nil {
		for _, l := range labels {
			meta.Labels = append(meta.Labels, Label{ID: strconv.FormatInt(l.ID, 10), Name: l.Name, Color: strings.TrimPrefix(l.Color, "#")})
		}
	}
	var members []glUser
	if _, err := doJSON(ctx, g.hc, ProviderGitLab, http.MethodGet,
		fmt.Sprintf("%s/projects/%s/members/all?per_page=100", g.apiBase(), url.PathEscape(proj)), hdrs, nil, &members); err == nil {
		for _, m := range members {
			meta.Assignees = append(meta.Assignees, m.toUser())
		}
	}
	return meta, nil
}
