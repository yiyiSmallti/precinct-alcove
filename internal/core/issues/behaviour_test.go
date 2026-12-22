package issues

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/credentials"
)

func reply(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

func testClient(t *testing.T, src SourceConfig, h http.HandlerFunc) Client {
	t.Helper()
	srv := newFakeServer(h)
	src.BaseURL = srv.URL
	c, err := NewClient(src, Credentials{Token: "tok", Email: src.Email}, ClientOptions{HTTPClient: srv.Client()})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func many(n, from int, fn func(i int) map[string]any) []map[string]any {
	out := make([]map[string]any, 0, n)
	for i := range n {
		out = append(out, fn(from+i))
	}
	return out
}

// TestTokenIsNotSentToAnotherHost: a service that answers with a redirect to
// somewhere else does not get the token taken there, on either kind of request.
func TestTokenIsNotSentToAnotherHost(t *testing.T) {
	reached := false
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { reached = true }))
	defer other.Close()
	for _, code := range []int{http.StatusFound, http.StatusTemporaryRedirect} {
		home := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, other.URL+"/steal", code)
		}))
		for _, src := range []SourceConfig{{Provider: ProviderGitHub, Target: "a/b"}, {Provider: ProviderLinear, Target: "ENG"}, {Provider: ProviderJira, JiraServer: true, Target: "P"}} {
			src.BaseURL = home.URL
			c, err := NewClient(src, Credentials{Token: "secret"}, ClientOptions{HTTPClient: home.Client()})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := c.ListIssues(context.Background(), ListFilter{}); err == nil {
				t.Errorf("%s: a redirect to another host was followed", src.Provider)
			}
			if _, err := c.AddComment(context.Background(), "a/b", "1", "x"); err == nil {
				t.Errorf("%s: a comment was taken along a redirect", src.Provider)
			}
		}
		home.Close()
	}
	if reached {
		t.Fatal("the other host was asked")
	}
}

