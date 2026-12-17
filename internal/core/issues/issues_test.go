package issues

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/credentials"
)

type fakeServer struct {
	URL     string
	handler http.Handler
}

func newFakeServer(fn http.HandlerFunc) *fakeServer {
	return &fakeServer{URL: "http://fake.local", handler: fn}
}

func (f *fakeServer) Client() *http.Client {
	return &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		rec := httptest.NewRecorder()
		r := req.Clone(req.Context())
		if req.Body != nil {
			b, err := io.ReadAll(req.Body)
			if err != nil {
				return nil, err
			}
			r.Body = io.NopCloser(bytes.NewReader(b))
		}
		f.handler.ServeHTTP(rec, r)
		resp := rec.Result()
		resp.Request = req
		return resp, nil
	})}
}

func (f *fakeServer) Close() {}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (fn roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) { return fn(req) }

func TestStoreSaveFindDeleteAndSecretIsolation(t *testing.T) {
	dir := t.TempDir()
	secrets := &credentials.MemorySecrets{}
	st := &Store{Path: filepath.Join(dir, "issues.json"), Secrets: secrets}

	saved, err := st.Save(SourceConfig{
		Provider: ProviderGitHub,
		Label:    "工作仓库",
		Target:   "acme/app",
		AuthMode: AuthToken,
	}, "ghp_supersecret_token")
	if err != nil {
		t.Fatalf("Save: %v", err)
	}
	if saved.ID == "" {
		t.Fatal("expected generated ID")
	}

	// Ensure secret token is NOT written to issues.json.
	raw, err := os.ReadFile(st.Path)
	if err != nil {
		t.Fatalf("read issues.json: %v", err)
	}
	if strings.Contains(string(raw), "ghp_supersecret_token") {
		t.Fatalf("token leaked into issues.json: %s", string(raw))
	}
	if !st.HasToken(saved.ID) {
		t.Fatal("expected HasToken to be true")
	}
	tok, err := st.Token(saved.ID)
	if err != nil || tok != "ghp_supersecret_token" {
		t.Fatalf("Token = %q, %v", tok, err)
	}

	// Updating metadata without passing token must preserve existing token.
	saved.Target = "acme/other"
	updated, err := st.Save(saved, "")
	if err != nil {
		t.Fatalf("Save update: %v", err)
	}
	if updated.Target != "acme/other" {
		t.Fatalf("Target = %q", updated.Target)
	}
	tok, _ = st.Token(saved.ID)
	if tok != "ghp_supersecret_token" {
		t.Fatalf("token lost on metadata update: %q", tok)
	}

	// Delete removes config and secret.
	if err := st.Delete(saved.ID); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	all, err := st.List()
	if err != nil || len(all) != 0 {
		t.Fatalf("List after delete = %v, %v", all, err)
	}
	if st.HasToken(saved.ID) {
		t.Fatal("secret not deleted")
	}
}

