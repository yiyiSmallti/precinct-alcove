package shell

import (
	"context"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/forge"
)

func TestPRWorkbenchPage(t *testing.T) {
	dir := t.TempDir()
	for _, args := range [][]string{{"init", "-b", "feature"}, {"remote", "add", "origin", "https://github.com/team/project.git"}} {
		if e := exec.Command("git", append([]string{"-C", dir}, args...)...).Run(); e != nil {
			t.Fatal(e)
		}
	}
	old := app.LookupPR
	t.Cleanup(func() { app.LookupPR = old })
	app.LookupPR = func(context.Context, string, string, forge.Options) (*forge.PR, error) {
		return &forge.PR{URL: "https://github.com/team/project/pull/5", Forge: "github", Title: "校验分支", Number: 5, Branch: "feature", Base: "main", Head: "abc", State: "open", Checks: []forge.Check{{Name: "unit", State: "failure", Job: "33"}}, Comments: []forge.Comment{{ID: "2", Body: "请修正空指针", Author: "lee", Thread: "t1", Resolvable: true}}}, nil
	}
	standInTargets(t, forge.Result{Targets: []forge.Target{{Web: "https://github.com/team/project", Name: "team/project", Base: "main"}}})
	s, tt := newShell(t)
	tt.SetSize(1280, 860)
	v := taskPage(t, s, dir)
	r := &ev{sid: "test-pr"}
	r.status(s, "running")
	r.user(s, "看看这个分支")
	openPage(s, v, "test-pr")
	tk := v.tasks["test-pr"]
	tk.meta.Runtime = "index"
	click := func(label string) {
		t.Helper()
		tt.Frame()
		if err := tt.Click(label); err != nil {
			t.Fatalf("%q: %v %v", label, err, tt.Texts())
		}
		tt.Frame()
	}
	click("显示任务概览")
	until(t, tt, s, func() bool { return !tk.overview.git.busy })
	click("PR 工作台")
	if tk.pr.desk == nil {
		t.Fatalf("did not open %v", tt.Texts())
	}
	until(t, tt, s, func() bool { return !tk.pr.busy && !tk.pr.desk.busy && !tk.pr.at.IsZero() })
	if !tt.HasText("请修正空指针") {
		t.Fatal(tt.Texts())
	}
	click("凭据")
	if !tt.HasText("保存令牌") {
		t.Fatal(tt.Texts())
	}
	click("新建")
	if !tt.HasText("创建请求") {
		t.Fatal(tt.Texts())
	}
	click("返回分支请求")
	click("合并与状态")
	click("压缩合并")
	click("关闭请求")
	if !tt.HasText("确认关闭请求") || tk.pr.desk.pending == nil || tk.pr.desk.busy {
		t.Fatal(tt.Texts())
	}
	click("取消")
	click("检查")
	if !tt.HasText("失败日志") || !tt.HasText("重跑检查") {
		t.Fatal(tt.Texts())
	}
	click("对话")
	click("交给代理修复")
	if tk.input != "" {
		t.Fatal("unconfirmed draft")
	}
	click("确认填入当前对话")
	if !strings.Contains(tk.input, "请修正空指针") || tk.pr.desk.open {
		t.Fatal(tk.input)
	}
}

// What became of the watched request stands in the conversation after the
// turn it was seen at, one seen later than any turn at the end, each once.
func TestPRNoticesInConversation(t *testing.T) {
	s, tt := newShell(t)
	tt.SetSize(1280, 860)
	v := taskPage(t, s, t.TempDir())
	openPage(s, v, "test-notices")
	r := &ev{sid: "test-notices"}
	r.status(s, "running")
	r.user(s, "第一句")
	r.user(s, "第二句")
	tk := v.tasks["test-notices"]
	s.mu.Lock()
	at := time.Now()
	tk.pr.watch.Notices = []app.PRNotice{{Turn: 1, At: at, Text: "PR #5 · 检查失败"}, {Turn: 1, At: at, Text: "PR #5 · 已批准"}, {Turn: 9, At: at, Text: "PR #5 · 已合并"}}
	s.mu.Unlock()
	tt.Frame()
	tt.Frame()
	var got []string
	for _, text := range tt.Texts() {
		if text == "第一句" || text == "第二句" || strings.HasPrefix(text, "PR #5 · ") {
			got = append(got, text)
		}
	}
	if all := strings.Join(got, "|"); !strings.HasSuffix(all, "第一句|PR #5 · 检查失败|PR #5 · 已批准|第二句|PR #5 · 已合并") || strings.Count(all, "PR #5") != 3 {
		t.Fatal(all, tt.Texts())
	}
}
