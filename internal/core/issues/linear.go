package issues

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
)

// LinearClient talks to Linear's GraphQL API.
type LinearClient struct {
	src   SourceConfig
	creds Credentials
	hc    *http.Client
}

func (l *LinearClient) endpoint() string {
	b := strings.TrimRight(l.src.EffectiveBaseURL(), "/")
	if b == "" {
		return "https://api.linear.app/graphql"
	}
	return b
}

func (l *LinearClient) doGraphQL(ctx context.Context, query string, vars map[string]any, out any) error {
	tok := strings.TrimSpace(l.creds.Token)
	if tok == "" {
		return errors.New("未配置 Linear API 密钥，请在「来源设置」中填写")
	}
	hdrs := map[string]string{
		"Authorization": tok,
	}
	var resp struct {
		Data   json.RawMessage `json:"data"`
		Errors []struct {
			Message string `json:"message"`
		} `json:"errors"`
	}
	if _, err := doJSON(ctx, l.hc, ProviderLinear, http.MethodPost, l.endpoint(), hdrs, map[string]any{
		"query":     query,
		"variables": vars,
	}, &resp); err != nil {
		return err
	}
	if len(resp.Errors) > 0 {
		msgs := make([]string, 0, len(resp.Errors))
		for _, e := range resp.Errors {
			if e.Message != "" {
				msgs = append(msgs, e.Message)
			}
		}
		return &APIError{Provider: ProviderLinear, Message: strings.Join(msgs, "；")}
	}
	if out != nil && len(resp.Data) > 0 {
		if err := json.Unmarshal(resp.Data, out); err != nil {
			return fmt.Errorf("解析 Linear GraphQL 响应失败：%w", err)
		}
	}
	return nil
}

type linearIssueNode struct {
	ID          string `json:"id"`
	Identifier  string `json:"identifier"`
	Number      int    `json:"number"`
	Title       string `json:"title"`
	Description string `json:"description"`
	URL         string `json:"url"`
	Priority    int    `json:"priority"`
	CreatedAt   string `json:"createdAt"`
	UpdatedAt   string `json:"updatedAt"`
	State       *struct {
		ID    string `json:"id"`
		Name  string `json:"name"`
		Type  string `json:"type"`
		Color string `json:"color"`
	} `json:"state"`
	Team *struct {
		ID     string `json:"id"`
		Key    string `json:"key"`
		Name   string `json:"name"`
		States *struct {
			Nodes []struct {
				ID    string `json:"id"`
				Name  string `json:"name"`
				Type  string `json:"type"`
				Color string `json:"color"`
			} `json:"nodes"`
		} `json:"states"`
	} `json:"team"`
	Creator *struct {
		ID          string `json:"id"`
		DisplayName string `json:"displayName"`
		Name        string `json:"name"`
		Email       string `json:"email"`
		AvatarURL   string `json:"avatarUrl"`
	} `json:"creator"`
	Assignee *struct {
		ID          string `json:"id"`
		DisplayName string `json:"displayName"`
		Name        string `json:"name"`
		Email       string `json:"email"`
		AvatarURL   string `json:"avatarUrl"`
	} `json:"assignee"`
	Labels *struct {
		Nodes []struct {
			ID    string `json:"id"`
			Name  string `json:"name"`
			Color string `json:"color"`
		} `json:"nodes"`
	} `json:"labels"`
	Comments *struct {
		Nodes []struct {
			ID        string `json:"id"`
			Body      string `json:"body"`
			URL       string `json:"url"`
			CreatedAt string `json:"createdAt"`
			UpdatedAt string `json:"updatedAt"`
			User      *struct {
				ID          string `json:"id"`
				DisplayName string `json:"displayName"`
				Name        string `json:"name"`
				AvatarURL   string `json:"avatarUrl"`
			} `json:"user"`
		} `json:"nodes"`
	} `json:"comments"`
}

func linearStateCategory(stType string) string {
	switch strings.ToLower(strings.TrimSpace(stType)) {
	case "completed", "canceled", "cancelled":
		return "closed"
	case "started":
		return "in_progress"
	default:
		return "open"
	}
}

