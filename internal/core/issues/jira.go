package issues

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
)

// JiraClient talks to Jira Cloud (REST v3 + ADF) and Jira Server/DC (REST v2).
type JiraClient struct {
	src   SourceConfig
	creds Credentials
	hc    *http.Client
}

func (j *JiraClient) siteBase() string {
	return strings.TrimRight(j.src.EffectiveBaseURL(), "/")
}

func (j *JiraClient) apiBase() string {
	if j.src.JiraServer {
		return j.siteBase() + "/rest/api/2"
	}
	return j.siteBase() + "/rest/api/3"
}

func (j *JiraClient) headers() (map[string]string, error) {
	tok := strings.TrimSpace(j.creds.Token)
	if tok == "" {
		return nil, errors.New("未配置 Jira 访问令牌，请在「来源设置」中填写")
	}
	if j.src.JiraServer {
		if email := strings.TrimSpace(j.creds.Email); email != "" {
			return map[string]string{
				"Authorization": "Basic " + base64.StdEncoding.EncodeToString([]byte(email+":"+tok)),
			}, nil
		}
		return map[string]string{"Authorization": "Bearer " + tok}, nil
	}
	email := strings.TrimSpace(j.creds.Email)
	if email == "" {
		email = strings.TrimSpace(j.src.Email)
	}
	if email == "" {
		return nil, errors.New("Jira Cloud 需要填写账号邮箱")
	}
	return map[string]string{
		"Authorization": "Basic " + base64.StdEncoding.EncodeToString([]byte(email+":"+tok)),
	}, nil
}

func (j *JiraClient) bodyPayload(text string) any {
	if j.src.JiraServer {
		return text
	}
	return MarkdownToADF(text)
}

func (j *JiraClient) userRef(id string) map[string]any {
	id = strings.TrimSpace(id)
	if id == "" {
		if j.src.JiraServer {
			return map[string]any{"name": nil}
		}
		return map[string]any{"accountId": nil}
	}
	if j.src.JiraServer {
		return map[string]any{"name": id}
	}
	return map[string]any{"accountId": id}
}

type jiraUser struct {
	AccountID    string `json:"accountId"`
	Name         string `json:"name"`
	DisplayName  string `json:"displayName"`
	EmailAddress string `json:"emailAddress"`
	AvatarURLs   struct {
		S48 string `json:"48x48"`
	} `json:"avatarUrls"`
}

func (u jiraUser) toUser(isServer bool) User {
	id := u.AccountID
	if isServer && u.Name != "" {
		id = u.Name
	}
	if id == "" {
		id = u.Name
	}
	return User{
		ID:     id,
		Login:  u.Name,
		Name:   u.DisplayName,
		Email:  u.EmailAddress,
		Avatar: u.AvatarURLs.S48,
	}
}

type jiraCommentRaw struct {
	ID      string   `json:"id"`
	Author  jiraUser `json:"author"`
	Body    any      `json:"body"`
	Created string   `json:"created"`
	Updated string   `json:"updated"`
}

type jiraTransitionRaw struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	To   struct {
		ID             string `json:"id"`
		Name           string `json:"name"`
		StatusCategory struct {
			Key string `json:"key"`
		} `json:"statusCategory"`
	} `json:"to"`
}

type jiraIssueRaw struct {
	ID          string              `json:"id"`
	Key         string              `json:"key"`
	Transitions []jiraTransitionRaw `json:"transitions"`
	Fields      struct {
		Summary     string   `json:"summary"`
		Description any      `json:"description"`
		Labels      []string `json:"labels"`
		Created     string   `json:"created"`
		Updated     string   `json:"updated"`
		Project     *struct {
			ID   string `json:"id"`
			Key  string `json:"key"`
			Name string `json:"name"`
		} `json:"project"`
		Status *struct {
			ID             string `json:"id"`
			Name           string `json:"name"`
			StatusCategory struct {
				Key string `json:"key"`
			} `json:"statusCategory"`
		} `json:"status"`
		Priority *struct {
			Name string `json:"name"`
		} `json:"priority"`
		Reporter *jiraUser `json:"reporter"`
		Assignee *jiraUser `json:"assignee"`
		Comment  *struct {
			Total    int              `json:"total"`
			Comments []jiraCommentRaw `json:"comments"`
		} `json:"comment"`
	} `json:"fields"`
}