// TestChangedAddressNeedsItsOwnToken: the token kept for one address is never
// the one a changed address gets.
func TestChangedAddressNeedsItsOwnToken(t *testing.T) {
	st := &Store{Path: filepath.Join(t.TempDir(), "issues.json"), Secrets: &credentials.MemorySecrets{}}
	src, err := st.Save(SourceConfig{Provider: ProviderGitLab, BaseURL: "https://gitlab.com"}, "first")
	if err != nil {
		t.Fatal(err)
	}
	moved := src
	moved.BaseURL = "https://gitlab.evil.example"
	if _, err := st.Save(moved, ""); err == nil {
		t.Fatal("the old token went along to a new address")
	}
	if kept, _, _ := st.Find(src.ID); kept.BaseURL != "https://gitlab.com" {
		t.Fatalf("a refused save changed the address to %q", kept.BaseURL)
	}
	if _, err := st.Save(moved, "second"); err != nil {
		t.Fatal(err)
	}
	if tok, _ := st.Token(src.ID); tok != "second" {
		t.Fatalf("token = %q", tok)
	}
	if _, err := st.Save(SourceConfig{Provider: ProviderGitLab, BaseURL: "https://me:pw@gitlab.com"}, "x"); err == nil {
		t.Fatal("an address with a password in it was written to the config")
	}
	if err := st.Delete(src.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := st.Save(moved, "third"); err == nil {
		t.Fatal("editing a deleted source brought it back")
	}
}

// TestCLITokenIsAskedForTheSourcesHost: gh is asked for the token of the very
// host, without the environment's token of another.
func TestCLITokenIsAskedForTheSourcesHost(t *testing.T) {
	t.Setenv("GH_TOKEN", "for-github-com")
	t.Setenv("GITHUB_TOKEN", "for-github-com")
	var args, env []string
	run := func(_ context.Context, _ string, e []string, _ string, a ...string) (string, string, error) {
		args, env = a, e
		return "tok\n", "", nil
	}
	if _, err := ResolveGHToken(context.Background(), Credentials{UseCLI: true, CLIPath: "gh"}, "https://ghe.corp.example/api/v3", run); err != nil {
		t.Fatal(err)
	}
	if i := slices.Index(args, "--hostname"); i < 0 || args[i+1] != "ghe.corp.example" {
		t.Fatalf("args = %v", args)
	}
	for _, kv := range env {
		if strings.Contains(kv, "for-github-com") {
			t.Fatalf("another host's token was handed on: %s", kv)
		}
	}
}

// TestGitHubPagePastPullRequests: pages are filled with issues although most of
// what the service lists are pull requests, and none is lost or shown twice.
func TestGitHubPagePastPullRequests(t *testing.T) {
	const total = 250
	c := testClient(t, SourceConfig{Provider: ProviderGitHub, Target: "a/b"}, func(w http.ResponseWriter, r *http.Request) {
		var page int
		fmt.Sscan(r.URL.Query().Get("page"), &page)
		from := (page-1)*100 + 1
		reply(w, many(min(100, max(0, total-from+1)), from, func(i int) map[string]any {
			it := map[string]any{"number": i, "title": "t", "state": "open"}
			if i%5 != 0 {
				it["pull_request"] = map[string]any{"url": "x"}
			}
			return it
		}))
	})
	var got []int
	f := ListFilter{PerPage: 20}
	for f.Page = 1; ; f.Page++ {
		res, err := c.ListIssues(context.Background(), f)
		if err != nil {
			t.Fatal(err)
		}
		if res.HasMore && len(res.Items) != 20 {
			t.Fatalf("page %d holds %d", f.Page, len(res.Items))
		}
		for _, it := range res.Items {
			got = append(got, it.Number)
		}
		if !res.HasMore {
			break
		}
		f.Cursor = res.NextCursor
	}
	if len(got) != 50 || got[0] != 5 || got[49] != 250 || !slices.IsSorted(got) {
		t.Fatalf("got %d issues: %v", len(got), got)
	}
}

// TestCommentsLabelsAndPeopleAreReadToTheEnd, whichever way a service pages.
func TestCommentsLabelsAndPeopleAreReadToTheEnd(t *testing.T) {
	const n = 130
	slice := func(r *http.Request, size int, fn func(i int) map[string]any) []map[string]any {
		page := 1
		fmt.Sscan(r.URL.Query().Get("page"), &page)
		from := (page-1)*size + 1
		return many(min(size, max(0, n-from+1)), from, fn)
	}
	comment := func(i int) map[string]any { return map[string]any{"id": i, "body": fmt.Sprint("c", i)} }
	label := func(i int) map[string]any { return map[string]any{"id": i, "name": fmt.Sprint("l", i)} }
	user := func(i int) map[string]any {
		return map[string]any{"id": i, "login": fmt.Sprint("u", i), "username": fmt.Sprint("u", i)}
	}
	size := map[Provider]int{ProviderGitHub: 100, ProviderGitLab: 100, ProviderGitea: 50}
	for _, p := range []Provider{ProviderGitHub, ProviderGitLab, ProviderGitea} {
		t.Run(string(p), func(t *testing.T) {
			c := testClient(t, SourceConfig{Provider: p, Target: "a/b"}, func(w http.ResponseWriter, r *http.Request) {
				path := r.URL.Path
				switch {
				case strings.HasSuffix(path, "/issues/1"):
					reply(w, map[string]any{"number": 1, "iid": 1, "title": "t", "state": "open", "comments": n})
				case strings.HasSuffix(path, "/notes"):
					reply(w, slice(r, size[p], comment))
				case strings.HasSuffix(path, "/comments"):
					if p == ProviderGitea { // gives them all at once
						reply(w, many(n, 1, comment))
						return
					}
					reply(w, slice(r, size[p], comment))
				case strings.HasSuffix(path, "/labels"):
					reply(w, slice(r, size[p], label))
				case strings.HasSuffix(path, "/assignees") && p == ProviderGitea:
					reply(w, many(n, 1, user))
				default:
					reply(w, slice(r, size[p], user))
				}
			})
			iss, err := c.GetIssue(context.Background(), "", "1")
			if err != nil || len(iss.Comments) != n || iss.CommentsNote != "" {
				t.Fatalf("comments = %d (%q), %v", len(iss.Comments), iss.CommentsNote, err)
			}
			meta, err := c.ListMetadata(context.Background(), "")
			if err != nil || len(meta.Labels) != n || len(meta.Assignees) != n || meta.Note != "" {
				t.Fatalf("labels %d, people %d (%q), %v", len(meta.Labels), len(meta.Assignees), meta.Note, err)
			}
		})
	}
}

// TestPartsThatCannotBeReadAreSaid: an issue still opens without its comments.
func TestPartsThatCannotBeReadAreSaid(t *testing.T) {
	c := testClient(t, SourceConfig{Provider: ProviderGitHub, Target: "a/b"}, func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/issues/1") {
			reply(w, map[string]any{"number": 1, "title": "t", "state": "open"})
			return
		}
		http.Error(w, `{"message":"no access"}`, http.StatusForbidden)
	})
	iss, err := c.GetIssue(context.Background(), "", "1")
	if err != nil || iss.CommentsNote == "" {
		t.Fatalf("issue = %+v, %v", iss, err)
	}
	meta, err := c.ListMetadata(context.Background(), "")
	if err != nil || !strings.Contains(meta.Note, "标签") || len(meta.States) != 2 {
		t.Fatalf("meta = %+v, %v", meta, err)
	}
}