func linearPriorityLabel(p int) string {
	switch p {
	case 1:
		return "紧急"
	case 2:
		return "高"
	case 3:
		return "中"
	case 4:
		return "低"
	default:
		return ""
	}
}

func (l *LinearClient) mapIssue(n linearIssueNode) Issue {
	iss := Issue{
		ID:        n.ID,
		Key:       n.Identifier,
		Number:    n.Number,
		Provider:  ProviderLinear,
		SourceID:  l.src.ID,
		Title:     n.Title,
		Body:      n.Description,
		Priority:  linearPriorityLabel(n.Priority),
		URL:       n.URL,
		CreatedAt: parseTime(n.CreatedAt),
		UpdatedAt: parseTime(n.UpdatedAt),
	}
	if n.State != nil {
		iss.State = n.State.Name
		iss.StateID = n.State.ID
		iss.StateCategory = linearStateCategory(n.State.Type)
	}
	if n.Team != nil {
		iss.Repo = n.Team.Key
		iss.TeamID = n.Team.ID
		if n.Team.States != nil {
			for _, st := range n.Team.States.Nodes {
				iss.Transitions = append(iss.Transitions, StateOption{
					ID:       st.ID,
					Name:     st.Name,
					Category: linearStateCategory(st.Type),
					Color:    strings.TrimPrefix(st.Color, "#"),
				})
			}
		}
	}
	if n.Creator != nil {
		name := n.Creator.DisplayName
		if name == "" {
			name = n.Creator.Name
		}
		iss.Author = User{ID: n.Creator.ID, Login: n.Creator.DisplayName, Name: name, Email: n.Creator.Email, Avatar: n.Creator.AvatarURL}
	}
	if n.Assignee != nil {
		name := n.Assignee.DisplayName
		if name == "" {
			name = n.Assignee.Name
		}
		iss.Assignees = []User{{ID: n.Assignee.ID, Login: n.Assignee.DisplayName, Name: name, Email: n.Assignee.Email, Avatar: n.Assignee.AvatarURL}}
	}
	if n.Labels != nil {
		for _, lb := range n.Labels.Nodes {
			iss.Labels = append(iss.Labels, Label{ID: lb.ID, Name: lb.Name, Color: strings.TrimPrefix(lb.Color, "#")})
		}
	}
	if n.Comments != nil {
		for _, c := range n.Comments.Nodes {
			var u User
			if c.User != nil {
				name := c.User.DisplayName
				if name == "" {
					name = c.User.Name
				}
				u = User{ID: c.User.ID, Login: c.User.DisplayName, Name: name, Avatar: c.User.AvatarURL}
			}
			iss.Comments = append(iss.Comments, Comment{
				ID:        c.ID,
				Author:    u,
				Body:      c.Body,
				URL:       c.URL,
				CreatedAt: parseTime(c.CreatedAt),
				UpdatedAt: parseTime(c.UpdatedAt),
			})
		}
		iss.CommentsCount = len(iss.Comments)
	}
	return iss
}

const linearIssueFields = `
  id
  identifier
  number
  title
  description
  url
  priority
  createdAt
  updatedAt
  state { id name type color }
  team { id key name }
  creator { id displayName name email avatarUrl }
  assignee { id displayName name email avatarUrl }
  labels(first: 25) { nodes { id name color } }
`

