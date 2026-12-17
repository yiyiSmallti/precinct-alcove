//go:build e2e && !windows

package shell

// The terminal session's side panel 拉取请求 against a stand-in Gitea.
// Failure modes, written before the e2e:
//   - the branch's pull request is not found (wrong owner/repo from the
//     origin URL, a sub-path Gitea, the head branch not matched);
//   - the member's git credential is not sent, or a prompt hangs;
//   - commit statuses, comments, review verdicts or a review's line
//     comments are dropped, or the summary says 可以合并 over a failing
//     check or a 要求修改;
//   - the session is not linked to the pull request, so once the branch is
//     merged and the folder back on main the panel loses it;
//   - the link is not saved, so a restart loses it;
//   - a branch without a pull request shows an empty or failing card;
//   - the card is drawn nowhere a terminal session's page leads to.
//
// Real git (origin, branch, credential helper), the panel's own refresh,
// lookup and drawing. Writes e2e/report/session-pr-panel.md and its
// screenshots (or under ALCOVE_PR_PANEL_REPORT).

import (
	"context"
	"encoding/json"
	"fmt"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/tasks"
	"github.com/yiyiSmallti/precinct-alcove/internal/termsess"
)

// fakeGitea is the part of Gitea's API the panel reads, for acme/app
// under the sub-path /git.
type fakeGitea struct {
	mu       sync.Mutex
	listed   bool   // the branch has its pull request
	check    string // the CI status of the head
	reviewed bool   // a reviewer asked for changes on a line
	merged   bool
	calls    []string
	badAuth  int
}

func (f *fakeGitea) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, r.URL.Path)
	if u, p, ok := r.BasicAuth(); !ok || u != "member" || p != "tok-e2e" {
		if r.URL.Path != "/git/api/v1/version" {
			f.badAuth++
			w.WriteHeader(401)
			fmt.Fprint(w, `{"message":"token is required"}`)
			return
		}
	}
	pull := map[string]any{"number": 7, "title": "给问候加上名字", "html_url": "BASE/acme/app/pulls/7", "state": "open", "draft": false,
		"merged": f.merged, "mergeable": true, "merged_at": nil, "closed_at": nil,
		"head": map[string]any{"ref": "feature/greet", "sha": "abc123", "repo": map[string]any{"full_name": "acme/app"}},
		"base": map[string]any{"ref": "main"}}
	if f.merged {
		pull["state"], pull["merged_at"], pull["closed_at"] = "closed", "2026-12-09T08:30:00Z", "2026-12-09T08:30:00Z"
	}
	other := map[string]any{"number": 3, "title": "别的分支", "html_url": "BASE/acme/app/pulls/3", "state": "open",
		"head": map[string]any{"ref": "feature/other", "sha": "def", "repo": map[string]any{"full_name": "acme/app"}}, "base": map[string]any{"ref": "main"}}
	var v any
	switch r.URL.Path {
	case "/git/api/v1/version":
		v = map[string]any{"version": "1.22.3"}
	case "/git/api/v1/repos/acme/app/pulls":
		// As Gitea pages: open #7 behind #3 on page 2, and once the
		// branch has it, an older closed #5 of the same branch.
		list := []any{}
		switch q := r.URL.Query(); q.Get("state") + "/" + q.Get("page") {
		case "open/1":
			list = append(list, other)
		case "open/2":
			if f.listed && !f.merged {
				list = append(list, pull)
			}
		case "closed/1":
			if f.listed {
				list = append(list, map[string]any{"number": 5, "title": "旧的尝试", "html_url": "BASE/acme/app/pulls/5", "state": "closed",
					"head": map[string]any{"ref": "feature/greet", "sha": "old", "repo": map[string]any{"full_name": "acme/app"}}, "base": map[string]any{"ref": "main"}})
			}
		}
		v = list
	case "/git/api/v1/repos/acme/app/pulls/7":
		v = pull
	case "/git/api/v1/repos/acme/app/commits/abc123/status":
		v = map[string]any{"state": f.check, "statuses": []any{map[string]any{"context": "ci / test", "status": f.check, "target_url": "BASE/acme/app/actions/runs/1"}}}
	case "/git/api/v1/repos/acme/app/issues/7/comments":
		v = []any{map[string]any{"id": 11, "body": "看起来不错，等 CI", "user": map[string]any{"login": "lead"}, "created_at": "2026-12-09T08:00:00Z"}}
	case "/git/api/v1/repos/acme/app/pulls/7/reviews":
		// Paged as Gitea pages: the first review on page 1, the
		// request for changes on page 2, nothing after.
		switch r.URL.Query().Get("page") {
		case "1":
			v = []any{map[string]any{"id": 2, "state": "APPROVED", "body": "", "user": map[string]any{"login": "reviewer"},
				"submitted_at": "2026-12-09T08:05:00Z", "comments_count": 0}}
		case "2":
			if f.reviewed {
				v = []any{map[string]any{"id": 3, "state": "REQUEST_CHANGES", "body": "名字要转义", "user": map[string]any{"login": "reviewer"},
					"submitted_at": "2026-12-09T08:10:00Z", "comments_count": 1}}
			} else {
				v = []any{}
			}
		default:
			v = []any{}
		}
	case "/git/api/v1/repos/acme/app/pulls/7/reviews/3/comments":
		v = []any{map[string]any{"id": 21, "body": "这里拼接了用户输入", "user": map[string]any{"login": "reviewer"}, "path": "greet.go", "position": 3,
			"created_at": "2026-12-09T08:11:00Z"}}
	default:
		w.WriteHeader(404)
		fmt.Fprint(w, `{"message":"not found"}`)
		return
	}
	b, _ := json.Marshal(v)
	w.Header().Set("Content-Type", "application/json")
	w.Write([]byte(strings.ReplaceAll(string(b), "BASE", "http://"+r.Host+"/git")))
}

