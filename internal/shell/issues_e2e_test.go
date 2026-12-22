package shell

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"strings"
	"sync"
	"testing"

	"github.com/egoist/mygo/ui"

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

// fakeTracker is a GitHub with one repository of a few issues and one project.
type fakeTracker struct {
	mu       sync.Mutex
	state    map[int]string
	labels   map[int][]string
	comments map[int][]string
	creates  int
	status   string // the option the project's card is in
	lists    []string
	hold     chan struct{} // a PATCH waits for it when set
}

func ghReply(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

func (f *fakeTracker) issue(n int) map[string]any {
	var labels []map[string]any
	for i, l := range f.labels[n] {
		labels = append(labels, map[string]any{"id": i + 1, "name": l})
	}
	return map[string]any{
		"id": n, "number": n, "title": fmt.Sprintf("问题 %d", n), "body": fmt.Sprintf("第 %d 条的描述", n), "state": f.state[n],
		"html_url": fmt.Sprintf("https://github.com/acme/app/issues/%d", n), "comments": len(f.comments[n]),
		"user": map[string]any{"login": "alice"}, "assignees": []map[string]any{{"login": "bob"}}, "labels": labels,
	}
}

func (f *fakeTracker) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	path := strings.TrimPrefix(r.URL.Path, "/api/v3")
	if r.Method == http.MethodPatch {
		f.mu.Lock()
		hold := f.hold
		f.mu.Unlock()
		if hold != nil {
			<-hold
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	var body map[string]any
	if r.Body != nil {
		_ = json.NewDecoder(r.Body).Decode(&body)
	}
	var n int
	switch {
	case path == "/repos/acme/app/issues" && r.Method == http.MethodGet:
		f.lists = append(f.lists, r.URL.RawQuery)
		var out []map[string]any
		for i := 30; i >= 1; i-- {
			if st := r.URL.Query().Get("state"); st == "all" || f.state[i] == st {
				out = append(out, f.issue(i))
			}
		}
		ghReply(w, out)
	case path == "/repos/acme/app/issues" && r.Method == http.MethodPost:
		f.creates++
		f.state[31] = "open"
		made := f.issue(31) // GitHub leaves out an assignee who may not be one
		made["title"] = body["title"]
		made["assignees"] = []any{}
		ghReply(w, made)
	case path == "/repos/acme/app/labels":
		ghReply(w, []map[string]any{{"id": 1, "name": "bug"}, {"id": 2, "name": "priority"}})
	case path == "/repos/acme/app/assignees":
		ghReply(w, []map[string]any{{"id": 2, "login": "bob"}, {"id": 3, "login": "carol"}})
	case strings.HasSuffix(path, "/comments"):
		_, _ = fmt.Sscanf(path, "/repos/acme/app/issues/%d/comments", &n)
		if r.Method == http.MethodPost {
			f.comments[n] = append(f.comments[n], fmt.Sprint(body["body"]))
			ghReply(w, map[string]any{"id": 99, "body": body["body"]})
			return
		}
		var out []map[string]any
		for i, c := range f.comments[n] {
			out = append(out, map[string]any{"id": i + 1, "body": c, "user": map[string]any{"login": "bob"}})
		}
		ghReply(w, out)
	case strings.HasPrefix(path, "/repos/acme/app/issues/"):
		_, _ = fmt.Sscanf(path, "/repos/acme/app/issues/%d", &n)
		if st, ok := body["state"].(string); ok {
			f.state[n] = st
		}
		if ls, ok := body["labels"].([]any); ok {
			f.labels[n] = nil
			for _, l := range ls {
				f.labels[n] = append(f.labels[n], fmt.Sprint(l))
			}
		}
		ghReply(w, f.issue(n))
	case path == "/api/graphql":
		f.graphQL(w, body)
	default:
		http.Error(w, path, http.StatusNotFound)
	}
}

func (f *fakeTracker) graphQL(w http.ResponseWriter, body map[string]any) {
	q := fmt.Sprint(body["query"])
	vars, _ := body["variables"].(map[string]any)
	data := func(v map[string]any) { ghReply(w, map[string]any{"data": v}) }
	switch {
	case strings.Contains(q, "updateProjectV2ItemFieldValue"):
		f.status = fmt.Sprint(vars["value"])
		data(map[string]any{"updateProjectV2ItemFieldValue": map[string]any{"projectV2Item": map[string]any{"id": "I"}}})
	case strings.Contains(q, "items(first: 100"):
		nodes := []map[string]any{
			{"id": "I", "type": "ISSUE",
				"content":     map[string]any{"id": "c", "number": 7, "title": "问题 7", "state": "OPEN", "url": "https://github.com/acme/app/issues/7", "repository": map[string]any{"nameWithOwner": "acme/app"}},
				"fieldValues": map[string]any{"nodes": []map[string]any{{"__typename": "ProjectV2ItemFieldSingleSelectValue", "field": map[string]any{"id": "F"}, "optionId": f.status, "name": f.status}}}},
			{"id": "D", "type": "DRAFT_ISSUE", "content": map[string]any{"id": "d", "title": "草稿想法", "body": "草稿正文"}, "fieldValues": map[string]any{"nodes": []any{}}},
		}
		for i := range 40 { // more than a window's height of cards
			nodes = append(nodes, map[string]any{"id": fmt.Sprint("E", i), "type": "DRAFT_ISSUE", "content": map[string]any{"id": "e", "title": fmt.Sprint("填充 ", i)},
				"fieldValues": map[string]any{"nodes": []map[string]any{{"__typename": "ProjectV2ItemFieldSingleSelectValue", "field": map[string]any{"id": "F"}, "optionId": "todo", "name": "Todo"}}}})
		}
		data(map[string]any{"node": map[string]any{"items": map[string]any{"totalCount": len(nodes), "nodes": nodes}}})
	case strings.Contains(q, "views(first"):
		data(map[string]any{"node": map[string]any{"id": "P", "number": 1, "title": "发版看板",
			"views": map[string]any{"nodes": []map[string]any{{"id": "V", "number": 1, "name": "主视图", "layout": "BOARD_LAYOUT", "verticalGroupByFields": map[string]any{"nodes": []map[string]any{{"id": "F"}}}}}},
			"fields": map[string]any{"nodes": []map[string]any{
				{"id": "F", "name": "Status", "dataType": "SINGLE_SELECT", "options": []map[string]any{{"id": "todo", "name": "Todo"}, {"id": "done", "name": "Done"}}},
				{"id": "N", "name": "估时", "dataType": "NUMBER"},
			}}}})
	case strings.Contains(q, "organizations("):
		data(map[string]any{"viewer": map[string]any{"organizations": map[string]any{"nodes": []any{}}}})
	case strings.Contains(q, "viewer"):
		data(map[string]any{"viewer": map[string]any{"projectsV2": map[string]any{"nodes": []map[string]any{{"id": "P", "number": 1, "title": "发版看板"}}}}})
	default:
		data(map[string]any{"repository": nil})
	}
}

// issuePage is a window on the Issue page with one source, opened from the
// sidebar, and its issues listed. Each of remotes is a workspace whose folder
// is a checkout of it.
func issuePage(t *testing.T, remotes ...string) (*Shell, *ui.Tester, *fakeTracker, []workspace.Workspace) {
	t.Helper()
	s, tt := newShell(t)
	tt.SetSize(1500, 1700)
	f := &fakeTracker{state: map[int]string{}, labels: map[int][]string{}, comments: map[int][]string{7: {"已有复现日志"}}, status: "todo"}
	for i := 1; i <= 30; i++ {
		f.state[i], f.labels[i] = "open", []string{"bug"}
	}
	s.App.SetIssueTestHooks(fakeShellHTTPClient(f.ServeHTTP), func(context.Context, string, []string, string, ...string) (string, string, error) {
		return "", "not logged in", context.Canceled
	})
	if _, err := s.App.SaveIssueSource(issues.SourceConfig{Provider: issues.ProviderGitHub, Label: "核心仓库", BaseURL: "http://fake.local", Target: "acme/app"}, "tok"); err != nil {
		t.Fatal(err)
	}
	var ws []workspace.Workspace
	for i, remote := range remotes {
		dir := t.TempDir()
		for _, args := range [][]string{{"init", "-q"}, {"remote", "add", "origin", remote}} {
			if out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput(); err != nil {
				t.Fatalf("git %v: %v %s", args, err, out)
			}
		}
		w, err := s.App.Workspaces.Create(fmt.Sprintf("检出%d", i+1), dir)
		if err != nil {
			t.Fatal(err)
		}
		ws = append(ws, *w)
	}
	s.mu.Lock()
	s.workspaces, s.page = append(s.workspaces, ws...), PageTasks
	s.mu.Unlock()
	tt.Frame()
	openMore(t, tt, "Issue")
	until(t, tt, s, func() bool {
		return len(s.issues.items) == 25 && !s.issues.probeJob.running() && !s.issues.metaJob.running()
	})
	tt.Frame()
	return s, tt, f, ws
}

func clickOn(t *testing.T, tt *ui.Tester, what string) {
	t.Helper()
	if err := tt.Click(what); err != nil {
		t.Fatalf("click %q: %v; shown: %v", what, err, tt.Texts())
	}
	tt.Frame()
}

// choose opens the picker labelled picker and takes what typing text and Enter
// finds in it.
func choose(t *testing.T, tt *ui.Tester, picker, text string) {
	t.Helper()
	clickOn(t, tt, picker)
	tt.Type(text)
	tt.Key(0, ui.KeyEnter)
	tt.Frame()
}

func wantText(t *testing.T, tt *ui.Tester, texts ...string) {
	t.Helper()
	for _, text := range texts {
		if !tt.HasText(text) {
			t.Fatalf("%q is not shown: %v", text, tt.Texts())
		}
	}
}

// TestIssuesListPagesAndFilters: the second page goes on where the first
// stopped, and a filter starts over.
func TestIssuesListPagesAndFilters(t *testing.T) {
	s, tt, f, _ := issuePage(t)
	wantText(t, tt, "问题 30", "第 1 页")
	clickOn(t, tt, "下一页")
	until(t, tt, s, func() bool { return !s.issues.loading && len(s.issues.items) == 5 })
	tt.Frame()
	wantText(t, tt, "问题 1", "第 2 页")
	clickOn(t, tt, "上一页")
	until(t, tt, s, func() bool { return !s.issues.loading && len(s.issues.items) == 25 })

	f.mu.Lock()
	f.state[4] = "closed"
	f.mu.Unlock()
	clickOn(t, tt, "已关闭")
	until(t, tt, s, func() bool { return !s.issues.loading && len(s.issues.items) == 1 })
	tt.Frame()
	wantText(t, tt, "问题 4")
	clickOn(t, tt, "按标签筛选")
	clickOn(t, tt, "priority")
	until(t, tt, s, func() bool {
		f.mu.Lock()
		defer f.mu.Unlock()
		return strings.Contains(f.lists[len(f.lists)-1], "labels=priority")
	})
}

// TestIssueChangesStayWithTheirIssue: a change that ends after another issue
// was opened is not shown as that one's, nor does a comment being written move
// over to it.
func TestIssueChangesStayWithTheirIssue(t *testing.T) {
	s, tt, f, _ := issuePage(t)
	read := func() bool {
		return s.issues.detail != nil && !s.issues.detailLoading && !s.issues.detailMetaJob.running()
	}
	clickOn(t, tt, "#7 问题 7")
	until(t, tt, s, read)
	tt.Frame()
	wantText(t, tt, "第 7 条的描述", "已有复现日志")

	clickOn(t, tt, "添加标签")
	clickOn(t, tt, "priority")
	until(t, tt, s, func() bool { return len(s.issues.busy) == 0 && read() && len(s.issues.detail.Labels) == 2 })

	s.mu.Lock()
	*s.issueComment(s.issues.sel) = "给七号的话"
	s.mu.Unlock()
	hold := make(chan struct{})
	f.mu.Lock()
	f.hold = hold
	f.mu.Unlock()
	tt.Frame()
	choose(t, tt, "改状态", "已关闭")
	clickOn(t, tt, "#8 问题 8")
	until(t, tt, s, read)
	s.mu.Lock()
	if got := *s.issueComment(s.issues.sel); got != "" {
		t.Errorf("a comment for #7 is in #8's box: %q", got)
	}
	s.mu.Unlock()
	close(hold)
	until(t, tt, s, func() bool { return len(s.issues.busy) == 0 })
	s.mu.Lock()
	if d := s.issues.detail; d.Number != 8 || d.IsClosed() {
		t.Errorf("shown after #7 was closed: %+v", d)
	}
	s.mu.Unlock()

	clickOn(t, tt, "#7 问题 7")
	until(t, tt, s, func() bool { return read() && s.issues.detail.IsClosed() })
	tt.Frame()
	clickOn(t, tt, "发表评论")
	until(t, tt, s, func() bool { return len(s.issues.busy) == 0 && read() && len(s.issues.detail.Comments) == 2 })
	s.mu.Lock()
	if got := *s.issueComment(s.issues.sel); got != "" {
		t.Errorf("the box still holds %q", got)
	}
	s.mu.Unlock()
}

// TestIssueTaskGoesToItsOwnCheckout as a draft: nothing is sent by itself, and
// what was typed there already stays.
func TestIssueTaskGoesToItsOwnCheckout(t *testing.T) {
	s, tt, _, ws := issuePage(t, "http://fake.local/acme/other.git", "http://fake.local/acme/app.git")
	s.mu.Lock()
	repos := s.issues.detected
	s.mu.Unlock()
	if len(repos) != 2 {
		t.Fatalf("checkouts found: %+v", repos)
	}
	s.mu.Lock()
	s.view(ws[1].ID).draft = "先看这个"
	s.mu.Unlock()
	clickOn(t, tt, "从 #7 开任务")
	until(t, tt, s, func() bool { return s.page == pageWS+ws[1].ID })
	s.mu.Lock()
	defer s.mu.Unlock()
	v := s.view(ws[1].ID)
	if !strings.HasPrefix(v.draft, "先看这个") || !strings.Contains(v.draft, "第 7 条的描述") || !strings.Contains(v.draft, "已有复现日志") {
		t.Fatalf("draft = %q", v.draft)
	}
	if len(v.tasks) != 0 {
		t.Fatal("a task was started without the user sending it")
	}
}

// TestIssueTaskAsksWhereWhenNoCheckoutMatches rather than taking any workspace.
func TestIssueTaskAsksWhereWhenNoCheckoutMatches(t *testing.T) {
	s, tt, _, ws := issuePage(t, "git@github.com:acme/unrelated.git")
	s.mu.Lock()
	s.curWS = ws[0].ID
	s.mu.Unlock()
	clickOn(t, tt, "从 #7 开任务")
	s.mu.Lock()
	if s.page != PageIssues || s.issues.launch == nil || s.issues.launch.busy {
		t.Fatalf("page %q, launch %+v", s.page, s.issues.launch)
	}
	s.mu.Unlock()
	choose(t, tt, "选择工作区", "检出1")
	until(t, tt, s, func() bool { return s.page == pageWS+ws[0].ID })
}

// TestIssueCreatedOnceWhenAPartDidNotTake: the issue opens with what is
// missing from it, and the form is gone, so it is not created again.
func TestIssueCreatedOnceWhenAPartDidNotTake(t *testing.T) {
	s, tt, f, _ := issuePage(t)
	clickOn(t, tt, "新建 Issue")
	until(t, tt, s, func() bool { return !s.issues.createMetaJob.running() })
	tt.Frame()
	clickOn(t, tt, "创建 Issue")
	wantText(t, tt, "请填写标题")
	s.mu.Lock()
	s.issues.create.title = "新问题"
	s.mu.Unlock()
	tt.Frame()
	clickOn(t, tt, "添加负责人")
	clickOn(t, tt, "carol")
	clickOn(t, tt, "创建 Issue")
	until(t, tt, s, func() bool { return s.issues.detail != nil && !s.issues.detailLoading && !s.issues.loading })
	s.mu.Lock()
	if s.issues.create != nil || s.issues.detail.Number != 31 || !strings.Contains(s.issues.changeErr, "carol") {
		t.Fatalf("form %v, detail %+v, said %q", s.issues.create, s.issues.detail, s.issues.changeErr)
	}
	s.mu.Unlock()
	if f.creates != 1 {
		t.Fatalf("created %d times", f.creates)
	}
}

// TestIssueProjects: the board's card moves by its menu and by dragging, the
// table's cells take a number and refuse a word, and a draft opens a task.
func TestIssueProjects(t *testing.T) {
	s, tt, f, ws := issuePage(t, "git@github.com:acme/unrelated.git")
	clickOn(t, tt, "GitHub Projects")
	until(t, tt, s, func() bool { return s.issues.project.table != nil && !s.issues.projectsJob.running() })
	tt.Frame()
	wantText(t, tt, "发版看板", "Todo", "Done", "草稿想法")
	if at, ok := tt.Find("Todo"); !ok || at.Y < 150 || at.Y > 300 {
		t.Fatalf("a column's head is at %+v, not at the top of the board", at)
	}
	status := func(want string) func() bool {
		return func() bool {
			f.mu.Lock()
			defer f.mu.Unlock()
			return f.status == want && len(s.issues.project.busy) == 0 && s.issues.project.table.Items[0].FieldValues["F"].OptionID == want
		}
	}
	choose(t, tt, "移动 问题 7", "Done")
	until(t, tt, s, status("done"))
	tt.Frame()

	card, ok := tt.Find("问题 7")
	to, ok2 := tt.Find("Todo")
	if !ok || !ok2 {
		t.Fatalf("card %v, column %v", ok, ok2)
	}
	tt.Press(card.X+card.W/2, card.Y+card.H/2)
	tt.Move(card.X+card.W/2-30, card.Y+card.H/2)
	tt.Move(to.X+to.W/2, to.Y+to.H/2)
	tt.Release(to.X+to.W/2, to.Y+to.H/2)
	tt.Frame()
	until(t, tt, s, status("todo"))

	clickOn(t, tt, "表格")
	wantText(t, tt, "估时")
	if at, ok := tt.Find("估时"); !ok || at.Y < 150 || at.Y > 300 {
		t.Fatalf("the table's head is at %+v, not at the top", at)
	}
	clickOn(t, tt, "改 问题 7 的 估时")
	s.mu.Lock()
	s.issues.project.draft = "三天"
	s.mu.Unlock()
	tt.Frame()
	wantText(t, tt, "「三天」不是数字")
	tt.Key(0, ui.KeyEscape)
	tt.Frame()

	clickOn(t, tt, "从 草稿想法 开任务")
	choose(t, tt, "选择工作区", "检出1")
	until(t, tt, s, func() bool { return s.page == pageWS+ws[0].ID })
	s.mu.Lock()
	defer s.mu.Unlock()
	if d := s.view(ws[0].ID).draft; !strings.Contains(d, "草稿正文") {
		t.Fatalf("draft = %q", d)
	}
}

// TestIssueSourcesAreEditedAndRemoved: a source goes only on the second press,
// and its form says when a token would travel in the clear.
func TestIssueSourcesAreEditedAndRemoved(t *testing.T) {
	s, tt, _, _ := issuePage(t)
	clickOn(t, tt, "管理来源")
	clickOn(t, tt, "编辑")
	wantText(t, tt, "这个地址不是 https，令牌会在网络上明文传送。")
	s.mu.Lock()
	s.issues.form.baseURL = "http://elsewhere.local"
	s.mu.Unlock()
	tt.Frame()
	clickOn(t, tt, "保存")
	until(t, tt, s, func() bool { return !s.issues.form.busy && s.issues.form.err != "" })
	s.mu.Lock()
	s.issues.form.baseURL, s.issues.form.label = "http://fake.local", "改过名"
	s.mu.Unlock()
	tt.Frame()
	clickOn(t, tt, "保存")
	until(t, tt, s, func() bool { return s.issues.form == nil && len(s.issues.items) == 25 })
	tt.Frame()
	wantText(t, tt, "改过名")

	clickOn(t, tt, "管理来源")
	clickOn(t, tt, "删除")
	if all, _ := s.App.IssueSources(); len(all) != 1 {
		t.Fatal("one press removed the source")
	}
	clickOn(t, tt, "确认删除")
	until(t, tt, s, func() bool { return len(s.issues.sources) == 0 })
	if all, _ := s.App.IssueSources(); len(all) != 0 {
		t.Fatal("the source is still there")
	}
}

func TestSentInClear(t *testing.T) {
	for addr, want := range map[string]bool{"http://git.corp": true, "https://git.corp": false, "http://localhost:3000": false, "http://127.0.0.1": false, "http://[::1]:80": false, "HTTP://10.0.0.2": true, "": false} {
		if got := sentInClear(addr); got != want {
			t.Errorf("sentInClear(%q) = %v", addr, got)
		}
	}
}
