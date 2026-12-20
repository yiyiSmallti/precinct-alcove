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

func TestPRLinkOf(t *testing.T) {
	repo := forge.Repository{Provider: "github", Web: "https://github.com/me/app"}
	for text, want := range map[string]string{
		"7": "https://github.com/me/app/pull/7", " #7 ": "https://github.com/me/app/pull/7",
		"https://github.com/team/app/pull/9": "https://github.com/team/app/pull/9",
		"":                                   "", "0": "", "-1": "", "abc": "", "file:///x/pull/9": "",
	} {
		if got, _ := prLinkOf(repo, text); got != want {
			t.Errorf("%q: %q", text, got)
		}
	}
}

// From the page: a reviewer is found by name, confirmed, and asked; one who
// was asked is taken off; and an approval says Gitea's own word.
func TestPRWorkbenchReviewers(t *testing.T) {
	var mu sync.Mutex
	var wrote []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		if r.Method != "GET" {
			b, _ := io.ReadAll(r.Body)
			wrote = append(wrote, r.Method+" "+strings.TrimPrefix(r.URL.Path, "/api/v1/repos/team/app")+" "+string(b))
		}
		switch r.Method + " " + strings.TrimPrefix(r.URL.Path, "/api/v1/repos/team/app") {
		case "GET /api/v1/version":
			fmt.Fprint(w, `{"version":"1.22.3"}`)
		case "GET /reviewers":
			fmt.Fprint(w, `[{"login":"kim"},{"login":"lee","full_name":"小李"}]`)
		case "GET /pulls/5":
			fmt.Fprintf(w, `{"number":5,"html_url":"http://%s/team/app/pulls/5","state":"open"}`, r.Host)
		case "POST /pulls/5/reviews":
			fmt.Fprint(w, `{"state":"APPROVED"}`)
		default:
			fmt.Fprint(w, `[]`)
		}
	}))
	defer srv.Close()
	dir := t.TempDir()
	for _, args := range [][]string{{"init", "-b", "feature"}, {"remote", "add", "origin", srv.URL + "/team/app.git"},
		{"config", "credential.helper", ""}, {"config", "--add", "credential.helper", `!printf 'username=me\npassword=fixture\n'`}} {
		if err := exec.Command("git", append([]string{"-C", dir}, args...)...).Run(); err != nil {
			t.Fatal(err)
		}
	}
	old := app.LookupPR
	t.Cleanup(func() { app.LookupPR = old })
	app.LookupPR = func(context.Context, string, string, forge.Options) (*forge.PR, error) {
		return &forge.PR{URL: srv.URL + "/team/app/pulls/5", Forge: forge.Gitea, Title: "问候", Number: 5, Branch: "feature", Base: "main", Head: "abc", State: "open",
			Reviewers: []string{"kim"}, People: []forge.Person{{ID: "kim", Name: "kim"}}, Note: "仅显示前 1000 个讨论"}, nil
	}
	s, tt := newShell(t)
	tt.SetSize(1280, 860)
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
		until(t, tt, s, func() bool { return tk.pr.desk == nil || !tk.pr.desk.busy && !tk.pr.busy && !tk.pr.at.IsZero() })
		tt.Frame()
	}
	click("显示任务概览")
	until(t, tt, s, func() bool { return !tk.overview.git.busy })
	click("PR 工作台")
	if !tt.HasText("仅显示前 1000 个讨论") {
		t.Fatal(tt.Texts())
	}
	click("审阅人")
	s.mu.Lock()
	tk.pr.desk.seek = "小李"
	s.mu.Unlock()
	click("查找")
	click("选择 lee")
	if mu.Lock(); len(wrote) != 0 {
		t.Fatal("asked before it was confirmed", wrote)
	}
	mu.Unlock()
	click("确认邀请审阅")
	click("移除 kim")
	click("确认移除审阅人")
	click("对话")
	click("批准")
	click("确认批准")
	mu.Lock()
	defer mu.Unlock()
	all := strings.Join(wrote, "\n")
	for _, want := range []string{`POST /pulls/5/requested_reviewers {"reviewers":["lee"]}`, `DELETE /pulls/5/requested_reviewers {"reviewers":["kim"]}`, `"event":"APPROVED"`} {
		if !strings.Contains(all, want) {
			t.Errorf("no %s in\n%s\n%s", want, all, tk.pr.desk.err)
		}
	}
}
