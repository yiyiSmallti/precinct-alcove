package forge

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

// answers stands in for a forge: "METHOD host/path" to the body it answers,
// with a status before it when that is not 200. What it does not know is a
// 404, as on a real server; asked is every request with what it carried.
type answers struct {
	t     *testing.T
	reply map[string]string
	asked []string
}

func (a *answers) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	key := r.Method + " " + r.Host + r.URL.EscapedPath()
	a.asked = append(a.asked, key+" "+string(body))
	v, ok := a.reply[key]
	if !ok {
		http.Error(w, `{"message":"not found"}`, 404)
		return
	}
	var status int
	if n, _ := fmt.Sscanf(v, "%3d ", &status); n == 1 && len(v) > 3 && v[3] == ' ' {
		if v = v[4:]; status/100 == 3 {
			w.Header().Set("Location", v)
		}
		w.WriteHeader(status)
	}
	fmt.Fprint(w, v)
}

func (a *answers) did(part string) bool {
	return slices.ContainsFunc(a.asked, func(s string) bool { return strings.Contains(s, part) })
}

func with(provider string) Options {
	return Options{Credentials: func(string) (Access, error) { return Access{Provider: provider, Token: giteaSample}, nil }}
}

const giteaPullJSON = `{"number":9,"title":"hello","html_url":"%s","state":"open","mergeable":true,"head":{"sha":"abc","ref":"feat/item","repo":{"full_name":"%s"}},"base":{"ref":"main"}}`

func giteaServer(t *testing.T, api, page, head string) *answers {
	a := &answers{t: t, reply: map[string]string{
		"GET " + api + "/pulls/9":                fmt.Sprintf(giteaPullJSON, page, head),
		"GET " + api + "/commits/abc/status":     `{"statuses":[]}`,
		"GET " + api + "/issues/9/comments":      `[]`,
		"GET " + api + "/pulls/9/reviews":        `[]`,
		"GET code.example/api/v1/version":        `{"version":"1.22.3"}`,
		"GET code.example/api/v1/repos/me/app":   `{"full_name":"me/app","parent":{"full_name":"team/app"}}`,
		"GET code.example/api/v1/repos/team/app": `{"full_name":"team/app"}`,
	}}
	standIn(t, a.ServeHTTP)
	return a
}

// A fork: the request lives in the repository origin was forked from. It is
// found by branch, read by link, and acted on there.
func TestPRUpstreamGitea(t *testing.T) {
	const api, page = "code.example/api/v1/repos/team/app", "https://code.example/team/app/pulls/9"
	a := giteaServer(t, api, page, "me/app")
	a.reply["GET code.example/api/v1/repos/me/app/pulls"] = `[]`
	pages := 0
	standIn(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Host+r.URL.Path == api+"/pulls" {
			if pages++; pages > 1 {
				fmt.Fprint(w, `[]`)
				return
			}
			// Someone else's request from a branch of the same name first.
			fmt.Fprintf(w, "["+strings.Replace(giteaPullJSON, ":9,", ":8,", 1)+","+giteaPullJSON+"]", page, "other/app", page, "me/app")
			return
		}
		a.ServeHTTP(w, r)
	})
	dir, o := checkout(t, "git@code.example:me/app.git"), with(Gitea)
	p, err := Lookup(t.Context(), dir, "", o)
	if err != nil || p == nil || p.Number != 9 || p.URL != page {
		t.Fatal(p, err)
	}
	if p, err = Lookup(t.Context(), dir, page, o); err != nil || p.Number != 9 {
		t.Fatal(p, err)
	}
	repo, _ := Identify(t.Context(), dir, o)
	a.reply["POST "+api+"/issues/9/comments"] = `{}`
	if _, err = Execute(t.Context(), dir, o, Request{Repo: repo, PR: p, Action: "comment", Body: "ok"}); err != nil {
		t.Fatal(err)
	}
	// A link to another server is never followed with the user's token.
	before := len(a.asked)
	if _, err = Lookup(t.Context(), dir, "https://elsewhere.example/team/app/pulls/9", o); err == nil {
		t.Fatal("followed a link to another server")
	}
	for _, q := range a.asked[before:] {
		if strings.Contains(q, "elsewhere") {
			t.Fatal("asked another server:", q)
		}
	}
}