// ListIssues lists or searches Linear issues.
func (l *LinearClient) ListIssues(ctx context.Context, filter ListFilter) (ListResult, error) {
	f := filter.Normalized()
	target := strings.TrimSpace(f.Target)
	if target == "" {
		target = strings.TrimSpace(l.src.Target)
	}

	if f.Query != "" {
		const searchQ = `
query($term: String!, $first: Int) {
  searchIssues(term: $term, first: $first) {
    nodes {` + linearIssueFields + `}
  }
}`
		var data struct {
			SearchIssues struct {
				Nodes []linearIssueNode `json:"nodes"`
			} `json:"searchIssues"`
		}
		if err := l.doGraphQL(ctx, searchQ, map[string]any{"term": f.Query, "first": f.PerPage}, &data); err != nil {
			return ListResult{}, err
		}
		var items []Issue
		for _, n := range data.SearchIssues.Nodes {
			iss := l.mapIssue(n)
			if target != "" && !strings.EqualFold(iss.Repo, target) && !strings.EqualFold(iss.TeamID, target) {
				continue
			}
			if f.State == "open" && iss.IsClosed() {
				continue
			}
			if f.State == "closed" && !iss.IsClosed() {
				continue
			}
			items = append(items, iss)
		}
		return ListResult{Items: items, Page: 1, TotalPages: 1}, nil
	}

	issueFilter := map[string]any{}
	if target != "" {
		if len(target) > 10 && strings.Contains(target, "-") {
			issueFilter["team"] = map[string]any{"id": map[string]any{"eq": target}}
		} else {
			issueFilter["team"] = map[string]any{"key": map[string]any{"eqIgnoreCase": target}}
		}
	}
	switch f.State {
	case "open":
		issueFilter["state"] = map[string]any{"type": map[string]any{"nin": []string{"completed", "canceled"}}}
	case "closed":
		issueFilter["state"] = map[string]any{"type": map[string]any{"in": []string{"completed", "canceled"}}}
	}
	if f.Assignee == "@me" {
		issueFilter["assignee"] = map[string]any{"isMe": map[string]any{"eq": true}}
	} else if f.Assignee != "" {
		issueFilter["assignee"] = map[string]any{"displayName": map[string]any{"containsIgnoreCase": f.Assignee}}
	}
	if f.Label != "" {
		issueFilter["labels"] = map[string]any{"name": map[string]any{"eqIgnoreCase": f.Label}}
	}

	const listQ = `
query($first: Int, $after: String, $filter: IssueFilter) {
  issues(first: $first, after: $after, filter: $filter, orderBy: updatedAt) {
    nodes {` + linearIssueFields + `}
    pageInfo { hasNextPage endCursor }
  }
}`
	vars := map[string]any{"first": f.PerPage}
	if f.Cursor != "" {
		vars["after"] = f.Cursor
	}
	if len(issueFilter) > 0 {
		vars["filter"] = issueFilter
	}
	var data struct {
		Issues struct {
			Nodes    []linearIssueNode `json:"nodes"`
			PageInfo struct {
				HasNextPage bool   `json:"hasNextPage"`
				EndCursor   string `json:"endCursor"`
			} `json:"pageInfo"`
		} `json:"issues"`
	}
	if err := l.doGraphQL(ctx, listQ, vars, &data); err != nil {
		return ListResult{}, err
	}
	items := make([]Issue, 0, len(data.Issues.Nodes))
	for _, n := range data.Issues.Nodes {
		items = append(items, l.mapIssue(n))
	}
	totalPages := f.Page
	if data.Issues.PageInfo.HasNextPage {
		totalPages = f.Page + 1
	}
	return ListResult{
		Items:      items,
		Page:       f.Page,
		TotalPages: totalPages,
		HasMore:    data.Issues.PageInfo.HasNextPage,
		NextCursor: data.Issues.PageInfo.EndCursor,
	}, nil
}

// GetIssue loads one Linear issue by UUID or identifier (e.g. ENG-42), including comments and team workflow states.
func (l *LinearClient) GetIssue(ctx context.Context, _ string, key string) (*Issue, error) {
	key = strings.TrimSpace(key)
	if key == "" {
		return nil, errors.New("缺少 Linear Issue ID")
	}
	const detailQ = `
query($id: String!) {
  issue(id: $id) {
    ` + linearIssueFields + `
    team {
      id
      key
      name
      states { nodes { id name type color } }
    }
    comments(first: 50) {
      nodes {
        id
        body
        url
        createdAt
        updatedAt
        user { id displayName name avatarUrl }
      }
    }
  }
}`
	var data struct {
		Issue *linearIssueNode `json:"issue"`
	}
	if err := l.doGraphQL(ctx, detailQ, map[string]any{"id": key}, &data); err != nil {
		return nil, err
	}
	if data.Issue == nil {
		return nil, fmt.Errorf("未找到 Linear Issue %s", key)
	}
	iss := l.mapIssue(*data.Issue)
	return &iss, nil
}