func jiraStatusCategory(catKey string) string {
	switch strings.ToLower(strings.TrimSpace(catKey)) {
	case "done":
		return "closed"
	case "indeterminate":
		return "in_progress"
	default:
		return "open"
	}
}

func (j *JiraClient) mapIssue(raw jiraIssueRaw) Issue {
	iss := Issue{
		ID:        raw.ID,
		Key:       raw.Key,
		Provider:  ProviderJira,
		SourceID:  j.src.ID,
		Title:     raw.Fields.Summary,
		Body:      ADFToMarkdown(raw.Fields.Description),
		URL:       j.siteBase() + "/browse/" + url.PathEscape(raw.Key),
		CreatedAt: parseTime(raw.Fields.Created),
		UpdatedAt: parseTime(raw.Fields.Updated),
	}
	if raw.Fields.Project != nil {
		iss.Repo = raw.Fields.Project.Key
	}
	if raw.Fields.Status != nil {
		iss.State = raw.Fields.Status.Name
		iss.StateID = raw.Fields.Status.ID
		iss.StateCategory = jiraStatusCategory(raw.Fields.Status.StatusCategory.Key)
	}
	if raw.Fields.Priority != nil {
		iss.Priority = raw.Fields.Priority.Name
	}
	if raw.Fields.Reporter != nil {
		iss.Author = raw.Fields.Reporter.toUser(j.src.JiraServer)
	}
	if raw.Fields.Assignee != nil {
		iss.Assignees = []User{raw.Fields.Assignee.toUser(j.src.JiraServer)}
	}
	for _, lb := range raw.Fields.Labels {
		iss.Labels = append(iss.Labels, Label{Name: lb})
	}
	if raw.Fields.Comment != nil {
		iss.CommentsCount = raw.Fields.Comment.Total
		for _, c := range raw.Fields.Comment.Comments {
			iss.Comments = append(iss.Comments, Comment{
				ID:        c.ID,
				Author:    c.Author.toUser(j.src.JiraServer),
				Body:      ADFToMarkdown(c.Body),
				CreatedAt: parseTime(c.Created),
				UpdatedAt: parseTime(c.Updated),
			})
		}
		if len(iss.Comments) > iss.CommentsCount {
			iss.CommentsCount = len(iss.Comments)
		}
	}
	for _, tr := range raw.Transitions {
		name := tr.To.Name
		if name == "" {
			name = tr.Name
		}
		iss.Transitions = append(iss.Transitions, StateOption{
			ID:       tr.ID,
			Name:     name,
			Category: jiraStatusCategory(tr.To.StatusCategory.Key),
		})
	}
	return iss
}

func looksLikeJQL(q string) bool {
	up := strings.ToUpper(q)
	for _, kw := range []string{" = ", " != ", " ~ ", " IN ", " AND ", " OR ", " ORDER BY "} {
		if strings.Contains(up, kw) {
			return true
		}
	}
	return false
}

func buildJiraJQL(target string, f ListFilter) string {
	if f.Query != "" && looksLikeJQL(f.Query) {
		return f.Query
	}
	var clauses []string
	if target != "" {
		clauses = append(clauses, fmt.Sprintf("project = %q", target))
	}
	switch f.State {
	case "open":
		clauses = append(clauses, "statusCategory != Done")
	case "closed":
		clauses = append(clauses, "statusCategory = Done")
	}
	if f.Assignee == "@me" {
		clauses = append(clauses, "assignee = currentUser()")
	} else if f.Assignee != "" {
		clauses = append(clauses, fmt.Sprintf("assignee = %q", f.Assignee))
	}
	if f.Label != "" {
		clauses = append(clauses, fmt.Sprintf("labels = %q", f.Label))
	}
	if f.Query != "" {
		escaped := strings.ReplaceAll(f.Query, `"`, `\"`)
		clauses = append(clauses, fmt.Sprintf(`(summary ~ "%s" OR description ~ "%s" OR key = "%s")`, escaped, escaped, escaped))
	}
	if len(clauses) == 0 {
		return "updated >= -90d ORDER BY updated DESC"
	}
	return strings.Join(clauses, " AND ") + " ORDER BY updated DESC"
}

