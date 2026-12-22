//go:build e2e && !windows

package shell

// What a bot's card asks of the user belongs to the bot and the card, end
// to end with a real Index and a scripted model: the bot 阿桂 takes a card
// (bound to a workspace), opens its hand on this computer and starts an
// Index executor for it (App.CardTaskStart, as the bot's engine does). The
// executor writes into .git/hooks, which Index asks the user about. Then:
// the sidebar's Index line holds no count, 阿桂's tile carries the badge;
// the board's card reads 等你确认 although its record still says running,
// under 阿桂 with the approval as its 去处理, and the executor is not a row
// of its own (one decision, one 等你); the approval in 待处理 names 阿桂 and
// the card's own title, not the executor's step, and its head reads
// 「卡片标题 · 阿桂」, not the executor; the executor's task page offers
// 返回 阿桂; its desktop notification does too, and no 已收到新任务
// or 本轮处理已结束 for the executor reaches the desktop. Denied, the card
// reads 进行中 again and 阿桂's badge goes. Then the daily plugin pushes an
// org Issue's plan approval onto the panel (tasks.upsert, the host's own
// handler) with executor bot:agui and 开工/退回: it is 阿桂's, in 待处理
// (阿桂, 来自 阿桂), on 阿桂's badge and requests, on the board under 阿桂, and
// its desktop notification reads 「阿桂 · Issue 标题」; Index's line holds
// none of it. A second one for bot:ghost, no contact, stays the plugin's
// and Index's.
//
// Ways this could pass while the window is wrong, each checked:
//  1. The count moved to 阿桂 but Index still says 待处理 · 1 (both read).
//  2. The board says 等你确认 because the card's record was changed (the
//     record is read back: it must still be running; the bot's engine owns
//     it).
//  3. The approval names the bot in one place and the executor in the
//     preview's head (its head line is read, and the screenshot).
//  5. The card row owns the request while the executor's row still lists
//     it as Index's (the board's rows are read: no executor row, the card
//     row's 去处理 is 1, 等你 counts 1, the badge's number).
//  4. The executor's own steps still notify (the desktop's requests are
//     all kept and listed in the report).
//  6. The plan approval names 阿桂 in the list but its preview or its
//     notification still names the plugin (the preview's lines, the
//     notification's title and the screenshot are read), or it counts on
//     Index's line as well as 阿桂's (indexWaiting, the badge and the
//     sidebar's texts are read).
//  7. Every bot:<id> is taken for a bot's, a missing one too (bot:ghost
//     must stay on Index's line, under the plugin's name).
//
// Needs ALCOVE_E2E_NODE, ALCOVE_E2E_INDEX_BIN and ALCOVE_RUNTIME_MODULES
// (absolute paths). Writes e2e/report/bot-card-pending.md; with
// ALCOVE_SCREENS set, screenshots there too.

import (
	"context"
	"encoding/json"
	"fmt"
	"image/png"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/e2e/fakemodel"
	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/board"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/bots"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/sidecar"
	alrt "github.com/yiyiSmallti/precinct-alcove/internal/runtime"
)

const pendingCardTitle = "门户首页嵌入辅导员工作台入口"

type pendingReport struct {
	t     *testing.T
	lines []string
}

func (r *pendingReport) step(name string, err error, detail string) {
	r.t.Helper()
	status := "PASS"
	if err != nil {
		status = "FAIL"
		detail = strings.TrimSpace(detail + " " + err.Error())
		r.t.Errorf("%s: %v", name, err)
	}
	r.lines = append(r.lines, fmt.Sprintf("| %s | %s | %s |", name, status, strings.ReplaceAll(strings.ReplaceAll(detail, "|", "/"), "\n", " ")))
}

func (r *pendingReport) write() {
	dir := os.Getenv("ALCOVE_E2E_REPORT_DIR")
	if dir == "" {
		dir = filepath.Join("..", "..", "e2e", "report")
	}
	env := fmt.Sprintf("%s/%s · %s\n\n复现：`ALCOVE_E2E_NODE=… ALCOVE_E2E_INDEX_BIN=… ALCOVE_RUNTIME_MODULES=… go test -tags e2e ./internal/shell -run '^TestBotCardPendingEndToEnd$' -count=1 -v`（三个路径写绝对路径）。真实 Index 运行时；模型是按步骤作答的假模型；bot 的卡片、手和执行者走 App.CardTaskStart（bot 引擎调用的同一个入口）；窗口由 ui.Tester 驱动，审批由窗口自己拒绝。", runtime.GOOS, runtime.GOARCH, time.Now().UTC().Format(time.RFC3339))
	body := "# Bot 卡片的待处理归属：侧栏、看板、审批和通知\n\n" + env + "\n\n| 步骤 | 结果 | 说明 |\n| --- | --- | --- |\n" + strings.Join(r.lines, "\n") + "\n"
	if err := os.WriteFile(filepath.Join(dir, "bot-card-pending.md"), []byte(body), 0o644); err != nil {
		r.t.Log(err)
	}
}