func TestPRUpstreamHosted(t *testing.T) {
	const detail = `{"iid":7,"title":"x","state":"opened","source_branch":"feat/item","target_branch":"main","sha":"abc","source_project_id":%s,"target_project_id":2,"head_pipeline":{"id":5,"project_id":1}}`
	gitlab := &answers{t: t, reply: map[string]string{
		"GET gitlab.com/api/v4/projects/me%2Frepo":                                `{"id":1,"path_with_namespace":"me/repo","forked_from_project":{"path_with_namespace":"team/repo"}}`,
		"GET gitlab.com/api/v4/projects/me%2Frepo/merge_requests":                 `403 {"message":"403 Forbidden"}`, // turned off in the fork
		"GET gitlab.com/api/v4/projects/team%2Frepo/merge_requests":               "[" + strings.Replace(fmt.Sprintf(detail, "3"), `"iid":7`, `"iid":6`, 1) + "," + fmt.Sprintf(detail, "1") + "]",
		"GET gitlab.com/api/v4/projects/team%2Frepo/merge_requests/7":             fmt.Sprintf(detail, "1"),
		"GET gitlab.com/api/v4/projects/team%2Frepo/merge_requests/7/approvals":   `{}`,
		"GET gitlab.com/api/v4/projects/team%2Frepo/merge_requests/7/reviewers":   `[]`,
		"GET gitlab.com/api/v4/projects/team%2Frepo/merge_requests/7/discussions": `[]`,
		"GET gitlab.com/api/v4/projects/1/pipelines/5/jobs":                       `[{"id":12,"name":"unit","status":"failed"}]`,
		"GET gitlab.com/api/v4/projects/1/jobs/12/trace":                          "boom",
	}}
	standIn(t, gitlab.ServeHTTP)
	dir, o := checkout(t, "git@gitlab.com:me/repo.git"), with("gitlab")
	p, err := Lookup(t.Context(), dir, "", o)
	if err != nil || p == nil || p.Number != 7 || p.URL != "https://gitlab.com/team/repo/-/merge_requests/7" || p.Warning != "" || len(p.Checks) != 1 {
		t.Fatal(p, err)
	}
	repo, _ := Identify(t.Context(), dir, o)
	res, err := Execute(t.Context(), dir, o, Request{Repo: repo, PR: p, Action: "log", Check: p.Checks[0]})
	if err != nil || res.Log != "boom" {
		t.Fatal("the fork's pipeline:", res, err)
	}

	const pull = `{"id":7,"state":"OPEN","source":{"branch":{"name":"feat/item"},"commit":{"hash":"abc"},"repository":{"full_name":"me/repo"}},"destination":{"branch":{"name":"main"}}}`
	bitbucket := &answers{t: t, reply: map[string]string{
		"GET api.bitbucket.org/2.0/repositories/me/repo":                           `{"full_name":"me/repo","parent":{"full_name":"team/repo"}}`,
		"GET api.bitbucket.org/2.0/repositories/me/repo/pullrequests":              `{"values":[]}`,
		"GET api.bitbucket.org/2.0/repositories/team/repo/pullrequests":            `{"values":[` + pull + `]}`,
		"GET api.bitbucket.org/2.0/repositories/team/repo/pullrequests/7":          pull,
		"GET api.bitbucket.org/2.0/repositories/team/repo/pullrequests/7/comments": `{"values":[]}`,
		"GET api.bitbucket.org/2.0/repositories/team/repo/commit/abc/statuses":     `{"values":[]}`,
	}}
	standIn(t, bitbucket.ServeHTTP)
	if p, err = Lookup(t.Context(), checkout(t, "git@bitbucket.org:me/repo.git"), "", with("bitbucket")); err != nil || p == nil || p.URL != "https://bitbucket.org/team/repo/pull-requests/7" {
		t.Fatal(p, err)
	}

	const azure = `{"pullRequestId":7,"status":"active","sourceRefName":"refs/heads/feat/item","targetRefName":"refs/heads/main","forkSource":{"repository":{"id":"FORK-1"}}}`
	devops := &answers{t: t, reply: map[string]string{
		"GET dev.azure.com/org/mine/_apis/git/repositories/repo":                                   `{"id":"fork-1","parentRepository":{"name":"repo","project":{"name":"Main Project"}}}`,
		"GET dev.azure.com/org/mine/_apis/git/repositories/repo/pullrequests":                      `{"value":[]}`,
		"GET dev.azure.com/org/Main%20Project/_apis/git/repositories/repo/pullrequests":            `{"value":[` + azure + `]}`,
		"GET dev.azure.com/org/Main%20Project/_apis/git/repositories/repo/pullrequests/7":          azure,
		"GET dev.azure.com/org/Main%20Project/_apis/git/repositories/repo/pullrequests/7/statuses": `{"value":[]}`,
		"GET dev.azure.com/org/Main%20Project/_apis/git/repositories/repo/pullrequests/7/threads":  `{"value":[]}`,
	}}
	standIn(t, devops.ServeHTTP)
	dir = checkout(t, "git@ssh.dev.azure.com:v3/org/mine/repo")
	if p, err = Lookup(t.Context(), dir, "", with("azure")); err != nil || p == nil || p.Number != 7 {
		t.Fatal(p, err, devops.asked)
	}
	if p, err = Lookup(t.Context(), dir, p.URL, with("azure")); err != nil || p.Number != 7 {
		t.Fatal(p, err)
	}
}

