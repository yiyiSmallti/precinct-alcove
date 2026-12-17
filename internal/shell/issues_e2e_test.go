package shell

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/issues"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/workspace"
)

type shellRoundTripFunc func(*http.Request) (*http.Response, error)

func (fn shellRoundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) { return fn(req) }

func fakeShellHTTPClient(handler http.HandlerFunc) *http.Client {
	return &http.Client{Transport: shellRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		rec := httptest.NewRecorder()
		r := req.Clone(req.Context())
		if req.Body != nil {
			b, err := io.ReadAll(req.Body)
			if err != nil {
				return nil, err
			}
			r.Body = io.NopCloser(bytes.NewReader(b))
		}
		handler(rec, r)
		resp := rec.Result()
		resp.Request = req
		return resp, nil
	})}
}

// TestIssuesPageLifecycle exercises the Issue page end-to-end: sidebar entry,
// listing, detail view, comment posting, status/label updates, GitHub Projects
// table & board switching and card column move, and one-click task launch.
func TestIssuesPageLifecycle(t *testing.T) {
	s, tt := newShell(t)
	tt.SetSize(1280, 1100)

	var mu sync.Mutex
	issueState := "open"
	issueLabels := []map[string]any{{"id": 1, "name": "bug"}}
	comments := []map[string]any{{"id": 10, "body": "已有复现日志", "user": map[string]any{"login": "bob"}}}
	cardStatusID := "OPT_TODO"
	cardStatusName := "Todo"

	hc := fakeShellHTTPClient(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/repos/acme/app/issues":
			_ = json.NewEncoder(w).Encode([]map[string]any{
				{
					"id": 1, "node_id": "I_1", "number": 42, "title": "修复同步卡死",
					"body": "在弱网下会重试失败", "state": issueState,
					"html_url": "https://github.com/acme/app/issues/42",
					"comments": len(comments), "user": map[string]any{"login": "alice"},
					"assignees": []map[string]any{{"login": "bob"}},
					"labels":    issueLabels,
				},
			})
		case r.Method == http.MethodGet && r.URL.Path == "/repos/acme/app/issues/42":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id": 1, "node_id": "I_1", "number": 42, "title": "修复同步卡死",
				"body": "在弱网下会重试失败", "state": issueState,
				"html_url":  "https://github.com/acme/app/issues/42",
				"assignees": []map[string]any{{"login": "bob"}},
				"labels":    issueLabels,
			})
		case r.Method == http.MethodGet && r.URL.Path == "/repos/acme/app/issues/42/comments":
			_ = json.NewEncoder(w).Encode(comments)
		case r.Method == http.MethodPost && r.URL.Path == "/repos/acme/app/issues/42/comments":
			var in map[string]string
			_ = json.NewDecoder(r.Body).Decode(&in)
			cm := map[string]any{"id": 11, "body": in["body"], "user": map[string]any{"login": "alice"}}
			comments = append(comments, cm)
			_ = json.NewEncoder(w).Encode(cm)
		case r.Method == http.MethodPatch && r.URL.Path == "/repos/acme/app/issues/42":
			var in map[string]any
			_ = json.NewDecoder(r.Body).Decode(&in)
			if st, ok := in["state"].(string); ok {
				issueState = st
			}
			if lbs, ok := in["labels"].([]any); ok {
				issueLabels = nil
				for i, raw := range lbs {
					if name, ok := raw.(string); ok {
						issueLabels = append(issueLabels, map[string]any{"id": i + 1, "name": name})
					}
				}
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id": 1, "number": 42, "title": "修复同步卡死", "state": issueState, "labels": issueLabels,
			})
		case r.Method == http.MethodGet && r.URL.Path == "/repos/acme/app/labels":
			_ = json.NewEncoder(w).Encode([]map[string]any{{"id": 1, "name": "bug"}, {"id": 2, "name": "priority"}})
		case r.Method == http.MethodGet && r.URL.Path == "/repos/acme/app/assignees":
			_ = json.NewEncoder(w).Encode([]map[string]any{{"id": 2, "login": "bob"}, {"id": 3, "login": "carol"}})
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
							"projectsV2": map[string]any{
								"nodes": []map[string]any{
									{"id": "PVT_1", "number": 1, "title": "发版看板", "url": "https://github.com/users/alice/projects/1", "items": map[string]any{"totalCount": 1}},
								},
							},
						},
					},
				})
			case strings.Contains(body.Query, "node(id: $projectId)"):
				_ = json.NewEncoder(w).Encode(map[string]any{
					"data": map[string]any{
						"node": map[string]any{
							"id": "PVT_1", "number": 1, "title": "发版看板", "url": "https://github.com/users/alice/projects/1",
							"views": map[string]any{"nodes": []map[string]any{
								{"id": "V1", "number": 1, "name": "主看板", "layout": "BOARD_LAYOUT", "verticalGroupByFields": map[string]any{"nodes": []map[string]any{{"id": "F_STATUS"}}}},
							}},
							"fields": map[string]any{"nodes": []map[string]any{
								{"__typename": "ProjectV2SingleSelectField", "id": "F_STATUS", "name": "Status", "dataType": "SINGLE_SELECT", "options": []map[string]any{
									{"id": "OPT_TODO", "name": "Todo"},
									{"id": "OPT_DONE", "name": "Done"},
								}},
							}},
							"items": map[string]any{"nodes": []map[string]any{
								{
									"id": "PVTI_1", "type": "ISSUE",
									"content": map[string]any{"__typename": "Issue", "id": "I_1", "number": 42, "title": "修复同步卡死", "state": "OPEN", "repository": map[string]any{"nameWithOwner": "acme/app"}},
									"fieldValues": map[string]any{"nodes": []map[string]any{
										{"__typename": "ProjectV2ItemFieldSingleSelectValue", "field": map[string]any{"id": "F_STATUS", "name": "Status"}, "optionId": cardStatusID, "name": cardStatusName},
									}},
								},
							}},
						},
					},
				})
			case strings.Contains(body.Query, "updateProjectV2ItemFieldValue"):
				if v, ok := body.Variables["value"].(string); ok && v == "OPT_DONE" {
					cardStatusID, cardStatusName = "OPT_DONE", "Done"
				}
				_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"updateProjectV2ItemFieldValue": map[string]any{"projectV2Item": map[string]any{"id": "PVTI_1"}}}})
			}
		default:
			http.Error(w, r.URL.Path, http.StatusNotFound)
		}
	})
	s.App.SetIssueTestHooks(hc, func(ctx context.Context, bin string, env []string, dir string, args ...string) (string, string, error) {
		return "", "not logged in", context.Canceled
	})

	if _, err := s.App.SaveIssueSource(issues.SourceConfig{
		Provider: issues.ProviderGitHub,
		Label:    "核心仓库",
		BaseURL:  "http://fake.local",
		Target:   "acme/app",
		AuthMode: issues.AuthToken,
	}, "ghp_test_token"); err != nil {
		t.Fatal(err)
	}

	wsDir := t.TempDir()
	ws, err := s.App.Workspaces.Create("acme-app", wsDir)
	if err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	s.workspaces = []workspace.Workspace{*ws}
	s.curWS = ws.ID
	s.page = PageTasks
	s.mu.Unlock()
	tt.Frame()

	// 1. Open Issue page from sidebar
	if err := tt.Click("Issue"); err != nil {
		t.Fatalf("click Issue in sidebar: %v; texts: %v", err, tt.Texts())
	}
	until(t, tt, s, func() bool { return s.page == PageIssues && len(s.issues.items) == 1 })
	tt.Frame()
	if !tt.HasText("修复同步卡死") || !tt.HasText("#42") {
		t.Fatalf("issue list missing expected issue; texts: %v", tt.Texts())
	}

	// 2. Open Issue detail
	if err := tt.Click("#42 修复同步卡死"); err != nil {
		t.Fatalf("click issue row: %v", err)
	}
	until(t, tt, s, func() bool {
		return s.issues.detail != nil && !s.issues.detailLoading && len(s.issues.detail.Comments) == 1
	})
	tt.Frame()
	if !tt.HasText("已有复现日志") || !tt.HasText("一键从 Issue 开任务") {
		t.Fatalf("detail missing expected content; texts: %v", tt.Texts())
	}

	// 3. Post a comment
	s.mu.Lock()
	s.issues.commentDraft = "已定位到超时参数"
	s.mu.Unlock()
	tt.Frame()
	if err := tt.Click("发表评论"); err != nil {
		t.Fatalf("click 发表评论: %v", err)
	}
	until(t, tt, s, func() bool { return s.issues.detail != nil && len(s.issues.detail.Comments) == 2 })

	// 4. Add label via metadata quick chip
	tt.Frame()
	if err := tt.Click("+ priority"); err != nil {
		t.Fatalf("click + priority: %v; texts: %v", err, tt.Texts())
	}
	until(t, tt, s, func() bool {
		return s.issues.detail != nil && !s.issues.mutating && len(s.issues.detail.Labels) == 2
	})

	// 5. Switch to GitHub Projects (board + table) and move card to Done
	if err := tt.Click("GitHub Projects"); err != nil {
		t.Fatalf("click Projects segment: %v; texts: %v", err, tt.Texts())
	}
	until(t, tt, s, func() bool { return s.issues.projects.table != nil && len(s.issues.projects.table.Items) == 1 })
	tt.Frame()
	if !tt.HasText("发版看板") || !tt.HasText("Todo") || !tt.HasText("Done") {
		t.Fatalf("project board missing expected columns; texts: %v", tt.Texts())
	}
	if err := tt.Click("移至列"); err != nil {
		t.Fatalf("click 移至列: %v", err)
	}
	tt.Frame()
	if err := tt.Click("Done"); err != nil {
		t.Fatalf("click Done target column: %v", err)
	}
	until(t, tt, s, func() bool {
		mu.Lock()
		defer mu.Unlock()
		return cardStatusID == "OPT_DONE" && !s.issues.projects.mutating
	})

	// Switch to Table view
	if err := tt.Click("表格视图"); err != nil {
		t.Fatalf("click 表格视图: %v", err)
	}
	tt.Frame()
	if !tt.HasText("条目") || !tt.HasText("修复同步卡死") {
		t.Fatalf("project table missing expected rows; texts: %v", tt.Texts())
	}

	// 6. One-click launch task from Issue
	if err := tt.Click("开任务"); err != nil {
		t.Fatalf("click 开任务: %v", err)
	}
	until(t, tt, s, func() bool { return s.page == pageWS+ws.ID })
}
