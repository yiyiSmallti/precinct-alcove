package issues

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

type ghGraphQLResp struct {
	Data   json.RawMessage `json:"data"`
	Errors []struct {
		Message string `json:"message"`
		Type    string `json:"type"`
	} `json:"errors"`
}

// graphQL runs query and fills out with what came. GitHub answers with data and
// errors together when only a part was refused (an organization behind a
// sign-in of its own); partial reports those, and is nil when all came.
func (g *GitHubClient) graphQL(ctx context.Context, query string, vars map[string]any, out any) (partial, err error) {
	hdrs, err := g.headers(ctx)
	if err != nil {
		return nil, err
	}
	var resp ghGraphQLResp
	if _, err := doJSON(ctx, g.hc, ProviderGitHub, http.MethodPost, g.graphqlURL(), hdrs, map[string]any{
		"query":     query,
		"variables": vars,
	}, &resp); err != nil {
		return nil, err
	}
	if len(resp.Errors) > 0 {
		msgs := make([]string, 0, len(resp.Errors))
		scope := false
		for _, e := range resp.Errors {
			if e.Message != "" && !slices.Contains(msgs, e.Message) {
				msgs = append(msgs, e.Message)
			}
			scope = scope || e.Type == "INSUFFICIENT_SCOPES"
		}
		msg := strings.Join(msgs, "；")
		if scope {
			msg = "登录缺少 Projects 权限：给令牌加上 project 权限，或运行 gh auth refresh -s project。" + msg
		}
		partial = &APIError{Provider: ProviderGitHub, Message: msg}
	}
	if out != nil && len(resp.Data) > 0 {
		if err := json.Unmarshal(resp.Data, out); err != nil {
			return partial, fmt.Errorf("解析 GitHub GraphQL 响应失败：%w", err)
		}
	}
	return partial, nil
}

// doGraphQL is graphQL where a part is not enough.
func (g *GitHubClient) doGraphQL(ctx context.Context, query string, vars map[string]any, out any) error {
	partial, err := g.graphQL(ctx, query, vars, out)
	if err != nil {
		return err
	}
	return partial
}

type ghPage struct {
	HasNextPage bool   `json:"hasNextPage"`
	EndCursor   string `json:"endCursor"`
}

func (p ghPage) more() bool { return p.HasNextPage && p.EndCursor != "" }

// after is a cursor as a GraphQL variable: null for the first page.
func after(cursor string) any {
	if cursor == "" {
		return nil
	}
	return cursor
}

const ghProjectFields = `
  id number title url closed
  items(first: 1) { totalCount }
  owner { __typename ... on User { login } ... on Organization { login } }
`

type ghProjectNode struct {
	ID     string `json:"id"`
	Number int    `json:"number"`
	Title  string `json:"title"`
	URL    string `json:"url"`
	Closed bool   `json:"closed"`
	Items  struct {
		TotalCount int `json:"totalCount"`
	} `json:"items"`
	Owner struct {
		Login string `json:"login"`
	} `json:"owner"`
}

func (n ghProjectNode) summary() ProjectSummary {
	return ProjectSummary{ID: n.ID, Number: n.Number, Title: n.Title, URL: n.URL, Owner: n.Owner.Login, Closed: n.Closed, ItemsCount: n.Items.TotalCount}
}

type ghProjects struct {
	Nodes    []ghProjectNode `json:"nodes"`
	PageInfo ghPage          `json:"pageInfo"`
}