func TestPRUpstreamGitHub(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX fixture")
	}
	upstreams.Clear()
	dir := checkout(t, "git@github.com:me/repo.git")
	bin := filepath.Join(dir, "gh")
	script := `#!/bin/sh
echo "$*" >> "$0.log"
view='{"id":"PR1","number":7,"url":"https://github.com/acme/repo/pull/7","state":"OPEN","headRefOid":"abc"}'
case "$*" in
 "pr view --repo https://github.com/me/repo "*" -- feat/item") echo 'no pull requests found for branch "feat/item"' >&2; exit 1 ;;
 *" repos/me/repo"*) echo '{"full_name":"me/repo","parent":{"full_name":"acme/repo"}}' ;;
 "pr view --repo https://github.com/acme/repo "*" -- me:feat/item") echo "$view" ;;
 "pr view --repo https://github.com/acme/repo "*" -- 7") echo "$view" ;;
 *graphql*) echo '{"data":{}}' ;;
 *"POST repos/acme/repo/issues/7/comments"*) echo '{}' ;;
 *) echo "unexpected $*" >&2; exit 3 ;;
esac
`
	if err := os.WriteFile(bin, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	o := Options{GitHubCLI: ghAt(bin)}
	for _, known := range []string{"", "https://github.com/acme/repo/pull/7"} {
		p, err := Lookup(t.Context(), dir, known, o)
		if err != nil || p == nil || p.Number != 7 {
			t.Fatal(known, p, err)
		}
		repo, _ := Identify(t.Context(), dir, o)
		if _, err := Execute(t.Context(), dir, o, Request{Repo: repo, PR: p, Action: "comment", Body: "ok"}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := Lookup(t.Context(), dir, "https://gitlab.com/acme/repo/-/merge_requests/7", o); err == nil {
		t.Fatal("read another platform's link")
	}
}

// Gitea gives its requests the address of its ROOT_URL, which need not be
// where origin points: the link it gave is read again.
func TestPRGiteaOtherRootURL(t *testing.T) {
	const api, page = "git.example/api/v1/repos/team/app", "http://code.example:3000/team/app/pulls/9"
	a := giteaServer(t, api, page, "team/app")
	dir, o := checkout(t, "git@git.example:team/app.git"), with(Gitea)
	repo, _ := Identify(t.Context(), dir, o)
	a.reply["POST "+api+"/issues/9/comments"] = `{}`
	p, err := Lookup(t.Context(), dir, page, o)
	if err != nil || p.Number != 9 {
		t.Fatal(p, err)
	}
	if _, err := Execute(t.Context(), dir, o, Request{Repo: repo, PR: p, Action: "comment", Body: "ok"}); err != nil {
		t.Fatal(err)
	}
	if _, err := Lookup(t.Context(), dir, "http://fake.example/team/app/pulls/9", o); err == nil {
		t.Fatal("took an address the server does not give")
	}
}

// An origin whose server sends http on to its other address still works, and
// a write goes there at once: a redirected POST would arrive as a GET.
func TestPRGiteaRedirect(t *testing.T) {
	var wrote string
	moved := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.Path {
		case "GET /api/v1/version":
			fmt.Fprint(w, `{"version":"1.22.3"}`)
		case "GET /api/v1/repos/team/app/pulls/9":
			fmt.Fprintf(w, giteaPullJSON, "http://"+r.Host+"/team/app/pulls/9", "team/app")
		case "GET /api/v1/repos/team/app/commits/abc/status":
			fmt.Fprint(w, `{"statuses":[]}`)
		case "POST /api/v1/repos/team/app/issues/9/comments":
			b, _ := io.ReadAll(r.Body)
			wrote = string(b)
			fmt.Fprint(w, `{}`)
		default:
			fmt.Fprint(w, `[]`)
		}
	}))
	defer moved.Close()
	first := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, moved.URL+r.URL.RequestURI(), http.StatusMovedPermanently)
	}))
	defer first.Close()
	dir := checkout(t, first.URL+"/team/app.git")
	if _, err := git(t.Context(), dir, "config", "credential.helper", ""); err != nil {
		t.Fatal(err)
	}
	p, err := Lookup(t.Context(), dir, first.URL+"/team/app/pulls/9", Options{})
	if err != nil || p == nil || p.Number != 9 {
		t.Fatal(p, err)
	}
	repo, _ := Identify(t.Context(), dir, Options{})
	// The test's server gives no credential to ask for: what matters is
	// where the write goes.
	c, err := connectFor(t, dir)
	if err != nil {
		t.Fatal(err)
	}
	c.g.pass = "x"
	if err := c.mutate(t.Context(), Request{Repo: repo, PR: p, Action: "comment", Body: "ok"}); err != nil || wrote != `{"body":"ok"}` {
		t.Fatal(wrote, err)
	}
}

func connectFor(t *testing.T, dir string) (*client, error) {
	r, err := originOf(t.Context(), dir)
	if err != nil {
		return nil, err
	}
	return connect(t.Context(), dir, r, Options{})
}

