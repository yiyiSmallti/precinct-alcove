package issues

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"regexp"
	"slices"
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
	Creator  *linearUser `json:"creator"`
	Assignee *linearUser `json:"assignee"`
	Labels   *struct {
		Nodes []struct {
			ID    string `json:"id"`
			Name  string `json:"name"`
			Color string `json:"color"`
		} `json:"nodes"`
	} `json:"labels"`
	Comments *struct {
		Nodes    []linearComment `json:"nodes"`
		PageInfo linearPage      `json:"pageInfo"`
	} `json:"comments"`
}

type linearPage struct {
	HasNextPage bool   `json:"hasNextPage"`
	EndCursor   string `json:"endCursor"`
}

type linearUser struct {
	ID          string `json:"id"`
	DisplayName string `json:"displayName"`
	Name        string `json:"name"`
	Email       string `json:"email"`
	AvatarURL   string `json:"avatarUrl"`
}

func (u *linearUser) toUser() User {
	if u == nil {
		return User{}
	}
	name := u.DisplayName
	if name == "" {
		name = u.Name
	}
	return User{ID: u.ID, Login: u.DisplayName, Name: name, Email: u.Email, Avatar: u.AvatarURL}
}

type linearComment struct {
	ID        string      `json:"id"`
	Body      string      `json:"body"`
	URL       string      `json:"url"`
	CreatedAt string      `json:"createdAt"`
	UpdatedAt string      `json:"updatedAt"`
	User      *linearUser `json:"user"`
}

func (c linearComment) toComment() Comment {
	return Comment{ID: c.ID, Author: c.User.toUser(), Body: c.Body, URL: c.URL, CreatedAt: parseTime(c.CreatedAt), UpdatedAt: parseTime(c.UpdatedAt)}
}