// ListProjects discovers the open Projects v2 of a repository, of the user and
// of the organizations the user is in. What was found comes back even with an
// error, which then says which part could not be read.
func (g *GitHubClient) ListProjects(ctx context.Context, owner, repo string) ([]ProjectSummary, error) {
	if owner == "" || repo == "" {
		owner, repo, _ = splitOwnerRepo(g.src.Target)
	}
	seen := map[string]bool{}
	var out []ProjectSummary
	var errs []error
	fail := func(err error) {
		if err != nil && !slices.ContainsFunc(errs, func(e error) bool { return e.Error() == err.Error() }) {
			errs = append(errs, err)
		}
	}
	add := func(nodes []ghProjectNode) {
		for _, n := range nodes {
			if n.ID == "" || seen[n.ID] || n.Closed {
				continue
			}
			seen[n.ID] = true
			out = append(out, n.summary())
		}
	}
	// read pages one owner's projects; pick takes them from the answer.
	read := func(query string, vars map[string]any, pick func(json.RawMessage) (ghProjects, error)) {
		cursor := ""
		for range maxPages {
			vars["after"] = after(cursor)
			var data json.RawMessage
			partial, err := g.graphQL(ctx, query, vars, &data)
			fail(partial)
			if err != nil {
				fail(err)
				return
			}
			page, err := pick(data)
			if err != nil {
				fail(err)
				return
			}
			add(page.Nodes)
			if !page.PageInfo.more() {
				return
			}
			cursor = page.PageInfo.EndCursor
		}
	}
	type holder struct {
		ProjectsV2 ghProjects `json:"projectsV2"`
	}
	under := func(name string) func(json.RawMessage) (ghProjects, error) {
		return func(raw json.RawMessage) (ghProjects, error) {
			var data map[string]*holder
			if len(raw) == 0 {
				return ghProjects{}, nil
			}
			if err := json.Unmarshal(raw, &data); err != nil {
				return ghProjects{}, err
			}
			if data[name] == nil {
				return ghProjects{}, nil
			}
			return data[name].ProjectsV2, nil
		}
	}
	const list = `projectsV2(first: 50, after: $after, orderBy: {field: UPDATED_AT, direction: DESC}) { nodes {` + ghProjectFields + `} pageInfo { hasNextPage endCursor } }`
	if owner != "" && repo != "" {
		read(`query($owner: String!, $repo: String!, $after: String) { repository(owner: $owner, name: $repo) { `+list+` } }`,
			map[string]any{"owner": owner, "repo": repo}, under("repository"))
	}
	read(`query($after: String) { viewer { `+list+` } }`, map[string]any{}, under("viewer"))

	orgs := ""
	for range maxPages {
		var data struct {
			Viewer struct {
				Organizations struct {
					Nodes []*struct {
						Login      string      `json:"login"`
						ProjectsV2 *ghProjects `json:"projectsV2"`
					} `json:"nodes"`
					PageInfo ghPage `json:"pageInfo"`
				} `json:"organizations"`
			} `json:"viewer"`
		}
		partial, err := g.graphQL(ctx, `query($orgs: String, $after: String) { viewer { organizations(first: 20, after: $orgs) { nodes { login `+list+` } pageInfo { hasNextPage endCursor } } } }`,
			map[string]any{"orgs": after(orgs), "after": nil}, &data)
		fail(partial)
		if err != nil {
			fail(err)
			break
		}
		for _, org := range data.Viewer.Organizations.Nodes {
			if org == nil || org.ProjectsV2 == nil {
				continue
			}
			add(org.ProjectsV2.Nodes)
			if org.ProjectsV2.PageInfo.more() {
				// The rest of this organization's, from its start: what came
				// already is skipped by ID.
				read(`query($login: String!, $after: String) { organization(login: $login) { `+list+` } }`,
					map[string]any{"login": org.Login}, under("organization"))
			}
		}
		if !data.Viewer.Organizations.PageInfo.more() {
			break
		}
		orgs = data.Viewer.Organizations.PageInfo.EndCursor
	}
	return out, errors.Join(errs...)
}

var (
	ghProjectPath = regexp.MustCompile(`^/(orgs|users)/([A-Za-z0-9_-]+)/projects/(\d+)(?:/views/(\d+))?/?$`)
	ghProjectRef  = regexp.MustCompile(`^([A-Za-z0-9_-]+)[/#](\d+)$`)
)

// webHost is the host people open this GitHub at.
func (g *GitHubClient) webHost() string { return hostFromURL(g.apiBase(), "github.com") }