// ListIssues runs a Jira JQL search (Cloud /rest/api/3/search/jql or Server /rest/api/2/search).
func (j *JiraClient) ListIssues(ctx context.Context, filter ListFilter) (ListResult, error) {
	f := filter.Normalized()
	hdrs, err := j.headers()
	if err != nil {
		return ListResult{}, err
	}
	target := strings.TrimSpace(f.Target)
	if target == "" {
		target = strings.TrimSpace(j.src.Target)
	}
	jql := buildJiraJQL(target, f)
	fields := []string{"summary", "description", "status", "priority", "labels", "assignee", "reporter", "project", "created", "updated", "comment"}

	if j.src.JiraServer {
		startAt := (f.Page - 1) * f.PerPage
		var resp struct {
			StartAt    int            `json:"startAt"`
			MaxResults int            `json:"maxResults"`
			Total      int            `json:"total"`
			Issues     []jiraIssueRaw `json:"issues"`
		}
		_, err := doJSON(ctx, j.hc, ProviderJira, http.MethodPost, j.apiBase()+"/search", hdrs, map[string]any{
			"jql":        jql,
			"startAt":    startAt,
			"maxResults": f.PerPage,
			"fields":     fields,
		}, &resp)
		if err != nil {
			return ListResult{}, err
		}
		items := make([]Issue, 0, len(resp.Issues))
		for _, it := range resp.Issues {
			items = append(items, j.mapIssue(it))
		}
		totalPages := 1
		if resp.Total > 0 {
			totalPages = (resp.Total + f.PerPage - 1) / f.PerPage
		}
		return ListResult{Items: items, Page: f.Page, TotalPages: totalPages, HasMore: f.Page < totalPages}, nil
	}

	// Jira Cloud: POST /rest/api/3/search/jql
	payload := map[string]any{
		"jql":        jql,
		"maxResults": f.PerPage,
		"fields":     fields,
	}
	if f.Cursor != "" {
		payload["nextPageToken"] = f.Cursor
	}
	var resp struct {
		Issues        []jiraIssueRaw `json:"issues"`
		IsLast        bool           `json:"isLast"`
		NextPageToken string         `json:"nextPageToken"`
	}
	_, err = doJSON(ctx, j.hc, ProviderJira, http.MethodPost, j.apiBase()+"/search/jql", hdrs, payload, &resp)
	if err != nil {
		// Retry with bounded project list if Cloud rejects an unbounded JQL (400), mirroring Orca.
		var ae *APIError
		if errors.As(err, &ae) && ae.StatusCode == http.StatusBadRequest && strings.Contains(strings.ToLower(ae.Message), "unbounded") {
			if meta, mErr := j.ListMetadata(ctx, ""); mErr == nil && len(meta.Scopes) > 0 {
				var keys []string
				for _, sc := range meta.Scopes {
					if sc.Key != "" {
						keys = append(keys, fmt.Sprintf("%q", sc.Key))
					}
				}
				if len(keys) > 0 {
					payload["jql"] = fmt.Sprintf("project in (%s) AND (%s)", strings.Join(keys, ", "), strings.TrimSuffix(jql, " ORDER BY updated DESC")) + " ORDER BY updated DESC"
					_, err = doJSON(ctx, j.hc, ProviderJira, http.MethodPost, j.apiBase()+"/search/jql", hdrs, payload, &resp)
				}
			}
		}
		if err != nil {
			return ListResult{}, err
		}
	}
	items := make([]Issue, 0, len(resp.Issues))
	for _, it := range resp.Issues {
		items = append(items, j.mapIssue(it))
	}
	hasMore := !resp.IsLast && resp.NextPageToken != ""
	totalPages := f.Page
	if hasMore {
		totalPages = f.Page + 1
	}
	return ListResult{Items: items, Page: f.Page, TotalPages: totalPages, HasMore: hasMore, NextCursor: resp.NextPageToken}, nil
}