func (l *LinearClient) resolveTeamID(ctx context.Context, target string) (string, Metadata, error) {
	meta, err := l.ListMetadata(ctx, target)
	if err != nil {
		return "", Metadata{}, err
	}
	target = strings.TrimSpace(target)
	if target == "" {
		target = strings.TrimSpace(l.src.Target)
	}
	for _, sc := range meta.Scopes {
		if strings.EqualFold(sc.ID, target) || strings.EqualFold(sc.Key, target) || strings.EqualFold(sc.Name, target) {
			return sc.ID, meta, nil
		}
	}
	if target == "" && len(meta.Scopes) > 0 {
		return meta.Scopes[0].ID, meta, nil
	}
	if target != "" {
		return target, meta, nil
	}
	return "", meta, errors.New("未找到可用的 Linear 团队，请先在目标中填写团队 Key")
}

// CreateIssue creates a Linear issue.
func (l *LinearClient) CreateIssue(ctx context.Context, in CreateInput) (*Issue, error) {
	title := strings.TrimSpace(in.Title)
	if title == "" {
		return nil, errors.New("标题不能为空")
	}
	teamID, meta, err := l.resolveTeamID(ctx, in.Target)
	if err != nil {
		return nil, err
	}
	input := map[string]any{
		"teamId": teamID,
		"title":  title,
	}
	if strings.TrimSpace(in.Body) != "" {
		input["description"] = in.Body
	}
	if in.StateID != "" {
		input["stateId"] = in.StateID
	}
	if len(in.Assignees) > 0 {
		if id := matchUserID(meta.Assignees, in.Assignees[0]); id != "" {
			input["assigneeId"] = id
		}
	}
	if len(in.Labels) > 0 {
		if ids := matchLabelIDs(meta.Labels, in.Labels); len(ids) > 0 {
			input["labelIds"] = ids
		}
	}
	const mut = `
mutation($input: IssueCreateInput!) {
  issueCreate(input: $input) {
    success
    issue {` + linearIssueFields + `}
  }
}`
	var data struct {
		IssueCreate struct {
			Success bool             `json:"success"`
			Issue   *linearIssueNode `json:"issue"`
		} `json:"issueCreate"`
	}
	if err := l.doGraphQL(ctx, mut, map[string]any{"input": input}, &data); err != nil {
		return nil, err
	}
	if !data.IssueCreate.Success || data.IssueCreate.Issue == nil {
		return nil, errors.New("创建 Linear Issue 失败")
	}
	iss := l.mapIssue(*data.IssueCreate.Issue)
	return &iss, nil
}

// UpdateIssue updates state, assignee, labels, title, or description on a Linear issue.
func (l *LinearClient) UpdateIssue(ctx context.Context, target, key string, in UpdateInput) (*Issue, error) {
	cur, err := l.GetIssue(ctx, target, key)
	if err != nil {
		return nil, err
	}
	meta, _ := l.ListMetadata(ctx, cur.Repo)
	input := map[string]any{}
	if in.Title != nil {
		input["title"] = *in.Title
	}
	if in.Body != nil {
		input["description"] = *in.Body
	}
	if in.StateID != nil && *in.StateID != "" {
		input["stateId"] = *in.StateID
	} else if in.State != nil && *in.State != "" {
		want := strings.ToLower(strings.TrimSpace(*in.State))
		for _, st := range cur.Transitions {
			if strings.EqualFold(st.ID, want) || strings.EqualFold(st.Name, want) ||
				(want == "closed" && st.Category == "closed") ||
				(want == "open" && st.Category != "closed") {
				input["stateId"] = st.ID
				break
			}
		}
	}
	if in.Assignees != nil || len(in.AddAssignees) > 0 || len(in.RemoveAssignees) > 0 {
		var curHandles []string
		for _, a := range cur.Assignees {
			curHandles = append(curHandles, a.Handle())
		}
		next := applyStringListDelta(curHandles, in.Assignees, in.AddAssignees, in.RemoveAssignees)
		if len(next) == 0 {
			input["assigneeId"] = nil
		} else {
			if id := matchUserID(meta.Assignees, next[len(next)-1]); id != "" {
				input["assigneeId"] = id
			}
		}
	}
	if in.Labels != nil || len(in.AddLabels) > 0 || len(in.RemoveLabels) > 0 {
		var curNames []string
		for _, lb := range cur.Labels {
			curNames = append(curNames, lb.Name)
		}
		next := applyStringListDelta(curNames, in.Labels, in.AddLabels, in.RemoveLabels)
		input["labelIds"] = matchLabelIDs(meta.Labels, next)
	}
	const mut = `
mutation($id: String!, $input: IssueUpdateInput!) {
  issueUpdate(id: $id, input: $input) {
    success
    issue {` + linearIssueFields + `}
  }
}`
	var data struct {
		IssueUpdate struct {
			Success bool             `json:"success"`
			Issue   *linearIssueNode `json:"issue"`
		} `json:"issueUpdate"`
	}
	if err := l.doGraphQL(ctx, mut, map[string]any{"id": cur.ID, "input": input}, &data); err != nil {
		return nil, err
	}
	if !data.IssueUpdate.Success || data.IssueUpdate.Issue == nil {
		return nil, errors.New("更新 Linear Issue 失败")
	}
	iss := l.mapIssue(*data.IssueUpdate.Issue)
	iss.Transitions = cur.Transitions
	return &iss, nil
}

