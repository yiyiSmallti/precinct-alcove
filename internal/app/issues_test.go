package app

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/credentials"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/issues"
)

type issueRoundTripFunc func(*http.Request) (*http.Response, error)

func (fn issueRoundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) { return fn(req) }

func fakeIssueHTTPClient(handler http.HandlerFunc) *http.Client {
	return &http.Client{Transport: issueRoundTripFunc(func(req *http.Request) (*http.Response, error) {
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

func TestAppIssuesEndToEnd(t *testing.T) {
	dir := t.TempDir()
	idx := filepath.Join(dir, "index.js")
	if err := os.WriteFile(idx, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	secrets := &credentials.MemorySecrets{}
	a, err := New(Config{DataDir: dir, IndexBin: idx, Secrets: secrets})
	if err != nil {
		t.Fatal(err)
	}

	var updatedField string
	hc := fakeIssueHTTPClient(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer tok_app_1" {
			http.Error(w, `{"message":"unauthorized"}`, http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v3/repos/acme/web/issues":
			_ = json.NewEncoder(w).Encode([]map[string]any{
				{"id": 1, "number": 11, "title": "首页闪烁", "state": "open", "body": "复现步骤"},
			})
		case r.Method == http.MethodGet && r.URL.Path == "/api/v3/repos/acme/web/issues/11":
			_ = json.NewEncoder(w).Encode(map[string]any{"id": 1, "number": 11, "title": "首页闪烁", "state": "open", "body": "复现步骤"})
		case r.Method == http.MethodGet && r.URL.Path == "/api/v3/repos/acme/web/issues/11/comments":
			_ = json.NewEncoder(w).Encode([]map[string]any{})
		case r.Method == http.MethodPost && r.URL.Path == "/api/v3/repos/acme/web/issues/11/comments":
			_ = json.NewEncoder(w).Encode(map[string]any{"id": 88, "body": "正在修", "user": map[string]any{"login": "me"}})
		case r.Method == http.MethodPost && r.URL.Path == "/api/graphql":
			var req struct {
				Query     string         `json:"query"`
				Variables map[string]any `json:"variables"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			switch {
			case strings.Contains(req.Query, "projectsV2"):
				_ = json.NewEncoder(w).Encode(map[string]any{
					"data": map[string]any{
						"viewer": map[string]any{
							"projectsV2": map[string]any{
								"nodes": []map[string]any{{"id": "PVT_A", "number": 1, "title": "迭代看板"}},
							},
						},
					},
				})
			case strings.Contains(req.Query, "updateProjectV2ItemFieldValue"):
				updatedField, _ = req.Variables["value"].(string)
				_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"updateProjectV2ItemFieldValue": map[string]any{"projectV2Item": map[string]any{"id": "I1"}}}})
			}
		default:
			http.Error(w, r.URL.Path, http.StatusNotFound)
		}
	})
	a.SetIssueTestHooks(hc, func(ctx context.Context, bin string, env []string, dir string, args ...string) (string, string, error) {
		return "Logged in to github.com account alice (oauth_token)\n", "", nil
	})

	saved, err := a.SaveIssueSource(issues.SourceConfig{
		Provider: issues.ProviderGitHub,
		Label:    "主仓库",
		BaseURL:  "http://fake.local",
		Target:   "acme/web",
		AuthMode: issues.AuthToken,
	}, "tok_app_1")
	if err != nil {
		t.Fatalf("SaveIssueSource: %v", err)
	}
	if !a.IssueSourceHasToken(saved.ID) {
		t.Fatal("expected token in secret store")
	}

	ctx := context.Background()
	st := a.ProbeIssueCLI(ctx, issues.ProviderGitHub, "github.com")
	if !st.LoggedIn || st.Account != "alice" {
		t.Fatalf("ProbeIssueCLI = %+v", st)
	}

	res, err := a.ListIssues(ctx, saved.ID, issues.ListFilter{State: "open"})
	if err != nil || len(res.Items) != 1 || res.Items[0].Number != 11 {
		t.Fatalf("ListIssues: %+v, %v", res, err)
	}
	cm, err := a.AddIssueComment(ctx, saved.ID, "", "#11", "正在修")
	if err != nil || cm.Body != "正在修" {
		t.Fatalf("AddIssueComment: %+v, %v", cm, err)
	}
	projs, err := a.ListGitHubProjects(ctx, saved.ID, "acme", "web")
	if err != nil || len(projs) != 1 || projs[0].Title != "迭代看板" {
		t.Fatalf("ListGitHubProjects: %+v, %v", projs, err)
	}
	if err := a.UpdateGitHubProjectField(ctx, saved.ID, "PVT_A", "I1", "F1", &issues.ProjectFieldMutation{Kind: "single-select", OptionID: "OPT_2"}); err != nil {
		t.Fatalf("UpdateGitHubProjectField: %v", err)
	}
	if updatedField != "OPT_2" {
		t.Fatalf("updatedField = %q", updatedField)
	}

	if err := a.DeleteIssueSource(saved.ID); err != nil {
		t.Fatalf("DeleteIssueSource: %v", err)
	}
	list, err := a.IssueSources()
	if err != nil || len(list) != 0 {
		t.Fatalf("sources after delete = %v, %v", list, err)
	}
}
