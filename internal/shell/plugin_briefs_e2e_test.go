//go:build e2e && !windows

package shell

// A bot's briefs to the executor of its card are not the user's words
// (2026-12-19：「任务交办过程中的系统提示词能不能不要显示在对话界面中」).
// End to end with a real Index and a scripted model: the bot 阿桂 takes a
// card bound to a workspace and starts its executor here as its engine
// does (App.CardTaskStart, the call task.launch with a cardId makes), with
// the daily plugin's plan brief; then hands over the next stage through
// the plugin service's session.prompt (Services.PromptSession, the hand's
// own plugin as hostTaskInput prompts it); then the user types a follow-up
// in the task's composer. The conversation shows each brief as one line
// 「阿桂 交办 · <阶段>」 with 查看原文, the words the bot passes on from the
// user under it, and the user's own message as their bubble; after a
// restart of Alcove the same.
//
// Ways this could pass while the window is wrong, each checked:
//  1. The brief is gone from the screen because it never reached the
//     executor (what the model received is read: both briefs verbatim).
//  2. The user's own follow-up is folded too (its bubble text is read).
//  3. The line names the plugin or the executor, not the bot (the exact
//     line is read).
//  4. The marks live only in the window's memory (the saved transcript is
//     read; Alcove is closed and opened again on the same data and the
//     screen read again).
//  5. 查看原文 shows nothing, or the text stays after 收起原文.
//
// Needs ALCOVE_E2E_NODE, ALCOVE_E2E_INDEX_BIN and ALCOVE_RUNTIME_MODULES
// (absolute paths). Writes e2e/report/plugin-briefs.md; with
// ALCOVE_SCREENS set, screenshots there too.

import (
	"context"
	"fmt"
	"image/png"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/e2e/fakemodel"
	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/board"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/bots"
	"github.com/yiyiSmallti/precinct-alcove/internal/runtime/events"
)

// The daily plugin's briefs (precinct-dovetail bundles/daily-tools
// src/app/code-tasks.ts, brief()), as it sends them.
var (
	briefPlan = strings.Join([]string{
		"/poteto-mode 门户首页嵌入辅导员工作台入口",
		"完成条件：首页出现「辅导员工作台」入口，点开进入工作台",
		"工作区：当前目录（Alcove 建的 worktree）",
		"约束：\n- 不推送、不开 PR、不合并，交付由 Alcove 做；可以在本分支上提交\n- 本地分支固定是 Alcove 建的任务分支（worktree 现在检出的那条）：只在它上面改和提交，不新建、不切换、不删除分支，不分离 HEAD",
		"阶段：计划",
		"只出计划、不改文件。输出：复述目标、选用的 playbook、test-strategy 选出的检查组合、吞吐检查点、完成条件；单独一行写远端分支名，格式「分支：feat/<名字>」或「分支：fix/<名字>」。",
	}, "\n")
	briefImplement = strings.Join([]string{
		"阶段：实现与自检",
		"约束：本地分支固定是 alcove/portal-entry：只在它上面改和提交，不新建、不切换、不删除分支，不分离 HEAD。",
		"计划已确认，开工：按 playbook 实现，用你自己的子代理，跑 test-strategy 选出的检查，产出验证报告。\n主人说：\n> 入口放在右上角，别挡住搜索框",
		"最后一段按这个格式：\n阶段：<阶段> · 结论：PASS | ISSUES | BLOCKED\n改了什么：3–5 行\n证据：跑了哪些检查、结果\n要人定的事：（没有就省略）",
	}, "\n")
)

const briefFollowUp = "顺便把入口按钮改成蓝色"

type briefReport struct {
	t     *testing.T
	lines []string
}

func (r *briefReport) step(name string, err error, detail string) {
	r.t.Helper()
	status := "PASS"
	if err != nil {
		status = "FAIL"
		detail = strings.TrimSpace(detail + " " + err.Error())
		r.t.Errorf("%s: %v", name, err)
	}
	r.lines = append(r.lines, fmt.Sprintf("| %s | %s | %s |", name, status, strings.ReplaceAll(strings.ReplaceAll(detail, "|", "/"), "\n", " ")))
}