func TestBotCardPendingEndToEnd(t *testing.T) {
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
	rep := &pendingReport{t: t}
	defer rep.write()

	model, err := fakemodel.Start(0)
	if err != nil {
		t.Fatal(err)
	}
	defer model.Close()
	// The executor's one step: a write Index asks about (.git/hooks is
	// guarded inside the workspace too); then it says it is done.
	var finished atomic.Bool
	model.Respond = func(body []byte) (*fakemodel.ToolCall, string) {
		if !strings.Contains(string(body), "审查门户首页") {
			return nil, "好"
		}
		if strings.Contains(string(body), "tool_result") || strings.Contains(string(body), `"role":"tool"`) {
			finished.Store(true)
			return nil, "审查做完了"
		}
		return &fakemodel.ToolCall{Name: "write", Input: map[string]any{"file_path": ".git/hooks/pre-commit", "content": "#!/bin/sh\nexit 0\n"}}, ""
	}

	s := New(nil)
	// The window's queue (win.Update in Alcove): each call is a frame
	// asked for. The approval must ask for one when it arrives, or a window
	// in the background shows it only after the next input.
	var posts atomic.Int64
	s.Post = func(fn func()) {
		posts.Add(1)
		go fn()
	}
	ans := &pendingAnswerer{Shell: s, posts: posts.Load}
	cfg.Answerer = ans
	cfg.TaskChanged = s.TaskChanged
	a, err := app.New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	s.App = a
	a.OnEvent, a.OnRuntimeExit = s.OnEvent, s.OnExit
	t.Cleanup(a.Close)
	t.Cleanup(s.inboxSaves.Wait)
	t.Cleanup(s.saves.pending.Wait)
	a.OnPanelTasks = s.PanelTasksChanged
	if err := a.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	cred, err := a.Creds.Add("假模型", "deepseek-official", model.URL, "sk-e2e", "deepseek-v4-flash")
	if err != nil {
		t.Fatal(err)
	}
	st, _ := a.Settings()
	st.DefaultCredential = cred.ID
	st.Interface.TasksOpen = true // its steps read and click the sidebar's tasks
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
	card := board.Card{ID: "card-e13ad986ab9a", Title: pendingCardTitle, Assignee: "agui", Home: home, Origin: "index", WorkspaceID: ws.ID,
		State: board.Running, Delivered: true, CreatedAt: now, UpdatedAt: now}
	if _, err := a.Board.Put(card); err != nil {
		t.Fatal(err)
	}

	var mu sync.Mutex
	var told []DesktopNotification
	s.Active = func() bool { return false } // the window is in the background
	s.DesktopNotify = func(req DesktopNotification) error {
		mu.Lock()
		told = append(told, req)
		mu.Unlock()
		return nil
	}
	notices := func() []DesktopNotification {
		mu.Lock()
		defer mu.Unlock()
		return append([]DesktopNotification(nil), told...)
	}

	s.Load()
	tt := ui.NewTester(s.View, 1280, 900)
	shot := func(name string) string {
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
	wait := func(what string, cond func() bool) error {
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
	hasPrefix := func(p string) bool {
		for _, x := range tt.Texts() {
			if strings.HasPrefix(x, p) {
				return true
			}
		}
		return false
	}

	// 1. The bot's hand and its executor, as its engine starts them.
	ctx := context.Background()
	var sid string
	fatal("阿桂的卡片在本机开手，起一个 Index 执行者", func() error {
		if _, err := a.SandboxOpen(ctx, "agui", card.ID, home, "本机有门户工作区", app.HandNeeds{Executors: []string{"index"}}); err != nil {
			return fmt.Errorf("SandboxOpen: %v", err)
		}
		res, err := a.CardTaskStart(ctx, "agui", card.ID, app.CardTaskRequest{Executor: "index", TaskID: "review-portal", Title: "审查：Portal 首页嵌入", Brief: "审查门户首页的嵌入方案，记下检查钩子。"})
		if err != nil {
			return fmt.Errorf("CardTaskStart: %v", err)
		}
		sid = res.SessionID
		return nil
	}(), "")
	s.mu.Lock()
	s.loadContacts()
	s.mu.Unlock()

	// 2. Index asks; the window shows it under 阿桂.
	fatal("执行者的写入请求到了窗口", wait("审批到达且看板读到卡片的手", func() bool {
		v := s.views[ws.ID]
		if v == nil || len(v.approvals) == 0 || s.bots.loading {
			return false
		}
		it, ok := s.handCard(ws.ID, sid)
		return ok && it.ID == card.ID
	}), "会话 "+sid)
	rep.step("审批进窗口时请求重画（窗口的 Update 队列）", func() error {
		at, before := ans.asked()
		if at.IsZero() || posts.Load() <= before {
			return fmt.Errorf("审批进来后没有请求重画：之前 %d 次，现在 %d 次", before, posts.Load())
		}
		return nil
	}(), "")
	var reqs int
	var ct app.Contact
	s.mu.Lock()
	ct, _ = s.contact(botPage(home, "agui"))
	reqs = len(s.requestsFor(ct))
	indexN, allN := s.indexWaiting().n, s.waitingSummary("").n
	s.mu.Unlock()
	sidebar := shot("01-sidebar")
	rep.step("侧栏：Index 一行不带这条审批，阿桂的头像带徽标", func() error {
		switch {
		case hasPrefix(wordPending + " · "):
			return fmt.Errorf("Index 一行还在说待处理：%v", tt.Texts())
		case reqs != 1 || indexN != 0 || allN != 1:
			return fmt.Errorf("阿桂的请求 %d、Index 的份 %d、全部 %d", reqs, indexN, allN)
		case !tt.HasText("阿桂") || !tt.HasText("1"):
			return fmt.Errorf("阿桂或徽标不在屏幕上：%v", tt.Texts())
		}
		return nil
	}(), "截图 "+sidebar+"；看板徽标仍是全部待处理（1）")

	// 3. The board: the card reads 等你确认, its record stays running.
	s.mu.Lock()
	s.page = PageTasks
	s.mu.Unlock()
	tt.Frame()
	boardShot := shot("02-board")
	rep.step("看板：卡片一行读「等你确认」、归阿桂、带去处理，执行者不另列一行；卡片记录仍是进行中", func() error {
		got, err := a.Board.Get(card.ID)
		if err != nil {
			return err
		}
		if got.State != board.Running {
			return fmt.Errorf("卡片记录被改成了 %s", got.State)
		}
		s.mu.Lock()
		rows := s.boardRows()
		waits := countRows(rows).group[groupWait]
		s.mu.Unlock()
		var row *taskRow
		for i, r := range rows {
			switch {
			case r.key == "b:"+card.ID:
				row = &rows[i]
			case r.key == "t:"+ws.ID+"/"+sid || r.loose:
				return fmt.Errorf("执行者另列了一行「%s」，归 %s", r.title, r.botName)
			}
		}
		switch {
		case row == nil:
			return fmt.Errorf("看板上没有卡片一行：%v", tt.Texts())
		case row.state != wordWaits || row.botName != "阿桂" || row.pending != 1:
			return fmt.Errorf("卡片一行读「%s」、归 %s、去处理 %d", row.state, row.botName, row.pending)
		case waits != 1:
			return fmt.Errorf("等你数 %d，待处理只有 1 件", waits)
		case !tt.HasText(pendingCardTitle) || !tt.HasText("去处理"):
			return fmt.Errorf("卡片一行或去处理不在屏幕上：%v", tt.Texts())
		}
		return nil
	}(), "截图 "+boardShot+"；等你 1 行，归阿桂，去处理 1")

	// 4. 待处理: the approval names 阿桂 and the card.
	s.mu.Lock()
	s.showWaiting()
	s.mu.Unlock()
	tt.Frame()
	if err := tt.Click(pendingCardTitle); err != nil {
		t.Log(err)
	}
	tt.Frame()
	inbox := shot("03-approval")
	rep.step("待处理：审批写阿桂和卡片原标题，标题下一行是「卡片标题 · 阿桂」", func() error {
		switch {
		case !tt.HasText("阿桂") || !hasPrefix(pendingCardTitle):
			return fmt.Errorf("审批没写阿桂或卡片标题：%v", tt.Texts())
		case !tt.HasText(pendingCardTitle+" · 阿桂") || tt.HasText(pendingCardTitle+" · Index"):
			return fmt.Errorf("审批的标题下一行没写阿桂：%v", tt.Texts())
		}
		return nil
	}(), "截图 "+inbox)

	// 5. The desktop: one notification for the approval, named after the
	// bot and the card; none for the executor's steps.
	rep.step("桌面通知：审批写「阿桂 · 卡片标题」", wait("审批的桌面通知", func() bool {
		for _, n := range notices() {
			if n.Body == "有操作等你审批" {
				return strings.HasPrefix(n.Title, "阿桂 · 门户首页")
			}
		}
		return false
	}), noticeList(notices()))

	// 6. The executor's own page: its head goes back to 阿桂, and its row
	// in the sidebar carries 阿桂's picture.
	s.mu.Lock()
	s.openTask(s.views[ws.ID], sid)
	v := s.views[ws.ID]
	o, owned := s.ownerOf(v, v.tasks[sid])
	s.mu.Unlock()
	tt.Frame()
	taskShot := shot("05-task")
	rep.step("任务页：标题栏写「返回 阿桂」，侧栏这一行归阿桂", func() error {
		switch {
		case !owned || o.ct.Name != "阿桂" || o.card == nil || o.card.ID != card.ID:
			return fmt.Errorf("执行者的任务归属：%+v %v", o.ct, owned)
		case !tt.HasText("返回 阿桂"):
			return fmt.Errorf("标题栏没有「返回 阿桂」：%v", tt.Texts())
		}
		return nil
	}(), "截图 "+taskShot)

	// 7. Denied from 待处理: the card is at work again, the badge goes.
	s.mu.Lock()
	s.showWaiting()
	s.mu.Unlock()
	tt.Frame()
	fatal("在待处理里拒绝", tt.Click("拒绝"), "")
	tt.Frame()
	rep.step("拒绝后卡片回到进行中，阿桂的徽标消失", wait("卡片不再等你", func() bool {
		ct, _ := s.contact(botPage(home, "agui"))
		return len(s.requestsFor(ct)) == 0 && s.cardWaits()[card.ID] == 0
	}), "")
	// The executor's turn ends after the refusal: its 本轮处理已结束 must
	// not reach the desktop.
	rep.step("执行者拿到拒绝后答完这一轮", wait("执行者回复", finished.Load), "")
	// The turn's end follows the model's last reply over the runtime's
	// events: give it time to reach the alerts before reading them.
	time.Sleep(2 * time.Second)
	tt.Frame()
	var sent []string
	for _, al := range a.RecentAlerts() {
		if al.Session == sid {
			sent = append(sent, al.Kind+":"+al.Message)
		}
	}
	rep.step("执行者的开工和这一轮结束不上桌面，也不发给手机", func() error {
		for _, n := range notices() {
			if n.Body == "已收到新任务" || n.Body == "本轮处理已结束" || n.Body == "任务收到补充" {
				return fmt.Errorf("执行者的过程通知上了桌面：%s", noticeList(notices()))
			}
		}
		for _, m := range sent {
			if m != "approval:有操作等你审批" {
				return fmt.Errorf("执行者的提醒：%v", sent)
			}
		}
		return nil
	}(), noticeList(notices())+"；这个会话发出的提醒："+strings.Join(sent, "、"))
	s.mu.Lock()
	s.page = PageTasks
	s.mu.Unlock()
	tt.Frame()
	shot("04-board-after")

	// 8. The daily plugin publishes an org Issue's plan approval as a panel
	// task run by 阿桂, through the host's handler of its tasks.upsert; and
	// one for a bot that is no contact here.
	const issueTitle = "教务系统成绩导出接口改造"
	plan := sidecar.PanelTask{ID: "issue-gxqt-42-plan", Title: issueTitle, State: "awaiting_start", Origin: "daily", WorkspaceID: ws.ID,
		Executor: "bot:agui", Detail: "计划：新增导出接口，按学期分页。",
		Actions: []sidecar.PanelAction{{ID: "start", Label: "开工", Style: "primary"}, {ID: "reject", Label: "退回"}}}
	ghost := plan
	ghost.ID, ghost.Title, ghost.Executor = "issue-gxqt-43-plan", "没有这个 Bot 的计划", "bot:ghost"
	// No daily sidecar runs in this test, so the host greys its tasks as
	// offline (来源离线); the window reads them as from a running one. The
	// tasks themselves come from the host's panel as pushed.
	s.mu.Lock()
	s.panelTasks = func() []app.PanelTask {
		list := a.PanelTasks()
		for i := range list {
			if list[i].Plugin == dailySource {
				list[i].Offline = false
			}
		}
		return list
	}
	s.mu.Unlock()
	fatal("daily 插件推来 Issue 的计划确认（executor bot:agui，开工/退回）", func() error {
		for _, task := range []sidecar.PanelTask{plan, ghost} {
			if err := a.Sidecars.Services.UpsertTask(dailySource, task); err != nil {
				return err
			}
		}
		return nil
	}(), "")
	fatal("计划确认进了待处理", wait("两条计划确认等你", func() bool { return s.waitingSummary("").n == 2 }), "")
	s.mu.Lock()
	s.page = PageTasks
	ct, _ = s.contact(botPage(home, "agui"))
	planReqs := s.requestsFor(ct)
	waitingCards, _ := s.botWork(ct)
	badge := s.botWaitCount(waitingCards, planReqs)
	indexSum := s.indexWaiting()
	var planRow, ghostRow *taskRow
	rows := s.boardRows()
	for i := range rows {
		switch rows[i].key {
		case "p:" + dailySource + "/" + plan.ID:
			planRow = &rows[i]
		case "p:" + dailySource + "/" + ghost.ID:
			ghostRow = &rows[i]
		}
	}
	pluginName := s.pluginTitle(dailySource)
	s.mu.Unlock()
	tt.Frame()
	planSidebar := shot("06-plan-sidebar")
	rep.step("计划确认归阿桂：阿桂的请求和徽标各 1，Index 一行只有 bot:ghost 那条；看板上这一行归阿桂", func() error {
		switch {
		case len(planReqs) != 1 || planReqs[0].panel == nil || planReqs[0].panel.ID != plan.ID:
			return fmt.Errorf("阿桂的请求：%+v", planReqs)
		case badge != 1:
			return fmt.Errorf("阿桂的徽标 %d", badge)
		case indexSum.n != 1 || indexSum.first.panel == nil || indexSum.first.panel.ID != ghost.ID:
			return fmt.Errorf("Index 的份 %d（%s）", indexSum.n, indexSum.first.title)
		case planRow == nil || planRow.botName != "阿桂":
			return fmt.Errorf("看板上计划确认一行：%+v", planRow)
		case ghostRow == nil || ghostRow.botName != pluginName:
			return fmt.Errorf("看板上 bot:ghost 一行：%+v，插件名 %s", ghostRow, pluginName)
		case !tt.HasText(issueTitle):
			return fmt.Errorf("看板上没有计划确认：%v", tt.Texts())
		}
		return nil
	}(), fmt.Sprintf("截图 %s；阿桂徽标 %d，Index 的份 %d（%s），bot:ghost 一行归 %s", planSidebar, badge, indexSum.n, indexSum.first.title, pluginName))

	s.mu.Lock()
	s.showWaiting()
	s.mu.Unlock()
	tt.Frame()
	if err := tt.Click(issueTitle); err != nil {
		t.Log(err)
	}
	tt.Frame()
	planShot := shot("07-plan-pending")
	rep.step("待处理：计划确认写阿桂和 Issue 原标题，来自阿桂，带开工和退回", func() error {
		switch {
		case !tt.HasText("阿桂") || !tt.HasText(issueTitle):
			return fmt.Errorf("没写阿桂或 Issue 标题：%v", tt.Texts())
		case !hasPrefix("来自 阿桂") || hasPrefix("来自 "+pluginName):
			return fmt.Errorf("预览没写来自阿桂：%v", tt.Texts())
		case !tt.HasText("开工") || !tt.HasText("退回"):
			return fmt.Errorf("没有开工、退回：%v", tt.Texts())
		}
		return nil
	}(), "截图 "+planShot)
	rep.step("桌面通知：计划确认写「阿桂 · Issue 标题」，bot:ghost 那条仍写插件", wait("计划确认的桌面通知", func() bool {
		var mine, other bool
		for _, n := range notices() {
			mine = mine || n.Title == "阿桂 · "+issueTitle && n.Subtitle == "等你确认开工"
			other = other || n.Title == pluginName && n.Body == ghost.Title
		}
		return mine && other
	}), noticeList(notices()))
}

// pendingAnswerer is the shell, noting when it is asked and how many
// frames the window had been asked for by then.
type pendingAnswerer struct {
	*Shell
	mu     sync.Mutex
	at     time.Time
	before int64
	posts  func() int64
}

func (a *pendingAnswerer) Approve(ctx context.Context, rt string, req alrt.ApprovalRequest) (string, error) {
	a.mu.Lock()
	if a.at.IsZero() {
		a.at = time.Now()
		if a.posts != nil {
			a.before = a.posts()
		}
	}
	a.mu.Unlock()
	return a.Shell.Approve(ctx, rt, req)
}

func (a *pendingAnswerer) asked() (time.Time, int64) {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.at, a.before
}

func noticeList(list []DesktopNotification) string {
	var out []string
	for _, n := range list {
		b, _ := json.Marshal(map[string]string{"title": n.Title, "subtitle": n.Subtitle, "body": n.Body})
		out = append(out, string(b))
	}
	return "桌面收到：" + strings.Join(out, "；")
}