func TestGiteaVerdictsAndDiscussions(t *testing.T) {
	const api, page = "code.example/api/v1/repos/team/app", "https://code.example/team/app/pulls/9"
	a := giteaServer(t, api, page, "team/app")
	standIn(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "GET" && r.Host+r.URL.Path == api+"/pulls/9/reviews" && r.URL.Query().Get("page") == "1" {
			fmt.Fprint(w, `[{"id":3,"state":"COMMENT","comments_count":1},{"id":4,"state":"COMMENT","comments_count":1}]`)
			return
		}
		a.ServeHTTP(w, r)
	})
	a.reply["GET "+api+"/pulls/9/reviews/3/comments"] = `[{"id":21,"body":"here","path":"a.go","position":3,"resolver":{"login":"lee"}}]`
	a.reply["GET "+api+"/pulls/9/reviews/4/comments"] = `[{"id":22,"body":"done","path":"a.go","position":3}]`
	dir, o := checkout(t, "https://code.example/team/app.git"), with(Gitea)
	repo, _ := Identify(t.Context(), dir, o)
	p, err := Lookup(t.Context(), dir, page, o)
	if err != nil || len(p.Comments) != 2 {
		t.Fatal(p, err)
	}
	for _, c := range p.Comments {
		if !c.Resolvable || !c.Resolved || c.Root != "21" || c.Thread != "3" {
			t.Fatalf("not one resolved discussion: %+v", c)
		}
	}
	do := func(action, body string) error {
		_, err := Execute(t.Context(), dir, o, Request{Repo: repo, PR: p, Action: action, Body: body, Method: "squash", Comment: p.Comments[1]})
		return err
	}

	// Gitea's word is APPROVED; one it does not know becomes a draft.
	a.reply["POST "+api+"/pulls/9/reviews"] = `{"state":"APPROVED"}`
	if err := do("approve", ""); err != nil || !a.did(`"event":"APPROVED"`) {
		t.Fatal(err, a.asked)
	}
	a.reply["POST "+api+"/pulls/9/reviews"] = `{"state":"PENDING"}`
	if err := do("approve", "fine"); err == nil {
		t.Fatal("a draft review passed for an approval")
	}

	// Without replies in its API, the answer is a comment on the same line.
	a.reply["POST "+api+"/pulls/9/reviews"] = `{"state":"COMMENT"}`
	if err := do("reply", "thanks"); err != nil || !a.did(`"new_position":3`) {
		t.Fatal(err, a.asked)
	}
	a.reply["POST "+api+"/pulls/9/comments/21/replies"] = `{}`
	if err := do("reply", "by the API"); err != nil || !a.did(`replies {"body":"by the API"}`) {
		t.Fatal(err, a.asked)
	}
	if err := do("unresolve", ""); err == nil || !strings.Contains(err.Error(), "版本") {
		t.Fatal("an old server resolved nothing:", err)
	}
	a.reply["POST "+api+"/pulls/comments/21/unresolve"] = `204 `
	if err := do("unresolve", ""); err != nil {
		t.Fatal(err)
	}

	// A server before 1.17 takes the same request as a merge now.
	a.reply["POST "+api+"/pulls/9/merge"] = `201 `
	if err := do("auto", ""); err != nil || !a.did(`"merge_when_checks_succeed":true`) {
		t.Fatal(err, a.asked)
	}
	a.reply["GET code.example/api/v1/version"] = `{"version":"1.16.9"}`
	before := len(a.asked)
	if err := do("auto", ""); err == nil || slices.ContainsFunc(a.asked[before:], func(s string) bool { return strings.Contains(s, "/merge") }) {
		t.Fatal("an old server was asked to merge", err)
	}
	if err := do("cancelAuto", ""); err == nil {
		t.Fatal("cancelled what was not on")
	}
	for version, want := range map[string]bool{"1.17.0": true, "1.22.0+dev-12-gabc": true, "7.0.3+gitea-1.21.11": true, "29.0.0+dev-4": true, "1.16.9": false, "main": false} {
		if schedulesMerge(version) != want {
			t.Error(version)
		}
	}
}

// Both generations of GitLab know one of the two names for an automatic
// merge; a server that knows neither would merge at once.
func TestGitLabMergeAndChanges(t *testing.T) {
	const api = "gitlab.com/api/v4/projects/team%2Frepo/merge_requests/7"
	a := &answers{t: t, reply: map[string]string{
		"PUT " + api + "/merge":                                `{}`,
		"POST " + api + "/cancel_merge_when_pipeline_succeeds": `201 {"status":"error","message":"Can't cancel"}`,
		"GET gitlab.com/api/v4/user":                           `{"id":5}`,
		"POST " + api + "/notes":                               `202 {}`,
		"GET " + api + "/reviewers":                            `[{"user":{"id":5},"state":"unreviewed"}]`,
	}}
	standIn(t, a.ServeHTTP)
	dir, o := checkout(t, "git@gitlab.com:team/repo.git"), with("gitlab")
	repo, _ := Identify(t.Context(), dir, o)
	p := &PR{Forge: "gitlab", Number: 7, URL: repo.Link(7), State: "open", Head: "abc"}
	do := func(action, body string) error {
		_, err := Execute(t.Context(), dir, o, Request{Repo: repo, PR: p, Action: action, Body: body, Method: "merge"})
		return err
	}
	if err := do("merge", ""); err != nil || a.did("auto_merge") || a.did("merge_when_pipeline") {
		t.Fatal(err, a.asked)
	}
	if err := do("auto", ""); err != nil || !a.did(`"auto_merge":true,"merge_when_pipeline_succeeds":true`) {
		t.Fatal(err, a.asked)
	}
	if do("cancelAuto", "") == nil {
		t.Fatal("a refusal with a success status passed")
	}
	if do("changes", "") == nil {
		t.Fatal("changes were not requested, and passed")
	}
	a.reply["GET "+api+"/reviewers"] = `[{"user":{"id":5},"state":"requested_changes"}]`
	if err := do("changes", "why"); err != nil || !a.did("/submit_review requested_changes") || !a.did(`{"body":"why"}`) {
		t.Fatal(err, a.asked)
	}
}

// Azure refuses a resource in preview until the version says so.
func TestAzurePreviewAndVotes(t *testing.T) {
	const api = "dev.azure.com/org/proj/_apis/git/repositories/repo/pullrequests/7"
	a := &answers{t: t, reply: map[string]string{
		"GET dev.azure.com/org/_apis/connectionData": `{"authenticatedUser":{"id":"me-1"}}`,
		"PUT " + api + "/reviewers/me-1":             `{}`,
		"PATCH " + api:                               `{}`,
	}}
	standIn(t, func(w http.ResponseWriter, r *http.Request) {
		version := r.URL.Query().Get("api-version")
		if strings.HasSuffix(r.URL.Path, "/connectionData") && version != "7.1-preview" {
			http.Error(w, `{"typeKey":"VssInvalidPreviewVersionException","message":"preview"}`, 400)
			return
		}
		a.ServeHTTP(w, r)
	})
	dir, o := checkout(t, "git@ssh.dev.azure.com:v3/org/proj/repo"), with("azure")
	repo, _ := Identify(t.Context(), dir, o)
	p := &PR{Forge: "azure", Number: 7, URL: repo.Link(7), State: "open", Head: "abc"}
	for action, want := range map[string]string{
		"approve": `{"vote":10}`, "changes": `{"vote":-5}`, "auto": `"autoCompleteSetBy":{"id":"me-1"}`,
		"cancelAuto": `"autoCompleteSetBy":{"id":"00000000-0000-0000-0000-000000000000"}`,
	} {
		if _, err := Execute(t.Context(), dir, o, Request{Repo: repo, PR: p, Action: action, Method: "squash"}); err != nil || !a.did(want) {
			t.Error(action, err, a.asked)
		}
	}
	c := &client{Repository: repo}
	var off hostedPull
	json.Unmarshal([]byte(`{"pullRequestId":7,"autoCompleteSetBy":{"id":"00000000-0000-0000-0000-000000000000"}}`), &off)
	if c.mapPull(off).Auto {
		t.Error("taken back, and still shown as on")
	}
}