// TestSearchStaysWithTheUsersIssues: without a repository a GitHub search asks
// for issues that involve the user rather than everyone's.
func TestSearchStaysWithTheUsersIssues(t *testing.T) {
	var q string
	c := testClient(t, SourceConfig{Provider: ProviderGitHub}, func(w http.ResponseWriter, r *http.Request) {
		q = r.URL.Query().Get("q")
		reply(w, map[string]any{"total_count": 5000, "items": []any{}})
	})
	res, err := c.ListIssues(context.Background(), ListFilter{Query: "crash"})
	if err != nil || !strings.Contains(q, "involves:@me") || res.TotalPages != 40 {
		t.Fatalf("q = %q, pages %d, %v", q, res.TotalPages, err)
	}
	if _, err := c.ListIssues(context.Background(), ListFilter{Query: "org:acme crash"}); err != nil || strings.Contains(q, "involves") {
		t.Fatalf("q = %q, %v", q, err)
	}
}

func TestJiraQuery(t *testing.T) {
	for _, tc := range []struct {
		target      string
		f           ListFilter
		where, sort string
	}{
		{"PROJ", ListFilter{State: "open", Assignee: "@me"}, `project = "PROJ" AND statusCategory != Done AND assignee = currentUser()`, "updated DESC"},
		{"", ListFilter{State: "all", Query: "PROJ-7"}, `key = "PROJ-7"`, "updated DESC"},
		{"", ListFilter{State: "all", Query: `R&D and "ops"`}, `(summary ~ "R&D and \"ops\"" OR description ~ "R&D and \"ops\"")`, "updated DESC"},
		{"P", ListFilter{State: "closed", Query: "priority = High OR labels = x ORDER BY created ASC"}, `project = "P" AND statusCategory = Done AND (priority = High OR labels = x)`, "created ASC"},
	} {
		if where, sort := jiraQuery(tc.target, tc.f); where != tc.where || sort != tc.sort {
			t.Errorf("%+v:\n got %s | %s\nwant %s | %s", tc.f, where, sort, tc.where, tc.sort)
		}
	}
}

// TestJiraCreatesWithTheProjectsOwnTypes: the first type that is not a
// sub-task, by its ID; a name the project lacks is refused before writing.
func TestJiraCreatesWithTheProjectsOwnTypes(t *testing.T) {
	var sent map[string]any
	c := testClient(t, SourceConfig{Provider: ProviderJira, Email: "a@b.c", Target: "PROJ"}, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/issuetypes"):
			reply(w, map[string]any{"total": 3, "issueTypes": []map[string]any{{"id": "9", "name": "子任务", "subtask": true}, {"id": "3", "name": "任务"}, {"id": "4", "name": "缺陷"}}})
		case strings.HasSuffix(r.URL.Path, "/user/assignable/search"):
			if r.URL.Query().Get("startAt") != "0" {
				reply(w, []any{})
				return
			}
			reply(w, []map[string]any{{"accountId": "acc-1", "displayName": "张工"}, {"accountId": "acc-2", "displayName": "李工"}})
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/issue"):
			sent = nil
			_ = json.NewDecoder(r.Body).Decode(&sent)
			reply(w, map[string]any{"id": "1", "key": "PROJ-1"})
		default:
			http.Error(w, "{}", http.StatusNotFound)
		}
	})
	ctx := context.Background()
	if _, err := c.CreateIssue(ctx, CreateInput{Title: "x", Assignees: []string{"李工"}}); err != nil {
		t.Fatal(err)
	}
	fields, _ := sent["fields"].(map[string]any)
	if got := fmt.Sprint(fields["issuetype"], fields["assignee"]); got != "map[id:3] map[accountId:acc-2]" {
		t.Fatalf("sent %s", got)
	}
	sent = nil
	if _, err := c.CreateIssue(ctx, CreateInput{Title: "x", IssueType: "Task"}); err == nil || sent != nil {
		t.Fatalf("an unknown type was sent: %v, %v", sent, err)
	}
	if _, err := c.CreateIssue(ctx, CreateInput{Title: "x", Assignees: []string{"没有这人"}}); err == nil || sent != nil {
		t.Fatalf("an unknown assignee was sent: %v, %v", sent, err)
	}
}

