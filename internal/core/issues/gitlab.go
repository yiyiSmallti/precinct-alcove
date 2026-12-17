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
	// Personal, project and OAuth tokens (what glab's sign-in holds) all go
	// as Bearer; PRIVATE-TOKEN takes only the first two.
	return map[string]string{"Authorization": "Bearer " + tok}, nil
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

func (n glNote) toComment(issueURL string) Comment {
	c := Comment{
		ID:        strconv.FormatInt(n.ID, 10),
		Author:    n.Author.toUser(),
		Body:      n.Body,
		CreatedAt: parseTime(n.CreatedAt),
		UpdatedAt: parseTime(n.UpdatedAt),
	}
	if issueURL != "" {
		c.URL = fmt.Sprintf("%s#note_%d", issueURL, n.ID)
	}
	return c
}

// glAll reads every page of the list at endpoint, which has no query of its own
// besides q's.
func glAll[T any](ctx context.Context, g *GitLabClient, hdrs map[string]string, endpoint string, q url.Values) ([]T, bool, error) {
	const size = 100
	return allPages(func(page int) ([]T, bool, error) {
		v := url.Values{"per_page": {strconv.Itoa(size)}, "page": {strconv.Itoa(page)}}
		for k := range q {
			v.Set(k, q.Get(k))
		}
		var raw []T
		hdr, err := doJSON(ctx, g.hc, ProviderGitLab, http.MethodGet, endpoint+"?"+v.Encode(), hdrs, nil, &raw)
		if err != nil {
			return nil, false, err
		}
		if _, told := hdr["X-Next-Page"]; told {
			return raw, strings.TrimSpace(hdr.Get("X-Next-Page")) != "", nil
		}
		return raw, len(raw) >= size, nil
	})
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
	res := ListResult{Items: items, Page: f.Page, HasMore: len(raw) >= f.PerPage}
	// Over ten thousand results GitLab leaves the totals out.
	if tp, err := strconv.Atoi(strings.TrimSpace(respHdr.Get("X-Total-Pages"))); err == nil {
		res.TotalPages = max(tp, 1)
		res.HasMore = f.Page < tp
	}
	return res, nil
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
	notes, cut, err := glAll[glNote](ctx, g, hdrs, base+"/notes", url.Values{"sort": {"asc"}, "order_by": {"created_at"}})
	iss.Comments = make([]Comment, 0, len(notes))
	for _, n := range notes {
		if !n.System {
			iss.Comments = append(iss.Comments, n.toComment(iss.URL))
		}
	}
	iss.CommentsCount = max(iss.CommentsCount, len(iss.Comments))
	iss.CommentsNote = commentsNote(len(iss.Comments), cut, err)
	return &iss, nil
}

// members reads everyone in the project.
func (g *GitLabClient) members(ctx context.Context, hdrs map[string]string, proj string) ([]User, error) {
	raw, _, err := glAll[glUser](ctx, g, hdrs, fmt.Sprintf("%s/projects/%s/members/all", g.apiBase(), url.PathEscape(proj)), nil)
	users := make([]User, 0, len(raw))
	for _, m := range raw {
		users = append(users, m.toUser())
	}
	return users, err
}

// assigneeIDs turns usernames into the IDs GitLab assigns by. One it cannot
// find is an error: leaving it out would quietly assign fewer people. known
// are users whose IDs are at hand, the issue's present assignees.
func (g *GitLabClient) assigneeIDs(ctx context.Context, hdrs map[string]string, proj string, handles []string, known []User) ([]int64, error) {
	ids := make([]int64, 0, len(handles))
	var members []User
	read := false
	for _, h := range handles {
		h = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(h), "@"))
		if h == "" {
			continue
		}
		u, err := pickUser(known, h)
		if err != nil {
			if !read {
				var mErr error
				if members, mErr = g.members(ctx, hdrs, proj); mErr != nil {
					return nil, mErr
				}
				read = true
			}
			if u, err = pickUser(members, h); err != nil {
				return nil, err
			}
		}
		id, err := strconv.ParseInt(u.ID, 10, 64)
		if err != nil {
			return nil, fmt.Errorf("用户「%s」没有可用的 ID", h)
		}
		ids = append(ids, id)
	}
	return ids, nil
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
		ids, err := g.assigneeIDs(ctx, hdrs, proj, in.Assignees, nil)
		if err != nil {
			return nil, err
		}
		payload["assignee_ids"] = ids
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
		var known []User
		if in.Assignees == nil {
			var cur glIssue
			if _, err := doJSON(ctx, g.hc, ProviderGitLab, http.MethodGet, endpoint, hdrs, nil, &cur); err != nil {
				return nil, err
			}
			for _, a := range cur.Assignees {
				curHandles = append(curHandles, a.Username)
				known = append(known, a.toUser())
			}
		}
		next := applyStringListDelta(curHandles, in.Assignees, in.AddAssignees, in.RemoveAssignees)
		ids, err := g.assigneeIDs(ctx, hdrs, proj, next, known)
		if err != nil {
			return nil, err
		}
		payload["assignee_ids"] = ids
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
	c := created.toComment("")
	return &c, nil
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
	labels, _, errL := glAll[glLabel](ctx, g, hdrs, fmt.Sprintf("%s/projects/%s/labels", g.apiBase(), url.PathEscape(proj)), nil)
	for _, l := range labels {
		meta.Labels = append(meta.Labels, Label{ID: strconv.FormatInt(l.ID, 10), Name: l.Name, Color: strings.TrimPrefix(l.Color, "#")})
	}
	users, errU := g.members(ctx, hdrs, proj)
	meta.Assignees = users
	meta.Note = metaNote(errL, errU)
	return meta, nil
}
