package shell

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"strings"
	"sync"
	"testing"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/forge"
)

func standInTargets(t *testing.T, res forge.Result) {
	old := app.ReadPRTargets
	t.Cleanup(func() { app.ReadPRTargets = old })
	app.ReadPRTargets = func(*app.App, context.Context, string, string, forge.Repository) (forge.Result, error) {
		return res, nil
	}
}

// From the page, on a fork: a request goes to the upstream repository, its
// words, labels and draft state change, and a line gets a comment, each only
// after it was confirmed.
func TestPRWorkbenchForkAndEdit(t *testing.T) {
	var mu sync.Mutex
	var wrote []string
	pull := func(host string) string {
		return fmt.Sprintf(`{"number":5,"title":"WIP: 旧标题","body":"旧说明","html_url":"http://%s/team/app/pulls/5","state":"open","head":{"ref":"feature","sha":"abc","repo":{"full_name":"me/app"}},"base":{"ref":"main"},"labels":[{"id":1,"name":"bug"}]}`, host)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		path := strings.TrimPrefix(r.URL.Path, "/api/v1")
		if r.Method != "GET" {
			b, _ := io.ReadAll(r.Body)
			wrote = append(wrote, r.Method+" "+path+" "+string(b))
		}
		first := r.URL.Query().Get("page") == "1"
		switch r.Method + " " + path {
		case "GET /version":
			fmt.Fprint(w, `{"version":"1.22.3"}`)
		case "GET /repos/me/app":
			fmt.Fprint(w, `{"full_name":"me/app","default_branch":"dev","parent":{"full_name":"team/app"}}`)
		case "GET /repos/team/app":
			fmt.Fprint(w, `{"full_name":"team/app","default_branch":"main"}`)
		case "GET /repos/team/app/branches":
			if first {
				fmt.Fprint(w, `[{"name":"main"},{"name":"release"}]`)
				return
			}
			fmt.Fprint(w, `[]`)
		case "GET /repos/team/app/labels":
			if first {
				fmt.Fprint(w, `[{"id":1,"name":"bug"},{"id":2,"name":"ui"}]`)
				return
			}
			fmt.Fprint(w, `[]`)
		case "GET /repos/team/app/pulls/5":
			fmt.Fprint(w, pull(r.Host))
		case "GET /repos/team/app/pulls/5/files":
			fmt.Fprint(w, `[{"filename":"a.go","status":"changed"}]`)
		case "GET /repos/team/app/pulls/5.diff":
			fmt.Fprint(w, "diff --git a/a.go b/a.go\n--- a/a.go\n+++ b/a.go\n@@ -1,1 +1,2 @@\n one\n+two\n")
		case "POST /repos/team/app/pulls":
			fmt.Fprint(w, `{"number":5}`)
		case "PATCH /repos/team/app/pulls/5":
			fmt.Fprint(w, `{"number":5,"title":"x"}`)
		default:
			if r.Method == "GET" {
				fmt.Fprint(w, `[]`)
			}
		}
	}))
	defer srv.Close()
	dir := t.TempDir()
	for _, args := range [][]string{{"init", "-b", "feature"}, {"remote", "add", "origin", srv.URL + "/me/app.git"},
		{"config", "credential.helper", ""}, {"config", "--add", "credential.helper", `!printf 'username=me\npassword=fixture\n'`}} {
		if err := exec.Command("git", append([]string{"-C", dir}, args...)...).Run(); err != nil {
			t.Fatal(err)
		}
	}
	old := app.LookupPR
	t.Cleanup(func() { app.LookupPR = old })
	app.LookupPR = func(_ context.Context, _, known string, _ forge.Options) (*forge.PR, error) {
		if known == "" {
			return nil, nil
		}
		return &forge.PR{URL: known, Forge: forge.Gitea, Title: "WIP: 旧标题", Body: "旧说明", Draft: true, Number: 5, Branch: "feature", Base: "main", Head: "abc", State: "open", Labels: []forge.Label{{ID: "1", Name: "bug"}}}, nil
	}
	s, tt := newShell(t)
	tt.SetSize(1280, 1400)
	v := taskPage(t, s, dir)
	r := &ev{sid: "test-pr"}
	r.status(s, "running")
	r.user(s, "看看这个分支")
	openPage(s, v, "test-pr")
	tk := v.tasks["test-pr"]
	settle := func() {
		t.Helper()
		until(t, tt, s, func() bool {
			d := tk.pr.desk
			return d == nil || !d.busy && !d.reading && !tk.pr.busy && !tk.pr.at.IsZero()
		})
		tt.Frame()
	}
	click := func(label string) {
		t.Helper()
		tt.Frame()
		if err := tt.Click(label); err != nil {
			t.Fatalf("%q: %v %v", label, err, tt.Texts())
		}
		tt.Frame()
		settle()
	}
	set := func(f func(*prWorkbench)) { s.mu.Lock(); f(tk.pr.desk); s.mu.Unlock() }
	sent := func(want ...string) {
		t.Helper()
		mu.Lock()
		defer mu.Unlock()
		if len(wrote) != 1 {
			t.Fatal(wrote, tk.pr.desk.err)
		}
		for _, w := range want {
			if !strings.Contains(wrote[0], w) {
				t.Errorf("no %s in %s", w, wrote[0])
			}
		}
		wrote = nil
	}
	nothing := func() {
		t.Helper()
		mu.Lock()
		defer mu.Unlock()
		if len(wrote) != 0 {
			t.Fatal("wrote before it was confirmed", wrote)
		}
	}
	click("显示任务概览")
	until(t, tt, s, func() bool { return !tk.overview.git.busy })
	click("PR 工作台")
	click("新建")
	if tk.pr.desk.target != "" || tk.pr.desk.base != "dev" {
		t.Fatal("a request goes to origin unless told otherwise", tk.pr.desk.target, tk.pr.desk.base)
	}
	click("team/app")
	if tk.pr.desk.base != "main" {
		t.Fatal(tk.pr.desk.base)
	}
	click("选择目标分支")
	click("release")
	set(func(d *prWorkbench) { d.title = "问候" })
	shot(t, tt, "pr1")
	click("创建请求")
	nothing()
	if !tt.HasText("提交到上游仓库 " + srv.URL + "/team/app") {
		t.Fatal(tt.Texts())
	}
	click("确认创建请求")
	sent("POST /repos/team/app/pulls ", `"head":"me:feature"`, `"base":"release"`)
	if tk.pr.linkURL != srv.URL+"/team/app/pulls/5" {
		t.Fatal(tk.pr.linkURL)
	}

	click("编辑")
	set(func(d *prWorkbench) { d.editTitle, d.editIn = "WIP: 新标题", "新说明" })
	click("保存修改")
	nothing()
	click("确认保存修改")
	sent("PATCH /repos/team/app/pulls/5 ", `"title":"WIP: 新标题"`, `"body":"新说明"`)

	click("编辑")
	click("添加标签")
	shot(t, tt, "pr2")
	click("添加 ui")
	nothing()
	click("确认添加标签")
	sent("POST /repos/team/app/issues/5/labels ", `{"labels":[2]}`)
	click("移除 bug")
	click("确认移除标签")
	sent("DELETE /repos/team/app/issues/5/labels/1")

	click("合并与状态")
	click("标记为可评审")
	nothing()
	click("确认标记为可评审")
	sent("PATCH /repos/team/app/pulls/5 ", `{"title":"旧标题"}`)

	click("文件")
	click("a.go  changed  +0 −0")
	click("评论第 2 行")
	shot(t, tt, "pr3")
	set(func(d *prWorkbench) { d.lineBody = "这里要改" })
	click("发表评论")
	nothing()
	click("确认评论这一行")
	sent("POST /repos/team/app/pulls/5/reviews ", `"new_position":2`, `"path":"a.go"`, "这里要改")
}