// AddComment posts a comment on a Linear issue.
func (l *LinearClient) AddComment(ctx context.Context, target, key, body string) (*Comment, error) {
	body = strings.TrimSpace(body)
	if body == "" {
		return nil, errors.New("评论内容不能为空")
	}
	issueID := strings.TrimSpace(key)
	// Linear commentCreate accepts UUID or identifier; resolve UUID if identifier given.
	if cur, err := l.GetIssue(ctx, target, issueID); err == nil && cur.ID != "" {
		issueID = cur.ID
	}
	const mut = `
mutation($input: CommentCreateInput!) {
  commentCreate(input: $input) {
    success
    comment {
      id
      body
      url
      createdAt
      updatedAt
      user { id displayName name avatarUrl }
    }
  }
}`
	var data struct {
		CommentCreate struct {
			Success bool `json:"success"`
			Comment *struct {
				ID        string `json:"id"`
				Body      string `json:"body"`
				URL       string `json:"url"`
				CreatedAt string `json:"createdAt"`
				UpdatedAt string `json:"updatedAt"`
				User      *struct {
					ID          string `json:"id"`
					DisplayName string `json:"displayName"`
					Name        string `json:"name"`
					AvatarURL   string `json:"avatarUrl"`
				} `json:"user"`
			} `json:"comment"`
		} `json:"commentCreate"`
	}
	if err := l.doGraphQL(ctx, mut, map[string]any{
		"input": map[string]any{"issueId": issueID, "body": body},
	}, &data); err != nil {
		return nil, err
	}
	if !data.CommentCreate.Success || data.CommentCreate.Comment == nil {
		return nil, errors.New("发表 Linear 评论失败")
	}
	c := data.CommentCreate.Comment
	var u User
	if c.User != nil {
		name := c.User.DisplayName
		if name == "" {
			name = c.User.Name
		}
		u = User{ID: c.User.ID, Login: c.User.DisplayName, Name: name, Avatar: c.User.AvatarURL}
	}
	return &Comment{
		ID:        c.ID,
		Author:    u,
		Body:      c.Body,
		URL:       c.URL,
		CreatedAt: parseTime(c.CreatedAt),
		UpdatedAt: parseTime(c.UpdatedAt),
	}, nil
}