// More than one page of a list is read whole; a list longer than that says
// so in Note, which does not stop the verdict and checks from being watched.
func TestPRLongLists(t *testing.T) {
	endless := false
	standIn(t, func(w http.ResponseWriter, r *http.Request) {
		path, page := r.URL.Path, r.URL.Query().Get("page")
		switch {
		case strings.HasSuffix(path, "/merge_requests/7"):
			fmt.Fprint(w, `{"iid":7,"state":"opened","head_pipeline":{"id":5}}`)
		case strings.HasSuffix(path, "/approvals"):
			fmt.Fprint(w, `{"approved":true}`)
		case strings.HasSuffix(path, "/jobs"):
			if page == "1" || endless {
				fmt.Fprint(w, "["+strings.Repeat(`{"id":1,"status":"success"},`, 99)+`{"id":1,"status":"success"}]`)
			} else {
				fmt.Fprint(w, `[{"id":2,"status":"failed"}]`)
			}
		case strings.HasSuffix(path, "/discussions"):
			if endless {
				http.Error(w, "{}", 500)
				return
			}
			fmt.Fprint(w, `[]`)
		default:
			fmt.Fprint(w, `[]`)
		}
	})
	dir, o := checkout(t, "git@gitlab.com:team/repo.git"), with("gitlab")
	link := "https://gitlab.com/team/repo/-/merge_requests/7"
	p, err := Lookup(t.Context(), dir, link, o)
	if err != nil || len(p.Checks) != 101 || p.ChecksState() != "failure" || p.Note+p.Warning != "" {
		t.Fatal(len(p.Checks), p.Note, p.Warning, err)
	}
	endless = true
	p, err = Lookup(t.Context(), dir, link, o)
	if err != nil || len(p.Checks) != 1000 || p.Warning != "" || !strings.Contains(p.Note, "1000") || !strings.Contains(p.Note, "讨论") {
		t.Fatal(len(p.Checks), p.Note, p.Warning, err)
	}
}

func TestPRReviewers(t *testing.T) {
	const one, two = "11111111-2222-3333-4444-555555555555", "99999999-2222-3333-4444-555555555555"
	for _, tc := range []struct {
		kind, origin, search, found, text, id, pull string
		invite, remove                              string
	}{
		{"gitlab", "git@gitlab.com:team/repo.git", "gitlab.com/api/v4/projects/team%2Frepo/users", `[{"id":45,"username":"lee","name":"小李"}]`, "lee", "45",
			"gitlab.com/api/v4/projects/team%2Frepo/merge_requests/7", `{"reviewer_ids":[3,45]}`, `{"reviewer_ids":[3]}`},
		{"bitbucket", "git@bitbucket.org:team/repo.git", "api.bitbucket.org/2.0/workspaces/team/members", `{"values":[{"user":{"uuid":"{` + two + `}","display_name":"Kim"}},{"user":{"uuid":"{` + one + `}","display_name":"Lee"}}]}`, "lee", one,
			"api.bitbucket.org/2.0/repositories/team/repo/pullrequests/7", `"reviewers":[{"uuid":"{` + two + `}"},{"uuid":"{` + one + `}"}],"title":"t"`, `"reviewers":[{"uuid":"{` + two + `}"}],"title":"t"`},
		{"azure", "git@ssh.dev.azure.com:v3/org/proj/repo", "vssps.dev.azure.com/org/_apis/identities", `{"value":[{"id":"` + one + `","providerDisplayName":"Lee","properties":{"Mail":{"$value":"lee@example.com"}}}]}`, "lee", one,
			"dev.azure.com/org/proj/_apis/git/repositories/repo/pullrequests/7", "PUT dev.azure.com/org/proj/_apis/git/repositories/repo/pullrequests/7/reviewers/" + one, "DELETE dev.azure.com/org/proj/_apis/git/repositories/repo/pullrequests/7/reviewers/" + one},
		{Gitea, "git@code.example:team/repo.git", "code.example/api/v1/repos/team/repo/reviewers", `[{"login":"kim"},{"login":"lee"}]`, "lee", "lee",
			"code.example/api/v1/repos/team/repo/pulls/7", `POST code.example/api/v1/repos/team/repo/pulls/7/requested_reviewers {"reviewers":["lee"]}`, `DELETE code.example/api/v1/repos/team/repo/pulls/7/requested_reviewers {"reviewers":["lee"]}`},
	} {
		t.Run(tc.kind, func(t *testing.T) {
			withLee := `{"title":"t","reviewers":[{"id":3,"uuid":"{` + two + `}"},{"id":45,"uuid":"{` + one + `}"}]}`
			without := `{"title":"t","reviewers":[{"id":3,"uuid":"{` + two + `}"}]}`
			if tc.kind == "gitlab" {
				withLee, without = `{"reviewers":[{"id":3},{"id":45}]}`, `{"reviewers":[{"id":3}]}`
			}
			a := &answers{t: t, reply: map[string]string{
				"GET " + tc.search:                           tc.found,
				"GET " + tc.pull:                             without,
				"PUT " + tc.pull:                             withLee,
				"PUT " + tc.pull + "/reviewers/" + tc.id:     `{}`,
				"DELETE " + tc.pull + "/reviewers/" + tc.id:  `{}`,
				"POST " + tc.pull + "/requested_reviewers":   `201 []`,
				"DELETE " + tc.pull + "/requested_reviewers": `204 `,
			}}
			standIn(t, a.ServeHTTP)
			dir, o := checkout(t, tc.origin), with(tc.kind)
			repo, _ := Identify(t.Context(), dir, o)
			p := &PR{Forge: tc.kind, Number: 7, URL: repo.Link(7), State: "open"}
			res, err := Execute(t.Context(), dir, o, Request{Repo: repo, Action: "people", Title: tc.text})
			if err != nil || len(res.People) != 1 || res.People[0].ID != tc.id {
				t.Fatal(res, err, a.asked)
			}
			lee := res.People[0]
			if _, err := Execute(t.Context(), dir, o, Request{Repo: repo, PR: p, Action: "invite", Person: lee}); err != nil || !a.did(tc.invite) {
				t.Fatal(err, a.asked)
			}
			a.reply["GET "+tc.pull], a.reply["PUT "+tc.pull] = withLee, without
			if _, err := Execute(t.Context(), dir, o, Request{Repo: repo, PR: p, Action: "uninvite", Person: lee}); err != nil || !a.did(tc.remove) {
				t.Fatal(err, a.asked)
			}
			if tc.kind == "gitlab" || tc.kind == "bitbucket" {
				a.reply["GET "+tc.pull] = without
				if _, err := Execute(t.Context(), dir, o, Request{Repo: repo, PR: p, Action: "invite", Person: lee}); err == nil {
					t.Fatal("dropped by the server, and passed")
				}
			}
		})
	}
	if _, err := (&client{Repository: Repository{Provider: "gitlab"}}).create(t.Context(), Options{}, Request{Repo: Repository{Branch: "b"}, Title: "t", Base: "main", Reviewers: []string{"lee"}}); err == nil {
		t.Fatal("took a name for a GitLab id")
	}
}