// ResolveProject finds the project ref names: its address, with the view it may
// point at, or "owner/number".
func (g *GitHubClient) ResolveProject(ctx context.Context, ref string) (ProjectSummary, int, error) {
	ref = strings.TrimSpace(ref)
	var owner, number, view string
	roots := []string{"organization", "user"}
	if m := ghProjectRef.FindStringSubmatch(ref); m != nil {
		owner, number = m[1], m[2]
	} else {
		u, err := url.Parse(ref)
		if err != nil || (u.Scheme != "https" && u.Scheme != "http") {
			return ProjectSummary{}, 0, errors.New("请粘贴 Project 的网址，或写成 owner/编号")
		}
		if !strings.EqualFold(u.Host, g.webHost()) {
			return ProjectSummary{}, 0, fmt.Errorf("这个网址在 %s，当前来源是 %s", u.Host, g.webHost())
		}
		m := ghProjectPath.FindStringSubmatch(u.Path)
		if m == nil {
			return ProjectSummary{}, 0, errors.New("这不是 Project 的网址，应像 https://github.com/orgs/名字/projects/1")
		}
		owner, number, view = m[2], m[3], m[4]
		roots = roots[:1]
		if m[1] == "users" {
			roots = []string{"user"}
		}
	}
	num, err := strconv.Atoi(number)
	if err != nil {
		return ProjectSummary{}, 0, fmt.Errorf("Project 编号无效：%s", number)
	}
	viewNumber, _ := strconv.Atoi(view)
	var last error
	for _, root := range roots {
		var data map[string]*struct {
			ProjectV2 *ghProjectNode `json:"projectV2"`
		}
		partial, err := g.graphQL(ctx, `query($owner: String!, $number: Int!) { `+root+`(login: $owner) { projectV2(number: $number) {`+ghProjectFields+`} } }`,
			map[string]any{"owner": owner, "number": num}, &data)
		if err != nil {
			return ProjectSummary{}, 0, err
		}
		if data[root] != nil && data[root].ProjectV2 != nil {
			return data[root].ProjectV2.summary(), viewNumber, nil
		}
		if partial != nil {
			last = partial
		}
	}
	if last == nil {
		last = errors.New("没有找到这个 Project，或当前登录看不到它")
	}
	return ProjectSummary{}, 0, last
}

const ghProjectConfigQuery = `
query($projectId: ID!, $views: String, $fields: String) {
  node(id: $projectId) {
    ... on ProjectV2 {` + ghProjectFields + `
      views(first: 50, after: $views) {
        pageInfo { hasNextPage endCursor }
        nodes {
          id number name layout filter
          groupByFields(first: 1) { nodes { ... on ProjectV2FieldCommon { id } } }
          verticalGroupByFields(first: 1) { nodes { ... on ProjectV2FieldCommon { id } } }
          sortByFields(first: 5) { nodes { direction field { ... on ProjectV2FieldCommon { id } } } }
          fields(first: 50) { nodes { ... on ProjectV2FieldCommon { id } } }
        }
      }
      fields(first: 50, after: $fields) {
        pageInfo { hasNextPage endCursor }
        nodes {
          __typename
          ... on ProjectV2Field { id name dataType }
          ... on ProjectV2SingleSelectField { id name dataType options { id name color } }
          ... on ProjectV2IterationField {
            id name dataType
            configuration {
              iterations { id title startDate duration }
              completedIterations { id title startDate duration }
            }
          }
        }
      }
    }
  }
}`

type ghFieldRefs struct {
	Nodes []struct {
		ID string `json:"id"`
	} `json:"nodes"`
}