// ListMetadata fetches Linear teams, workflow states, labels, and members.
func (l *LinearClient) ListMetadata(ctx context.Context, target string) (Metadata, error) {
	const metaQ = `
query {
  viewer { id displayName name email avatarUrl }
  teams(first: 50) {
    nodes {
      id
      key
      name
      states { nodes { id name type color } }
      labels(first: 100) { nodes { id name color } }
      members(first: 100) { nodes { id displayName name email avatarUrl } }
    }
  }
}`
	var data struct {
		Viewer *struct {
			ID          string `json:"id"`
			DisplayName string `json:"displayName"`
			Name        string `json:"name"`
			Email       string `json:"email"`
			AvatarURL   string `json:"avatarUrl"`
		} `json:"viewer"`
		Teams struct {
			Nodes []struct {
				ID     string `json:"id"`
				Key    string `json:"key"`
				Name   string `json:"name"`
				States struct {
					Nodes []struct {
						ID    string `json:"id"`
						Name  string `json:"name"`
						Type  string `json:"type"`
						Color string `json:"color"`
					} `json:"nodes"`
				} `json:"states"`
				Labels struct {
					Nodes []struct {
						ID    string `json:"id"`
						Name  string `json:"name"`
						Color string `json:"color"`
					} `json:"nodes"`
				} `json:"labels"`
				Members struct {
					Nodes []struct {
						ID          string `json:"id"`
						DisplayName string `json:"displayName"`
						Name        string `json:"name"`
						Email       string `json:"email"`
						AvatarURL   string `json:"avatarUrl"`
					} `json:"nodes"`
				} `json:"members"`
			} `json:"nodes"`
		} `json:"teams"`
	}
	if err := l.doGraphQL(ctx, metaQ, nil, &data); err != nil {
		return Metadata{}, err
	}
	var meta Metadata
	if data.Viewer != nil {
		meta.CurrentUser = &User{
			ID:     data.Viewer.ID,
			Login:  data.Viewer.DisplayName,
			Name:   data.Viewer.Name,
			Email:  data.Viewer.Email,
			Avatar: data.Viewer.AvatarURL,
		}
	}
	want := strings.TrimSpace(target)
	if want == "" {
		want = strings.TrimSpace(l.src.Target)
	}
	seenUser := map[string]bool{}
	seenLabel := map[string]bool{}
	seenState := map[string]bool{}
	for _, tm := range data.Teams.Nodes {
		meta.Scopes = append(meta.Scopes, TeamOrProject{ID: tm.ID, Key: tm.Key, Name: tm.Name})
		if want != "" && !strings.EqualFold(tm.Key, want) && !strings.EqualFold(tm.ID, want) && !strings.EqualFold(tm.Name, want) {
			continue
		}
		for _, st := range tm.States.Nodes {
			if !seenState[st.ID] {
				seenState[st.ID] = true
				meta.States = append(meta.States, StateOption{ID: st.ID, Name: st.Name, Category: linearStateCategory(st.Type), Color: strings.TrimPrefix(st.Color, "#")})
			}
		}
		for _, lb := range tm.Labels.Nodes {
			if !seenLabel[lb.ID] {
				seenLabel[lb.ID] = true
				meta.Labels = append(meta.Labels, Label{ID: lb.ID, Name: lb.Name, Color: strings.TrimPrefix(lb.Color, "#")})
			}
		}
		for _, m := range tm.Members.Nodes {
			if !seenUser[m.ID] {
				seenUser[m.ID] = true
				name := m.DisplayName
				if name == "" {
					name = m.Name
				}
				meta.Assignees = append(meta.Assignees, User{ID: m.ID, Login: m.DisplayName, Name: name, Email: m.Email, Avatar: m.AvatarURL})
			}
		}
	}
	return meta, nil
}

func matchUserID(users []User, q string) string {
	q = strings.TrimSpace(strings.TrimPrefix(q, "@"))
	if q == "" {
		return ""
	}
	for _, u := range users {
		if strings.EqualFold(u.ID, q) || strings.EqualFold(u.Login, q) || strings.EqualFold(u.Name, q) || strings.EqualFold(u.Email, q) {
			return u.ID
		}
	}
	return q
}

func matchLabelIDs(labels []Label, names []string) []string {
	out := make([]string, 0, len(names))
	for _, n := range names {
		n = strings.TrimSpace(n)
		if n == "" {
			continue
		}
		found := ""
		for _, lb := range labels {
			if strings.EqualFold(lb.ID, n) || strings.EqualFold(lb.Name, n) {
				found = lb.ID
				break
			}
		}
		if found != "" {
			out = append(out, found)
		} else {
			out = append(out, n)
		}
	}
	return out
}
