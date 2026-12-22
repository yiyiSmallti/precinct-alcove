//go:build e2e && !windows

package shell

// 看板「任务」页一件活一行，状态和来源对得上，删掉的活不再列出，end to end
// with a real Index and a scripted model. 阿桂 holds three cards of an
// organisation's Issues, each made the way the bot's engine makes them
// (Board.Put, the hand and its executor through App.CardTaskStart), and the
// daily plugin pushes the organisation Index's Tickets onto the panel
// through the host's own tasks.upsert handler:
//
//   - 导出 Excel: its pull request waits on the organisation's review
//     (state waiting, review): one row, 进行中 · 等你评审, its Ticket no second
//     row of Index's;
//   - iframe: it ran here, its owner cancelled it, then deleted its
//     executor's task from the sidebar: listed under 已停止 while the task
//     is there, gone with its Ticket once the task is deleted;
//   - 鉴权失败: it failed before it ever ran here: still 出错, the failure
//     to start must not vanish with the rest.
//
// And the panel keeps when each Ticket last changed (panel.json), so a
// restart no longer shows every Ticket as just updated. Last the owner
// deletes the failed card from its row's head: 删除 only asks (the card is
// read still there after it), 确认删除 takes the card's record and its row
// away and leaves the other two cards' records and rows as they were.
//
// Ways this could pass while the window is wrong, each checked: the rows
// are read from the board (boardRows) and the screen (texts and
// screenshots); the cancelled card is read listed before the deletion, so
// its absence after is the deletion's doing; the failed card that never
// ran is read after the deletion too; the Ticket rows are looked up by
// their own keys.
//
// Needs ALCOVE_E2E_NODE, ALCOVE_E2E_INDEX_BIN and ALCOVE_RUNTIME_MODULES
// (absolute paths). Writes e2e/report/board-rows.md; with ALCOVE_SCREENS
// set, screenshots there too.

import (
	"context"
	"encoding/json"
	"fmt"
	"image/png"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/e2e/fakemodel"
	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/board"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/bots"
	"github.com/yiyiSmallti/precinct-alcove/internal/mesh"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/sidecar"
)

type boardRowsReport struct {
	t     *testing.T
	lines []string
}

func (r *boardRowsReport) step(name string, err error, detail string) {
	r.t.Helper()
	status := "PASS"
	if err != nil {
		status = "FAIL"
		detail = strings.TrimSpace(detail + " " + err.Error())
		r.t.Errorf("%s: %v", name, err)
	}
	r.lines = append(r.lines, fmt.Sprintf("| %s | %s | %s |", name, status, strings.ReplaceAll(strings.ReplaceAll(detail, "|", "/"), "\n", " ")))
}

func (r *boardRowsReport) write() {
	dir := os.Getenv("ALCOVE_E2E_REPORT_DIR")
	if dir == "" {
		dir = filepath.Join("..", "..", "e2e", "report")
	}
	env := fmt.Sprintf("%s/%s · %s\n\n复现：`ALCOVE_E2E_NODE=… ALCOVE_E2E_INDEX_BIN=… ALCOVE_RUNTIME_MODULES=… go test -tags e2e ./internal/shell -run '^TestBoardRowsEndToEnd$' -count=1 -v`（三个路径写绝对路径）。真实 Index 运行时；模型是假模型；卡片按 bot 引擎的做法放进看板，手和执行者走 App.CardTaskStart，取消走 App.CardAction；组织 Index 的单子走宿主的 tasks.upsert；删除执行者的任务走侧栏右键「从列表移除」，删卡片走任务页预览头上的「删除」「确认删除」。", runtime.GOOS, runtime.GOARCH, time.Now().UTC().Format(time.RFC3339))
	body := "# 看板「任务」页：一件活一行，删掉的活不再列出，卡片能删\n\n" + env + "\n\n| 步骤 | 结果 | 说明 |\n| --- | --- | --- |\n" + strings.Join(r.lines, "\n") + "\n"
	if err := os.WriteFile(filepath.Join(dir, "board-rows.md"), []byte(body), 0o644); err != nil {
		r.t.Log(err)
	}
}