func TestGitHubIssuesAndProjectsClient(t *testing.T) {
	var gotPatch map[string]any
	var gotProjectMut map[string]any
	srv := newFakeServer(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer gh_tok_123" {
			http.Error(w, `{"message":"bad credentials"}`, http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/repos/acme/app/issues":
			w.Header().Set("Link", `<http://example/issues?page=2>; rel="next", <http://example/issues?page=3>; rel="last"`)
			_ = json.NewEncoder(w).Encode([]map[string]any{
				{"id": 1, "node_id": "I_1", "number": 42, "title": "修复登录超时", "body": "复现步骤", "state": "open", "html_url": "https://github.com/acme/app/issues/42", "comments": 1, "user": map[string]any{"login": "alice"}, "assignees": []map[string]any{{"login": "bob"}}, "labels": []map[string]any{{"id": 7, "name": "bug", "color": "d73a4a"}}},
				{"id": 2, "number": 43, "title": "PR should be excluded", "state": "open", "pull_request": map[string]any{"url": "x"}},
			})
		case r.Method == http.MethodGet && r.URL.Path == "/search/issues":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"total_count": 1,
				"items": []map[string]any{
					{"id": 1, "number": 42, "title": "修复登录超时", "state": "open", "repository_url": "https://api.github.com/repos/acme/app"},
				},
			})
		case r.Method == http.MethodGet && r.URL.Path == "/repos/acme/app/issues/42":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id": 1, "node_id": "I_1", "number": 42, "title": "修复登录超时", "body": "详细描述", "state": "open",
				"assignees": []map[string]any{{"login": "bob"}}, "labels": []map[string]any{{"name": "bug"}},
			})
		case r.Method == http.MethodGet && r.URL.Path == "/repos/acme/app/issues/42/comments":
			_ = json.NewEncoder(w).Encode([]map[string]any{
				{"id": 100, "body": "已在排查", "user": map[string]any{"login": "bob"}, "created_at": "2026-01-02T03:04:05Z"},
			})
		case r.Method == http.MethodPost && r.URL.Path == "/repos/acme/app/issues":
			var in map[string]any
			_ = json.NewDecoder(r.Body).Decode(&in)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id": 9, "number": 99, "title": in["title"], "body": in["body"], "state": "open",
			})
		case r.Method == http.MethodPatch && r.URL.Path == "/repos/acme/app/issues/42":
			_ = json.NewDecoder(r.Body).Decode(&gotPatch)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id": 1, "number": 42, "title": "修复登录超时", "state": gotPatch["state"],
				"assignees": []map[string]any{{"login": "bob"}, {"login": "carol"}},
				"labels":    []map[string]any{{"name": "bug"}, {"name": "p1"}},
			})
		case r.Method == http.MethodPost && r.URL.Path == "/repos/acme/app/issues/42/comments":
			var in map[string]string
			_ = json.NewDecoder(r.Body).Decode(&in)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id": 101, "body": in["body"], "user": map[string]any{"login": "alice"},
			})
		case r.Method == http.MethodGet && r.URL.Path == "/repos/acme/app/labels":
			_ = json.NewEncoder(w).Encode([]map[string]any{{"id": 7, "name": "bug", "color": "d73a4a"}})
		case r.Method == http.MethodGet && r.URL.Path == "/repos/acme/app/assignees":
			_ = json.NewEncoder(w).Encode([]map[string]any{{"id": 2, "login": "bob"}})
		case r.Method == http.MethodPost && r.URL.Path == "/graphql":
			var body struct {
				Query     string         `json:"query"`
				Variables map[string]any `json:"variables"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			switch {
			case strings.Contains(body.Query, "projectsV2"):
				_ = json.NewEncoder(w).Encode(map[string]any{
					"data": map[string]any{
						"viewer": map[string]any{
							"login": "alice",
							"projectsV2": map[string]any{
								"nodes": []map[string]any{
									{"id": "PVT_1", "number": 3, "title": "Q1 路线图", "url": "https://github.com/users/alice/projects/3", "owner": map[string]any{"login": "alice"}, "items": map[string]any{"totalCount": 2}},
								},
							},
						},
					},
				})
			case strings.Contains(body.Query, "node(id: $projectId)"):
				_ = json.NewEncoder(w).Encode(map[string]any{
					"data": map[string]any{
						"node": map[string]any{
							"id": "PVT_1", "number": 3, "title": "Q1 路线图", "url": "https://github.com/users/alice/projects/3",
							"owner": map[string]any{"login": "alice"},
							"views": map[string]any{
								"nodes": []map[string]any{
									{"id": "V_1", "number": 1, "name": "看板", "layout": "BOARD_LAYOUT", "verticalGroupByFields": map[string]any{"nodes": []map[string]any{{"id": "F_STATUS"}}}},
								},
							},
							"fields": map[string]any{
								"nodes": []map[string]any{
									{"__typename": "ProjectV2SingleSelectField", "id": "F_STATUS", "name": "Status", "dataType": "SINGLE_SELECT", "options": []map[string]any{
										{"id": "OPT_TODO", "name": "Todo", "color": "GRAY"},
										{"id": "OPT_DONE", "name": "Done", "color": "GREEN"},
									}},
								},
							},
							"items": map[string]any{
								"nodes": []map[string]any{
									{
										"id": "PVTI_1", "type": "ISSUE",
										"content": map[string]any{"__typename": "Issue", "id": "I_1", "number": 42, "title": "修复登录超时", "state": "OPEN", "url": "https://github.com/acme/app/issues/42", "repository": map[string]any{"nameWithOwner": "acme/app"}},
										"fieldValues": map[string]any{"nodes": []map[string]any{
											{"__typename": "ProjectV2ItemFieldSingleSelectValue", "field": map[string]any{"id": "F_STATUS", "name": "Status"}, "optionId": "OPT_TODO", "name": "Todo", "color": "GRAY"},
										}},
									},
									{
										"id": "PVTI_2", "type": "DRAFT_ISSUE",
										"content":     map[string]any{"__typename": "DraftIssue", "id": "D_1", "title": "草稿任务"},
										"fieldValues": map[string]any{"nodes": []map[string]any{}},
									},
								},
							},
						},
					},
				})
			case strings.Contains(body.Query, "updateProjectV2ItemFieldValue"):
				gotProjectMut = body.Variables
				_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"updateProjectV2ItemFieldValue": map[string]any{"projectV2Item": map[string]any{"id": "PVTI_1"}}}})
			default:
				http.Error(w, `{"message":"unexpected graphql"}`, http.StatusBadRequest)
			}
		default:
			http.Error(w, `{"message":"not found: `+r.Method+` `+r.URL.Path+`"}`, http.StatusNotFound)
		}
	})
	defer srv.Close()

	// Verify gh CLI auth mode via injected CLIRunner.
	client, err := NewClient(SourceConfig{
		ID:       "src-gh",
		Provider: ProviderGitHub,
		BaseURL:  srv.URL,
		Target:   "acme/app",
		AuthMode: AuthCLI,
	}, Credentials{UseCLI: true, CLIPath: "gh"}, ClientOptions{
		HTTPClient: srv.Client(),
		CLIRunner: func(ctx context.Context, bin string, env []string, dir string, args ...string) (string, string, error) {
			return "gh_tok_123\n", "", nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()

	list, err := client.ListIssues(ctx, ListFilter{State: "open"})
	if err != nil {
		t.Fatalf("ListIssues: %v", err)
	}
	if len(list.Items) != 1 || list.Items[0].Number != 42 || list.TotalPages != 3 || !list.HasMore {
		t.Fatalf("unexpected list result: %+v", list)
	}

	search, err := client.ListIssues(ctx, ListFilter{Query: "超时"})
	if err != nil || len(search.Items) != 1 {
		t.Fatalf("search failed: %+v, %v", search, err)
	}

	detail, err := client.GetIssue(ctx, "", "42")
	if err != nil || len(detail.Comments) != 1 || detail.Comments[0].Body != "已在排查" {
		t.Fatalf("GetIssue: %+v, %v", detail, err)
	}

	created, err := client.CreateIssue(ctx, CreateInput{Title: "新功能", Body: "说明"})
	if err != nil || created.Number != 99 {
		t.Fatalf("CreateIssue: %+v, %v", created, err)
	}

	closed := "closed"
	updated, err := client.UpdateIssue(ctx, "", "42", UpdateInput{
		State:        &closed,
		AddAssignees: []string{"carol"},
		AddLabels:    []string{"p1"},
	})
	if err != nil || !updated.IsClosed() {
		t.Fatalf("UpdateIssue: %+v, %v", updated, err)
	}
	if gotPatch["state"] != "closed" {
		t.Fatalf("patch state = %v", gotPatch["state"])
	}

	cm, err := client.AddComment(ctx, "", "42", "已修复")
	if err != nil || cm.Body != "已修复" {
		t.Fatalf("AddComment: %+v, %v", cm, err)
	}

	meta, err := client.ListMetadata(ctx, "")
	if err != nil || len(meta.Labels) != 1 || len(meta.Assignees) != 1 {
		t.Fatalf("ListMetadata: %+v, %v", meta, err)
	}

	// Test GitHub Projects v2
	pc := client.(GitHubProjectsClient)
	projs, err := pc.ListProjects(ctx, "acme", "app")
	if err != nil || len(projs) != 1 || projs[0].ID != "PVT_1" {
		t.Fatalf("ListProjects: %+v, %v", projs, err)
	}
	table, err := pc.GetProjectTable(ctx, "PVT_1", 1)
	if err != nil || len(table.Items) != 2 || table.SelectedView.Layout != LayoutBoard {
		t.Fatalf("GetProjectTable: %+v, %v", table, err)
	}
	cols, field := BuildProjectBoardColumns(table)
	if field == nil || field.ID != "F_STATUS" || len(cols) != 3 { // empty + Todo + Done
		t.Fatalf("BuildProjectBoardColumns: field=%+v cols=%+v", field, cols)
	}
	if err := pc.UpdateProjectItemField(ctx, "PVT_1", "PVTI_1", "F_STATUS", &ProjectFieldMutation{Kind: "single-select", OptionID: "OPT_DONE"}); err != nil {
		t.Fatalf("UpdateProjectItemField: %v", err)
	}
	if gotProjectMut["value"] != "OPT_DONE" {
		t.Fatalf("unexpected project mutation vars: %+v", gotProjectMut)
	}
}

func TestGitLabClient(t *testing.T) {
	var gotPut map[string]any
	srv := newFakeServer(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("PRIVATE-TOKEN") != "glpat-xyz" {
			http.Error(w, `{"message":"401 Unauthorized"}`, http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v4/projects/team/web/issues":
			w.Header().Set("X-Total-Pages", "2")
			if r.URL.Query().Get("iids[]") == "7" {
				_ = json.NewEncoder(w).Encode([]map[string]any{{"id": 70, "iid": 7, "title": "七号任务", "state": "opened"}})
				return
			}
			_ = json.NewEncoder(w).Encode([]map[string]any{
				{"id": 70, "iid": 7, "title": "七号任务", "state": "opened", "labels": []string{"frontend"}, "assignees": []map[string]any{{"id": 5, "username": "lin"}}},
			})
		case r.Method == http.MethodGet && r.URL.Path == "/api/v4/projects/team/web/issues/7":
			_ = json.NewEncoder(w).Encode(map[string]any{"id": 70, "iid": 7, "title": "七号任务", "description": "详情", "state": "opened", "web_url": "https://gitlab.example/team/web/-/issues/7"})
		case r.Method == http.MethodGet && r.URL.Path == "/api/v4/projects/team/web/issues/7/notes":
			_ = json.NewEncoder(w).Encode([]map[string]any{
				{"id": 1, "body": "assigned to @lin", "system": true},
				{"id": 2, "body": "今天处理", "system": false, "author": map[string]any{"username": "lin"}},
			})
		case r.Method == http.MethodPost && r.URL.Path == "/api/v4/projects/team/web/issues":
			_ = json.NewEncoder(w).Encode(map[string]any{"id": 71, "iid": 8, "title": "新建 GitLab Issue", "state": "opened"})
		case r.Method == http.MethodPut && r.URL.Path == "/api/v4/projects/team/web/issues/7":
			_ = json.NewDecoder(r.Body).Decode(&gotPut)
			_ = json.NewEncoder(w).Encode(map[string]any{"id": 70, "iid": 7, "title": "七号任务", "state": "closed", "labels": []string{"done"}})
		case r.Method == http.MethodPost && r.URL.Path == "/api/v4/projects/team/web/issues/7/notes":
			_ = json.NewEncoder(w).Encode(map[string]any{"id": 3, "body": "已解决", "author": map[string]any{"username": "lin"}})
		case r.Method == http.MethodGet && r.URL.Path == "/api/v4/projects/team/web/members/all":
			_ = json.NewEncoder(w).Encode([]map[string]any{{"id": 5, "username": "lin", "name": "林"}})
		case r.Method == http.MethodGet && r.URL.Path == "/api/v4/projects/team/web/labels":
			_ = json.NewEncoder(w).Encode([]map[string]any{{"id": 1, "name": "frontend", "color": "#428bca"}})
		default:
			http.Error(w, r.URL.Path, http.StatusNotFound)
		}
	})
	defer srv.Close()

	client, err := NewClient(SourceConfig{
		ID:       "src-gl",
		Provider: ProviderGitLab,
		BaseURL:  srv.URL,
		Target:   "team/web",
		AuthMode: AuthCLI,
	}, Credentials{UseCLI: true, CLIPath: "glab"}, ClientOptions{
		HTTPClient: srv.Client(),
		CLIRunner: func(ctx context.Context, bin string, env []string, dir string, args ...string) (string, string, error) {
			return "glpat-xyz\n", "", nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()

	res, err := client.ListIssues(ctx, ListFilter{State: "open"})
	if err != nil || len(res.Items) != 1 || res.TotalPages != 2 {
		t.Fatalf("ListIssues: %+v, %v", res, err)
	}
	byIID, err := client.ListIssues(ctx, ListFilter{Query: "#7"})
	if err != nil || len(byIID.Items) != 1 || byIID.Items[0].Number != 7 {
		t.Fatalf("ListIssues #7: %+v, %v", byIID, err)
	}
	detail, err := client.GetIssue(ctx, "", "7")
	if err != nil || len(detail.Comments) != 1 || detail.Comments[0].Body != "今天处理" {
		t.Fatalf("GetIssue (system note should be filtered): %+v, %v", detail, err)
	}
	closed := "closed"
	upd, err := client.UpdateIssue(ctx, "", "7", UpdateInput{State: &closed, AddLabels: []string{"done"}, Assignees: &[]string{"lin"}})
	if err != nil || !upd.IsClosed() || gotPut["state_event"] != "close" {
		t.Fatalf("UpdateIssue: %+v, %v, put=%+v", upd, err, gotPut)
	}
	if cm, err := client.AddComment(ctx, "", "7", "已解决"); err != nil || cm.Body != "已解决" {
		t.Fatalf("AddComment: %+v, %v", cm, err)
	}
}

func TestLinearClient(t *testing.T) {
	srv := newFakeServer(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "lin_api_key" {
			http.Error(w, `{"errors":[{"message":"Authentication required"}]}`, http.StatusUnauthorized)
			return
		}
		var req struct {
			Query     string         `json:"query"`
			Variables map[string]any `json:"variables"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		w.Header().Set("Content-Type", "application/json")
		issueJSON := map[string]any{
			"id": "uuid-1", "identifier": "ENG-12", "number": 12, "title": "支持深色模式", "description": "需要适配暗色主题",
			"url": "https://linear.app/acme/issue/ENG-12", "priority": 2,
			"state":    map[string]any{"id": "st-1", "name": "In Progress", "type": "started"},
			"team":     map[string]any{"id": "tm-1", "key": "ENG", "name": "Engineering", "states": map[string]any{"nodes": []map[string]any{{"id": "st-1", "name": "In Progress", "type": "started"}, {"id": "st-2", "name": "Done", "type": "completed"}}}},
			"assignee": map[string]any{"id": "u-1", "displayName": "chen"},
			"labels":   map[string]any{"nodes": []map[string]any{{"id": "lb-1", "name": "UI"}}},
			"comments": map[string]any{"nodes": []map[string]any{{"id": "c-1", "body": "开始做了", "user": map[string]any{"id": "u-1", "displayName": "chen"}}}},
		}
		switch {
		case strings.Contains(req.Query, "issues("):
			_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"issues": map[string]any{"nodes": []any{issueJSON}, "pageInfo": map[string]any{"hasNextPage": false}}}})
		case strings.Contains(req.Query, "searchIssues"):
			_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"searchIssues": map[string]any{"nodes": []any{issueJSON}}}})
		case strings.Contains(req.Query, "issue(id:"):
			_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"issue": issueJSON}})
		case strings.Contains(req.Query, "teams("):
			_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{
				"viewer": map[string]any{"id": "u-1", "displayName": "chen"},
				"teams": map[string]any{"nodes": []map[string]any{{
					"id": "tm-1", "key": "ENG", "name": "Engineering",
					"states":  map[string]any{"nodes": []map[string]any{{"id": "st-1", "name": "In Progress", "type": "started"}, {"id": "st-2", "name": "Done", "type": "completed"}}},
					"labels":  map[string]any{"nodes": []map[string]any{{"id": "lb-1", "name": "UI"}}},
					"members": map[string]any{"nodes": []map[string]any{{"id": "u-1", "displayName": "chen"}}},
				}}},
			}})
		case strings.Contains(req.Query, "issueCreate"):
			_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"issueCreate": map[string]any{"success": true, "issue": issueJSON}}})
		case strings.Contains(req.Query, "issueUpdate"):
			issueJSON["state"] = map[string]any{"id": "st-2", "name": "Done", "type": "completed"}
			_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"issueUpdate": map[string]any{"success": true, "issue": issueJSON}}})
		case strings.Contains(req.Query, "commentCreate"):
			_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"commentCreate": map[string]any{"success": true, "comment": map[string]any{"id": "c-2", "body": "搞定", "user": map[string]any{"displayName": "chen"}}}}})
		}
	})
	defer srv.Close()

	client, err := NewClient(SourceConfig{ID: "src-lin", Provider: ProviderLinear, BaseURL: srv.URL, Target: "ENG"}, Credentials{Token: "lin_api_key"}, ClientOptions{HTTPClient: srv.Client()})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	res, err := client.ListIssues(ctx, ListFilter{State: "open"})
	if err != nil || len(res.Items) != 1 || res.Items[0].Key != "ENG-12" {
		t.Fatalf("ListIssues: %+v, %v", res, err)
	}
	detail, err := client.GetIssue(ctx, "", "ENG-12")
	if err != nil || len(detail.Transitions) != 2 || len(detail.Comments) != 1 {
		t.Fatalf("GetIssue: %+v, %v", detail, err)
	}
	st2 := "st-2"
	upd, err := client.UpdateIssue(ctx, "", "ENG-12", UpdateInput{StateID: &st2})
	if err != nil || !upd.IsClosed() {
		t.Fatalf("UpdateIssue: %+v, %v", upd, err)
	}
	if cm, err := client.AddComment(ctx, "", "ENG-12", "搞定"); err != nil || cm.Body != "搞定" {
		t.Fatalf("AddComment: %+v, %v", cm, err)
	}
}