func (r *briefReport) write() {
	dir := os.Getenv("ALCOVE_E2E_REPORT_DIR")
	if dir == "" {
		dir = filepath.Join("..", "..", "e2e", "report")
	}
	env := fmt.Sprintf("%s/%s · %s\n\n复现：`ALCOVE_E2E_NODE=… ALCOVE_E2E_INDEX_BIN=… ALCOVE_RUNTIME_MODULES=… go test -tags e2e ./internal/shell -run '^TestPluginBriefsEndToEnd$' -count=1 -v`（三个路径写绝对路径）。真实 Index 运行时；模型是按步骤作答的假模型；执行者由 App.CardTaskStart 起（bot 引擎 task.launch 带 cardId 走的入口），下一阶段走插件服务的 session.prompt；用户的追问在窗口的输入框里打。", runtime.GOOS, runtime.GOARCH, time.Now().UTC().Format(time.RFC3339))
	body := "# Bot 交办给执行者的说明不当作用户消息\n\n" + env + "\n\n| 步骤 | 结果 | 说明 |\n| --- | --- | --- |\n" + strings.Join(r.lines, "\n") + "\n"
	if err := os.WriteFile(filepath.Join(dir, "plugin-briefs.md"), []byte(body), 0o644); err != nil {
		r.t.Log(err)
	}
}

