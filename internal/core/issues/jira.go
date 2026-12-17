package issues

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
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

func (j *JiraClient) toComment(c jiraCommentRaw) Comment {
	return Comment{
		ID:        c.ID,
		Author:    c.Author.toUser(j.src.JiraServer),
		Body:      ADFToMarkdown(c.Body),
		CreatedAt: parseTime(c.Created),
		UpdatedAt: parseTime(c.Updated),
	}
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
			iss.Comments = append(iss.Comments, j.toComment(c))
		}
		if len(iss.Comments) > iss.CommentsCount {
			iss.CommentsCount = len(iss.Comments)
		}
	}
	iss.Transitions = jiraTransitions(raw.Transitions)
	return iss
}

// jiraTransitions are the moves an issue can make now, each named by the state
// it leads to; two that lead to the same state say which move each is.
func jiraTransitions(raw []jiraTransitionRaw) []StateOption {
	to := map[string]int{}
	for _, tr := range raw {
		to[tr.To.Name]++
	}
	var out []StateOption
	for _, tr := range raw {
		name := tr.To.Name
		switch {
		case name == "":
			name = tr.Name
		case to[name] > 1 && tr.Name != name:
			name += "（" + tr.Name + "）"
		}
		out = append(out, StateOption{ID: tr.ID, Name: name, Category: jiraStatusCategory(tr.To.StatusCategory.Key)})
	}
	return out
}

var (
	// jqlClause is a JQL field, an operator and a value: what tells a query
	// from words to search for, which may well hold "and" or an equals sign.
	jqlClause = regexp.MustCompile(`(?i)(^|[\s(])("[^"]+"|cf\[\d+\]|project|status|statusCategory|assignee|reporter|creator|labels|priority|key|issuekey|id|text|summary|description|comment|environment|created|updated|due|duedate|resolution|resolved|resolutiondate|sprint|parent|type|issuetype|component|fixVersion|affectedVersion|watcher|voter|filter|category|level)\s*(!?=|!?~|[<>]=?|\s(not\s+)?in\s*\(|\sin\s+\w+\(\)|\sis\s+(not\s+)?(empty|null)\b|\swas\s|\schanged\b)`)
	jqlOrder  = regexp.MustCompile(`(?i)(^|\s)order\s+by\s`)
	jiraKey   = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_]*-\d+$`)
)

func looksLikeJQL(q string) bool {
	return jqlClause.MatchString(q) || strings.HasPrefix(strings.ToLower(strings.TrimSpace(q)), "order by ")
}

func jqlQuote(s string) string {
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(s) + `"`
}

// jiraQuery is the JQL of a filter, as its conditions and its order: the page's
// filters and what the user typed all hold together, whether that is words or
// JQL of their own.
func jiraQuery(target string, f ListFilter) (where, order string) {
	order = "updated DESC"
	var clauses []string
	if target != "" {
		clauses = append(clauses, "project = "+jqlQuote(target))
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
		clauses = append(clauses, "assignee = "+jqlQuote(f.Assignee))
	}
	if f.Label != "" {
		clauses = append(clauses, "labels = "+jqlQuote(f.Label))
	}
	switch q := f.Query; {
	case q == "":
	case looksLikeJQL(q):
		if at := jqlOrder.FindStringIndex(q); at != nil {
			order = strings.TrimSpace(q[at[1]:])
			q = strings.TrimSpace(q[:at[0]])
		}
		if q != "" {
			clauses = append(clauses, "("+q+")")
		}
	case jiraKey.MatchString(q):
		// A key that is not one is an error to Jira, so words never ask by key.
		clauses = append(clauses, "key = "+jqlQuote(strings.ToUpper(q)))
	default:
		clauses = append(clauses, fmt.Sprintf("(summary ~ %s OR description ~ %s)", jqlQuote(q), jqlQuote(q)))
	}
	return strings.Join(clauses, " AND "), order
}