// openChangesTab opens the right column's 改动, where a terminal session's
// pull request stands, the way a person does: the title bar's switch, then
// the column's 打开 menu.
func openChangesTab(tt *ui.Tester) error {
	tt.Frame()
	for _, l := range []string{"显示右栏", "打开", "改动"} {
		if err := tt.Click(l); err != nil {
			return fmt.Errorf("%w; on screen: %v", err, tt.Texts())
		}
		tt.Frame()
	}
	return nil
}

func TestSessionPRPanelGiteaEndToEnd(t *testing.T) {
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	work := t.TempDir()
	report := os.Getenv("ALCOVE_PR_PANEL_REPORT")
	if report == "" {
		report = filepath.Join("..", "..", "e2e", "report")
	}
	shots := filepath.Join(report, "session-pr-panel")
	must(os.RemoveAll(shots))
	must(os.MkdirAll(shots, 0o755))
	var lines []string
	step := func(name string, err error, shot string) {
		t.Helper()
		res, detail := "PASS", ""
		if err != nil {
			res, detail = "FAIL", err.Error()
			t.Errorf("%s: %v", name, err)
		}
		if shot != "" {
			detail = strings.TrimSpace(detail + " ![](session-pr-panel/" + shot + ")")
		}
		lines = append(lines, fmt.Sprintf("| %s | %s | %s |", name, res, strings.ReplaceAll(detail, "|", "/")))
	}
	fg := &fakeGitea{check: "pending"}
	srv := httptest.NewServer(fg)
	defer srv.Close()
	defer func() {
		fg.mu.Lock()
		calls := strings.Join(fg.calls, "\n")
		fg.mu.Unlock()
		body := fmt.Sprintf("# 终端会话侧栏「拉取请求」：Gitea\n\n%s/%s · %s\n\n复现：`go test -p 2 -tags e2e ./internal/shell -run '^TestSessionPRPanelGiteaEndToEnd$' -count=1 -v`。临时仓库的 origin 是替身 Gitea（子路径 /git，仓库 acme/app），origin 带账号 member，仓库里配了 useHttpPath、只对完整路径 git/acme/app.git 和账号 member 答 tok-e2e 的 git 凭据助手；替身 Gitea 没带这份凭据的请求一律 401。走侧栏自己的 refreshPR、forge.Lookup 和绘制。\n\n| 步骤 | 结果 | 说明 |\n| --- | --- | --- |\n%s\n\n替身 Gitea 收到的请求：\n\n```\n%s\n```\n",
			runtime.GOOS, runtime.GOARCH, time.Now().UTC().Format(time.RFC3339), strings.Join(lines, "\n"), calls)
		os.WriteFile(filepath.Join(report, "session-pr-panel.md"), []byte(body), 0o644)
	}()

	// No global or system git config: only the repository's own helper
	// answers for the stand-in's host.
	gitconfig := filepath.Join(work, "gitconfig")
	must(os.WriteFile(gitconfig, nil, 0o644))
	t.Setenv("GIT_CONFIG_GLOBAL", gitconfig)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	repo := filepath.Join(work, "app")
	must(os.MkdirAll(repo, 0o755))
	git := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", repo, "-c", "user.name=t", "-c", "user.email=t@example.invalid"}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	git("init", "-q", "-b", "main")
	must(os.WriteFile(filepath.Join(repo, "greet.go"), []byte("package app\n"), 0o644))
	git("add", ".")
	git("commit", "-qm", "init")
	// The account in the URL, as a member's clone of a Gitea may have it.
	git("remote", "add", "origin", strings.Replace(srv.URL, "http://", "http://member@", 1)+"/git/acme/app.git")
	// Scoped to the remote's whole path, sub-path included, as a push with
	// useHttpPath stores it: any other path gets nothing.
	git("config", "credential.useHttpPath", "true")
	git("config", "credential.helper", "!f() { test \"$1\" = get || return; in=$(cat); echo \"$in\" | grep -qx path=git/acme/app.git && echo \"$in\" | grep -qx username=member && echo username=member && echo password=tok-e2e; }; f")
	git("checkout", "-q", "-b", "feature/greet")

	data := filepath.Join(work, "data")
	index := filepath.Join(work, "index.js")
	must(os.WriteFile(index, nil, 0o600))
	secrets := &memSecrets{m: map[string][]byte{}}
	open := func() (*app.App, *Shell, *ui.Tester) {
		a, err := app.New(app.Config{DataDir: data, AlcoveVersion: "0.1.0", IndexBin: index, Secrets: secrets})
		must(err)
		s := New(a)
		s.Load()
		t.Cleanup(s.saves.pending.Wait)
		// Wide enough for the title bar's PR tag.
		return a, s, ui.NewTester(s.View, 1440, 860)
	}
	a, s, tt := open()
	ws, err := a.Workspaces.Create("app", repo)
	must(err)
	const id = "term-pr"
	now := time.Now().UTC()
	must(a.Tasks.Put(ws.ID, tasks.Task{ID: id, Title: "改问候", Runtime: tasks.RuntimeTerminal, CreatedAt: now, UpdatedAt: now,
		Terminal: &tasks.Terminal{Program: termsess.Shell, RepoSession: "r-pr", Exited: true}}))
	var v *wsView
	show := func() {
		s.reload()
		s.mu.Lock()
		v = s.view(ws.ID)
		s.focus(ws.ID)
		s.openTask(v, id)
		s.mu.Unlock()
		must(openChangesTab(tt))
	}
	show()
	shot := func(name string) string {
		t.Helper()
		tt.Frame()
		tt.Advance(600 * time.Millisecond)
		tt.Frame()
		f, err := os.Create(filepath.Join(shots, name+".png"))
		must(err)
		must(png.Encode(f, tt.Image()))
		must(f.Close())
		return name + ".png"
	}
	tk := func() *taskView { return v.tasks[id] }
	// refresh asks the panel to read again now and waits for the answer.
	refresh := func() error {
		s.mu.Lock()
		tk().pr.at = time.Time{}
		s.mu.Unlock()
		for deadline := time.Now().Add(time.Minute); ; {
			tt.Frame()
			s.mu.Lock()
			p := &tk().pr
			done := !p.busy && !p.at.IsZero()
			s.mu.Unlock()
			if done {
				tt.Frame()
				return nil
			}
			if time.Now().After(deadline) {
				return fmt.Errorf("the panel never read the pull request")
			}
			time.Sleep(20 * time.Millisecond)
		}
	}
	screen := func() string { return strings.Join(tt.Texts(), "\n") }
	want := func(texts ...string) error {
		got := screen()
		for _, w := range texts {
			if !strings.Contains(got, w) {
				return fmt.Errorf("%q is not on screen; panel error %q", w, tk().pr.err)
			}
		}
		return nil
	}

	// 1. The branch has no pull request yet: no card, no link.
	err = refresh()
	if u, _ := a.SessionPRLink(ws.ID, id); err == nil && (strings.Contains(screen(), "拉取请求") || u != "") {
		err = fmt.Errorf("a card or a link without a pull request (err %q)", tk().pr.err)
	}
	step("分支还没有 PR：侧栏没有「拉取请求」卡片，会话没有关联", err, shot("01-no-pr"))

	// 2. The agent opened it; CI runs.
	fg.mu.Lock()
	fg.listed = true
	fg.mu.Unlock()
	err = refresh()
	if err == nil {
		err = want("拉取请求 #7", "给问候加上名字", "检查中", "feature/greet → main", "检查 0/1 通过", "ci / test", "评论（2）", "看起来不错，等 CI", "批准", "PR #7")
	}
	if err == nil {
		if u, n := a.SessionPRLink(ws.ID, id); n != 7 || !strings.HasSuffix(u, "/git/acme/app/pulls/7") {
			err = fmt.Errorf("session link %q #%d", u, n)
		}
	}
	step("PR 开出后：按分支找到第 2 页上打开的 #7（跳过别的分支的 #3，也不取同分支已关闭的旧 #5），显示标题、分支、「检查中」、检查和评论，标题栏出现「PR #7」，会话关联到它", err, shot("02-open-ci-running"))

	// 3. CI passed, a reviewer asked for changes on a line.
	fg.mu.Lock()
	fg.check, fg.reviewed = "success", true
	fg.mu.Unlock()
	err = refresh()
	if err == nil {
		err = want("要求修改", "检查 1/1 通过", "评论（4）", "名字要转义", "greet.go:3", "这里拼接了用户输入")
	}
	if err == nil && strings.Contains(screen(), "可以合并") {
		err = fmt.Errorf("可以合并 shows over a 要求修改")
	}
	step("CI 通过、评审第 2 页要求修改（第 1 页是同一人先前的批准）：读完所有页，状态是「要求修改」不是「可以合并」，评审意见和行内评论（greet.go:3）都在", err, shot("03-changes-requested"))

	// 4. Merged; the branch is deleted and the folder is back on main.
	fg.mu.Lock()
	fg.merged = true
	fg.mu.Unlock()
	git("checkout", "-q", "main")
	git("branch", "-q", "-D", "feature/greet")
	err = refresh()
	if err == nil {
		err = want("已合并", "合并于", "拉取请求 #7")
	}
	step("合并后分支删掉、文件夹回到 main：会话仍显示关联的 #7「已合并」", err, shot("04-merged"))

	// 5. The link outlives a restart.
	s.saves.pending.Wait()
	a, s, tt = open()
	show()
	err = refresh()
	if err == nil {
		err = want("已合并", "PR #7")
	}
	if u, n := a.SessionPRLink(ws.ID, id); err == nil && n != 7 {
		err = fmt.Errorf("saved link %q #%d", u, n)
	}
	step("重启 Alcove 后：session-prs.json 里存着会话和 PR 的关联，侧栏照样显示 #7「已合并」", err, shot("05-after-restart"))

	fg.mu.Lock()
	bad := fg.badAuth
	fg.mu.Unlock()
	var authErr error
	if bad != 0 {
		authErr = fmt.Errorf("%d request(s) without the member's credential", bad)
	}
	step("每个 API 请求都带着成员自己的 git 凭据（Basic member/tok-e2e），没有弹提示", authErr, "")
}

