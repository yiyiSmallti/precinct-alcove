package issues

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
)

type ghGraphQLResp struct {
	Data   json.RawMessage `json:"data"`
	Errors []struct {
		Message string `json:"message"`
		Type    string `json:"type"`
	} `json:"errors"`
}

func (g *GitHubClient) doGraphQL(ctx context.Context, query string, vars map[string]any, out any) error {
	hdrs, err := g.headers(ctx)
	if err != nil {
		return err
	}
	var resp ghGraphQLResp
	if _, err := doJSON(ctx, g.hc, ProviderGitHub, http.MethodPost, g.graphqlURL(), hdrs, map[string]any{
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
		return &APIError{Provider: ProviderGitHub, Message: strings.Join(msgs, "；")}
	}
	if out != nil && len(resp.Data) > 0 {
		if err := json.Unmarshal(resp.Data, out); err != nil {
			return fmt.Errorf("解析 GitHub GraphQL 响应失败：%w", err)
		}
	}
	return nil
}

const ghListProjectsQuery = `
query($hasRepo: Boolean!, $owner: String!, $repo: String!) {
  viewer {
    login
    projectsV2(first: 25, orderBy: {field: UPDATED_AT, direction: DESC}) {
      nodes {
        id
        number
        title
        url
        closed
        items { totalCount }
        owner {
          __typename
          ... on User { login }
          ... on Organization { login }
        }
      }
    }
  }
  repository(owner: $owner, name: $repo) @include(if: $hasRepo) {
    projectsV2(first: 25, orderBy: {field: UPDATED_AT, direction: DESC}) {
      nodes {
        id
        number
        title
        url
        closed
        items { totalCount }
        owner {
          __typename
          ... on User { login }
          ... on Organization { login }
        }
      }
    }
  }
}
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

// ListProjects discovers GitHub Projects v2 for the authenticated viewer and optional repo.
func (g *GitHubClient) ListProjects(ctx context.Context, owner, repo string) ([]ProjectSummary, error) {
	if owner == "" || repo == "" {
		if o, r, ok := splitOwnerRepo(g.src.Target); ok {
			owner, repo = o, r
		}
	}
	hasRepo := owner != "" && repo != ""
	var data struct {
		Viewer *struct {
			Login      string `json:"login"`
			ProjectsV2 struct {
				Nodes []ghProjectNode `json:"nodes"`
			} `json:"projectsV2"`
		} `json:"viewer"`
		Repository *struct {
			ProjectsV2 struct {
				Nodes []ghProjectNode `json:"nodes"`
			} `json:"projectsV2"`
		} `json:"repository"`
	}
	vars := map[string]any{
		"hasRepo": hasRepo,
		"owner":   owner,
		"repo":    repo,
	}
	if err := g.doGraphQL(ctx, ghListProjectsQuery, vars, &data); err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	var out []ProjectSummary
	appendNodes := func(nodes []ghProjectNode) {
		for _, n := range nodes {
			if n.ID == "" || seen[n.ID] {
				continue
			}
			seen[n.ID] = true
			out = append(out, ProjectSummary{
				ID:         n.ID,
				Number:     n.Number,
				Title:      n.Title,
				URL:        n.URL,
				Owner:      n.Owner.Login,
				Closed:     n.Closed,
				ItemsCount: n.Items.TotalCount,
			})
		}
	}
	if data.Repository != nil {
		appendNodes(data.Repository.ProjectsV2.Nodes)
	}
	if data.Viewer != nil {
		appendNodes(data.Viewer.ProjectsV2.Nodes)
	}
	return out, nil
}

const ghProjectTableQuery = `
query($projectId: ID!) {
  node(id: $projectId) {
    ... on ProjectV2 {
      id
      number
      title
      url
      closed
      owner {
        ... on User { login }
        ... on Organization { login }
      }
      views(first: 20) {
        nodes {
          id
          number
          name
          layout
          filter
          groupByFields(first: 5) {
            nodes {
              ... on ProjectV2FieldCommon { id }
            }
          }
          verticalGroupByFields(first: 5) {
            nodes {
              ... on ProjectV2FieldCommon { id }
            }
          }
          fields(first: 30) {
            nodes {
              ... on ProjectV2FieldCommon { id }
            }
          }
        }
      }
      fields(first: 50) {
        nodes {
          __typename
          ... on ProjectV2Field { id name dataType }
          ... on ProjectV2SingleSelectField {
            id
            name
            dataType
            options { id name color }
          }
          ... on ProjectV2IterationField {
            id
            name
            dataType
            configuration {
              iterations { id title startDate duration }
              completedIterations { id title startDate duration }
            }
          }
        }
      }
      items(first: 100) {
        nodes {
          id
          type
          content {
            __typename
            ... on Issue {
              id
              number
              title
              body
              url
              state
              repository { nameWithOwner }
              assignees(first: 5) { nodes { login name avatarUrl } }
              labels(first: 10) { nodes { name color } }
            }
            ... on PullRequest {
              id
              number
              title
              body
              url
              state
              repository { nameWithOwner }
              assignees(first: 5) { nodes { login name avatarUrl } }
              labels(first: 10) { nodes { name color } }
            }
            ... on DraftIssue {
              id
              title
              body
            }
          }
          fieldValues(first: 30) {
            nodes {
              __typename
              ... on ProjectV2ItemFieldSingleSelectValue {
                field { ... on ProjectV2FieldCommon { id name } }
                optionId
                name
                color
              }
              ... on ProjectV2ItemFieldIterationValue {
                field { ... on ProjectV2FieldCommon { id name } }
                iterationId
                title
                startDate
                duration
              }
              ... on ProjectV2ItemFieldTextValue {
                field { ... on ProjectV2FieldCommon { id name } }
                text
              }
              ... on ProjectV2ItemFieldNumberValue {
                field { ... on ProjectV2FieldCommon { id name } }
                number
              }
              ... on ProjectV2ItemFieldDateValue {
                field { ... on ProjectV2FieldCommon { id name } }
                date
              }
            }
          }
        }
      }
    }
  }
}
`

// GetProjectTable loads a GitHub Project v2's views, fields, and items.
func (g *GitHubClient) GetProjectTable(ctx context.Context, projectID string, viewNumber int) (*ProjectTable, error) {
	if strings.TrimSpace(projectID) == "" {
		return nil, errors.New("缺少 GitHub Project ID")
	}
	var data struct {
		Node *struct {
			ID     string `json:"id"`
			Number int    `json:"number"`
			Title  string `json:"title"`
			URL    string `json:"url"`
			Closed bool   `json:"closed"`
			Owner  struct {
				Login string `json:"login"`
			} `json:"owner"`
			Views struct {
				Nodes []struct {
					ID            string `json:"id"`
					Number        int    `json:"number"`
					Name          string `json:"name"`
					Layout        string `json:"layout"`
					Filter        string `json:"filter"`
					GroupByFields struct {
						Nodes []struct {
							ID string `json:"id"`
						} `json:"nodes"`
					} `json:"groupByFields"`
					VerticalGroupByFields struct {
						Nodes []struct {
							ID string `json:"id"`
						} `json:"nodes"`
					} `json:"verticalGroupByFields"`
					Fields struct {
						Nodes []struct {
							ID string `json:"id"`
						} `json:"nodes"`
					} `json:"fields"`
				} `json:"nodes"`
			} `json:"views"`
			Fields struct {
				Nodes []struct {
					Typename string `json:"__typename"`
					ID       string `json:"id"`
					Name     string `json:"name"`
					DataType string `json:"dataType"`
					Options  []struct {
						ID    string `json:"id"`
						Name  string `json:"name"`
						Color string `json:"color"`
					} `json:"options"`
					Configuration *struct {
						Iterations          []ProjectIteration `json:"iterations"`
						CompletedIterations []ProjectIteration `json:"completedIterations"`
					} `json:"configuration"`
				} `json:"nodes"`
			} `json:"fields"`
			Items struct {
				Nodes []struct {
					ID      string `json:"id"`
					Type    string `json:"type"`
					Content *struct {
						Typename   string `json:"__typename"`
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
				} `json:"nodes"`
			} `json:"items"`
		} `json:"node"`
	}
	if err := g.doGraphQL(ctx, ghProjectTableQuery, map[string]any{"projectId": projectID}, &data); err != nil {
		return nil, err
	}
	if data.Node == nil || data.Node.ID == "" {
		return nil, errors.New("未找到对应的 GitHub Project")
	}
	n := data.Node
	table := &ProjectTable{
		Project: ProjectSummary{
			ID:         n.ID,
			Number:     n.Number,
			Title:      n.Title,
			URL:        n.URL,
			Owner:      n.Owner.Login,
			Closed:     n.Closed,
			ItemsCount: len(n.Items.Nodes),
		},
	}
	for _, v := range n.Views.Nodes {
		pv := ProjectView{
			ID:     v.ID,
			Number: v.Number,
			Name:   v.Name,
			Layout: ProjectViewLayout(v.Layout),
			Filter: v.Filter,
		}
		if len(v.VerticalGroupByFields.Nodes) > 0 && v.VerticalGroupByFields.Nodes[0].ID != "" {
			pv.GroupByField = v.VerticalGroupByFields.Nodes[0].ID
		} else if len(v.GroupByFields.Nodes) > 0 && v.GroupByFields.Nodes[0].ID != "" {
			pv.GroupByField = v.GroupByFields.Nodes[0].ID
		}
		for _, f := range v.Fields.Nodes {
			if f.ID != "" {
				pv.VisibleFields = append(pv.VisibleFields, f.ID)
			}
		}
		table.Views = append(table.Views, pv)
	}
	if len(table.Views) > 0 {
		table.SelectedView = table.Views[0]
		if viewNumber > 0 {
			for _, v := range table.Views {
				if v.Number == viewNumber {
					table.SelectedView = v
					break
				}
			}
		}
	} else {
		table.SelectedView = ProjectView{Name: "全部条目", Layout: LayoutTable}
	}

	for _, f := range n.Fields.Nodes {
		if f.ID == "" {
			continue
		}
		pf := ProjectField{ID: f.ID, Name: f.Name, DataType: f.DataType}
		for _, o := range f.Options {
			pf.Options = append(pf.Options, ProjectFieldOption{ID: o.ID, Name: o.Name, Color: o.Color})
		}
		if f.Configuration != nil {
			pf.Iterations = append(pf.Iterations, f.Configuration.Iterations...)
			pf.Iterations = append(pf.Iterations, f.Configuration.CompletedIterations...)
		}
		table.Fields = append(table.Fields, pf)
	}

	for _, rawItem := range n.Items.Nodes {
		it := ProjectItem{
			ID:          rawItem.ID,
			ItemType:    rawItem.Type,
			FieldValues: map[string]ProjectFieldValue{},
		}
		if rawItem.Content != nil {
			c := rawItem.Content
			it.ContentID = c.ID
			it.Number = c.Number
			it.Title = c.Title
			it.Body = c.Body
			it.URL = c.URL
			it.State = strings.ToLower(c.State)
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
		for _, fv := range rawItem.FieldValues.Nodes {
			if fv.Field == nil || fv.Field.ID == "" {
				continue
			}
			val := ProjectFieldValue{FieldID: fv.Field.ID, FieldName: fv.Field.Name}
			switch fv.Typename {
			case "ProjectV2ItemFieldSingleSelectValue":
				val.Kind = "single-select"
				val.OptionID = fv.OptionID
				val.OptionName = fv.Name
				val.OptionColor = fv.Color
			case "ProjectV2ItemFieldIterationValue":
				val.Kind = "iteration"
				val.IterationID = fv.IterationID
				val.Text = fv.Title
			case "ProjectV2ItemFieldTextValue":
				val.Kind = "text"
				val.Text = fv.Text
				if it.Title == "" && strings.EqualFold(fv.Field.Name, "Title") {
					it.Title = fv.Text
				}
			case "ProjectV2ItemFieldNumberValue":
				val.Kind = "number"
				val.Number = fv.Number
			case "ProjectV2ItemFieldDateValue":
				val.Kind = "date"
				val.Date = fv.Date
			default:
				continue
			}
			it.FieldValues[fv.Field.ID] = val
		}
		if it.Title == "" {
			it.Title = "(无标题条目)"
		}
		table.Items = append(table.Items, it)
	}
	return table, nil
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
			optCopy := opt
			idxByKey[opt.ID] = len(cols)
			cols = append(cols, ProjectBoardColumn{
				Key:       opt.ID,
				Label:     opt.Name,
				Color:     opt.Color,
				FieldID:   field.ID,
				DropValue: &ProjectFieldMutation{Kind: "single-select", OptionID: optCopy.ID},
			})
		}
	} else {
		for _, it := range field.Iterations {
			itCopy := it
			idxByKey[it.ID] = len(cols)
			cols = append(cols, ProjectBoardColumn{
				Key:       it.ID,
				Label:     it.Title,
				FieldID:   field.ID,
				DropValue: &ProjectFieldMutation{Kind: "iteration", IterationID: itCopy.ID},
			})
		}
	}

	const emptyKey = "__empty__"
	emptyCol := ProjectBoardColumn{
		Key:       emptyKey,
		Label:     "未设置 " + field.Name,
		FieldID:   field.ID,
		DropValue: nil,
	}

	for _, item := range table.Items {
		fv, ok := item.FieldValues[field.ID]
		if !ok {
			emptyCol.Items = append(emptyCol.Items, item)
			continue
		}
		k := fv.OptionID
		if k == "" {
			k = fv.IterationID
		}
		if idx, found := idxByKey[k]; found {
			cols[idx].Items = append(cols[idx].Items, item)
		} else {
			emptyCol.Items = append(emptyCol.Items, item)
		}
	}
	if len(emptyCol.Items) > 0 || len(cols) == 0 {
		cols = append([]ProjectBoardColumn{emptyCol}, cols...)
	}
	return cols, field
}