// GetIssue loads a Jira issue with comments and available transitions.
func (j *JiraClient) GetIssue(ctx context.Context, _ string, key string) (*Issue, error) {
	key = strings.TrimSpace(key)
	if key == "" {
		return nil, errors.New("缺少 Jira Issue Key")
	}
	hdrs, err := j.headers()
	if err != nil {
		return nil, err
	}
	endpoint := fmt.Sprintf("%s/issue/%s?expand=transitions", j.apiBase(), url.PathEscape(key))
	var raw jiraIssueRaw
	if _, err := doJSON(ctx, j.hc, ProviderJira, http.MethodGet, endpoint, hdrs, nil, &raw); err != nil {
		return nil, err
	}
	iss := j.mapIssue(raw)
	if len(iss.Transitions) == 0 {
		var trResp struct {
			Transitions []jiraTransitionRaw `json:"transitions"`
		}
		if _, err := doJSON(ctx, j.hc, ProviderJira, http.MethodGet,
			fmt.Sprintf("%s/issue/%s/transitions", j.apiBase(), url.PathEscape(key)), hdrs, nil, &trResp); err == nil {
			for _, tr := range trResp.Transitions {
				name := tr.To.Name
				if name == "" {
					name = tr.Name
				}
				iss.Transitions = append(iss.Transitions, StateOption{
					ID:       tr.ID,
					Name:     name,
					Category: jiraStatusCategory(tr.To.StatusCategory.Key),
				})
			}
		}
	}
	return &iss, nil
}

// CreateIssue creates a Jira issue.
func (j *JiraClient) CreateIssue(ctx context.Context, in CreateInput) (*Issue, error) {
	proj := strings.TrimSpace(in.Target)
	if proj == "" {
		proj = strings.TrimSpace(j.src.Target)
	}
	if proj == "" {
		return nil, errors.New("创建 Jira Issue 需要指定项目 Key（例如 PROJ）")
	}
	title := strings.TrimSpace(in.Title)
	if title == "" {
		return nil, errors.New("标题不能为空")
	}
	hdrs, err := j.headers()
	if err != nil {
		return nil, err
	}
	issueType := strings.TrimSpace(in.IssueType)
	if issueType == "" {
		issueType = "Task"
	}
	fields := map[string]any{
		"project":   map[string]any{"key": proj},
		"issuetype": map[string]any{"name": issueType},
		"summary":   title,
	}
	if strings.TrimSpace(in.Body) != "" {
		fields["description"] = j.bodyPayload(in.Body)
	}
	if len(in.Labels) > 0 {
		fields["labels"] = in.Labels
	}
	if len(in.Assignees) > 0 {
		fields["assignee"] = j.userRef(in.Assignees[0])
	}
	var created struct {
		ID  string `json:"id"`
		Key string `json:"key"`
	}
	if _, err := doJSON(ctx, j.hc, ProviderJira, http.MethodPost, j.apiBase()+"/issue", hdrs, map[string]any{"fields": fields}, &created); err != nil {
		return nil, err
	}
	if created.Key != "" {
		if full, err := j.GetIssue(ctx, proj, created.Key); err == nil {
			return full, nil
		}
	}
	return &Issue{
		ID:       created.ID,
		Key:      created.Key,
		Provider: ProviderJira,
		SourceID: j.src.ID,
		Repo:     proj,
		Title:    title,
		Body:     in.Body,
		URL:      j.siteBase() + "/browse/" + url.PathEscape(created.Key),
	}, nil
}

// UpdateIssue updates Jira summary, description, labels, assignee, and/or executes a transition.
func (j *JiraClient) UpdateIssue(ctx context.Context, target, key string, in UpdateInput) (*Issue, error) {
	key = strings.TrimSpace(key)
	if key == "" {
		return nil, errors.New("缺少 Jira Issue Key")
	}
	hdrs, err := j.headers()
	if err != nil {
		return nil, err
	}
	issueBase := fmt.Sprintf("%s/issue/%s", j.apiBase(), url.PathEscape(key))

	fields := map[string]any{}
	if in.Title != nil {
		fields["summary"] = *in.Title
	}
	if in.Body != nil {
		fields["description"] = j.bodyPayload(*in.Body)
	}
	if in.Labels != nil {
		fields["labels"] = *in.Labels
	}
	var labelOps []map[string]string
	if in.Labels == nil {
		for _, a := range in.AddLabels {
			if a = strings.TrimSpace(a); a != "" {
				labelOps = append(labelOps, map[string]string{"add": a})
			}
		}
		for _, r := range in.RemoveLabels {
			if r = strings.TrimSpace(r); r != "" {
				labelOps = append(labelOps, map[string]string{"remove": r})
			}
		}
	}
	if len(fields) > 0 || len(labelOps) > 0 {
		body := map[string]any{}
		if len(fields) > 0 {
			body["fields"] = fields
		}
		if len(labelOps) > 0 {
			body["update"] = map[string]any{"labels": labelOps}
		}
		if _, err := doJSON(ctx, j.hc, ProviderJira, http.MethodPut, issueBase, hdrs, body, nil); err != nil {
			return nil, err
		}
	}

	if in.Assignees != nil || len(in.AddAssignees) > 0 || len(in.RemoveAssignees) > 0 {
		nextID := ""
		if in.Assignees != nil {
			if len(*in.Assignees) > 0 {
				nextID = (*in.Assignees)[0]
			}
		} else if len(in.AddAssignees) > 0 {
			nextID = in.AddAssignees[0]
		}
		if _, err := doJSON(ctx, j.hc, ProviderJira, http.MethodPut, issueBase+"/assignee", hdrs, j.userRef(nextID), nil); err != nil {
			return nil, err
		}
	}

	transitionID := ""
	if in.TransitionID != nil && *in.TransitionID != "" {
		transitionID = *in.TransitionID
	} else if in.StateID != nil && *in.StateID != "" {
		transitionID = *in.StateID
	}
	if transitionID != "" {
		if _, err := doJSON(ctx, j.hc, ProviderJira, http.MethodPost, issueBase+"/transitions", hdrs, map[string]any{
			"transition": map[string]string{"id": transitionID},
		}, nil); err != nil {
			return nil, err
		}
	}

	return j.GetIssue(ctx, target, key)
}