// Bitbucket's automatic merge says what it does before it is turned on, and
// what it waits for after.
func TestPRWorkbenchBitbucketAuto(t *testing.T) {
	dir := t.TempDir()
	for _, args := range [][]string{{"init", "-b", "feature"}, {"remote", "add", "origin", "git@bitbucket.org:team/app.git"}} {
		if err := exec.Command("git", append([]string{"-C", dir}, args...)...).Run(); err != nil {
			t.Fatal(err)
		}
	}
	old := app.LookupPR
	t.Cleanup(func() { app.LookupPR = old })
	app.LookupPR = func(context.Context, string, string, forge.Options) (*forge.PR, error) {
		return &forge.PR{URL: "https://bitbucket.org/team/app/pull-requests/5", Forge: "bitbucket", Title: "问候", Number: 5, Branch: "feature", Base: "main", Head: "abc", State: "open",
			Checks: []forge.Check{{Name: "unit", State: "pending"}}}, nil
	}
	s, tt := newShell(t)
	tt.SetSize(1280, 1000)
	v := taskPage(t, s, dir)
	r := &ev{sid: "test-pr"}
	r.status(s, "running")
	r.user(s, "看看这个分支")
	openPage(s, v, "test-pr")
	tk := v.tasks["test-pr"]
	click := func(label string) {
		t.Helper()
		tt.Frame()
		if err := tt.Click(label); err != nil {
			t.Fatalf("%q: %v %v", label, err, tt.Texts())
		}
		tt.Frame()
		until(t, tt, s, func() bool {
			return tk.pr.desk == nil || !tk.pr.desk.busy && !tk.pr.busy && !tk.pr.at.IsZero()
		})
		tt.Frame()
	}
	click("显示任务概览")
	until(t, tt, s, func() bool { return !tk.overview.git.busy })
	click("PR 工作台")
	repo := tk.pr.desk.repo
	if err := s.App.SavePRAccess(t.Context(), dir, repo.Web, forge.Access{Provider: "bitbucket", Token: "fixture"}); err != nil {
		t.Fatal(err)
	}
	click("合并与状态")
	shot(t, tt, "pr4")
	click("开启自动合并")
	shot(t, tt, "pr5")
	if !tt.HasText("检查全部通过、有人批准且没有人要求修改时，由 Alcove 合并。") || tk.pr.pr.Auto {
		t.Fatal(tt.Texts())
	}
	click("确认开启自动合并")
	if !tk.pr.pr.Auto || !tt.HasText("已开启自动合并") {
		t.Fatal(tk.pr.desk.err, tt.Texts())
	}
	click("取消自动合并")
	click("确认取消自动合并")
	if tk.pr.pr.Auto {
		t.Fatal(tt.Texts())
	}
}