func TestPluginBriefsEndToEnd(t *testing.T) {
	cfg := app.Config{AlcoveVersion: "0.1.0", MeshListenAddr: "-", Secrets: &memSecrets{m: map[string][]byte{}}}
	for _, setting := range []struct {
		env  string
		path *string
	}{{"ALCOVE_E2E_NODE", &cfg.Node}, {"ALCOVE_E2E_INDEX_BIN", &cfg.IndexBin}, {"ALCOVE_RUNTIME_MODULES", &cfg.RuntimeModules}} {
		*setting.path = os.Getenv(setting.env)
		if *setting.path == "" {
			t.Skipf("set %s to run Index e2e", setting.env)
		}
		if !filepath.IsAbs(*setting.path) {
			t.Fatalf("%s must be an absolute path", setting.env)
		}
	}
	work := t.TempDir()
	cfg.DataDir = filepath.Join(work, "data")
	cfg.ScratchDir = filepath.Join(work, "scratch")
	rep := &briefReport{t: t}
	defer rep.write()

	model, err := fakemodel.Start(0)
	if err != nil {
		t.Fatal(err)
	}
	defer model.Close()
	// Each turn answers the latest message: the one of the three that
	// comes last in what Index sent. What the model received is kept.
	var bodiesMu sync.Mutex
	var bodies []string
	model.Respond = func(body []byte) (*fakemodel.ToolCall, string) {
		text, at := string(body), -1
		bodiesMu.Lock()
		bodies = append(bodies, text)
		bodiesMu.Unlock()
		reply := "好"
		for _, m := range []struct{ key, reply string }{
			{"只出计划、不改文件", "计划：在首页右上角加「辅导员工作台」入口。\n分支：feat/portal-entry"},
			{"计划已确认，开工", "入口加好了。\n阶段：实现与自检 · 结论：PASS"},
			{briefFollowUp, "按钮改成蓝色了。"},
		} {
			if i := strings.LastIndex(text, m.key); i > at {
				at, reply = i, m.reply
			}
		}
		return nil, reply
	}

	// open builds the window on the app: once at the start, again after
	// Alcove restarts.
	open := func() (*Shell, *app.App, *ui.Tester) {
		s := New(nil)
		s.Post = func(fn func()) { go fn() }
		cfg.Answerer = s
		cfg.TaskChanged = s.TaskChanged
		a, err := app.New(cfg)
		if err != nil {
			t.Fatal(err)
		}
		s.App = a
		a.OnEvent, a.OnRuntimeExit = s.OnEvent, s.OnExit
		if err := a.Start(context.Background()); err != nil {
			t.Fatal(err)
		}
		return s, a, ui.NewTester(s.View, 1280, 900)
	}
	s, a, tt := open()
	closed := false
	t.Cleanup(func() {
		if !closed {
			s.inboxSaves.Wait()
			s.saves.pending.Wait()
			a.Close()
		}
	})
	cred, err := a.Creds.Add("假模型", "deepseek-official", model.URL, "sk-e2e", "deepseek-v4-flash")
	if err != nil {
		t.Fatal(err)
	}
	st, _ := a.Settings()
	st.DefaultCredential = cred.ID
	if err := a.SaveSettings(st); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(work, "portal")
	os.MkdirAll(dir, 0o755)
	ws, err := a.Workspaces.Create("门户", dir)
	if err != nil {
		t.Fatal(err)
	}
	home := a.Identity.ID
	if _, err := a.PutBot(bots.Def{ID: "agui", Name: "阿桂", Signature: "写 gxqt 的应用", Source: bots.SourceSelf, Home: home,
		Triggers: []bots.Trigger{{Kind: "chat"}}}, "# 阿桂\n\n写 gxqt 的应用。\n"); err != nil {
		t.Fatal(err)
	}
	if _, err := a.SetBotExecutors("agui", []string{"index"}); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	card := board.Card{ID: "card-portal-entry", Title: "门户首页嵌入辅导员工作台入口", Assignee: "agui", Home: home, Origin: "index", WorkspaceID: ws.ID,
		State: board.Running, Delivered: true, CreatedAt: now, UpdatedAt: now}
	if _, err := a.Board.Put(card); err != nil {
		t.Fatal(err)
	}
	s.Load()

	shot := func(tt *ui.Tester, name string) string {
		tt.Advance(time.Second)
		tt.Frame()
		d := os.Getenv("ALCOVE_SCREENS")
		if d == "" {
			return ""
		}
		os.MkdirAll(d, 0o755)
		path := filepath.Join(d, name+".png")
		if f, err := os.Create(path); err == nil {
			png.Encode(f, tt.Image())
			f.Close()
		}
		return path
	}
	wait := func(s *Shell, tt *ui.Tester, what string, cond func() bool) error {
		deadline := time.Now().Add(90 * time.Second)
		for {
			s.mu.Lock()
			ok := cond()
			s.mu.Unlock()
			tt.Advance(50 * time.Millisecond)
			tt.Frame()
			if ok {
				return nil
			}
			if time.Now().After(deadline) {
				return fmt.Errorf("等「%s」超时；界面：%v", what, tt.Texts())
			}
			time.Sleep(20 * time.Millisecond)
		}
	}
	fatal := func(name string, err error, detail string) {
		t.Helper()
		rep.step(name, err, detail)
		if err != nil {
			t.FailNow()
		}
	}
	// replied reports whether the task's turn is over with reply as its
	// last words.
	replied := func(s *Shell, sid, reply string) func() bool {
		return func() bool {
			v := s.views[ws.ID]
			if v == nil || v.tasks[sid] == nil {
				return false
			}
			ses := v.tasks[sid].session
			es := ses.Entries
			return !ses.Running() && len(es) > 0 && es[len(es)-1].Kind == events.Assistant && strings.Contains(es[len(es)-1].Text, reply)
		}
	}
	onScreen := func(tt *ui.Tester, part string) bool {
		for _, x := range tt.Texts() {
			if strings.Contains(x, part) {
				return true
			}
		}
		return false
	}

	// 1. 阿桂's engine starts the card's executor with the plan brief.
	ctx := context.Background()
	var sid string
	fatal("阿桂的卡片在本机开手，用计划说明起一个 Index 执行者", func() error {
		if _, err := a.SandboxOpen(ctx, "agui", card.ID, home, "本机有门户工作区", app.HandNeeds{Executors: []string{"index"}}); err != nil {
			return fmt.Errorf("SandboxOpen: %v", err)
		}
		res, err := a.CardTaskStart(ctx, "agui", card.ID, app.CardTaskRequest{Executor: "index", TaskID: "portal-entry-owner", Title: "编码：门户首页嵌入辅导员工作台入口", Brief: briefPlan})
		if err != nil {
			return fmt.Errorf("CardTaskStart: %v", err)
		}
		sid = res.SessionID
		return nil
	}(), "")
	s.mu.Lock()
	s.loadContacts()
	s.mu.Unlock()
	fatal("执行者答完计划", wait(s, tt, "计划的回复", func() bool {
		if v := s.views[ws.ID]; v != nil && v.tasks[sid] != nil && v.current != sid {
			s.openTask(v, sid)
		}
		return replied(s, sid, "分支：feat/portal-entry")()
	}), "会话 "+sid)

	// 2. The next stage, as the plugin hands it over (session.prompt).
	meta, _ := a.Tasks.Get(ws.ID, sid)
	plugin := meta.Source
	fatal("插件经 session.prompt 交下一阶段（实现与自检）", func() error {
		_, err := a.Sidecars.Services.PromptSession(ctx, plugin, ws.ID, sid, briefImplement)
		return err
	}(), "插件 "+plugin)
	fatal("执行者答完实现", wait(s, tt, "实现的回复", replied(s, sid, "入口加好了")), "")

	// 3. The user's own follow-up, typed in the task's composer.
	fatal("用户在任务输入框里追问", func() error {
		if err := tt.Click("消息"); err != nil {
			return fmt.Errorf("%v；界面：%v", err, tt.Texts())
		}
		tt.Type(briefFollowUp)
		tt.Frame()
		tt.Key(0, ui.KeyEnter)
		tt.Frame()
		return nil
	}(), "")
	fatal("执行者答完追问", wait(s, tt, "追问的回复", replied(s, sid, "按钮改成蓝色了")), "")

	conv := shot(tt, "01-conversation")
	rep.step("对话：两段说明各是一行「阿桂 交办 · 阶段」，原文不在屏幕上；转达的原话在下面", func() error {
		switch {
		case !tt.HasText("阿桂 交办 · 计划") || !tt.HasText("阿桂 交办 · 实现与自检"):
			return fmt.Errorf("没有交办的那两行：%v", tt.Texts())
		case !tt.HasText("转达：入口放在右上角，别挡住搜索框"):
			return fmt.Errorf("转达的原话不在：%v", tt.Texts())
		case onScreen(tt, "/poteto-mode") || onScreen(tt, "只出计划、不改文件") || onScreen(tt, "计划已确认，开工") || onScreen(tt, "最后一段按这个格式"):
			return fmt.Errorf("说明的原文还画在对话里：%v", tt.Texts())
		}
		return nil
	}(), "截图 "+conv)
	rep.step("对话：用户自己打的追问照旧是气泡", func() error {
		if !tt.HasText(briefFollowUp) {
			return fmt.Errorf("追问不在屏幕上：%v", tt.Texts())
		}
		return nil
	}(), "")
	rep.step("执行者收到的是完整的说明（模型收到的请求里有两段原文）", func() error {
		bodiesMu.Lock()
		defer bodiesMu.Unlock()
		var plan, impl bool
		for _, b := range bodies {
			plan = plan || strings.Contains(b, "只出计划、不改文件") && strings.Contains(b, "/poteto-mode 门户首页嵌入辅导员工作台入口")
			impl = impl || strings.Contains(b, "计划已确认，开工") && strings.Contains(b, "入口放在右上角，别挡住搜索框")
		}
		if !plan || !impl {
			return fmt.Errorf("计划说明 %v，实现说明 %v（共 %d 次请求）", plan, impl, len(bodies))
		}
		return nil
	}(), "")

	// 4. 查看原文 shows the brief, 收起原文 folds it again.
	fatal("点第一条的「查看原文」", tt.Click("查看原文"), "")
	tt.Frame()
	raw := shot(tt, "02-raw-brief")
	rep.step("查看原文：计划说明的全文出现，按钮变「收起原文」", func() error {
		if !onScreen(tt, "/poteto-mode 门户首页嵌入辅导员工作台入口") || !tt.HasText("收起原文") {
			return fmt.Errorf("原文没有出现：%v", tt.Texts())
		}
		return nil
	}(), "截图 "+raw)
	fatal("点「收起原文」", tt.Click("收起原文"), "")
	tt.Frame()
	rep.step("收起原文：全文又收起", func() error {
		if onScreen(tt, "/poteto-mode") {
			return fmt.Errorf("原文还在：%v", tt.Texts())
		}
		return nil
	}(), "")

	// 5. The saved transcript carries who sent what.
	var saved struct {
		Entries []struct {
			Kind, Text, From string
		}
	}
	rep.step("保存的对话记录：两段说明记着插件，追问没有", wait(s, tt, "对话记录写好", func() bool {
		saved.Entries = nil
		if a.Tasks.LoadTranscript(ws.ID, sid, &saved) != nil {
			return false
		}
		var from []string
		for _, e := range saved.Entries {
			if e.Kind == "user" {
				from = append(from, e.From)
			}
		}
		return len(from) == 3 && from[0] == plugin && from[1] == plugin && from[2] == ""
	}), fmt.Sprintf("%+v", saved.Entries))

	// 6. Alcove restarts on the same data: the same lines.
	s.inboxSaves.Wait()
	s.saves.pending.Wait()
	a.Close()
	closed = true
	s, a, tt = open()
	t.Cleanup(func() {
		s.inboxSaves.Wait()
		s.saves.pending.Wait()
		a.Close()
	})
	s.Load()
	s.mu.Lock()
	s.loadContacts()
	s.mu.Unlock()
	fatal("重开后打开这个任务", wait(s, tt, "任务回来", func() bool {
		v := s.views[ws.ID]
		if v == nil || v.tasks[sid] == nil {
			return false
		}
		if v.current != sid {
			s.openTask(v, sid)
		}
		return len(v.tasks[sid].session.Entries) > 0
	}), "")
	after := shot(tt, "03-after-restart")
	rep.step("重开 Alcove 后：仍是两行交办和一个追问气泡，原文不在", func() error {
		switch {
		case !tt.HasText("阿桂 交办 · 计划") || !tt.HasText("阿桂 交办 · 实现与自检") || !tt.HasText(briefFollowUp):
			return fmt.Errorf("重开后的对话：%v", tt.Texts())
		case onScreen(tt, "/poteto-mode") || onScreen(tt, "计划已确认，开工"):
			return fmt.Errorf("重开后原文画出来了：%v", tt.Texts())
		}
		return nil
	}(), "截图 "+after)
}