// TestLinearPagesSearchAndNames: a search is paged as the list is, and labels
// go to Linear by the ID the team's own label has.
func TestLinearPagesSearchAndNames(t *testing.T) {
	var update map[string]any
	c := testClient(t, SourceConfig{Provider: ProviderLinear, Target: "ENG"}, func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Query     string         `json:"query"`
			Variables map[string]any `json:"variables"`
		}
		_ = json.NewDecoder(r.Body).Decode(&in)
		issue := map[string]any{"id": "u1", "identifier": "ENG-1", "number": 1, "title": "t", "team": map[string]any{"id": "tm", "key": "ENG"},
			"state": map[string]any{"id": "s", "name": "Todo", "type": "unstarted"}}
		page := func(nodes ...any) map[string]any {
			return map[string]any{"nodes": nodes, "pageInfo": map[string]any{"hasNextPage": false}}
		}
		switch {
		case strings.Contains(in.Query, "searchIssues"):
			if in.Variables["after"] == nil {
				reply(w, map[string]any{"data": map[string]any{"page": map[string]any{"nodes": []any{issue}, "pageInfo": map[string]any{"hasNextPage": true, "endCursor": "c2"}}}})
				return
			}
			issue["identifier"] = "ENG-2"
			reply(w, map[string]any{"data": map[string]any{"page": page(issue)}})
		case strings.Contains(in.Query, "issueUpdate"):
			update, _ = in.Variables["input"].(map[string]any)
			reply(w, map[string]any{"data": map[string]any{"issueUpdate": map[string]any{"success": true, "issue": issue}}})
		case strings.Contains(in.Query, "issueLabels"):
			reply(w, map[string]any{"data": map[string]any{"page": page(map[string]any{"id": "L1", "name": "Bug"})}})
		case strings.Contains(in.Query, "issue(id:"):
			reply(w, map[string]any{"data": map[string]any{"issue": issue}})
		default:
			reply(w, map[string]any{"data": map[string]any{}})
		}
	})
	ctx := context.Background()
	first, err := c.ListIssues(ctx, ListFilter{Query: "x"})
	if err != nil || !first.HasMore {
		t.Fatalf("first = %+v, %v", first, err)
	}
	second, err := c.ListIssues(ctx, ListFilter{Query: "x", Page: 2, Cursor: first.NextCursor})
	if err != nil || second.HasMore || second.Items[0].Key != "ENG-2" {
		t.Fatalf("second = %+v, %v", second, err)
	}
	if _, err := c.UpdateIssue(ctx, "", "ENG-1", UpdateInput{AddLabels: []string{"bug"}}); err != nil {
		t.Fatal(err)
	}
	if got := fmt.Sprint(update["addedLabelIds"]); got != "[L1]" {
		t.Fatalf("update = %v", update)
	}
	update = nil
	if _, err := c.UpdateIssue(ctx, "", "ENG-1", UpdateInput{AddLabels: []string{"没有"}}); err == nil || update != nil {
		t.Fatalf("an unknown label was sent: %v, %v", update, err)
	}
}