func TestJiraCloudAndADF(t *testing.T) {
	expectedAuth := "Basic " + base64.StdEncoding.EncodeToString([]byte("dev@acme.com:jira_tok"))
	var gotTransition string
	srv := newFakeServer(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != expectedAuth {
			http.Error(w, `{"errorMessages":["Unauthorized"]}`, http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		adfDesc := MarkdownToADF("第一段说明\n\n第二段说明")
		issuePayload := map[string]any{
			"id": "10001", "key": "PROJ-5",
			"transitions": []map[string]any{
				{"id": "31", "name": "完成", "to": map[string]any{"id": "3", "name": "Done", "statusCategory": map[string]any{"key": "done"}}},
			},
			"fields": map[string]any{
				"summary":     "修复导出编码",
				"description": adfDesc,
				"labels":      []string{"backend"},
				"project":     map[string]any{"id": "100", "key": "PROJ", "name": "Main"},
				"status":      map[string]any{"id": "1", "name": "In Progress", "statusCategory": map[string]any{"key": "indeterminate"}},
				"assignee":    map[string]any{"accountId": "acc-1", "displayName": "张工"},
				"comment": map[string]any{
					"total":    1,
					"comments": []map[string]any{{"id": "501", "author": map[string]any{"displayName": "张工"}, "body": MarkdownToADF("已确认复现")}},
				},
			},
		}
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/rest/api/3/search/jql":
			_ = json.NewEncoder(w).Encode(map[string]any{"issues": []any{issuePayload}, "isLast": true})
		case r.Method == http.MethodGet && r.URL.Path == "/rest/api/3/issue/PROJ-5":
			_ = json.NewEncoder(w).Encode(issuePayload)
		case r.Method == http.MethodPost && r.URL.Path == "/rest/api/3/issue":
			_ = json.NewEncoder(w).Encode(map[string]any{"id": "10002", "key": "PROJ-6"})
		case r.Method == http.MethodGet && r.URL.Path == "/rest/api/3/issue/PROJ-6":
			issuePayload["key"] = "PROJ-6"
			_ = json.NewEncoder(w).Encode(issuePayload)
		case r.Method == http.MethodPut && r.URL.Path == "/rest/api/3/issue/PROJ-5":
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodPut && r.URL.Path == "/rest/api/3/issue/PROJ-5/assignee":
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodPost && r.URL.Path == "/rest/api/3/issue/PROJ-5/transitions":
			var body struct {
				Transition struct{ ID string } `json:"transition"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			gotTransition = body.Transition.ID
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodPost && r.URL.Path == "/rest/api/3/issue/PROJ-5/comment":
			_ = json.NewEncoder(w).Encode(map[string]any{"id": "502", "author": map[string]any{"displayName": "张工"}, "body": MarkdownToADF("已提交修复")})
		default:
			http.Error(w, r.URL.Path, http.StatusNotFound)
		}
	})
	defer srv.Close()

	client, err := NewClient(SourceConfig{
		ID:       "src-jira",
		Provider: ProviderJira,
		BaseURL:  srv.URL,
		Email:    "dev@acme.com",
		Target:   "PROJ",
	}, Credentials{Token: "jira_tok", Email: "dev@acme.com"}, ClientOptions{HTTPClient: srv.Client()})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	res, err := client.ListIssues(ctx, ListFilter{State: "open"})
	if err != nil || len(res.Items) != 1 || res.Items[0].Key != "PROJ-5" {
		t.Fatalf("ListIssues: %+v, %v", res, err)
	}
	if !strings.Contains(res.Items[0].Body, "第一段说明") || !strings.Contains(res.Items[0].Body, "第二段说明") {
		t.Fatalf("ADF conversion failed: %q", res.Items[0].Body)
	}
	trID := "31"
	if _, err := client.UpdateIssue(ctx, "", "PROJ-5", UpdateInput{TransitionID: &trID, AddLabels: []string{"urgent"}}); err != nil {
		t.Fatalf("UpdateIssue: %v", err)
	}
	if gotTransition != "31" {
		t.Fatalf("transition = %q, want 31", gotTransition)
	}
	if cm, err := client.AddComment(ctx, "", "PROJ-5", "已提交修复"); err != nil || cm.Body != "已提交修复" {
		t.Fatalf("AddComment: %+v, %v", cm, err)
	}
}

func TestGiteaClient(t *testing.T) {
	var gotLabelsPut []int64
	srv := newFakeServer(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "token gt_tok" {
			http.Error(w, `{"message":"unauthorized"}`, http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/repos/org/core/issues":
			w.Header().Set("X-Total-Count", "1")
			_ = json.NewEncoder(w).Encode([]map[string]any{
				{"id": 10, "number": 3, "title": "清理过期缓存", "body": "细节", "state": "open", "labels": []map[string]any{{"id": 21, "name": "ops"}}},
			})
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/repos/org/core/issues/3":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id": 10, "number": 3, "title": "清理过期缓存", "body": "细节", "state": "open", "labels": []map[string]any{{"id": 21, "name": "ops"}},
			})
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/repos/org/core/issues/3/comments":
			_ = json.NewEncoder(w).Encode([]map[string]any{{"id": 9, "body": "看看日志", "user": map[string]any{"login": "wang"}}})
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/repos/org/core/labels":
			_ = json.NewEncoder(w).Encode([]map[string]any{{"id": 21, "name": "ops"}, {"id": 22, "name": "bug"}})
		case r.Method == http.MethodPatch && r.URL.Path == "/api/v1/repos/org/core/issues/3":
			_ = json.NewEncoder(w).Encode(map[string]any{"id": 10, "number": 3, "title": "清理过期缓存", "state": "closed"})
		case r.Method == http.MethodPut && r.URL.Path == "/api/v1/repos/org/core/issues/3/labels":
			var body struct {
				Labels []int64 `json:"labels"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			gotLabelsPut = body.Labels
			_ = json.NewEncoder(w).Encode([]map[string]any{})
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/repos/org/core/issues/3/comments":
			_ = json.NewEncoder(w).Encode(map[string]any{"id": 10, "body": "完成", "user": map[string]any{"login": "wang"}})
		default:
			http.Error(w, r.URL.Path, http.StatusNotFound)
		}
	})
	defer srv.Close()

	client, err := NewClient(SourceConfig{ID: "src-gt", Provider: ProviderGitea, BaseURL: srv.URL, Target: "org/core"}, Credentials{Token: "gt_tok"}, ClientOptions{HTTPClient: srv.Client()})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	res, err := client.ListIssues(ctx, ListFilter{State: "open"})
	if err != nil || len(res.Items) != 1 || res.Items[0].Number != 3 {
		t.Fatalf("ListIssues: %+v, %v", res, err)
	}
	closed := "closed"
	if _, err := client.UpdateIssue(ctx, "", "3", UpdateInput{State: &closed, AddLabels: []string{"bug"}}); err != nil {
		t.Fatalf("UpdateIssue: %v", err)
	}
	if len(gotLabelsPut) != 2 {
		t.Fatalf("expected 2 label IDs, got %v", gotLabelsPut)
	}
	if cm, err := client.AddComment(ctx, "", "3", "完成"); err != nil || cm.Body != "完成" {
		t.Fatalf("AddComment: %+v, %v", cm, err)
	}
}

func TestParseGitRemoteAndPrompt(t *testing.T) {
	cases := []struct {
		url      string
		provider Provider
		target   string
	}{
		{"git@github.com:acme/alcove.git", ProviderGitHub, "acme/alcove"},
		{"https://gitlab.example.com/group/sub/repo.git", ProviderGitLab, "group/sub/repo"},
		{"https://codeberg.org/dev/tool.git", ProviderGitea, "dev/tool"},
	}
	for _, tc := range cases {
		p, _, _, target, ok := ParseGitRemote(tc.url)
		if !ok || p != tc.provider || target != tc.target {
			t.Errorf("ParseGitRemote(%q) = (%v, %q, %v), want (%v, %q, true)", tc.url, p, target, ok, tc.provider, tc.target)
		}
	}

	prompt := FormatTaskPrompt(Issue{
		Provider: ProviderGitHub,
		Key:      "#42",
		Repo:     "acme/alcove",
		Title:    "修复构建",
		URL:      "https://github.com/acme/alcove/issues/42",
		Body:     "CI 在 Windows 下失败",
		Comments: []Comment{{Author: User{Login: "alice"}, Body: "请检查路径分隔符"}},
	})
	for _, want := range []string{"#42", "修复构建", "acme/alcove", "CI 在 Windows 下失败", "请检查路径分隔符"} {
		if !strings.Contains(prompt, want) {
			t.Fatalf("prompt missing %q:\n%s", want, prompt)
		}
	}
}