func TestPRJobs(t *testing.T) {
	for _, tc := range []struct {
		name, kind, origin string
		check              Check
		reply              map[string]string
		log, rerun         string
	}{
		{"gitea", Gitea, "git@code.example:team/repo.git", Check{Job: "0", Run: "12"}, map[string]string{
			"GET code.example/api/v1/version":                                         `{"version":"1.25.0"}`,
			"GET code.example/api/v1/repos/team/repo/actions/runs":                    `{"workflow_runs":[{"id":900,"html_url":"https://code.example/team/repo/actions/runs/12"}]}`,
			"GET code.example/api/v1/repos/team/repo/actions/runs/900/jobs":           `{"jobs":[{"id":31,"html_url":"https://code.example/team/repo/actions/runs/12/jobs/1"},{"id":30,"html_url":"https://code.example/team/repo/actions/runs/12/jobs/0"}]}`,
			"GET code.example/api/v1/repos/team/repo/actions/jobs/30/logs":            "boom",
			"POST code.example/api/v1/repos/team/repo/actions/runs/900/jobs/30/rerun": `201 {}`,
		}, "boom", "/actions/runs/900/jobs/30/rerun"},
		{"forgejo", Gitea, "git@code.example:team/repo.git", Check{Job: "0", Run: "12"}, map[string]string{
			"GET code.example/api/v1/version":                                `{"version":"13.0.0+gitea-1.22.0"}`,
			"GET code.example/api/v1/repos/team/repo/actions/runs":           `{"workflow_runs":[{"id":900,"html_url":"https://code.example/team/repo/actions/runs/12"}]}`,
			"GET code.example/api/v1/repos/team/repo/actions/runs/900/jobs":  `[{"id":30,"html_url":"https://code.example/team/repo/actions/runs/12/jobs/0/attempt/1"}]`,
			"GET code.example/api/v1/repos/team/repo/actions/jobs/30/logs":   "boom",
			"POST code.example/api/v1/repos/team/repo/actions/jobs/30/rerun": `204 `,
		}, "boom", "/actions/jobs/30/rerun"},
		{"bitbucket", "bitbucket", "git@bitbucket.org:team/repo.git", Check{Job: "12"}, map[string]string{
			"GET api.bitbucket.org/2.0/repositories/team/repo/pipelines":                           `{"values":[{"uuid":"{p}","build_number":12,"target":{"type":"pipeline_ref_target","ref_type":"branch","ref_name":"feat/item","commit":{"type":"commit","hash":"abc","links":{}},"selector":{"type":"default"}}}]}`,
			"GET api.bitbucket.org/2.0/repositories/team/repo/pipelines/%7Bp%7D/steps":             `{"values":[{"uuid":"{ok}","name":"lint","state":{"result":{"name":"SUCCESSFUL"}}},{"uuid":"{s}","name":"unit","state":{"result":{"name":"FAILED"}}}]}`,
			"GET api.bitbucket.org/2.0/repositories/team/repo/pipelines/%7Bp%7D/steps/%7Bs%7D/log": "307 https://storage.example/log",
			"GET storage.example/log":                                     "boom",
			"POST api.bitbucket.org/2.0/repositories/team/repo/pipelines": `201 {}`,
		}, "── unit ──\nboom", `{"target":{"commit":{"hash":"abc","type":"commit"},"ref_name":"feat/item","ref_type":"branch","type":"pipeline_ref_target"}}`},
		{"azure build", "azure", "git@ssh.dev.azure.com:v3/org/proj/repo", Check{Job: "44"}, map[string]string{
			"GET dev.azure.com/org/proj/_apis/build/builds/44/timeline": `{"records":[{"type":"Job","name":"job","result":"failed","log":{"id":1}},{"type":"Task","name":"unit","result":"failed","log":{"id":9}}]}`,
			"GET dev.azure.com/org/proj/_apis/build/builds/44/logs/9":   "boom",
			"PATCH dev.azure.com/org/proj/_apis/build/builds/44":        `{}`,
		}, "── unit ──\nboom", "PATCH dev.azure.com/org/proj/_apis/build/builds/44"},
		{"azure policy", "azure", "git@ssh.dev.azure.com:v3/org/proj/repo", Check{Job: "44", Run: "eval-1"}, map[string]string{
			"GET dev.azure.com/org/proj/_apis/build/builds/44/timeline":    `{"records":[{"type":"Task","name":"unit","result":"failed","log":{"id":9}}]}`,
			"GET dev.azure.com/org/proj/_apis/build/builds/44/logs/9":      "boom",
			"PATCH dev.azure.com/org/proj/_apis/policy/evaluations/eval-1": `{}`,
		}, "── unit ──\nboom", "PATCH dev.azure.com/org/proj/_apis/policy/evaluations/eval-1"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := &answers{t: t, reply: tc.reply}
			standIn(t, func(w http.ResponseWriter, r *http.Request) {
				if r.Host == "storage.example" && r.Header.Get("Authorization") != "" {
					t.Error("the token went to the log storage")
				}
				a.ServeHTTP(w, r)
			})
			dir, o := checkout(t, tc.origin), with(tc.kind)
			repo, _ := Identify(t.Context(), dir, o)
			p := &PR{Forge: tc.kind, Number: 7, URL: repo.Link(7), State: "open", Head: "abc", Checks: []Check{tc.check}}
			res, err := Execute(t.Context(), dir, o, Request{Repo: repo, PR: p, Action: "log", Check: tc.check})
			if err != nil || strings.TrimSpace(res.Log) != tc.log {
				t.Fatal(res, err, a.asked)
			}
			if _, err := Execute(t.Context(), dir, o, Request{Repo: repo, PR: p, Action: "rerun", Check: tc.check}); err != nil || !a.did(tc.rerun) {
				t.Fatal(err, a.asked)
			}
		})
	}
}