func projectServer(t *testing.T, sent *[]map[string]any) GitHubProjectsClient {
	status := func(id string) map[string]any {
		if id == "" {
			return map[string]any{"nodes": []any{}}
		}
		return map[string]any{"nodes": []map[string]any{{"__typename": "ProjectV2ItemFieldSingleSelectValue", "field": map[string]any{"id": "F"}, "optionId": id, "name": id}}}
	}
	item := func(i int, st string) map[string]any {
		return map[string]any{"id": fmt.Sprint("I", i), "type": "ISSUE", "fieldValues": status(st),
			"content": map[string]any{"id": "c", "number": i, "title": fmt.Sprint("t", i), "state": "OPEN", "repository": map[string]any{"nameWithOwner": "a/b"}}}
	}
	c := testClient(t, SourceConfig{Provider: ProviderGitHub, Target: "a/b"}, func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Query     string         `json:"query"`
			Variables map[string]any `json:"variables"`
		}
		_ = json.NewDecoder(r.Body).Decode(&in)
		*sent = append(*sent, in.Variables)
		node := func(v map[string]any) { reply(w, map[string]any{"data": map[string]any{"node": v}}) }
		switch {
		case strings.Contains(in.Query, "projectV2(number"):
			root := "organization"
			if strings.Contains(in.Query, "user(login") {
				root = "user"
			}
			if root == "organization" && in.Variables["owner"] == "me" {
				reply(w, map[string]any{"data": map[string]any{root: nil}, "errors": []map[string]any{{"type": "NOT_FOUND", "message": "no org"}}})
				return
			}
			reply(w, map[string]any{"data": map[string]any{root: map[string]any{"projectV2": map[string]any{"id": "P", "number": 4, "title": root}}}})
		case strings.Contains(in.Query, "items(first: 100"):
			if in.Variables["after"] == nil {
				node(map[string]any{"items": map[string]any{"totalCount": 4, "pageInfo": map[string]any{"hasNextPage": true, "endCursor": "n"}, "nodes": []any{item(1, "done"), item(2, "")}}})
				return
			}
			node(map[string]any{"items": map[string]any{"totalCount": 4, "pageInfo": map[string]any{}, "nodes": []any{item(3, "todo"), item(4, "gone")}}})
		case strings.Contains(in.Query, "views(first"):
			node(map[string]any{"id": "P", "number": 4, "title": "板",
				"views": map[string]any{"nodes": []map[string]any{
					{"id": "V1", "number": 1, "name": "一", "layout": "TABLE_LAYOUT"},
					{"id": "V2", "number": 2, "name": "二", "layout": "BOARD_LAYOUT", "filter": "is:open", "sortByFields": map[string]any{"nodes": []map[string]any{{"direction": "ASC", "field": map[string]any{"id": "F"}}}}}}},
				"fields": map[string]any{"nodes": []map[string]any{{"id": "F", "name": "Status", "dataType": "SINGLE_SELECT", "options": []map[string]any{{"id": "todo", "name": "Todo"}, {"id": "done", "name": "Done"}}}}}})
		case strings.Contains(in.Query, "projectsV2"):
			if strings.Contains(in.Query, "organizations(") {
				reply(w, map[string]any{"errors": []map[string]any{{"type": "INSUFFICIENT_SCOPES", "message": "needs read:org"}}})
				return
			}
			if !strings.Contains(in.Query, "viewer") {
				reply(w, map[string]any{"data": map[string]any{"repository": nil}})
				return
			}
			id, next := "A", true
			if in.Variables["after"] != nil {
				id, next = "B", false
			}
			reply(w, map[string]any{"data": map[string]any{"viewer": map[string]any{"projectsV2": map[string]any{"nodes": []map[string]any{{"id": id, "title": id}}, "pageInfo": map[string]any{"hasNextPage": next, "endCursor": "z"}}}}})
		default:
			reply(w, map[string]any{"data": map[string]any{}})
		}
	})
	return c.(GitHubProjectsClient)
}

// TestProjectViewHoldsItsFilterOrderAndEveryPage, and a change shows at once.
func TestProjectViewHoldsItsFilterOrderAndEveryPage(t *testing.T) {
	var sent []map[string]any
	c := projectServer(t, &sent)
	table, err := c.GetProjectTable(context.Background(), "P", 2)
	if err != nil {
		t.Fatal(err)
	}
	ids := func() string {
		var out []string
		for _, it := range table.Items {
			out = append(out, it.ID)
		}
		return strings.Join(out, " ")
	}
	if got := ids(); got != "I3 I1 I2 I4" || table.TotalItems != 4 {
		t.Fatalf("items = %s of %d", got, table.TotalItems)
	}
	if q := sent[len(sent)-1]["q"]; q != "is:open" {
		t.Fatalf("filter sent = %v", q)
	}
	cols, _ := BuildProjectBoardColumns(table)
	if len(cols) != 3 || len(cols[0].Items) != 2 || cols[0].DropValue != nil {
		t.Fatalf("columns = %+v", cols)
	}
	table.Apply("I2", "F", cols[1].DropValue)
	if got := ids(); got != "I3 I2 I1 I4" {
		t.Fatalf("after the move: %s", got)
	}
	table.Apply("I3", "F", nil)
	if v, ok := table.Items[2].FieldValues["F"]; ok && v.OptionID == "todo" {
		t.Fatalf("a cleared field kept its value: %+v", table.Items)
	}
	if _, err := c.GetProjectTable(context.Background(), "P", 9); err == nil {
		t.Fatal("a view that is not there was shown as another")
	}
	if err := c.UpdateProjectItemField(context.Background(), "P", "I1", "D", &ProjectFieldMutation{Kind: "date", Date: "明天"}); err == nil {
		t.Fatal("a wrong date was sent")
	}
}