type ghProjectConfig struct {
	ghProjectNode
	Views struct {
		PageInfo ghPage `json:"pageInfo"`
		Nodes    []struct {
			ID                    string      `json:"id"`
			Number                int         `json:"number"`
			Name                  string      `json:"name"`
			Layout                string      `json:"layout"`
			Filter                string      `json:"filter"`
			GroupByFields         ghFieldRefs `json:"groupByFields"`
			VerticalGroupByFields ghFieldRefs `json:"verticalGroupByFields"`
			Fields                ghFieldRefs `json:"fields"`
			SortByFields          struct {
				Nodes []struct {
					Direction string `json:"direction"`
					Field     struct {
						ID string `json:"id"`
					} `json:"field"`
				} `json:"nodes"`
			} `json:"sortByFields"`
		} `json:"nodes"`
	} `json:"views"`
	Fields struct {
		PageInfo ghPage `json:"pageInfo"`
		Nodes    []struct {
			ID            string               `json:"id"`
			Name          string               `json:"name"`
			DataType      string               `json:"dataType"`
			Options       []ProjectFieldOption `json:"options"`
			Configuration *struct {
				Iterations          []ProjectIteration `json:"iterations"`
				CompletedIterations []ProjectIteration `json:"completedIterations"`
			} `json:"configuration"`
		} `json:"nodes"`
	} `json:"fields"`
}

const ghProjectItemsQuery = `
query($projectId: ID!, $after: String, $q: String) {
  node(id: $projectId) {
    ... on ProjectV2 {
      items(first: 100, after: $after, query: $q, orderBy: {field: POSITION, direction: ASC}) {
        totalCount
        pageInfo { hasNextPage endCursor }
        nodes {
          id
          type
          content {
            __typename
            ... on Issue {
              id number title body url state
              repository { nameWithOwner }
              assignees(first: 10) { nodes { login name avatarUrl } }
              labels(first: 20) { nodes { name color } }
            }
            ... on PullRequest {
              id number title body url state
              repository { nameWithOwner }
              assignees(first: 10) { nodes { login name avatarUrl } }
              labels(first: 20) { nodes { name color } }
            }
            ... on DraftIssue {
              id title body
              assignees(first: 10) { nodes { login name avatarUrl } }
            }
          }
          fieldValues(first: 50) {
            nodes {
              __typename
              ... on ProjectV2ItemFieldSingleSelectValue { field { ... on ProjectV2FieldCommon { id name } } optionId name color }
              ... on ProjectV2ItemFieldIterationValue { field { ... on ProjectV2FieldCommon { id name } } iterationId title }
              ... on ProjectV2ItemFieldTextValue { field { ... on ProjectV2FieldCommon { id name } } text }
              ... on ProjectV2ItemFieldNumberValue { field { ... on ProjectV2FieldCommon { id name } } number }
              ... on ProjectV2ItemFieldDateValue { field { ... on ProjectV2FieldCommon { id name } } date }
            }
          }
        }
      }
    }
  }
}`

type ghProjectItem struct {
	ID      string `json:"id"`
	Type    string `json:"type"`
	Content *struct {
		ID         string `json:"id"`
		Number     int    `json:"number"`
		Title      string `json:"title"`
		Body       string `json:"body"`
		URL        string `json:"url"`
		State      string `json:"state"`
		Repository *struct {
			NameWithOwner string `json:"nameWithOwner"`
		} `json:"repository"`
		Assignees *struct {
			Nodes []struct {
				Login     string `json:"login"`
				Name      string `json:"name"`
				AvatarURL string `json:"avatarUrl"`
			} `json:"nodes"`
		} `json:"assignees"`
		Labels *struct {
			Nodes []struct {
				Name  string `json:"name"`
				Color string `json:"color"`
			} `json:"nodes"`
		} `json:"labels"`
	} `json:"content"`
	FieldValues struct {
		Nodes []struct {
			Typename string `json:"__typename"`
			Field    *struct {
				ID   string `json:"id"`
				Name string `json:"name"`
			} `json:"field"`
			OptionID    string   `json:"optionId"`
			Name        string   `json:"name"`
			Color       string   `json:"color"`
			IterationID string   `json:"iterationId"`
			Title       string   `json:"title"`
			Text        string   `json:"text"`
			Number      *float64 `json:"number"`
			Date        string   `json:"date"`
		} `json:"nodes"`
	} `json:"fieldValues"`
}