// The pages of each forge's checks lead to their jobs.
func TestPRCheckJobs(t *testing.T) {
	const api, page = "code.example/api/v1/repos/team/app", "https://code.example/team/app/pulls/9"
	a := giteaServer(t, api, page, "team/app")
	a.reply["GET "+api+"/commits/abc/status"] = `{"statuses":[{"context":"ci","status":"failure","target_url":"/team/app/actions/runs/12/jobs/0"},{"context":"other","status":"failure","target_url":"https://ci.example/1"}]}`
	p, err := Lookup(t.Context(), checkout(t, "git@code.example:team/app.git"), page, with(Gitea))
	if err != nil || p.Checks[0].Run != "12" || p.Checks[0].Job != "0" || p.Checks[0].URL != "https://code.example/team/app/actions/runs/12/jobs/0" || p.Checks[1].Job != "" {
		t.Fatalf("%+v %v", p, err)
	}

	const pull = "api.bitbucket.org/2.0/repositories/team/repo"
	b := &answers{t: t, reply: map[string]string{
		"GET " + pull + "/pullrequests/7":          `{"id":7,"state":"OPEN","source":{"commit":{"hash":"abc"}}}`,
		"GET " + pull + "/pullrequests/7/comments": `{"values":[]}`,
		"GET " + pull + "/commit/abc/statuses":     `{"values":[{"name":"a","state":"FAILED","url":"https://bitbucket.org/team/repo/addon/pipelines/home#!/results/12"},{"name":"b","state":"FAILED","url":"https://bitbucket.org/other/repo/pipelines/results/3"}]}`,
	}}
	standIn(t, b.ServeHTTP)
	p, err = Lookup(t.Context(), checkout(t, "git@bitbucket.org:team/repo.git"), "https://bitbucket.org/team/repo/pull-requests/7", with("bitbucket"))
	if err != nil || p.Checks[0].Job != "12" || p.Checks[1].Job != "" {
		t.Fatalf("%+v %v", p, err)
	}

	const azure = "dev.azure.com/org/proj/_apis"
	z := &answers{t: t, reply: map[string]string{
		"GET " + azure + "/git/repositories/repo/pullrequests/7":          `{"pullRequestId":7,"status":"active","repository":{"project":{"id":"p-1"}}}`,
		"GET " + azure + "/git/repositories/repo/pullrequests/7/statuses": `{"value":[{"id":1,"state":"failed","context":{"name":"ci"},"targetUrl":"https://dev.azure.com/org/proj/_build/results?buildId=43"}]}`,
		"GET " + azure + "/git/repositories/repo/pullrequests/7/threads":  `{"value":[]}`,
		"GET " + azure + "/policy/evaluations":                            `{"value":[{"evaluationId":"e-1","status":"rejected","configuration":{"type":{"displayName":"Build"},"settings":{"displayName":"PR build"}},"context":{"buildId":44}},{"status":"approved","configuration":{"type":{"displayName":"Minimum number of reviewers"}}}]}`,
	}}
	standIn(t, z.ServeHTTP)
	p, err = Lookup(t.Context(), checkout(t, "git@ssh.dev.azure.com:v3/org/proj/repo"), "https://dev.azure.com/org/proj/_git/repo/pullrequest/7", with("azure"))
	if err != nil || len(p.Checks) != 2 || p.Checks[0].Job != "43" || p.Checks[1].Job != "44" || p.Checks[1].Run != "e-1" || p.Checks[1].State != "failure" || p.Warning != "" {
		t.Fatalf("%+v %v", p, err)
	}
}