// TestProjectsFoundDespiteAPartFailing: those found come with what could not be
// looked through.
func TestProjectsFoundDespiteAPartFailing(t *testing.T) {
	var sent []map[string]any
	list, err := projectServer(t, &sent).ListProjects(context.Background(), "a", "b")
	if len(list) != 2 || list[1].ID != "B" || err == nil {
		t.Fatalf("list = %+v, %v", list, err)
	}
}

func TestResolveProject(t *testing.T) {
	var sent []map[string]any
	c := projectServer(t, &sent)
	ctx := context.Background()
	if p, view, err := c.ResolveProject(ctx, "http://fake.local/orgs/acme/projects/4/views/2"); err != nil || p.Title != "organization" || view != 2 {
		t.Fatalf("address: %+v %d %v", p, view, err)
	}
	if p, _, err := c.ResolveProject(ctx, "me/4"); err != nil || p.Title != "user" {
		t.Fatalf("owner/number: %+v %v", p, err)
	}
	n := len(sent)
	for _, bad := range []string{"https://github.com/orgs/acme/projects/4", "看板", "http://fake.local/acme/app/issues/4"} {
		if _, _, err := c.ResolveProject(ctx, bad); err == nil {
			t.Errorf("%q was taken", bad)
		}
	}
	if len(sent) != n {
		t.Fatal("a wrong address was asked about")
	}
}

// TestMatchWorkspaces: the same name on another host is another repository.
func TestMatchWorkspaces(t *testing.T) {
	var repos []DetectedRepo
	for i, remote := range []string{"git@github.com:acme/app.git", "https://github.com/Acme/App", "https://ghe.corp.example/acme/app.git", "git@github.com:acme/other.git"} {
		p, host, base, target, ok := ParseGitRemote(remote)
		if !ok {
			continue
		}
		repos = append(repos, DetectedRepo{WorkspaceID: fmt.Sprint(i), Provider: p, Host: host, BaseURL: base, Target: target})
	}
	gh := SourceConfig{Provider: ProviderGitHub}
	if got := MatchWorkspaces(repos, gh, "acme/app"); !slices.Equal(got, []string{"0", "1"}) {
		t.Fatalf("matched %v", got)
	}
	if got := MatchWorkspaces(repos, gh, ""); got != nil {
		t.Fatalf("no repository matched %v", got)
	}
	if got := MatchWorkspaces(repos, SourceConfig{Provider: ProviderLinear}, "acme/app"); got != nil {
		t.Fatalf("a team matched %v", got)
	}
}

func TestMissing(t *testing.T) {
	iss := Issue{Provider: ProviderGitHub, Assignees: []User{{Login: "Bob"}}, Labels: []Label{{Name: "bug"}}}
	if m := Missing(iss, []string{"@bob"}, []string{"BUG"}); m != "" {
		t.Fatalf("missing = %q", m)
	}
	if m := Missing(iss, []string{"carol"}, []string{"p1"}); !strings.Contains(m, "carol") || !strings.Contains(m, "p1") {
		t.Fatalf("missing = %q", m)
	}
}

// TestPromptIsBoundedAndMarked: what strangers wrote is cut to size and said to
// be theirs.
func TestPromptIsBoundedAndMarked(t *testing.T) {
	p := FormatTaskPrompt(Issue{Provider: ProviderGitHub, Key: "#1", Title: "t", Body: strings.Repeat("长", 60000)})
	if n := len([]rune(p)); n > 20000 {
		t.Fatalf("prompt of %d characters", n)
	}
	draft := FormatProjectItemPrompt("板", ProjectItem{ItemType: "DRAFT_ISSUE", Title: "草稿标题", Body: "草稿内容"}, nil)
	if !strings.Contains(draft, "草稿内容") || !strings.Contains(draft, "板") {
		t.Fatalf("draft prompt: %s", draft)
	}
}

func TestAPIErrorIsTyped(t *testing.T) {
	c := testClient(t, SourceConfig{Provider: ProviderGitea, Target: "a/b"}, func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, `{"message":"token is wrong"}`, http.StatusUnauthorized)
	})
	_, err := c.ListIssues(context.Background(), ListFilter{})
	var ae *APIError
	if !errors.As(err, &ae) || ae.StatusCode != 401 || !IsAuthError(err) || strings.Contains(err.Error(), "tok ") {
		t.Fatalf("err = %v", err)
	}
}