func (raw ghProjectItem) item() ProjectItem {
	it := ProjectItem{ID: raw.ID, ItemType: raw.Type, FieldValues: map[string]ProjectFieldValue{}}
	if c := raw.Content; c != nil {
		it.ContentID, it.Number, it.Title, it.Body, it.URL, it.State = c.ID, c.Number, c.Title, c.Body, c.URL, strings.ToLower(c.State)
		if c.Repository != nil {
			it.Repo = c.Repository.NameWithOwner
		}
		if c.Assignees != nil {
			for _, a := range c.Assignees.Nodes {
				it.Assignees = append(it.Assignees, User{Login: a.Login, Name: a.Name, Avatar: a.AvatarURL})
			}
		}
		if c.Labels != nil {
			for _, l := range c.Labels.Nodes {
				it.Labels = append(it.Labels, Label{Name: l.Name, Color: l.Color})
			}
		}
	}
	for _, fv := range raw.FieldValues.Nodes {
		if fv.Field == nil || fv.Field.ID == "" {
			continue
		}
		val := ProjectFieldValue{FieldID: fv.Field.ID, FieldName: fv.Field.Name}
		switch fv.Typename {
		case "ProjectV2ItemFieldSingleSelectValue":
			val.Kind, val.OptionID, val.OptionName, val.OptionColor = "single-select", fv.OptionID, fv.Name, fv.Color
		case "ProjectV2ItemFieldIterationValue":
			val.Kind, val.IterationID, val.Text = "iteration", fv.IterationID, fv.Title
		case "ProjectV2ItemFieldTextValue":
			val.Kind, val.Text = "text", fv.Text
		case "ProjectV2ItemFieldNumberValue":
			val.Kind, val.Number = "number", fv.Number
		case "ProjectV2ItemFieldDateValue":
			val.Kind, val.Date = "date", fv.Date
		default:
			continue
		}
		it.FieldValues[fv.Field.ID] = val
	}
	if it.Title == "" {
		it.Title = "（没有权限查看）"
		if it.ItemType != "REDACTED" {
			it.Title = "（没有标题）"
		}
	}
	return it
}

// MaxProjectItems bounds how many items of a project's view are loaded;
// ProjectTable.TotalItems says how many there are.
const MaxProjectItems = 1000