func TestPRFileDiffs(t *testing.T) {
	const diff = "diff --git a/a.go b/a.go\nindex 1..2 100644\n--- a/a.go\n+++ b/a.go\n@@ -1 +1 @@\n-x\n++++ b/not-a-file\n" +
		"diff --git \"a/\\346\\226\\207.md\" \"b/\\346\\226\\207.md\"\ndeleted file mode 100644\n--- \"a/\\346\\226\\207.md\"\n+++ /dev/null\n@@ -1 +0,0 @@\n-gone\n"
	const pull = "api.bitbucket.org/2.0/repositories/team/repo"
	b := &answers{t: t, reply: map[string]string{
		"GET " + pull + "/pullrequests/7/diffstat": `{"values":[{"status":"modified","new":{"path":"a.go"},"lines_added":1},{"status":"removed","old":{"path":"文.md"}}]}`,
		"GET " + pull + "/pullrequests/7/diff":     "302 https://api.bitbucket.org/2.0/repositories/team/repo/diff/abc",
		"GET " + pull + "/diff/abc":                diff,
	}}
	standIn(t, b.ServeHTTP)
	dir, o := checkout(t, "git@bitbucket.org:team/repo.git"), with("bitbucket")
	repo, _ := Identify(t.Context(), dir, o)
	p := &PR{Forge: "bitbucket", Number: 7, URL: repo.Link(7), State: "open"}
	res, err := Execute(t.Context(), dir, o, Request{Repo: repo, PR: p, Action: "files"})
	if err != nil || len(res.Items) != 2 || !strings.Contains(res.Items[0].Detail, "not-a-file") || strings.Contains(res.Items[0].Detail, "gone") || !strings.Contains(res.Items[1].Detail, "-gone") {
		t.Fatalf("%+v %v", res, err)
	}

	const azure = "dev.azure.com/org/proj/_apis/git/repositories/repo"
	z := &answers{t: t, reply: map[string]string{
		"GET " + azure + "/pullrequests/7/iterations":           `{"value":[{"id":1},{"id":2}]}`,
		"GET " + azure + "/pullrequests/7/iterations/2/changes": `{"changeEntries":[{"changeType":"edit","item":{"path":"/a.go","objectId":"n1","originalObjectId":"o1"}},{"changeType":"delete","item":{"path":"/b.go","objectId":"o2"}}]}`,
		"GET " + azure + "/blobs/n1":                            "new\n",
		"GET " + azure + "/blobs/o1":                            "old\n",
		"GET " + azure + "/blobs/o2":                            "gone\n",
	}}
	standIn(t, z.ServeHTTP)
	dir, o = checkout(t, "git@ssh.dev.azure.com:v3/org/proj/repo"), with("azure")
	repo, _ = Identify(t.Context(), dir, o)
	p = &PR{Forge: "azure", Number: 7, URL: repo.Link(7), State: "open"}
	if res, err = Execute(t.Context(), dir, o, Request{Repo: repo, PR: p, Action: "files"}); err != nil || len(res.Items) != 2 {
		t.Fatal(res, err)
	}
	for i, want := range []string{"-old\n+new\n", "-gone\n"} {
		one, err := Execute(t.Context(), dir, o, Request{Repo: repo, PR: p, Action: "file", Item: res.Items[i]})
		if err != nil || !strings.Contains(one.Log, "@@") || !strings.Contains(one.Log, want) {
			t.Fatal(one, err)
		}
	}
}

func ghAt(bin string) func(context.Context) (string, []string) {
	return func(context.Context) (string, []string) { return bin, nil }
}

// The cleanup of task copies asks every forge the workbench reads, with the
// access saved there, and takes no answer for "unknown", never for "none".
func TestOpenBranchPRHosted(t *testing.T) {
	const list = "GET gitlab.com/api/v4/projects/team%2Frepo/merge_requests"
	a := &answers{t: t, reply: map[string]string{
		list: `[{"iid":7,"state":"opened","source_branch":"feat/item","target_branch":"main","web_url":"https://gitlab.com/team/repo/-/merge_requests/7"}]`,
		"GET gitlab.com/api/v4/projects/team%2Frepo/merge_requests/7": `{"iid":7,"state":"opened","source_branch":"feat/item","target_branch":"main","web_url":"https://gitlab.com/team/repo/-/merge_requests/7"}`,
		"GET gitlab.com/api/v4/projects/team%2Frepo":                  `{"id":1,"path_with_namespace":"team/repo"}`,
	}}
	standIn(t, a.ServeHTTP)
	dir := checkout(t, "https://gitlab.com/team/repo.git")
	if open, err := OpenBranchPR(t.Context(), dir, "feat/item", with("gitlab")); err != nil || !open {
		t.Fatal("open request missed", open, err)
	}
	a.reply[list] = `[]`
	if open, err := OpenBranchPR(t.Context(), dir, "feat/item", with("gitlab")); err != nil || open {
		t.Fatal("no request", open, err)
	}
	a.reply[list] = `500 {}`
	if _, err := OpenBranchPR(t.Context(), dir, "feat/item", with("gitlab")); err == nil {
		t.Fatal("a failed read counted as no request")
	}
}