func TestBoardRowsEndToEnd(t *testing.T) {
	// The pump checks every hand each round (pumpHands); quick here, so
	// the rounds a card must stay unchanged through take a moment.
	cfg := app.Config{AlcoveVersion: "0.1.0", MeshListenAddr: "-", Secrets: &memSecrets{m: map[string][]byte{}}, BotRetry: 100 * time.Millisecond}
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
	rep := &boardRowsReport{t: t}
	defer rep.write()

	model, err := fakemodel.Start(0)
	if err != nil {
		t.Fatal(err)
	}
	defer model.Close()
	model.Respond = func([]byte) (*fakemodel.ToolCall, string) {
		return nil, "看过了，同站点放行、跨站照旧跳出。"
	}

	s := New(nil)
	s.Post = func(fn func()) { go fn() }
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
	ctx := context.Background()
	if err := a.Start(ctx); err != nil {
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
	dir := filepath.Join(work, "fdyworkbench")
	os.MkdirAll(dir, 0o755)
	ws, err := a.Workspaces.Create("辅导员工作台", dir)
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
	s.DesktopNotify = func(DesktopNotification) error { return nil }
	// No daily sidecar runs here, so the host greys its tasks as offline
	// (来源离线); the window reads them as from a running one.
	s.panelTasks = func() []app.PanelTask {
		list := a.PanelTasks()
		for i := range list {
			if list[i].Plugin == dailySource {
				list[i].Offline = false
			}
		}
		return list
	}

	s.Load()
	tt := ui.NewTester(s.View, 1280, 900)
	shot := func(name string) {
		tt.Advance(time.Second)
		tt.Frame()
		d := os.Getenv("ALCOVE_SCREENS")
		if d == "" {
			return
		}
		os.MkdirAll(d, 0o755)
		if f, err := os.Create(filepath.Join(d, name+".png")); err == nil {
			png.Encode(f, tt.Image())
			f.Close()
		}
	}
	wait := func(what string, limit time.Duration, cond func() bool) error {
		deadline := time.Now().Add(limit)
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

	const (
		exportTitle = "工作记录列表加「导出 Excel」"
		iframeTitle = "门户首页 iframe 内嵌辅导员工作台"
		failedTitle = "发布打包保留 WAR 排除规则"
		execTitle   = "审查 iframe 方案"
	)
	now := time.Now().UTC()
	issue := func(id, title, ticket string, state string) board.Card {
		return board.Card{ID: id, Title: title, Assignee: "agui", Home: home, Origin: "org:index", WorkspaceID: ws.ID, Device: home,
			State: state, Delivered: true, CreatedAt: now, UpdatedAt: now,
			Project: &board.Project{ProjectID: "p-fdy", IssueID: "i-" + id, Repo: "rc001/gxqt-fdyworkbench", TicketID: ticket}}
	}
	ticket := func(id, title string) sidecar.PanelTask {
		return sidecar.PanelTask{ID: id, Title: title, State: "running", Origin: "daily", WorkspaceID: ws.ID, Executor: "bot:agui",
			Detail: "**执行方案**\n\n" + title}
	}

	// 1. The cards as 阿桂's engine keeps them, and the organisation Index's
	// Tickets as the daily plugin pushes them.
	var sid string
	fatal("阿桂的三张组织 Issue 卡片和组织 Index 的单子就位；iframe 那张在本机开手起执行者", func() error {
		review := issue("card-export", exportTitle, "tkt-export", board.Waiting)
		review.Review, review.Question = true, "已开 PR #12，等组织评审。"
		failed := issue("card-war", failedTitle, "tkt-war", board.Failed)
		failed.Question = "取远端基线时 git 鉴权失败"
		// The iframe card runs here: an org Issue's hand runs only in the
		// repository's organisation workspace, whose plugin (连廊) this
		// test leaves out (e2e/orgcode_memberbot_test.go has it), so this
		// one is a card of the user's Index with the same Ticket link; the
		// board reads a card's Ticket from its Project, whatever its origin.
		running := issue("card-iframe", iframeTitle, "tkt-iframe", board.Running)
		running.Origin = "index"
		for _, c := range []board.Card{review, running, failed} {
			if _, err := a.Board.Put(c); err != nil {
				return err
			}
		}
		for _, p := range []sidecar.PanelTask{ticket("tkt-export", exportTitle), ticket("tkt-iframe", iframeTitle)} {
			if err := a.Sidecars.Services.UpsertTask(dailySource, p); err != nil {
				return err
			}
		}
		if _, err := a.SandboxOpen(ctx, "agui", "card-iframe", home, "本机有工作区", app.HandNeeds{Executors: []string{"index"}}); err != nil {
			return fmt.Errorf("SandboxOpen: %v", err)
		}
		res, err := a.CardTaskStart(ctx, "agui", "card-iframe", app.CardTaskRequest{Executor: "index", TaskID: "iframe", Title: execTitle, Brief: "看一下门户首页 iframe 内嵌的方案。"})
		if err != nil {
			return fmt.Errorf("CardTaskStart: %v", err)
		}
		sid = res.SessionID
		return nil
	}(), "")
	s.mu.Lock()
	s.loadContacts()
	s.mu.Unlock()
	fatal("执行者答完这一轮", wait("执行者的回答", 90*time.Second, func() bool {
		v := s.views[ws.ID]
		if v == nil || v.tasks[sid] == nil || v.tasks[sid].session == nil {
			return false
		}
		for _, e := range v.tasks[sid].session.Entries {
			if strings.Contains(e.Text, "同站点放行") {
				return true
			}
		}
		return false
	}), "会话 "+sid)
	rep.step("手开着、什么都没变时，卡片的更新时间不跟着巡检走（看板不会一直写「刚刚」）", func() error {
		before, err := a.Board.Get("card-iframe")
		if err != nil {
			return err
		}
		// Twenty rounds of the pump, each checking the open hand.
		time.Sleep(20 * 100 * time.Millisecond)
		after, err := a.Board.Get("card-iframe")
		switch {
		case err != nil:
			return err
		case after.Hand == nil || after.Hand.State != board.HandOpen:
			return fmt.Errorf("手不开着了：%+v", after.Hand)
		case !after.UpdatedAt.Equal(before.UpdatedAt):
			return fmt.Errorf("卡片没变，更新时间从 %s 变成了 %s", before.UpdatedAt.Format(time.RFC3339Nano), after.UpdatedAt.Format(time.RFC3339Nano))
		}
		return nil
	}(), "")
	fatal("卡片的主人取消 iframe 那张卡片", func() error {
		_, err := a.CardAction(ctx, mesh.CardUpdateRequest{ID: "card-iframe", Action: "cancel"})
		return err
	}(), "")

	rowsOf := func() map[string][]taskRow {
		out := map[string][]taskRow{}
		for _, r := range s.boardRows() {
			out[r.title] = append(out[r.title], r)
		}
		return out
	}
	keyed := func(key string) bool {
		for _, r := range s.boardRows() {
			if r.key == key {
				return true
			}
		}
		return false
	}
	s.mu.Lock()
	s.page = PageTasks
	s.mu.Unlock()

	// 2. One row a piece of work, in the state 连廊 has it.
	var before string
	err = wait("三张卡片各一行，单子并进卡片", 60*time.Second, func() bool {
		rows := rowsOf()
		ex, fr, wr := rows[exportTitle], rows[iframeTitle], rows[failedTitle]
		before = fmt.Sprintf("导出 %d 行，iframe %d 行，WAR %d 行", len(ex), len(fr), len(wr))
		return len(ex) == 1 && len(fr) == 1 && len(wr) == 1 && fr[0].mark == markStop
	})
	if err == nil {
		s.mu.Lock()
		rows := rowsOf()
		ex, wr := rows[exportTitle][0], rows[failedTitle][0]
		switch {
		case ex.mark != markRun || ex.state != wordInReview || ex.group != groupOf(markRun, wordRunning):
			err = fmt.Errorf("等组织评审的卡片是 mark %v「%s」组 %d，不是进行中 · %s", ex.mark, ex.state, ex.group, wordInReview)
		case keyed("p:" + dailySource + "/tkt-export"):
			err = fmt.Errorf("组织 Index 的单子 tkt-export 还单独占一行")
		case wr.mark != markFail:
			err = fmt.Errorf("没跑起来就失败的卡片是 %v，不是出错", wr.mark)
		}
		s.mu.Unlock()
	}
	if err == nil {
		switch texts := strings.Join(tt.Texts(), "\n"); {
		case !hasExact(tt, exportTitle) || !strings.Contains(texts, wordInReview):
			err = fmt.Errorf("屏幕上没有「%s」和「%s」", exportTitle, wordInReview)
		case strings.Contains(texts, "来自 "+s.pluginTitle(app.BoardPlugin)):
			err = fmt.Errorf("卡片行还写着「来自 %s」", s.pluginTitle(app.BoardPlugin))
		}
	}
	shot("01-board")
	fatal("任务页一件活一行：导出 Excel 在进行中写「"+wordInReview+"」，它的单子没有另起一行；取消的 iframe 在已停止；没跑起来的失败在出错；卡片行不写「来自 board」", err, before)

	// 3. The user deletes the iframe card's executor task from the sidebar.
	label := ""
	for _, x := range tt.Texts() {
		if strings.HasPrefix(x, execTitle) {
			label = x
			break
		}
	}
	fatal("侧栏里有执行者的任务", func() error {
		if label == "" {
			return fmt.Errorf("侧栏没有「%s」；界面：%v", execTitle, tt.Texts())
		}
		return nil
	}(), label)
	fatal("侧栏右键「从列表移除」", func() error {
		if err := tt.RightClick(label); err != nil {
			return err
		}
		tt.Frame()
		if err := tt.Click("从列表移除"); err != nil {
			return err
		}
		tt.Frame()
		if tt.HasText("移除这个任务？") {
			return tt.Click("移除")
		}
		return nil
	}(), "")
	err = wait("撤销时限过后任务删掉", undoWindow+60*time.Second, func() bool {
		_, ok := a.Tasks.Get(ws.ID, sid)
		return !ok
	})
	if err == nil {
		err = wait("iframe 和它的单子从任务页消失", 30*time.Second, func() bool {
			return len(rowsOf()[iframeTitle]) == 0 && !keyed("p:"+dailySource+"/tkt-iframe") && !keyed("p:"+app.BoardPlugin+"/card-iframe")
		})
	}
	var after string
	if err == nil {
		s.mu.Lock()
		rows := rowsOf()
		after = fmt.Sprintf("导出 %d 行，iframe %d 行，WAR %d 行", len(rows[exportTitle]), len(rows[iframeTitle]), len(rows[failedTitle]))
		if len(rows[exportTitle]) != 1 || len(rows[failedTitle]) != 1 {
			err = fmt.Errorf("删 iframe 的任务连带动了别的行：%s", after)
		}
		s.mu.Unlock()
	}
	if err == nil && hasExact(tt, iframeTitle) {
		err = fmt.Errorf("屏幕上还有「%s」", iframeTitle)
	}
	if c, gerr := a.Board.Get("card-iframe"); err == nil && (gerr != nil || c.State != board.Cancelled) {
		err = fmt.Errorf("iframe 卡片的记录变了：%+v %v", c, gerr)
	}
	shot("02-board-after-delete")
	fatal("执行者的任务删掉后，iframe 卡片和它的单子不再列出；导出 Excel 和没跑起来的失败照旧；卡片记录本身还在（bot 的记录）", err, after)

	// 4. When a Ticket last changed is kept for the next start.
	fatal("panel.json 记下单子最后一次变化的时间，重启后不再显示成刚更新", func() error {
		var saved map[string]map[string]struct {
			UpdatedAt time.Time `json:"updatedAt"`
		}
		b, err := os.ReadFile(filepath.Join(a.Layout.HostState(), "panel.json"))
		if err != nil {
			return err
		}
		if err := json.Unmarshal(b, &saved); err != nil {
			return err
		}
		for _, p := range a.PanelTasks() {
			if p.Plugin == dailySource && p.ID == "tkt-export" {
				got := saved[dailySource]["tkt-export"].UpdatedAt
				if got.IsZero() || !got.Equal(p.UpdatedAt) {
					return fmt.Errorf("panel.json 里是 %v，面板上是 %v", got, p.UpdatedAt)
				}
				return nil
			}
		}
		return fmt.Errorf("面板上没有 tkt-export")
	}(), "")

	// 5. The user deletes the card that never ran from its row's head: 删除
	// asks once, 确认删除 takes it off the board for good and leaves the
	// others as they were.
	fatal("在任务页点开没跑起来的 WAR 卡片", func() error {
		if err := tt.Click(failedTitle); err != nil {
			return err
		}
		return wait("WAR 卡片的预览打开", 10*time.Second, func() bool { return s.taskSel == "b:card-war" })
	}(), "")
	fatal("点「删除」只是问一次：出现「确认删除」，卡片还在", func() error {
		if err := tt.Click("删除卡片 " + failedTitle); err != nil {
			return err
		}
		if err := wait("「确认删除」出现", 10*time.Second, func() bool { return s.danger.waiting("card-delete:card-war") }); err != nil {
			return err
		}
		if !tt.HasText("确认删除") {
			return fmt.Errorf("屏幕上没有「确认删除」；界面：%v", tt.Texts())
		}
		if _, err := a.Board.Get("card-war"); err != nil {
			return fmt.Errorf("只点了一次就删了：%v", err)
		}
		return nil
	}(), "")
	shot("03-board-delete-asks")
	err = func() error {
		if err := tt.Click("确认删除 " + failedTitle); err != nil {
			return err
		}
		return wait("WAR 卡片从记录和任务页消失", 30*time.Second, func() bool {
			_, gerr := a.Board.Get("card-war")
			return gerr != nil && len(rowsOf()[failedTitle]) == 0
		})
	}()
	var left string
	if err == nil {
		s.mu.Lock()
		rows := rowsOf()
		left = fmt.Sprintf("导出 %d 行，WAR %d 行", len(rows[exportTitle]), len(rows[failedTitle]))
		if len(rows[exportTitle]) != 1 {
			err = fmt.Errorf("删 WAR 卡片动了别的行：%s", left)
		}
		s.mu.Unlock()
	}
	for _, id := range []string{"card-export", "card-iframe"} {
		if _, gerr := a.Board.Get(id); err == nil && gerr != nil {
			err = fmt.Errorf("%s 跟着没了：%v", id, gerr)
		}
	}
	if err == nil && hasExact(tt, failedTitle) {
		err = fmt.Errorf("屏幕上还有「%s」", failedTitle)
	}
	if err == nil && s.notice != "" {
		err = fmt.Errorf("删掉了却报了：%s", s.notice)
	}
	shot("04-board-after-card-delete")
	fatal("确认删除后，WAR 卡片的记录和它那一行都没了，没有报错；导出 Excel 和 iframe 两张卡片还在", err, left)
}