func linearStateCategory(stType string) string {
	switch strings.ToLower(strings.TrimSpace(stType)) {
	case "completed", "canceled", "cancelled", "duplicate":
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
	iss.Author = n.Creator.toUser()
	if n.Assignee != nil {
		iss.Assignees = []User{n.Assignee.toUser()}
	}
	if n.Labels != nil {
		for _, lb := range n.Labels.Nodes {
			iss.Labels = append(iss.Labels, Label{ID: lb.ID, Name: lb.Name, Color: strings.TrimPrefix(lb.Color, "#")})
		}
	}
	if n.Comments != nil {
		for _, c := range n.Comments.Nodes {
			iss.Comments = append(iss.Comments, c.toComment())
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
  labels(first: 50) { nodes { id name color } }
`

var linearUUID = regexp.MustCompile(`^[0-9a-fA-F]{8}(-[0-9a-fA-F]{4}){3}-[0-9a-fA-F]{12}$`)

var linearClosed = []string{"completed", "canceled", "duplicate"}

// linearFilter is the page's filters as Linear's IssueFilter, which its list
// and its search both take.
func linearFilter(target string, f ListFilter) map[string]any {
	out := map[string]any{}
	if linearUUID.MatchString(target) {
		out["team"] = map[string]any{"id": map[string]any{"eq": target}}
	} else if target != "" {
		out["team"] = map[string]any{"key": map[string]any{"eqIgnoreCase": target}}
	}
	switch f.State {
	case "open":
		out["state"] = map[string]any{"type": map[string]any{"nin": linearClosed}}
	case "closed":
		out["state"] = map[string]any{"type": map[string]any{"in": linearClosed}}
	}
	switch {
	case f.Assignee == "@me":
		out["assignee"] = map[string]any{"isMe": map[string]any{"eq": true}}
	case linearUUID.MatchString(f.Assignee):
		out["assignee"] = map[string]any{"id": map[string]any{"eq": f.Assignee}}
	case f.Assignee != "":
		out["assignee"] = map[string]any{"displayName": map[string]any{"eqIgnoreCase": f.Assignee}}
	}
	if f.Label != "" {
		out["labels"] = map[string]any{"some": map[string]any{"name": map[string]any{"eqIgnoreCase": f.Label}}}
	}
	return out
}

// ListIssues lists or searches Linear issues.
func (l *LinearClient) ListIssues(ctx context.Context, filter ListFilter) (ListResult, error) {
	f := filter.Normalized()
	target := strings.TrimSpace(f.Target)
	if target == "" {
		target = strings.TrimSpace(l.src.Target)
	}
	vars := map[string]any{"first": f.PerPage, "filter": linearFilter(target, f)}
	if f.Cursor != "" {
		vars["after"] = f.Cursor
	}
	query := `
query($first: Int, $after: String, $filter: IssueFilter) {
  page: issues(first: $first, after: $after, filter: $filter, orderBy: updatedAt) {
    nodes {` + linearIssueFields + `}
    pageInfo { hasNextPage endCursor }
  }
}`
	if f.Query != "" {
		vars["term"] = f.Query
		query = `
query($term: String!, $first: Int, $after: String, $filter: IssueFilter) {
  page: searchIssues(term: $term, first: $first, after: $after, filter: $filter) {
    nodes {` + linearIssueFields + `}
    pageInfo { hasNextPage endCursor }
  }
}`
	}
	var data struct {
		Page struct {
			Nodes    []linearIssueNode `json:"nodes"`
			PageInfo linearPage        `json:"pageInfo"`
		} `json:"page"`
	}
	if err := l.doGraphQL(ctx, query, vars, &data); err != nil {
		return ListResult{}, err
	}
	items := make([]Issue, 0, len(data.Page.Nodes))
	for _, n := range data.Page.Nodes {
		items = append(items, l.mapIssue(n))
	}
	return ListResult{Items: items, Page: f.Page, HasMore: data.Page.PageInfo.HasNextPage, NextCursor: data.Page.PageInfo.EndCursor}, nil
}

// linearAll reads every page of the connection query asks for as "page", on the
// root or, with under set, inside the object of that name.
func linearAll[T any](ctx context.Context, l *LinearClient, query, under string, vars map[string]any) ([]T, bool, error) {
	after := ""
	return allPages(func(int) ([]T, bool, error) {
		v := maps.Clone(vars)
		if v == nil {
			v = map[string]any{}
		}
		if after != "" {
			v["after"] = after
		}
		var data map[string]json.RawMessage
		if err := l.doGraphQL(ctx, query, v, &data); err != nil {
			return nil, false, err
		}
		if under != "" {
			raw := data[under]
			data = nil
			if err := json.Unmarshal(raw, &data); err != nil || data == nil {
				return nil, false, errors.New("Linear 没有返回要读的内容，可能没有权限")
			}
		}
		var page struct {
			Nodes    []T        `json:"nodes"`
			PageInfo linearPage `json:"pageInfo"`
		}
		if err := json.Unmarshal(data["page"], &page); err != nil {
			return nil, false, fmt.Errorf("解析 Linear GraphQL 响应失败：%w", err)
		}
		after = page.PageInfo.EndCursor
		return page.Nodes, page.PageInfo.HasNextPage && after != "", nil
	})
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
      states(first: 100) { nodes { id name type color } }
    }
    comments(first: 50) {
      nodes { id body url createdAt updatedAt user { id displayName name avatarUrl } }
      pageInfo { hasNextPage endCursor }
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
	if cs := data.Issue.Comments; cs != nil && cs.PageInfo.HasNextPage {
		const moreQ = `
query($id: String!, $after: String) {
  issue(id: $id) {
    page: comments(first: 100, after: $after) {
      nodes { id body url createdAt updatedAt user { id displayName name avatarUrl } }
      pageInfo { hasNextPage endCursor }
    }
  }
}`
		all, cut, err := linearAll[linearComment](ctx, l, moreQ, "issue", map[string]any{"id": iss.ID})
		if len(all) > len(iss.Comments) {
			iss.Comments = nil
			for _, c := range all {
				iss.Comments = append(iss.Comments, c.toComment())
			}
		}
		iss.CommentsCount = len(iss.Comments)
		iss.CommentsNote = commentsNote(len(iss.Comments), cut, err)
	}
	slices.SortStableFunc(iss.Comments, func(a, b Comment) int { return a.CreatedAt.Compare(b.CreatedAt) })
	return &iss, nil
}

// teams are the teams the user is in or can see.
func (l *LinearClient) teams(ctx context.Context) ([]TeamOrProject, error) {
	all, _, err := linearAll[TeamOrProject](ctx, l, `
query($after: String) {
  page: teams(first: 100, after: $after) { nodes { id key name } pageInfo { hasNextPage endCursor } }
}`, "", nil)
	return all, err
}

// team finds the team target names, the source's own when it is "". Without
// either it is the only team there is; among several it has to be said.
func (l *LinearClient) team(ctx context.Context, target string) (TeamOrProject, error) {
	teams, err := l.teams(ctx)
	if err != nil {
		return TeamOrProject{}, err
	}
	if target = strings.TrimSpace(target); target == "" {
		target = strings.TrimSpace(l.src.Target)
	}
	if t, ok := pickTeam(teams, target); ok {
		return t, nil
	}
	if target != "" {
		return TeamOrProject{}, fmt.Errorf("找不到 Linear 团队「%s」", target)
	}
	if len(teams) == 1 {
		return teams[0], nil
	}
	return TeamOrProject{}, errors.New("请先选一个 Linear 团队")
}

func pickTeam(teams []TeamOrProject, want string) (TeamOrProject, bool) {
	for _, t := range teams {
		if want != "" && (t.ID == want || strings.EqualFold(t.Key, want) || strings.EqualFold(t.Name, want)) {
			return t, true
		}
	}
	return TeamOrProject{}, false
}

const (
	linearMemberNodes = `nodes { id displayName name email avatarUrl } pageInfo { hasNextPage endCursor }`
	linearLabelNodes  = `nodes { id name color isGroup } pageInfo { hasNextPage endCursor }`
)

// members are the people of a team, or of the whole workspace for "".
func (l *LinearClient) members(ctx context.Context, teamID string) ([]User, error) {
	query, under, vars := `query($after: String) { page: users(first: 100, after: $after) { `+linearMemberNodes+` } }`, "", map[string]any(nil)
	if teamID != "" {
		query = `query($id: String!, $after: String) { team(id: $id) { page: members(first: 100, after: $after) { ` + linearMemberNodes + ` } } }`
		under, vars = "team", map[string]any{"id": teamID}
	}
	raw, _, err := linearAll[linearUser](ctx, l, query, under, vars)
	users := make([]User, 0, len(raw))
	for _, u := range raw {
		users = append(users, u.toUser())
	}
	return users, err
}

// labels are the labels an issue of a team can carry: the team's own and the
// workspace's. A group of labels is not one that can be put on an issue.
func (l *LinearClient) labels(ctx context.Context, teamID string) ([]Label, error) {
	filter := map[string]any{}
	if teamID != "" {
		filter["or"] = []any{
			map[string]any{"team": map[string]any{"id": map[string]any{"eq": teamID}}},
			map[string]any{"team": map[string]any{"null": true}},
		}
	}
	type node struct {
		ID      string `json:"id"`
		Name    string `json:"name"`
		Color   string `json:"color"`
		IsGroup bool   `json:"isGroup"`
	}
	raw, _, err := linearAll[node](ctx, l, `query($after: String, $filter: IssueLabelFilter) { page: issueLabels(first: 100, after: $after, filter: $filter) { `+linearLabelNodes+` } }`, "", map[string]any{"filter": filter})
	out := make([]Label, 0, len(raw))
	for _, n := range raw {
		if !n.IsGroup {
			out = append(out, Label{ID: n.ID, Name: n.Name, Color: strings.TrimPrefix(n.Color, "#")})
		}
	}
	return out, err
}

// memberID finds the one member of a team q names.
func (l *LinearClient) memberID(ctx context.Context, teamID, q string) (string, error) {
	users, err := l.members(ctx, teamID)
	if err != nil {
		return "", err
	}
	u, err := pickUser(users, q)
	return u.ID, err
}

// labelIDs finds the labels names name among a team's.
func (l *LinearClient) labelIDs(ctx context.Context, teamID string, names []string) ([]string, error) {
	all, err := l.labels(ctx, teamID)
	if err != nil {
		return nil, err
	}
	picked, err := pickLabels(all, names)
	ids := make([]string, 0, len(picked))
	for _, lb := range picked {
		ids = append(ids, lb.ID)
	}
	return ids, err
}

// CreateIssue creates a Linear issue.
func (l *LinearClient) CreateIssue(ctx context.Context, in CreateInput) (*Issue, error) {
	title := strings.TrimSpace(in.Title)
	if title == "" {
		return nil, errors.New("标题不能为空")
	}
	team, err := l.team(ctx, in.Target)
	if err != nil {
		return nil, err
	}
	input := map[string]any{
		"teamId": team.ID,
		"title":  title,
	}
	if strings.TrimSpace(in.Body) != "" {
		input["description"] = in.Body
	}
	if in.StateID != "" {
		input["stateId"] = in.StateID
	}
	if len(in.Assignees) > 1 {
		return nil, errors.New("Linear 的 Issue 只能有一位负责人")
	}
	if len(in.Assignees) > 0 {
		if input["assigneeId"], err = l.memberID(ctx, team.ID, in.Assignees[0]); err != nil {
			return nil, err
		}
	}
	if len(in.Labels) > 0 {
		if input["labelIds"], err = l.labelIDs(ctx, team.ID, in.Labels); err != nil {
			return nil, err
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
	switch {
	case in.Assignees != nil && len(*in.Assignees) > 0:
		input["assigneeId"], err = l.memberID(ctx, cur.TeamID, (*in.Assignees)[0])
	case len(in.AddAssignees) > 0:
		input["assigneeId"], err = l.memberID(ctx, cur.TeamID, in.AddAssignees[len(in.AddAssignees)-1])
	case in.Assignees != nil || len(in.RemoveAssignees) > 0: // an issue has one
		input["assigneeId"] = nil
	}
	if err != nil {
		return nil, err
	}
	switch {
	case in.Labels != nil:
		if input["labelIds"], err = l.labelIDs(ctx, cur.TeamID, *in.Labels); err != nil {
			return nil, err
		}
	case len(in.AddLabels) > 0 || len(in.RemoveLabels) > 0:
		// Added and removed rather than set, so that labels someone else puts
		// on meanwhile stay.
		if len(in.AddLabels) > 0 {
			if input["addedLabelIds"], err = l.labelIDs(ctx, cur.TeamID, in.AddLabels); err != nil {
				return nil, err
			}
		}
		if len(in.RemoveLabels) > 0 {
			gone, err := pickLabels(cur.Labels, in.RemoveLabels)
			if err != nil {
				return nil, err
			}
			ids := make([]string, 0, len(gone))
			for _, lb := range gone {
				ids = append(ids, lb.ID)
			}
			input["removedLabelIds"] = ids
		}
	}
	if len(input) == 0 {
		return cur, nil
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
	if !linearUUID.MatchString(issueID) {
		cur, err := l.GetIssue(ctx, target, issueID)
		if err != nil {
			return nil, err
		}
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
			Success bool           `json:"success"`
			Comment *linearComment `json:"comment"`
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
	c := data.CommentCreate.Comment.toComment()
	return &c, nil
}

// ListMetadata fetches the teams, and the people and labels of the team target
// names (of the whole workspace for none), with that team's workflow states.
func (l *LinearClient) ListMetadata(ctx context.Context, target string) (Metadata, error) {
	var meta Metadata
	var err error
	if meta.Scopes, err = l.teams(ctx); err != nil {
		return Metadata{}, err
	}
	want := strings.TrimSpace(target)
	if want == "" {
		want = strings.TrimSpace(l.src.Target)
	}
	team, _ := pickTeam(meta.Scopes, want)
	if team.ID != "" {
		type node struct{ ID, Name, Type, Color string }
		states, _, err := linearAll[node](ctx, l, `query($id: String!, $after: String) { team(id: $id) { page: states(first: 100, after: $after) { nodes { id name type color } pageInfo { hasNextPage endCursor } } } }`, "team", map[string]any{"id": team.ID})
		if err != nil {
			return meta, err
		}
		for _, st := range states {
			meta.States = append(meta.States, StateOption{ID: st.ID, Name: st.Name, Category: linearStateCategory(st.Type), Color: strings.TrimPrefix(st.Color, "#")})
		}
	}
	var errL, errU error
	meta.Labels, errL = l.labels(ctx, team.ID)
	meta.Assignees, errU = l.members(ctx, team.ID)
	meta.Note = metaNote(errL, errU)
	return meta, nil
}