// GetProjectTable loads a project's views and fields and the items of one view:
// the one numbered viewNumber, or the first for 0. The view's own filter and
// order hold.
func (g *GitHubClient) GetProjectTable(ctx context.Context, projectID string, viewNumber int) (*ProjectTable, error) {
	if strings.TrimSpace(projectID) == "" {
		return nil, errors.New("缺少 GitHub Project ID")
	}
	table := &ProjectTable{}
	views, fields := "", ""
	seen := map[string]bool{}
	for page := 0; ; page++ {
		var data struct {
			Node *ghProjectConfig `json:"node"`
		}
		if err := g.doGraphQL(ctx, ghProjectConfigQuery, map[string]any{"projectId": projectID, "views": after(views), "fields": after(fields)}, &data); err != nil {
			return nil, err
		}
		n := data.Node
		if n == nil || n.ID == "" {
			return nil, errors.New("没有找到这个 GitHub Project")
		}
		table.Project = n.summary()
		for _, v := range n.Views.Nodes {
			if v.ID == "" || seen[v.ID] {
				continue
			}
			seen[v.ID] = true
			pv := ProjectView{ID: v.ID, Number: v.Number, Name: v.Name, Layout: ProjectViewLayout(v.Layout), Filter: v.Filter}
			group := append(v.VerticalGroupByFields.Nodes, v.GroupByFields.Nodes...)
			if pv.Layout != LayoutBoard {
				group = append(v.GroupByFields.Nodes, v.VerticalGroupByFields.Nodes...)
			}
			if len(group) > 0 {
				pv.GroupByField = group[0].ID
			}
			for _, f := range v.Fields.Nodes {
				if f.ID != "" {
					pv.VisibleFields = append(pv.VisibleFields, f.ID)
				}
			}
			for _, by := range v.SortByFields.Nodes {
				if by.Field.ID != "" {
					pv.SortBy = append(pv.SortBy, ProjectSort{FieldID: by.Field.ID, Desc: by.Direction == "DESC"})
				}
			}
			table.Views = append(table.Views, pv)
		}
		for _, f := range n.Fields.Nodes {
			if f.ID == "" || seen[f.ID] {
				continue
			}
			seen[f.ID] = true
			pf := ProjectField{ID: f.ID, Name: f.Name, DataType: f.DataType, Options: f.Options}
			if f.Configuration != nil {
				pf.Iterations = append(append(pf.Iterations, f.Configuration.CompletedIterations...), f.Configuration.Iterations...)
				slices.SortStableFunc(pf.Iterations, func(a, b ProjectIteration) int { return strings.Compare(a.StartDate, b.StartDate) })
			}
			table.Fields = append(table.Fields, pf)
		}
		if !n.Views.PageInfo.more() && !n.Fields.PageInfo.more() || page == maxPages {
			break
		}
		// The end's cursor of a list that is done gives nothing more.
		if n.Views.PageInfo.EndCursor != "" {
			views = n.Views.PageInfo.EndCursor
		}
		if n.Fields.PageInfo.EndCursor != "" {
			fields = n.Fields.PageInfo.EndCursor
		}
	}

	table.SelectedView = ProjectView{Name: "全部条目", Layout: LayoutTable}
	if len(table.Views) > 0 {
		table.SelectedView = table.Views[0]
	}
	if viewNumber > 0 {
		at := slices.IndexFunc(table.Views, func(v ProjectView) bool { return v.Number == viewNumber })
		if at < 0 {
			return nil, fmt.Errorf("这个 Project 里没有第 %d 号视图，可能已被删除", viewNumber)
		}
		table.SelectedView = table.Views[at]
	}

	cursor := ""
	for len(table.Items) < MaxProjectItems {
		var data struct {
			Node *struct {
				Items struct {
					TotalCount int             `json:"totalCount"`
					PageInfo   ghPage          `json:"pageInfo"`
					Nodes      []ghProjectItem `json:"nodes"`
				} `json:"items"`
			} `json:"node"`
		}
		if err := g.doGraphQL(ctx, ghProjectItemsQuery, map[string]any{"projectId": projectID, "after": after(cursor), "q": table.SelectedView.Filter}, &data); err != nil {
			return nil, err
		}
		if data.Node == nil {
			return nil, errors.New("没有找到这个 GitHub Project")
		}
		table.TotalItems = data.Node.Items.TotalCount
		for _, raw := range data.Node.Items.Nodes {
			table.Items = append(table.Items, raw.item())
		}
		if !data.Node.Items.PageInfo.more() {
			break
		}
		cursor = data.Node.Items.PageInfo.EndCursor
	}
	table.TotalItems = max(table.TotalItems, len(table.Items))
	table.sort()
	return table, nil
}

// Field is the project's field id, or nil.
func (t *ProjectTable) Field(id string) *ProjectField {
	for i := range t.Fields {
		if t.Fields[i].ID == id {
			return &t.Fields[i]
		}
	}
	return nil
}

// sort orders the items as the view does; items without a value come last
// either way, and ties keep the project's own order.
func (t *ProjectTable) sort() {
	if len(t.SelectedView.SortBy) == 0 {
		return
	}
	slices.SortStableFunc(t.Items, func(a, b ProjectItem) int {
		for _, by := range t.SelectedView.SortBy {
			f := t.Field(by.FieldID)
			if f == nil {
				continue
			}
			ka, oka := f.sortKey(a)
			kb, okb := f.sortKey(b)
			switch {
			case !oka && !okb:
				continue
			case !oka:
				return 1
			case !okb:
				return -1
			}
			n := cmp.Or(cmp.Compare(ka.n, kb.n), strings.Compare(ka.s, kb.s))
			if by.Desc {
				n = -n
			}
			if n != 0 {
				return n
			}
		}
		return 0
	})
}