// AddComment posts a comment on a Jira issue.
func (j *JiraClient) AddComment(ctx context.Context, _ string, key, body string) (*Comment, error) {
	key = strings.TrimSpace(key)
	body = strings.TrimSpace(body)
	if key == "" {
		return nil, errors.New("缺少 Jira Issue Key")
	}
	if body == "" {
		return nil, errors.New("评论内容不能为空")
	}
	hdrs, err := j.headers()
	if err != nil {
		return nil, err
	}
	endpoint := fmt.Sprintf("%s/issue/%s/comment", j.apiBase(), url.PathEscape(key))
	var created jiraCommentRaw
	if _, err := doJSON(ctx, j.hc, ProviderJira, http.MethodPost, endpoint, hdrs, map[string]any{
		"body": j.bodyPayload(body),
	}, &created); err != nil {
		return nil, err
	}
	return &Comment{
		ID:        created.ID,
		Author:    created.Author.toUser(j.src.JiraServer),
		Body:      ADFToMarkdown(created.Body),
		CreatedAt: parseTime(created.Created),
		UpdatedAt: parseTime(created.Updated),
	}, nil
}

// ListMetadata fetches Jira projects, assignable users, and issue types.
func (j *JiraClient) ListMetadata(ctx context.Context, target string) (Metadata, error) {
	hdrs, err := j.headers()
	if err != nil {
		return Metadata{}, err
	}
	var meta Metadata
	var projects []struct {
		ID   string `json:"id"`
		Key  string `json:"key"`
		Name string `json:"name"`
	}
	if _, err := doJSON(ctx, j.hc, ProviderJira, http.MethodGet, j.apiBase()+"/project", hdrs, nil, &projects); err == nil {
		for _, p := range projects {
			meta.Scopes = append(meta.Scopes, TeamOrProject{ID: p.ID, Key: p.Key, Name: p.Name})
		}
	}
	proj := strings.TrimSpace(target)
	if proj == "" {
		proj = strings.TrimSpace(j.src.Target)
	}
	if proj != "" {
		var users []jiraUser
		if _, err := doJSON(ctx, j.hc, ProviderJira, http.MethodGet,
			j.apiBase()+"/user/assignable/search?project="+url.QueryEscape(proj)+"&maxResults=50", hdrs, nil, &users); err == nil {
			for _, u := range users {
				meta.Assignees = append(meta.Assignees, u.toUser(j.src.JiraServer))
			}
		}
	}
	var types []struct {
		ID      string `json:"id"`
		Name    string `json:"name"`
		Subtask bool   `json:"subtask"`
	}
	if _, err := doJSON(ctx, j.hc, ProviderJira, http.MethodGet, j.apiBase()+"/issuetype", hdrs, nil, &types); err == nil {
		seen := map[string]bool{}
		for _, t := range types {
			if t.Subtask || seen[t.Name] {
				continue
			}
			seen[t.Name] = true
			meta.IssueTypes = append(meta.IssueTypes, IssueTypeOption{ID: t.ID, Name: t.Name})
		}
	}
	return meta, nil
}