func joinJQL(where, order string) string {
	return strings.TrimSpace(where + " ORDER BY " + order)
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
	where, order := jiraQuery(target, f)
	jql := joinJQL(where, order)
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
		// Cloud refuses a query with no bound, which asking for every open
		// issue is: bound it by the projects the user sees.
		var ae *APIError
		if errors.As(err, &ae) && ae.StatusCode == http.StatusBadRequest && strings.Contains(strings.ToLower(ae.Message), "unbounded") {
			projects, pErr := j.projects(ctx, hdrs)
			if pErr != nil {
				return ListResult{}, pErr
			}
			if len(projects) > 0 {
				keys := make([]string, 0, len(projects))
				for _, p := range projects {
					keys = append(keys, jqlQuote(p.Key))
				}
				bound := "project in (" + strings.Join(keys, ", ") + ")"
				if where != "" {
					bound += " AND " + where
				}
				payload["jql"] = joinJQL(bound, order)
				_, err = doJSON(ctx, j.hc, ProviderJira, http.MethodPost, j.apiBase()+"/search/jql", hdrs, payload, &resp)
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
	return ListResult{Items: items, Page: f.Page, HasMore: hasMore, NextCursor: resp.NextPageToken}, nil
}

// jiraAll reads every page of the list at endpoint, which is either the bare
// array Server gives, or a page object whose records are under one of keys.
func jiraAll[T any](ctx context.Context, j *JiraClient, hdrs map[string]string, endpoint string, q url.Values, keys ...string) ([]T, bool, error) {
	const size = 100
	startAt := 0
	return allPages(func(int) ([]T, bool, error) {
		v := url.Values{"startAt": {strconv.Itoa(startAt)}, "maxResults": {strconv.Itoa(size)}}
		for k := range q {
			v.Set(k, q.Get(k))
		}
		var body json.RawMessage
		if _, err := doJSON(ctx, j.hc, ProviderJira, http.MethodGet, endpoint+"?"+v.Encode(), hdrs, nil, &body); err != nil {
			return nil, false, err
		}
		var items []T
		if bytes.HasPrefix(bytes.TrimSpace(body), []byte("[")) {
			if err := json.Unmarshal(body, &items); err != nil {
				return nil, false, err
			}
			// The users of a range who may not be assigned are left out of
			// it, so only an empty page is the end.
			startAt += size
			return items, len(items) > 0, nil
		}
		var page map[string]json.RawMessage
		if err := json.Unmarshal(body, &page); err != nil {
			return nil, false, fmt.Errorf("Jira 返回的 JSON 无法解析：%w", err)
		}
		for _, k := range keys {
			if raw, ok := page[k]; ok {
				if err := json.Unmarshal(raw, &items); err != nil {
					return nil, false, err
				}
				break
			}
		}
		startAt += len(items)
		var last bool
		if raw, ok := page["isLast"]; ok && json.Unmarshal(raw, &last) == nil {
			return items, !last, nil
		}
		var total int
		if raw, ok := page["total"]; ok && json.Unmarshal(raw, &total) == nil {
			return items, startAt < total, nil
		}
		return items, len(items) >= size, nil
	})
}

// projects are the projects the user sees.
func (j *JiraClient) projects(ctx context.Context, hdrs map[string]string) ([]TeamOrProject, error) {
	if j.src.JiraServer { // the whole list in one answer
		var all []TeamOrProject
		_, err := doJSON(ctx, j.hc, ProviderJira, http.MethodGet, j.apiBase()+"/project", hdrs, nil, &all)
		return all, err
	}
	all, _, err := jiraAll[TeamOrProject](ctx, j, hdrs, j.apiBase()+"/project/search", nil, "values")
	return all, err
}

// assignable are the users an issue in scope (an issueKey or a project) can be
// given to, those matching query when it is not "".
func (j *JiraClient) assignable(ctx context.Context, hdrs map[string]string, scope, value, query string) ([]User, error) {
	q := url.Values{scope: {value}}
	if query != "" {
		// Server filters by username; query is Cloud's.
		if j.src.JiraServer {
			q.Set("username", query)
		} else {
			q.Set("query", query)
		}
	}
	raw, _, err := jiraAll[jiraUser](ctx, j, hdrs, j.apiBase()+"/user/assignable/search", q)
	users := make([]User, 0, len(raw))
	for _, u := range raw {
		users = append(users, u.toUser(j.src.JiraServer))
	}
	return users, err
}

// resolveUser turns what the user typed (a name, an email or an account ID)
// into the ID Jira assigns by.
func (j *JiraClient) resolveUser(ctx context.Context, hdrs map[string]string, scope, value, q string) (string, error) {
	users, err := j.assignable(ctx, hdrs, scope, value, "")
	if err != nil {
		return "", err
	}
	u, err := pickUser(users, q)
	if err == nil {
		return u.ID, nil
	}
	// Cloud hides most emails from the list yet still finds people by them.
	found, sErr := j.assignable(ctx, hdrs, scope, value, strings.TrimPrefix(strings.TrimSpace(q), "@"))
	if sErr == nil && len(found) == 1 && strings.Contains(q, "@") {
		return found[0].ID, nil
	}
	return "", err
}

// issueTypes are the types an issue of project can be created as, without the
// sub-task ones, which need a parent.
func (j *JiraClient) issueTypes(ctx context.Context, hdrs map[string]string, project string) ([]IssueTypeOption, error) {
	type rawType struct {
		ID      string `json:"id"`
		Name    string `json:"name"`
		Subtask bool   `json:"subtask"`
	}
	raw, _, err := jiraAll[rawType](ctx, j, hdrs, fmt.Sprintf("%s/issue/createmeta/%s/issuetypes", j.apiBase(), url.PathEscape(project)), nil, "issueTypes", "values")
	var out []IssueTypeOption
	for _, t := range raw {
		if !t.Subtask {
			out = append(out, IssueTypeOption{ID: t.ID, Name: t.Name})
		}
	}
	return out, err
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
	// An issue's answer holds its first comments only.
	if n := len(iss.Comments); n < iss.CommentsCount || raw.Fields.Comment == nil {
		rest, cut, err := jiraAll[jiraCommentRaw](ctx, j, hdrs, fmt.Sprintf("%s/issue/%s/comment", j.apiBase(), url.PathEscape(key)), nil, "comments")
		if err == nil || len(rest) > n {
			iss.Comments = nil
			for _, c := range rest {
				iss.Comments = append(iss.Comments, j.toComment(c))
			}
		}
		iss.CommentsCount = max(iss.CommentsCount, len(iss.Comments))
		iss.CommentsNote = commentsNote(len(iss.Comments), cut, err)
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
	// The types a project has, and what they are called, are its own.
	types, err := j.issueTypes(ctx, hdrs, proj)
	if err != nil {
		return nil, fmt.Errorf("读取项目 %s 的 Issue 类型失败：%w", proj, err)
	}
	if len(types) == 0 {
		return nil, fmt.Errorf("项目 %s 没有可以新建的 Issue 类型", proj)
	}
	issueType := types[0]
	if want := strings.TrimSpace(in.IssueType); want != "" {
		at := slices.IndexFunc(types, func(t IssueTypeOption) bool { return t.ID == want || strings.EqualFold(t.Name, want) })
		if at < 0 {
			names := make([]string, 0, len(types))
			for _, t := range types {
				names = append(names, t.Name)
			}
			return nil, fmt.Errorf("项目 %s 没有「%s」类型，可用：%s", proj, want, strings.Join(names, "、"))
		}
		issueType = types[at]
	}
	fields := map[string]any{
		"project":   map[string]any{"key": proj},
		"issuetype": map[string]any{"id": issueType.ID},
		"summary":   title,
	}
	if strings.TrimSpace(in.Body) != "" {
		fields["description"] = j.bodyPayload(in.Body)
	}
	if len(in.Labels) > 0 {
		fields["labels"] = in.Labels
	}
	if len(in.Assignees) > 0 {
		if len(in.Assignees) > 1 {
			return nil, errors.New("Jira 的 Issue 只能有一位负责人")
		}
		id, err := j.resolveUser(ctx, hdrs, "project", proj, in.Assignees[0])
		if err != nil {
			return nil, err
		}
		fields["assignee"] = j.userRef(id)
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

	// Who it goes to is found before anything is written, so that a wrong name
	// changes nothing.
	assign, assignee := false, ""
	var want []string
	switch {
	case in.Assignees != nil:
		assign, want = true, *in.Assignees
	case len(in.AddAssignees) > 0:
		assign, want = true, in.AddAssignees
	case len(in.RemoveAssignees) > 0:
		assign = true
	}
	if len(want) > 0 {
		if assignee, err = j.resolveUser(ctx, hdrs, "issueKey", key, want[len(want)-1]); err != nil {
			return nil, err
		}
	}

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

	if assign {
		if _, err := doJSON(ctx, j.hc, ProviderJira, http.MethodPut, issueBase+"/assignee", hdrs, j.userRef(assignee), nil); err != nil {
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
	c := j.toComment(created)
	return &c, nil
}

// ListMetadata fetches the projects, and for one project its assignable users
// and issue types, and the labels in use.
func (j *JiraClient) ListMetadata(ctx context.Context, target string) (Metadata, error) {
	hdrs, err := j.headers()
	if err != nil {
		return Metadata{}, err
	}
	var meta Metadata
	if meta.Scopes, err = j.projects(ctx, hdrs); err != nil {
		return Metadata{}, err
	}
	proj := strings.TrimSpace(target)
	if proj == "" {
		proj = strings.TrimSpace(j.src.Target)
	}
	var errL, errU error
	if proj != "" {
		meta.Assignees, errU = j.assignable(ctx, hdrs, "project", proj, "")
		// Creating reads the types again and says what is wrong with them.
		meta.IssueTypes, _ = j.issueTypes(ctx, hdrs, proj)
	}
	if !j.src.JiraServer { // Server has no list of labels
		var names []string
		names, _, errL = jiraAll[string](ctx, j, hdrs, j.apiBase()+"/label", url.Values{"maxResults": {"1000"}}, "values")
		for _, n := range names {
			meta.Labels = append(meta.Labels, Label{Name: n})
		}
	}
	meta.Note = metaNote(errL, errU)
	return meta, nil
}