type projectKey struct {
	n float64
	s string
}

// sortKey is what item sorts by in field f, false when it has no value there.
func (f ProjectField) sortKey(item ProjectItem) (projectKey, bool) {
	switch f.DataType {
	case "TITLE":
		return projectKey{s: strings.ToLower(item.Title)}, true
	case "REPOSITORY":
		return projectKey{s: strings.ToLower(item.Repo)}, item.Repo != ""
	case "ASSIGNEES":
		if len(item.Assignees) == 0 {
			return projectKey{}, false
		}
		return projectKey{s: strings.ToLower(item.Assignees[0].Display())}, true
	}
	v, ok := item.FieldValues[f.ID]
	if !ok {
		return projectKey{}, false
	}
	switch v.Kind {
	case "single-select":
		i := slices.IndexFunc(f.Options, func(o ProjectFieldOption) bool { return o.ID == v.OptionID })
		return projectKey{n: float64(i)}, i >= 0
	case "iteration":
		i := slices.IndexFunc(f.Iterations, func(it ProjectIteration) bool { return it.ID == v.IterationID })
		return projectKey{n: float64(i)}, i >= 0
	case "number":
		if v.Number == nil {
			return projectKey{}, false
		}
		return projectKey{n: *v.Number}, true
	}
	return projectKey{s: strings.ToLower(v.Display())}, v.Display() != ""
}

// Apply puts a change UpdateProjectItemField made onto the loaded table, so
// that the window need not read the whole project again to show it.
func (t *ProjectTable) Apply(itemID, fieldID string, value *ProjectFieldMutation) {
	f := t.Field(fieldID)
	i := slices.IndexFunc(t.Items, func(it ProjectItem) bool { return it.ID == itemID })
	if f == nil || i < 0 {
		return
	}
	values := maps.Clone(t.Items[i].FieldValues)
	if values == nil {
		values = map[string]ProjectFieldValue{}
	}
	if value == nil {
		delete(values, fieldID)
		t.Items[i].FieldValues = values
		return
	}
	v := ProjectFieldValue{FieldID: f.ID, FieldName: f.Name, Kind: value.Kind, Text: value.Text, Number: value.Number, Date: value.Date,
		OptionID: value.OptionID, IterationID: value.IterationID}
	for _, o := range f.Options {
		if o.ID == value.OptionID {
			v.OptionName, v.OptionColor = o.Name, o.Color
		}
	}
	for _, it := range f.Iterations {
		if it.ID == value.IterationID {
			v.Text = it.Title
		}
	}
	values[fieldID] = v
	t.Items[i].FieldValues = values
	t.sort()
}