// A window attached to a resident host on this computer (ADR 0017 第 2
// 期): the host runs the terminal session, the window looks its pull
// request up in the session's folder, shows it beside the host's screen and
// keeps the link in its own data, not the host's task list. Failure modes:
// the host session never looks its pull request up (no panel there); the
// link is written to the host's tasks; another device's session is looked
// up on this computer. Writes e2e/report/session-pr-panel-host.md.
func TestSessionPRPanelResidentHostEndToEnd(t *testing.T) {
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	report := os.Getenv("ALCOVE_PR_PANEL_REPORT")
	if report == "" {
		report = filepath.Join("..", "..", "e2e", "report")
	}
	must(os.MkdirAll(filepath.Join(report, "session-pr-panel"), 0o755))
	var lines []string
	step := func(name string, err error, shot string) {
		t.Helper()
		res, detail := "PASS", ""
		if err != nil {
			res, detail = "FAIL", err.Error()
			t.Errorf("%s: %v", name, err)
		}
		if shot != "" {
			detail = strings.TrimSpace(detail + " ![](session-pr-panel/" + shot + ")")
		}
		lines = append(lines, fmt.Sprintf("| %s | %s | %s |", name, res, strings.ReplaceAll(detail, "|", "/")))
	}
	defer func() {
		body := fmt.Sprintf("# 常驻宿主上的终端会话：侧栏「拉取请求」\n\n%s/%s · %s\n\n复现：`go test -p 2 -tags e2e ./internal/shell -run '^TestSessionPRPanelResidentHostEndToEnd$' -count=1 -v`。真实常驻宿主（ServeWindows）和挂上去的窗口（UseHost），宿主里开 shell 会话；会话文件夹的 origin 是替身 Gitea，凭据同本地那条用例。\n\n| 步骤 | 结果 | 说明 |\n| --- | --- | --- |\n%s\n",
			runtime.GOOS, runtime.GOARCH, time.Now().UTC().Format(time.RFC3339), strings.Join(lines, "\n"))
		os.WriteFile(filepath.Join(report, "session-pr-panel-host.md"), []byte(body), 0o644)
	}()

	fg := &fakeGitea{check: "success", listed: true}
	srv := httptest.NewServer(fg)
	defer srv.Close()
	work := t.TempDir()
	gitconfig := filepath.Join(work, "gitconfig")
	must(os.WriteFile(gitconfig, nil, 0o644))
	t.Setenv("GIT_CONFIG_GLOBAL", gitconfig)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("SHELL", "/bin/sh")
	dir := filepath.Join(work, "宿主项目")
	must(os.MkdirAll(dir, 0o755))
	git := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=t", "-c", "user.email=t@example.invalid"}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	git("init", "-q", "-b", "main")
	must(os.WriteFile(filepath.Join(dir, "greet.go"), []byte("package app\n"), 0o644))
	git("add", ".")
	git("commit", "-qm", "init")
	git("remote", "add", "origin", strings.Replace(srv.URL, "http://", "http://member@", 1)+"/git/acme/app.git")
	git("config", "credential.useHttpPath", "true")
	git("config", "credential.helper", "!f() { test \"$1\" = get || return; in=$(cat); echo \"$in\" | grep -qx path=git/acme/app.git && echo \"$in\" | grep -qx username=member && echo username=member && echo password=tok-e2e; }; f")
	git("checkout", "-q", "-b", "feature/greet")

	data := filepath.Join(work, "data")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	relay := app.NewUIRelay()
	host, err := app.New(app.Config{DataDir: data, Secrets: &memSecrets{m: map[string][]byte{}}, SidecarUI: relay})
	must(err)
	relay.App = host
	terms := app.NewHostTerminals(host)
	host.Terminals = terms
	defer terms.HangUp()
	must(host.Start(ctx))
	defer host.Close()
	must(host.ServeWindows(ctx))
	ws, err := host.Workspaces.Create("宿主项目", dir)
	must(err)
	win, err := app.New(app.Config{DataDir: filepath.Join(data, "host", "window"), Secrets: &memSecrets{m: map[string][]byte{}}})
	must(err)
	must(win.Start(ctx))
	defer win.Close()
	s := New(win)
	s.Load()
	t.Cleanup(s.inboxSaves.Wait)
	t.Cleanup(s.saves.pending.Wait)
	must(s.UseHost(func(ctx context.Context) (string, error) { return win.AttachHost(ctx, data) }))
	tt := ui.NewTester(s.View, 1280, 860)
	wait := func(what string, cond func() bool) error {
		for deadline := time.Now().Add(30 * time.Second); ; time.Sleep(30 * time.Millisecond) {
			tt.Frame()
			s.mu.Lock()
			ok := cond()
			s.mu.Unlock()
			if ok {
				tt.Frame()
				return nil
			}
			if time.Now().After(deadline) {
				return fmt.Errorf("timed out waiting for %s", what)
			}
		}
	}
	must(wait("the host's workspace", func() bool { return s.showsHost() && s.views[ws.ID] != nil }))
	s.mu.Lock()
	s.newTerminal(s.views[ws.ID], "shell", false, "")
	s.mu.Unlock()
	id := ""
	must(wait("the host session in the window", func() bool {
		if infos := terms.RemoteTerminalInfos(); len(infos) == 1 {
			id = infos[0].SessionID
		}
		return id != "" && s.views[ws.ID].current == id && s.views[ws.ID].tasks[id] != nil
	}))
	must(openChangesTab(tt))
	err = wait("the pull request", func() bool {
		tk := s.views[ws.ID].tasks[id]
		return tk.pr.pr != nil || tk.pr.err != ""
	})
	if err == nil {
		for _, w := range []string{"拉取请求 #7", "给问候加上名字", "已批准，可合并", "检查 1/1 通过", "宿主项目 · " + s.remote.activeName, "PR #7"} {
			if !tt.HasText(w) {
				err = fmt.Errorf("%q is not on screen; panel error %q", w, s.views[ws.ID].tasks[id].pr.err)
				break
			}
		}
	}
	tt.Advance(600 * time.Millisecond)
	tt.Frame()
	f, ferr := os.Create(filepath.Join(report, "session-pr-panel", "06-resident-host.png"))
	must(ferr)
	must(png.Encode(f, tt.Image()))
	must(f.Close())
	step("宿主上的 shell 会话：窗口在会话文件夹里查到 #7，宿主终端画面旁边显示「拉取请求」，标题栏有「PR #7」", err, "06-resident-host.png")

	u, n := win.SessionPRLink(ws.ID, id)
	hu, _ := host.SessionPRLink(ws.ID, id)
	var linkErr error
	if n != 7 || hu != "" {
		linkErr = fmt.Errorf("window link %q #%d, host link %q", u, n, hu)
	}
	if b, rerr := os.ReadFile(host.Tasks.Path); rerr == nil && strings.Contains(string(b), "pulls/7") {
		linkErr = fmt.Errorf("the host's task list got the link")
	}
	step("关联存在窗口自己的数据里（host/window/session-prs.json），没写进宿主的任务列表", linkErr, "")
}
