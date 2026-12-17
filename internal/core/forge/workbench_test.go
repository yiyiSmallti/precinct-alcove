package forge

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
)

func checkout(t *testing.T, remote string) string {
	t.Helper()
	dir := t.TempDir()
	for _, args := range [][]string{{"init", "-b", "feat/item"}, {"remote", "add", "origin", remote}} {
		if _, err := git(t.Context(), dir, args...); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

type localTransport struct{ server *url.URL }

func (rt localTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	if r.Host == "" { // a redirect's
		r.Host = r.URL.Host
	}
	r.URL.Scheme = rt.server.Scheme
	r.URL.Host = rt.server.Host
	return http.DefaultTransport.RoundTrip(r)
}
func standIn(t *testing.T, f http.HandlerFunc) {
	server := httptest.NewServer(f)
	u, _ := url.Parse(server.URL)
	previous := httpClient
	local := *previous
	local.Transport = localTransport{u}
	httpClient = &local
	// What other tests learned of servers by the same name is not true here.
	for _, m := range []*sync.Map{&upstreams, &verified} {
		m.Clear()
	}
	giteaMu.Lock()
	clear(giteaBases)
	giteaMu.Unlock()
	t.Cleanup(func() { httpClient = previous; server.Close() })
}

func TestPRWorkbenchHosted(t *testing.T) {
	for _, tc := range []struct{ kind, origin, route, detail, number, reviewer, field string }{
		{"gitlab", "git@gitlab.com:group/sub/repo.git", "/api/v4/projects/group%2Fsub%2Frepo/merge_requests", `{"id":899,"iid":7,"title":"change","state":"opened","source_branch":"feat/item","target_branch":"main","sha":"abc","has_conflicts":true,"head_pipeline":{"id":5},"reviewers":[{"username":"Lee"}]}`, `{"iid":7,"id":899}`, "45", "reviewer_ids"},
		{"bitbucket", "https://bitbucket.org/team/repo.git", "/2.0/repositories/team/repo/pullrequests", `{"id":7,"state":"OPEN","source":{"branch":{"name":"feat/item"},"commit":{"hash":"abc"}},"destination":{"branch":{"name":"main"}},"reviewers":[{"display_name":"Lee"}]}`, `{"id":7}`, "11111111-2222-3333-4444-555555555555", "reviewers"},
		{"azure", "git@ssh.dev.azure.com:v3/team/Test%20Project/repo", "/team/Test%20Project/_apis/git/repositories/repo/pullrequests", `{"pullRequestId":7,"status":"active","sourceRefName":"refs/heads/feat/item","targetRefName":"refs/heads/main","lastMergeSourceCommit":{"commitId":"abc"},"reviewers":[{"displayName":"Lee","vote":10}]}`, `{"pullRequestId":7}`, "11111111-2222-3333-4444-555555555555", "reviewers"},
	} {
		t.Run(tc.kind, func(t *testing.T) {
			dir := checkout(t, tc.origin)
			ctx := t.Context()
			opts := Options{Credentials: func(web string) (Access, error) { return Access{Provider: tc.kind, Token: "test-token"}, nil }}
			repo, err := Identify(ctx, dir, opts)
			if err != nil || repo.Provider != tc.kind || NumberOf(repo.Link(7)) != 7 {
				t.Fatal(repo, err)
			}
			standIn(t, func(w http.ResponseWriter, r *http.Request) {
				if tc.kind == "azure" {
					if _, pass, _ := r.BasicAuth(); pass != "test-token" || r.URL.Query().Get("api-version") != "7.1" {
						t.Errorf("wrong Azure credentials/version")
					}
				} else if r.Header.Get("Authorization") != "Bearer test-token" {
					t.Error("missing token")
				}
				path := r.URL.EscapedPath()
				switch {
				case path == tc.route && r.Method == "POST":
					var body fields
					if e := json.NewDecoder(r.Body).Decode(&body); e != nil {
						t.Error(e)
					}
					if body[tc.field] == nil || !strings.Contains(fmt.Sprint(body), tc.reviewer) || !strings.Contains(fmt.Sprint(body), "feat/item") || !strings.Contains(fmt.Sprint(body), "main") {
						t.Error(body)
					}
					if body["draft"] != true && body["isDraft"] != true && body["title"] != "Draft: new" {
						t.Error("missing draft", body)
					}
					fmt.Fprint(w, tc.number)
				case path == tc.route:
					if !strings.Contains(r.URL.Query().Encode(), "feat%2Fitem") {
						t.Error(r.URL)
					}
					list := "[" + tc.detail + "]"
					if tc.kind == "bitbucket" {
						list = `{"values":` + list + "}"
					} else if tc.kind == "azure" {
						list = `{"value":` + list + "}"
					}
					fmt.Fprint(w, list)
				case path == tc.route+"/7":
					fmt.Fprint(w, tc.detail)
				case strings.HasSuffix(path, "/statuses"):
					if tc.kind == "azure" {
						fmt.Fprint(w, `{"value":[{"id":1,"state":"succeeded","context":{"name":"ci"}},{"id":2,"state":"failed","context":{"name":"ci"}}]}`)
					} else {
						fmt.Fprint(w, `{"values":[{"name":"ci","state":"FAILED"}]}`)
					}
				case strings.HasSuffix(path, "/approvals"):
					fmt.Fprint(w, `{"approved":false}`)
				case strings.HasSuffix(path, "/merge_requests/7/reviewers"):
					fmt.Fprint(w, `[{"user":{"id":45},"state":"unreviewed"}]`)
				case strings.HasSuffix(path, "/pipelines/5/jobs"):
					fmt.Fprint(w, `[{"id":123,"name":"ci","status":"failed"}]`)
				case strings.HasSuffix(path, "/discussions"):
					fmt.Fprint(w, `[{"id":"abc","notes":[{"id":1,"body":"fix","resolvable":true}]}]`)
				case strings.HasSuffix(path, "/comments"):
					fmt.Fprint(w, `{"values":[{"id":3,"content":{"raw":"fix"}}]}`)
				case strings.HasSuffix(path, "/threads"):
					fmt.Fprint(w, `{"value":[{"id":8,"status":"active","comments":[{"id":1,"content":"fix"}]}]}`)
				case strings.HasSuffix(path, "/discussions/abc") && r.Method == "PUT":
					b, _ := io.ReadAll(r.Body)
					if string(b) != `{"resolved":true}` {
						t.Error(string(b))
					}
				case strings.HasSuffix(path, "/jobs/123/trace"):
					fmt.Fprint(w, "test failed")
				case strings.HasSuffix(path, "/jobs/123/retry") && r.Method == "POST":
				default:
					t.Errorf("unexpected %s %s", r.Method, r.URL)
					http.Error(w, "bad", 400)
				}
			})
			res, err := Execute(ctx, dir, opts, Request{Repo: repo, Action: "create", Title: "new", Base: "main", Draft: true, Reviewers: []string{tc.reviewer}})
			if err != nil || res.Created != 7 {
				t.Fatal(res, err)
			}
			for _, link := range []string{"", repo.Link(7)} {
				p, e := Lookup(ctx, dir, link, opts)
				if e != nil || p == nil || p.Base != "main" || p.Number != 7 || p.ChecksState() != "failure" || len(p.Checks) != 1 || len(p.Comments) != 1 || p.Comments[0].Body != "fix" || len(p.Reviewers) != 1 || p.Reviewers[0] != "Lee" || p.Warning != "" {
					t.Fatalf("%+v %v", p, e)
				}
				if tc.kind == "gitlab" {
					if p.Mergeable != "conflicting" {
						t.Fatal(p)
					}
					for _, action := range []string{"resolve", "log", "rerun"} {
						result, e := Execute(ctx, dir, opts, Request{Repo: repo, PR: p, Action: action, Comment: p.Comments[0], Check: p.Checks[0]})
						if e != nil || action == "log" && result.Log != "test failed" {
							t.Fatal(result, e)
						}
					}
				}
			}
		})
	}
}

func TestPRWorkbenchGH(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX fixture")
	}
	dir := checkout(t, "git@github.com:acme/repo.git")
	bin := filepath.Join(dir, "gh")
	script := `#!/bin/sh
case "$*" in
 "pr view "*) echo '{"id":"PR1","number":7,"url":"https://github.com/acme/repo/pull/7","state":"OPEN","headRefOid":"abc","statusCheckRollup":[{"name":"test","status":"COMPLETED","conclusion":"FAILURE","detailsUrl":"https://github.com/acme/repo/actions/runs/1/job/32"}]}' ;;
 *graphql*) echo '{"data":{"node":{"reviewThreads":{"nodes":[{"id":"thread","viewerCanResolve":true,"comments":{"nodes":[{"databaseId":123,"body":"fix"}]}}]}}}}' ;;
 *pulls/7/merge*) grep -q '"sha":"abc"' || exit 2; echo '{"merged":true}' ;;
 *pulls/7/comments/123/replies*) grep -q '"body":"ok"' || exit 2 ;;
 *requested_reviewers*) exit 1 ;;
 *"POST repos/acme/repo/pulls "*) grep -q '"draft":true' || exit 2; echo '{"number":7}' ;;
 *) exit 3 ;;
esac
`
	if e := os.WriteFile(bin, []byte(script), 0700); e != nil {
		t.Fatal(e)
	}
	o := Options{GitHubCLI: func(context.Context) (string, []string) { return bin, nil }}
	ctx := t.Context()
	repo, _ := Identify(ctx, dir, o)
	res, e := Execute(ctx, dir, o, Request{Repo: repo, Action: "create", Base: "main", Title: "test", Draft: true, Reviewers: []string{"Lee"}})
	if e == nil || res.Created != 7 {
		t.Fatal("lost partial creation", res, e)
	}
	p, e := Lookup(ctx, dir, "", o)
	if e != nil || p == nil || len(p.Comments) != 1 || p.Checks[0].Job != "32" {
		t.Fatal(p, e)
	}
	for _, action := range []string{"reply", "merge"} {
		if _, err := Execute(ctx, dir, o, Request{Repo: repo, PR: p, Action: action, Comment: p.Comments[0], Body: "ok", Method: "squash"}); err != nil {
			t.Fatal(err)
		}
	}
	if _, e = git(ctx, dir, "remote", "set-url", "origin", "git@github.com:other/repo.git"); e != nil {
		t.Fatal(e)
	}
	if _, e = Execute(ctx, dir, o, Request{Repo: repo, PR: p, Action: "merge", Method: "merge"}); e == nil {
		t.Fatal("accepted changed origin")
	}
}

const giteaSample = "sample"

func TestPRWorkbenchGitea(t *testing.T) {
	dir := checkout(t, "https://code.example/git/team/app.git")
	opts := Options{Credentials: func(web string) (Access, error) { return Access{Provider: Gitea, Token: giteaSample}, nil }}
	ctx := t.Context()
	repo, err := Identify(ctx, dir, opts)
	if err != nil {
		t.Fatal(err)
	}
	standIn(t, func(w http.ResponseWriter, r *http.Request) {
		const root = "/git/api/v1/repos/team/app"
		if r.Header.Get("Authorization") != "token "+giteaSample || !strings.HasPrefix(r.URL.Path, root) {
			t.Error("incorrect Gitea credentials or path")
		}
		body, _ := io.ReadAll(r.Body)
		switch r.Method + " " + strings.TrimPrefix(r.URL.Path, root) {
		case "POST /pulls":
			if !strings.Contains(string(body), `"title":"WIP: hello"`) {
				t.Error(string(body))
			}
			fmt.Fprint(w, `{"number":9}`)
		case "POST /pulls/9/requested_reviewers":
			if string(body) != `{"reviewers":["reviewer"]}` {
				t.Error(string(body))
			}
		case "GET /pulls/9":
			fmt.Fprint(w, `{"number":9,"title":"hello","html_url":"https://code.example/git/team/app/pulls/9","state":"open","mergeable":true,"head":{"sha":"abc","ref":"feat/item"},"base":{"ref":"main"},"requested_reviewers":[{"login":"reviewer"}]}`)
		case "GET /commits/abc/status":
			fmt.Fprint(w, `{"statuses":[]}`)
		case "GET /issues/9/comments", "GET /pulls/9/reviews":
			fmt.Fprint(w, `[]`)
		case "GET /pulls/9/files": // as Gitea answers: no patch with it
			fmt.Fprint(w, `[{"filename":"test.go","status":"changed","additions":1}]`)
		case "GET /pulls/9.diff":
			fmt.Fprint(w, "diff --git a/test.go b/test.go\n--- a/test.go\n+++ b/test.go\n@@ -0,0 +1 @@\n+x\n")
		case "GET /pulls/9/commits":
			fmt.Fprint(w, `[{"sha":"aaabbb","commit":{"message":"fix bug"}}]`)
		case "POST /pulls/9/merge":
			if !strings.Contains(string(body), `"head_commit_id":"abc"`) {
				t.Error(string(body))
			}
		default:
			t.Errorf("unexpected %s %s", r.Method, r.URL)
			http.Error(w, "bad", 400)
		}
	})
	res, err := Execute(ctx, dir, opts, Request{Repo: repo, Action: "create", Title: "hello", Base: "main", Draft: true, Reviewers: []string{"reviewer"}})
	if err != nil || res.Created != 9 {
		t.Fatal(res, err)
	}
	p, err := Lookup(ctx, dir, repo.Link(9), opts)
	if err != nil || len(p.Reviewers) != 1 {
		t.Fatal(p, err)
	}
	for _, action := range []string{"files", "commits", "merge"} {
		res, err := Execute(ctx, dir, opts, Request{Repo: repo, PR: p, Action: action, Method: "squash"})
		if err != nil || action != "merge" && (len(res.Items) != 1 || res.Items[0].Detail == "") {
			t.Fatal(action, res, err)
		}
	}
}