// UpdateProjectItemField sets or clears a field value on a GitHub Project v2 item.
func (g *GitHubClient) UpdateProjectItemField(ctx context.Context, projectID, itemID, fieldID string, value *ProjectFieldMutation) error {
	if projectID == "" || itemID == "" || fieldID == "" {
		return errors.New("缺少项目、条目或字段 ID")
	}
	if value == nil {
		const clearMut = `
mutation($projectId: ID!, $itemId: ID!, $fieldId: ID!) {
  clearProjectV2ItemFieldValue(input: {
    projectId: $projectId
    itemId: $itemId
    fieldId: $fieldId
  }) { projectV2Item { id } }
}`
		return g.doGraphQL(ctx, clearMut, map[string]any{
			"projectId": projectID,
			"itemId":    itemID,
			"fieldId":   fieldID,
		}, nil)
	}

	var valueExpr, varType string
	var varVal any
	switch value.Kind {
	case "single-select":
		valueExpr, varType, varVal = "singleSelectOptionId: $value", "String!", value.OptionID
	case "iteration":
		valueExpr, varType, varVal = "iterationId: $value", "String!", value.IterationID
	case "text":
		valueExpr, varType, varVal = "text: $value", "String!", value.Text
	case "number":
		if value.Number == nil {
			return errors.New("数值字段不能为空")
		}
		valueExpr, varType, varVal = "number: $value", "Float!", *value.Number
	case "date":
		if _, err := time.Parse("2006-01-02", value.Date); err != nil {
			return errors.New("日期要写成 2026-01-31 这样")
		}
		valueExpr, varType, varVal = "date: $value", "Date!", value.Date
	default:
		return fmt.Errorf("不支持的字段更新类型：%q", value.Kind)
	}
	mut := fmt.Sprintf(`
mutation($projectId: ID!, $itemId: ID!, $fieldId: ID!, $value: %s) {
  updateProjectV2ItemFieldValue(input: {
    projectId: $projectId
    itemId: $itemId
    fieldId: $fieldId
    value: { %s }
  }) { projectV2Item { id } }
}`, varType, valueExpr)
	return g.doGraphQL(ctx, mut, map[string]any{
		"projectId": projectID,
		"itemId":    itemID,
		"fieldId":   fieldID,
		"value":     varVal,
	}, nil)
}

// ResolveBoardColumnField picks the SingleSelect or Iteration field used for
// GitHub Projects board columns (matching Orca's resolveBoardColumnField).
func ResolveBoardColumnField(table *ProjectTable) *ProjectField {
	if table == nil {
		return nil
	}
	byID := map[string]*ProjectField{}
	for i := range table.Fields {
		byID[table.Fields[i].ID] = &table.Fields[i]
	}
	if f := byID[table.SelectedView.GroupByField]; f != nil && (len(f.Options) > 0 || len(f.Iterations) > 0) {
		return f
	}
	for i := range table.Fields {
		if strings.EqualFold(table.Fields[i].Name, "Status") && len(table.Fields[i].Options) > 0 {
			return &table.Fields[i]
		}
	}
	for i := range table.Fields {
		if len(table.Fields[i].Options) > 0 || len(table.Fields[i].Iterations) > 0 {
			return &table.Fields[i]
		}
	}
	return nil
}

// BuildProjectBoardColumns groups table items into board columns for field.
func BuildProjectBoardColumns(table *ProjectTable) ([]ProjectBoardColumn, *ProjectField) {
	field := ResolveBoardColumnField(table)
	if field == nil || table == nil {
		return nil, nil
	}
	var cols []ProjectBoardColumn
	idxByKey := map[string]int{}

	if len(field.Options) > 0 {
		for _, opt := range field.Options {
			idxByKey[opt.ID] = len(cols)
			cols = append(cols, ProjectBoardColumn{
				Key:       opt.ID,
				Label:     opt.Name,
				Color:     opt.Color,
				FieldID:   field.ID,
				DropValue: &ProjectFieldMutation{Kind: "single-select", OptionID: opt.ID},
			})
		}
	} else {
		for _, it := range field.Iterations {
			idxByKey[it.ID] = len(cols)
			cols = append(cols, ProjectBoardColumn{
				Key:       it.ID,
				Label:     it.Title,
				FieldID:   field.ID,
				DropValue: &ProjectFieldMutation{Kind: "iteration", IterationID: it.ID},
			})
		}
	}

	// Items without a value, and those whose option or iteration has since been
	// deleted, stand in a column of their own, which is always there to move a
	// card out of the others.
	none := ProjectBoardColumn{Key: "__empty__", Label: "未设置 " + field.Name, FieldID: field.ID}
	for _, item := range table.Items {
		fv := item.FieldValues[field.ID]
		if idx, found := idxByKey[fv.OptionID+fv.IterationID]; found {
			cols[idx].Items = append(cols[idx].Items, item)
		} else {
			none.Items = append(none.Items, item)
		}
	}
	return append([]ProjectBoardColumn{none}, cols...), field
}
