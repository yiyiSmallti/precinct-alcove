//go:build e2e && !windows

package shell

// 阿桂的对话里，一件活是一张会走的进度卡片；交付和完成时阿桂说一声、桌面
// 提醒一次；在干活的 bot 排在侧栏前面，end to end with a real Index and a
// scripted model.
//
// 阿桂 takes an organisation's Issue the way the daily plugin hands it on:
// the approved plan posted to its conversation (bots.post, the host's own
// handler), the card on its board, its hand opened and two executors
// started through it (App.SandboxOpen, App.CardTaskStart), each start
// announced by a task-started notice (bots.post). Then its engine reports
// the pull request opened and waiting on the organisation's review, and
// later the review passed, through the host's own cards.update handler.
//
// Ways this could pass while the window is wrong, each checked: the lines
// the card replaces are looked for on screen and must be gone (the plan
// card's title, the device line, the start notices), while a line of the
// bot's own about something else stays; the card's title must be on screen
// exactly once; the step it is on is read from the card's state as the
// window computes it, and from the screen; the reminder is read from the
// conversation file and the app's alerts, and a repeated report must not
// say it twice; the sidebar's order is read before 阿桂 had work (name
// order, 老周 first) so 阿桂 coming first after is the work's doing; the
// light round a working card is read from the frame's pixels on the
// card's edge, must move between frames, and must be gone once the card
// waits on review.
//
// Needs ALCOVE_E2E_NODE, ALCOVE_E2E_INDEX_BIN and ALCOVE_RUNTIME_MODULES
// (absolute paths). Writes e2e/report/bot-flow.md; with ALCOVE_SCREENS
// set, screenshots there too.

import (
	"context"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/e2e/fakemodel"
	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/board"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/bots"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/worktree"
	"github.com/yiyiSmallti/precinct-alcove/internal/mesh"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/sidecar"
)

type botFlowReport struct {
	t     *testing.T
	lines []string
}

func (r *botFlowReport) step(name string, err error, detail string) {
	r.t.Helper()
	status := "PASS"
	if err != nil {
		status = "FAIL"
		detail = strings.TrimSpace(detail + " " + err.Error())
		r.t.Errorf("%s: %v", name, err)
	}
	r.lines = append(r.lines, fmt.Sprintf("| %s | %s | %s |", name, status, strings.ReplaceAll(strings.ReplaceAll(detail, "|", "/"), "\n", " ")))
}

func (r *botFlowReport) write() {
	dir := os.Getenv("ALCOVE_E2E_REPORT_DIR")
	if dir == "" {
		dir = filepath.Join("..", "..", "e2e", "report")
	}
	env := fmt.Sprintf("%s/%s · %s\n\n复现：`ALCOVE_E2E_NODE=… ALCOVE_E2E_INDEX_BIN=… ALCOVE_RUNTIME_MODULES=… go test -tags e2e ./internal/shell -run '^TestBotFlowEndToEnd$' -count=1 -v`（三个路径写绝对路径）。真实 Index 运行时；模型是假模型；方案和开工通知走宿主的 bots.post，卡片的手和执行者走 App.SandboxOpen / App.CardTaskStart，开 PR 和评审通过走宿主的 cards.update。", runtime.GOOS, runtime.GOARCH, time.Now().UTC().Format(time.RFC3339))
	body := "# Bot 对话里的进度卡片、交付提醒和侧栏排序\n\n" + env + "\n\n| 步骤 | 结果 | 说明 |\n| --- | --- | --- |\n" + strings.Join(r.lines, "\n") + "\n"
	if err := os.WriteFile(filepath.Join(dir, "bot-flow.md"), []byte(body), 0o644); err != nil {
		r.t.Log(err)
	}
}

func TestBotFlowEndToEnd(t *testing.T) {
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
	rep := &botFlowReport{t: t}
	defer rep.write()

	model, err := fakemodel.Start(0)
	if err != nil {
		t.Fatal(err)
	}
	defer model.Close()
	model.Respond = func([]byte) (*fakemodel.ToolCall, string) {
		return nil, "导出按钮加好了。"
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
	for _, b := range []bots.Def{
		{ID: "agui", Name: "阿桂", Signature: "写 gxqt 的应用", Source: bots.SourceSelf, Home: home, Triggers: []bots.Trigger{{Kind: "chat"}}},
		{ID: "laozhou", Name: "老周", Signature: "看周报", Source: bots.SourceSelf, Home: home, Triggers: []bots.Trigger{{Kind: "chat"}}},
	} {
		if _, err := a.PutBot(b, "# "+b.Name+"\n\n"+b.Signature+"。\n"); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := a.SetBotExecutors("agui", []string{"index"}); err != nil {
		t.Fatal(err)
	}
	s.DesktopNotify = func(DesktopNotification) error { return nil }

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
	reload := func() {
		s.mu.Lock()
		s.loadContacts()
		s.mu.Unlock()
	}
	order := func() []string {
		s.mu.Lock()
		defer s.mu.Unlock()
		var names []string
		for _, ct := range s.sidebarBots() {
			names = append(names, ct.Name)
		}
		return names
	}
	post := func(item map[string]any) error {
		raw, _ := json.Marshal(item)
		return a.Sidecars.Services.Bots.Post(ctx, dailySource, "agui", raw)
	}
	countExact := func(text string) int {
		n := 0
		for _, x := range tt.Texts() {
			if x == text {
				n++
			}
		}
		return n
	}
	onScreen := func(part string) bool {
		for _, x := range tt.Texts() {
			if strings.Contains(x, part) {
				return true
			}
		}
		return false
	}

	const (
		title   = "工作记录列表加「导出 Excel」"
		cardID  = "card-export"
		run     = "code-07cda4eb"
		prURL   = "https://gitea.example/rc001/gxqt-fdyworkbench/pulls/13"
		ownLine = "这个仓库的列表页都在 workrecord 模块里。"
	)

	// 1. Before 阿桂 has any work, the sidebar lists the bots by name.
	var first []string
	fatal("还没有活时，侧栏的 bot 按名字排：老周在阿桂前面", func() error {
		first = order()
		if i, j := slices.Index(first, "老周"), slices.Index(first, "阿桂"); i < 0 || j < 0 || i > j {
			return fmt.Errorf("侧栏顺序是 %v", first)
		}
		return nil
	}(), strings.Join(first, "、"))

	// 2. The Issue reaches 阿桂 as the daily plugin hands it on.
	var sids []string
	fatal("组织 Issue 交给阿桂：方案通过的卡片、看板卡片、手开在本机、起编码和审查两个执行者，各有开工通知；阿桂另说了一句别的", func() error {
		if err := post(map[string]any{"id": "org-issue-plan-trg_project_e2e", "kind": "card", "card": map[string]any{
			"title": "组织 · 阿桂 · Issue 方案已通过",
			"body":  "阿桂接手的 Issue「" + title + "」，开工后是阿桂看板上的同名卡片。\n\n计划供受派执行者确认后开工：\n1. 在工作记录列表的工具栏加「导出 Excel」按钮。\n2. 导出当前筛选条件下的全部记录。",
		}}); err != nil {
			return fmt.Errorf("bots.post 方案：%v", err)
		}
		now := time.Now().UTC()
		// An org Issue's hand runs only in the repository's organisation
		// workspace, whose plugin (连廊) this test leaves out
		// (e2e/orgcode_memberbot_test.go has it): the card is the user's
		// Index's with the Issue's Project, as board_rows_e2e_test.go does.
		c := board.Card{ID: cardID, Title: title, Assignee: "agui", Home: home, Origin: "index", WorkspaceID: ws.ID, Device: home,
			State: board.Running, Delivered: true, CreatedAt: now, UpdatedAt: now,
			Project: &board.Project{ProjectID: "p-fdy", IssueID: "i-export", Repo: "rc001/gxqt-fdyworkbench", TicketID: "tkt-export"}}
		if _, err := a.Board.Put(c); err != nil {
			return err
		}
		if _, err := a.SandboxOpen(ctx, "agui", cardID, home, "本机有工作区", app.HandNeeds{Executors: []string{"index"}}); err != nil {
			return fmt.Errorf("SandboxOpen: %v", err)
		}
		for _, r := range []struct{ id, what string }{{run + "-owner", "编码"}, {run + "-review-1", "审查"}} {
			res, err := a.CardTaskStart(ctx, "agui", cardID, app.CardTaskRequest{Executor: "index", TaskID: r.id, Title: r.what + "：" + title, Brief: "给工作记录列表加导出 Excel。"})
			if err != nil {
				return fmt.Errorf("CardTaskStart %s: %v", r.id, err)
			}
			sids = append(sids, res.SessionID)
			if err := post(map[string]any{"id": "task-started-" + r.id, "kind": "message",
				"text": "已在工作区「辅导员工作台」开始：" + r.what + "：" + title + "。进展在那个工作区的任务里看，做完我会告诉你。"}); err != nil {
				return fmt.Errorf("bots.post 开工通知：%v", err)
			}
		}
		return post(map[string]any{"id": "own-line", "kind": "message", "text": ownLine})
	}(), "")
	reload()

	// 3. 阿桂 at work comes first.
	var second []string
	err = wait("阿桂排到侧栏最前", 30*time.Second, func() bool {
		var names []string
		for _, ct := range s.sidebarBots() {
			names = append(names, ct.Name)
		}
		second = names
		return len(names) >= 2 && names[0] == "阿桂"
	})
	fatal("阿桂有活在跑，侧栏把它排到最前，老周和自带的 bot 都在它后面", err, strings.Join(second, "、"))

	// 4. The conversation: one card for the work, the lines it replaces
	// gone, the bot's other line kept.
	s.mu.Lock()
	ct, ok := s.contact(botPage(home, "agui"))
	if ok {
		s.openBotHistory(ct)
		// The rail lists the bot's cards by title too; closed, the title on
		// screen is the conversation's.
		s.botChatState(botPage(home, "agui")).rail = "closed"
	}
	s.mu.Unlock()
	if !ok {
		fatal("打开阿桂的对话", fmt.Errorf("没有阿桂这个联系人"), "")
	}
	err = wait("对话里的进度卡片", 30*time.Second, func() bool {
		return countExact(title) == 1 && onScreen("编码 1 次 · 审查 1 次") && onScreen(ownLine)
	})
	if err == nil {
		for _, gone := range []string{"组织 · 阿桂 · Issue 方案已通过", "已在工作区「辅导员工作台」开始", "这件事我在"} {
			if onScreen(gone) {
				err = fmt.Errorf("屏幕上还有被卡片替掉的「%s」", gone)
				break
			}
		}
	}
	if err == nil {
		for _, step := range []string{"方案通过", "编码", "开 PR", "组织评审", "完成", "打开任务", "看方案", "在看板里看"} {
			if !hasExact(tt, step) {
				err = fmt.Errorf("卡片上没有「%s」", step)
				break
			}
		}
	}
	var stage flowStage
	if err == nil {
		s.mu.Lock()
		conv, cerr := a.Chats.Get(home, "agui")
		flows, of := s.botFlows(ct, conv.Messages)
		linked := 0
		for _, f := range of {
			if f >= 0 {
				linked++
			}
		}
		switch {
		case cerr != nil:
			err = cerr
		case len(flows) != 1 || flows[0].card == nil || flows[0].card.ID != cardID:
			err = fmt.Errorf("对话连出 %d 件活：%+v", len(flows), flows)
		case linked != len(conv.Messages)-1:
			err = fmt.Errorf("%d 条消息里连到这件活的是 %d 条，应当只有阿桂那句别的不算", len(conv.Messages), linked)
		default:
			stage = stageOf(&flows[0])
			if stage.at != 1 || stage.m != markRun {
				err = fmt.Errorf("卡片停在第 %d 步「%s」，不是编码 · 进行中", stage.at, stage.word)
			}
		}
		s.mu.Unlock()
	}
	shot("01-flow-running")
	fatal("对话里这件活只剩一张进度卡片，停在「编码」、写着编码 1 次 · 审查 1 次；方案卡片、设备那句和两条开工通知不再各占一行；阿桂说的别的话照旧", err, "")

	// While the work goes on, a light runs round the card's edge
	// (2026-12-21), read from the frame, not from the code that draws it:
	// lit points on the edge, elsewhere a second later; with less motion
	// asked for, the whole edge lit and still.
	s.mu.Lock()
	ap, _ := s.extensionAppearance()
	s.mu.Unlock()
	lit := lookFor(ap, false).pal.running
	var edge image.Rectangle
	litNow := func() []image.Point {
		tt.Frame()
		r, ok := tt.Find(title)
		if !ok {
			return nil
		}
		var pts []image.Point
		pts, edge = edgeLight(tt.Image(), r, lit)
		return pts
	}
	a1 := litNow()
	tt.Advance(time.Second)
	a2 := litNow()
	var b1, b2 []image.Point
	switch {
	case len(a1) < 20 || len(a2) < 20:
		err = fmt.Errorf("卡片边上亮的点只有 %d、%d 个", len(a1), len(a2))
	case pointDist(centroid(a1), centroid(a2)) < 8:
		err = fmt.Errorf("隔一秒光还在原处：%v → %v", centroid(a1), centroid(a2))
	}
	shot("01b-flow-beam")
	if err == nil {
		tt.SetPreferences(ui.Preferences{ReduceMotion: true})
		b1 = litNow()
		tt.Advance(time.Second)
		b2 = litNow()
		shot("01c-flow-beam-still")
		tt.SetPreferences(ui.Preferences{})
		tt.SetDark(true)
		shot("01d-flow-beam-dark")
		tt.SetDark(false)
		if len(b1) <= len(a1) || !slices.Equal(b1, b2) {
			err = fmt.Errorf("少动画时边上亮 %d、%d 个点（动着时 %d 个），应当整圈亮着、不动", len(b1), len(b2), len(a1))
		}
	}
	fatal("干活中的卡片边上有一道光绕着走，一秒后换了位置；系统要少动画时整圈静静亮着", err,
		fmt.Sprintf("亮点 %d → %d，中心 %v → %v；少动画 %d / %d", len(a1), len(a2), centroid(a1), centroid(a2), len(b1), len(b2)))

	// 5. The plan opens in the pane beside the conversation (2026-12-21),
	// not on the card, and closes from the card or the pane's head; its
	// task opens.
	chat := s.botChatState(botPage(home, "agui"))
	// Called in wait's conditions, which hold s.mu.
	inPane := func(kind string) bool { return chat.showing(cardID, kind) }
	planOpen := func() bool {
		return onScreen("导出当前筛选条件下的全部记录") && hasExact(tt, "收起方案") && hasExact(tt, "方案") &&
			countExact(title) == 2 && inPane(flowDetailPlan)
	}
	planShut := func() bool {
		return !onScreen("导出当前筛选条件下的全部记录") && hasExact(tt, "看方案") && chat.rail == "closed"
	}
	err = tt.Click("看方案")
	if err == nil {
		err = wait("方案在右栏打开", 10*time.Second, planOpen)
	}
	shot("02-flow-plan")
	if err == nil {
		err = tt.Click("收起方案")
	}
	if err == nil {
		err = wait("卡片上收起方案", 10*time.Second, planShut)
	}
	if err == nil {
		err = tt.Click("看方案")
	}
	if err == nil {
		err = wait("方案再打开", 10*time.Second, planOpen)
	}
	// The new-message notice hangs over the pane's head: put it away, as
	// a person would, before reaching for the pane's close.
	for i := 0; err == nil && i < 5 && onScreen("发来新消息"); i++ {
		err = tt.Click("关闭")
		tt.Advance(50 * time.Millisecond)
		tt.Frame()
	}
	if err == nil {
		err = tt.Click("关闭方案")
	}
	if err == nil {
		err = wait("右栏顶上关掉方案", 10*time.Second, planShut)
	}
	fatal("点「看方案」在右侧栏打开通过的方案（对话里卡片照旧，标题在卡片和右栏各一次），卡片上「收起方案」或右栏顶上的关闭都能收回，右栏回到原来的样子", err, "")
	err = tt.Click("打开任务")
	if err == nil {
		err = wait("打开最近一个执行者的任务", 10*time.Second, func() bool {
			v := s.views[ws.ID]
			return v != nil && len(sids) == 2 && v.current == sids[1]
		})
	}
	fatal("点「打开任务」打开它最近的执行者任务（审查那个）", err, "")
	s.mu.Lock()
	s.openBotHistory(ct)
	s.mu.Unlock()

	// 6. The engine reports the pull request opened, waiting on review.
	review := true
	pr := json.RawMessage(`{"kind":"pr","summary":"PR #13","url":"` + prURL + `"}`)
	update := sidecar.CardUpdate{ID: cardID, State: board.Waiting, Review: &review, Deliverable: pr}
	alertsBefore := len(a.RecentAlerts())
	_, err = a.Sidecars.Services.Bots.UpdateCard(ctx, dailySource, update)
	if err == nil {
		// The engine reports it again on its next round: said once.
		_, err = a.Sidecars.Services.Bots.UpdateCard(ctx, dailySource, update)
	}
	var said []string
	if err == nil {
		conv, _ := a.Chats.Get(home, "agui")
		for _, m := range conv.Messages {
			if strings.HasPrefix(m.ID, "card-"+cardID+"-") {
				said = append(said, m.Text)
			}
		}
		var alerts []string
		for _, al := range a.RecentAlerts()[:len(a.RecentAlerts())-alertsBefore] {
			if strings.Contains(al.Message, title) {
				alerts = append(alerts, al.Kind+" "+al.Message)
			}
		}
		want := "「" + title + "」做好了，已开 PR：" + prURL + "，等组织评审。"
		switch {
		case len(said) != 1 || said[0] != want:
			err = fmt.Errorf("阿桂在对话里说的是 %q，要的是一句 %q", said, want)
		case len(alerts) != 1 || !strings.HasPrefix(alerts[0], mesh.AlertDone+" "):
			err = fmt.Errorf("提醒是 %q，要的是一条做好了的提醒", alerts)
		}
	}
	fatal("开出 PR 等组织评审：阿桂在对话里说一句做好了、附 PR 链接，桌面提醒一次；引擎重复上报不再说第二遍", err, strings.Join(said, " / "))
	reload()
	err = wait("卡片走到组织评审", 30*time.Second, func() bool {
		return countExact(title) == 1 && hasExact(tt, wordInReview) && hasExact(tt, "合并") && hasExact(tt, "要求修改") && hasExact(tt, "看改动") &&
			onScreen("做好了，已开 PR")
	})
	if err == nil && (hasExact(tt, "查看 PR") || hasExact(tt, "去评审") || hasExact(tt, wordWaits)) {
		err = fmt.Errorf("等评审的卡片上还有「查看 PR」「去评审」或「%s」：%v", wordWaits, tt.Texts())
	}
	if err == nil {
		s.mu.Lock()
		conv, _ := a.Chats.Get(home, "agui")
		flows, _ := s.botFlows(ct, conv.Messages)
		if len(flows) != 1 {
			err = fmt.Errorf("对话连出 %d 件活", len(flows))
		} else if stage = stageOf(&flows[0]); stage.at != 3 || stage.word != wordInReview {
			err = fmt.Errorf("卡片停在第 %d 步「%s」，不是组织评审 · %s", stage.at, stage.word, wordInReview)
		}
		s.mu.Unlock()
	}
	if err == nil {
		if pts := litNow(); len(pts) > 2 {
			err = fmt.Errorf("等评审的卡片边上还亮着 %d 个点（%v…，边 %v）：光只在干活时有", len(pts), pts[:8], edge)
		}
	}
	shot("03-flow-review")
	fatal("进度卡片挪到最新一行：走到「组织评审」、写「"+wordInReview+"」，评审就在卡片上：「合并」「要求修改」「看改动」（不再有跳到网页的「去评审」「查看 PR」），带阿桂那句做好了；轮到评审，边上的光熄了", err, "")

	// The review is done on the card (2026-12-21), never in a browser: 合并
	// asks once more, 要求修改 opens a box for what to change, and 看改动
	// asks the 连廊 plugin, which this test leaves out (e2e/orgcode_test.go
	// has it), so the card says why it cannot.
	opened := len(tt.OpenedURLs())
	err = tt.Click("合并")
	if err == nil {
		err = wait("合并要再确认一次", 10*time.Second, func() bool {
			return hasExact(tt, "确认合并") && hasExact(tt, "取消") && onScreen("合并后连廊把这个 Issue 记为完成") && !hasExact(tt, "要求修改")
		})
	}
	shot("03c-flow-merge-confirm")
	if err == nil {
		err = tt.Click("取消")
	}
	if err == nil {
		err = wait("取消合并", 10*time.Second, func() bool { return hasExact(tt, "合并") && !hasExact(tt, "确认合并") })
	}
	fatal("点「合并」先问一次（「确认合并」「取消」，说明合并后 Issue 记为完成），「取消」回到原样", err, "")
	err = tt.Click("要求修改")
	if err == nil {
		err = wait("修改意见的输入框", 10*time.Second, func() bool { return hasExact(tt, "修改意见") && hasExact(tt, "发回修改") })
	}
	if err == nil {
		err = tt.Click("修改意见")
	}
	if err == nil {
		tt.Type("导出按钮的文案改成「导出当前筛选」")
		err = tt.Click("发回修改")
	}
	if err == nil {
		// Sent to the 连廊 plugin, which is not here: the card says so and
		// keeps what was written.
		err = wait("发回修改说为什么不行", 10*time.Second, func() bool { return onScreen("连廊插件") && hasExact(tt, "发回修改") })
	}
	if err == nil {
		s.mu.Lock()
		text := s.botChatState(botPage(home, "agui")).flowReviews[cardID].text
		s.mu.Unlock()
		if text != "导出按钮的文案改成「导出当前筛选」" {
			err = fmt.Errorf("没发出去的修改意见变成了 %q", text)
		}
	}
	shot("03d-flow-changes")
	if err == nil {
		err = tt.Click("取消")
	}
	if err == nil {
		err = wait("收起输入框", 10*time.Second, func() bool { return !hasExact(tt, "发回修改") })
	}
	fatal("点「要求修改」在卡片上展开写修改意见的框，写好点「发回修改」交给连廊插件（这里没装，卡片上说原因、写的话留着），「取消」收起", err, "")
	err = tt.Click("看改动")
	if err == nil {
		err = wait("看改动在右栏说为什么不行", 10*time.Second, func() bool {
			r := chat.flowReviews[cardID]
			why := r != nil && strings.Contains(r.diffErr, "连廊插件")
			return why && inPane(flowDetailDiff) && hasExact(tt, "PR 改动") && hasExact(tt, "重试") && hasExact(tt, "收起改动")
		})
	}
	shot("03e-flow-diff-unavailable")
	fatal("点「看改动」在右侧栏读 PR 的差异，不挤在对话的卡片里；没装连廊插件时右栏说原因、给「重试」", err, prURL)

	// How a read diff lays out in the pane: the 连廊 plugin is not here, so
	// the answer it gives (e2e/orgcode_test.go) is put in its place. The
	// files are a tree, single-child folders one row; the first file's diff
	// shows beside it, a click shows another's, a folder closes.
	s.mu.Lock()
	r := chat.flowReviews[cardID]
	r.diffErr, r.loaded, r.truncated = "", true, false
	r.files = worktree.ParseGitDiff(flowSampleDiff)
	s.mu.Unlock()
	const controller, jsp, javaDir = "WorkRecordController.java", "list.jsp", "java/com/guoxinqitong/workrecord"
	err = wait("右栏把 PR 的文件排成树，先显示第一个文件的差异", 10*time.Second, func() bool {
		for _, row := range []string{"src/main", javaDir, "webapp/workrecord", controller, jsp} {
			if !hasExact(tt, row) {
				return false
			}
		}
		// A row names its file and its change's letter; the lines it
		// gained are in the chosen file's head, so list.jsp's +1 is not up.
		return onScreen("2 个文件") && onScreen("receiptStatusFilter") && !onScreen(`id="export"`) && !onScreen("src/main/java/com/guoxinqitong/workrecord/"+controller) &&
			!hasExact(tt, "+1")
	})
	if err == nil {
		// Two columns: the chosen file's head stands right of the tree and
		// above its last row, not under the whole tree.
		top, _ := tt.Find("src/main")
		last, _ := tt.Find(jsp)
		dir, ok := tt.Find("src/main/java/com/guoxinqitong/workrecord")
		switch {
		case !ok:
			err = fmt.Errorf("没看到所选文件的目录：%v", tt.Texts())
		case dir.X < top.X+top.W || dir.Y > last.Y:
			err = fmt.Errorf("文件树（%v … %v）和所选文件（%v）不是左右两列", top, last, dir)
		case hasExact(tt, "方案通过") || !hasExact(tt, "组织评审"):
			// The pane took the conversation's room: the card's steps
			// keep only the name of the one it is on.
			err = fmt.Errorf("对话挤窄后卡片的步骤没收起名字：%v", tt.Texts())
		}
	}
	shot("03e2-flow-diff-tree")
	if err == nil {
		err = tt.Click(jsp)
	}
	if err == nil {
		err = wait("点另一个文件看它的差异", 10*time.Second, func() bool {
			return onScreen(`id="export"`) && !onScreen("receiptStatusFilter") && chat.flowReviews[cardID].sel == "src/main/webapp/workrecord/"+jsp && countExact("+1") == 1
		})
	}
	shot("03e3-flow-diff-tree-file")
	if err == nil {
		err = tt.Click(javaDir)
	}
	if err == nil {
		err = wait("收起文件夹", 10*time.Second, func() bool { return !hasExact(tt, controller) && hasExact(tt, jsp) })
	}
	if err == nil {
		err = tt.Click(javaDir)
	}
	if err == nil {
		err = wait("再展开文件夹", 10*time.Second, func() bool { return hasExact(tt, controller) })
	}
	fatal("右栏分两列：左边 PR 的文件树（只有一个子文件夹的连成一行，如 src/main；行里只有文件名和改动字母，行数在右边文件头），右边所选文件的差异，对话被挤窄时卡片步骤只留当前一步的名字；先显示第一个文件，点哪个文件看哪个，文件夹能收起展开", err, "")

	err = tt.Click("收起改动")
	if err == nil {
		err = wait("收起改动", 10*time.Second, func() bool {
			return !inPane(flowDetailDiff) && !hasExact(tt, "PR 改动") && hasExact(tt, "看改动") && hasExact(tt, "方案通过")
		})
	}
	if err == nil && len(tt.OpenedURLs()) != opened {
		err = fmt.Errorf("评审时打开了网页 %q", tt.OpenedURLs()[opened:])
	}
	fatal("「收起改动」关掉右栏、卡片的步骤名字都回来；整个评审没有打开任何网页", err, prURL)

	// The bot's settings list the card among its work as waiting on the
	// review, not on the user.
	s.mu.Lock()
	s.botChatState(botPage(home, "agui")).rail = "settings"
	s.mu.Unlock()
	err = wait("设定里的手上的任务", 10*time.Second, func() bool {
		return hasExact(tt, "手上的任务") && countExact(title) > 1
	})
	if err == nil {
		switch {
		case countExact(wordInReview) != 2:
			err = fmt.Errorf("「%s」出现 %d 次，要的是卡片和设定里的那一行各一次：%v", wordInReview, countExact(wordInReview), tt.Texts())
		case hasExact(tt, wordWaits):
			err = fmt.Errorf("屏幕上有「%s」：%v", wordWaits, tt.Texts())
		}
	}
	shot("03b-flow-review-rail")
	s.mu.Lock()
	s.botChatState(botPage(home, "agui")).rail = "closed"
	s.mu.Unlock()
	fatal("阿桂的设定里「手上的任务」把这件活写成「"+wordInReview+"」，不是「"+wordWaits+"」", err, "")

	// 6b. Changes asked in review (2026-12-21): the card works again with
	// its pull request open, so its steps keep 开 PR ticked and say 返工中,
	// never back at 编码 as if no pull request were opened.
	reviewing := false
	_, err = a.Sidecars.Services.Bots.UpdateCard(ctx, dailySource, sidecar.CardUpdate{ID: cardID, State: board.Running, Review: &reviewing})
	if err == nil {
		reload()
		err = wait("返工中的卡片", 30*time.Second, func() bool { return countExact(title) == 1 && hasExact(tt, wordRework) })
	}
	if err == nil {
		s.mu.Lock()
		conv, _ := a.Chats.Get(home, "agui")
		flows, _ := s.botFlows(ct, conv.Messages)
		if len(flows) != 1 {
			err = fmt.Errorf("对话连出 %d 件活", len(flows))
		} else if stage = stageOf(&flows[0]); stage.at != 3 || stage.word != wordRework {
			err = fmt.Errorf("卡片停在第 %d 步「%s」，不是组织评审 · %s", stage.at, stage.word, wordRework)
		}
		s.mu.Unlock()
	}
	shot("03f-flow-rework")
	fatal("评审要求修改后卡片重新干活：PR 已开，进度停在「组织评审」、写「"+wordRework+"」，不退回「编码」", err, "")

	// A question in that round is mirrored on the organisation's ticket,
	// whose detail is still the plan: 查看请求 shows the question and where
	// to answer it, and an answer typed there goes back to the conversation.
	ask := "主理停下了：没看到别的修改意见，把意见原文贴过来，我马上继续处理。"
	_, err = a.Sidecars.Services.Bots.UpdateCard(ctx, dailySource, sidecar.CardUpdate{ID: cardID, State: board.Waiting, Question: &ask, Review: &reviewing})
	ticket := app.PanelTask{Plugin: dailySource, PanelTask: sidecar.PanelTask{ID: "tkt-export", Title: title, State: "waiting", Origin: "daily",
		Executor: "bot:agui", Detail: "**执行方案**\n\n只在工单详情里的方案原文。",
		Actions:  []sidecar.PanelAction{{ID: "cancel", Label: "取消", Style: "danger"}},
		Attempts: []sidecar.PanelAttempt{{ID: "run-1", Attempt: 1, State: "running", Executor: "bot:agui", Summary: ask}}}}
	s.mu.Lock()
	s.panelTasks = func() []app.PanelTask { return []app.PanelTask{ticket} }
	s.mu.Unlock()
	if err == nil {
		reload()
		err = wait("查看请求", 30*time.Second, func() bool { return hasExact(tt, "查看请求") })
	}
	if err == nil {
		err = tt.Click("查看请求")
	}
	hint := "在下面的输入框回复阿桂，它接着做"
	if err == nil {
		err = wait("请求页写出要定的事", 10*time.Second, func() bool {
			return hasExact(tt, "返回对话") && onScreen(ask) && onScreen(hint)
		})
	}
	if err == nil && onScreen("只在工单详情里的方案原文") {
		err = fmt.Errorf("请求页还在写方案原文：%v", tt.Texts())
	}
	shot("03g-flow-request")
	if err == nil {
		err = tt.Click("消息")
	}
	if err == nil {
		tt.Type("没有别的意见，就是评审里那一条。")
		tt.Key(0, ui.KeyEnter)
		err = wait("回到对话", 10*time.Second, func() bool {
			return s.botChatState(botPage(home, "agui")).review == nil && !hasExact(tt, "返回对话")
		})
	}
	s.mu.Lock()
	s.panelTasks = nil
	s.mu.Unlock()
	fatal("返工里主理停下问人：「查看请求」页写的是要定的事（不是方案原文）和「"+hint+"」，在下面输入框回复后回到对话", err, "")

	// 7. The organisation's review passes.
	_, err = a.Sidecars.Services.Bots.UpdateCard(ctx, dailySource, sidecar.CardUpdate{ID: cardID, State: board.Done})
	if err == nil {
		reload()
		err = wait("卡片完成", 30*time.Second, func() bool {
			return countExact(title) == 1 && hasExact(tt, wordDone) && onScreen("组织评审通过，完成了")
		})
	}
	if err == nil {
		s.mu.Lock()
		conv, _ := a.Chats.Get(home, "agui")
		flows, _ := s.botFlows(ct, conv.Messages)
		if len(flows) != 1 {
			err = fmt.Errorf("对话连出 %d 件活", len(flows))
		} else if stage = stageOf(&flows[0]); stage.at != len(stage.steps) || stage.m != markDone {
			err = fmt.Errorf("卡片停在第 %d 步「%s」，不是全部完成", stage.at, stage.word)
		}
		s.mu.Unlock()
	}
	shot("04-flow-done")
	fatal("组织评审通过：卡片五步全勾上、写「已完成」，阿桂说一句完成了", err, "")
}

// edgeLight is where the card around the text at r is lit in col on its
// edge in a frame: points of a band 4 DIPs either side of its border, the
// border found from beside the text out to the first pixel unlike the
// card's ground; a point is lit when nearer col than that ground and well
// off it.
func edgeLight(img *image.RGBA, r ui.Rect, col ui.Color) ([]image.Point, image.Rectangle) {
	s := float32(img.Bounds().Dx()) / 1280
	px := func(v float32) int { return int(v * s) }
	dist := func(a, b color.RGBA) int {
		d := func(x, y uint8) int { return max(int(x), int(y)) - min(int(x), int(y)) }
		return d(a.R, b.R) + d(a.G, b.G) + d(a.B, b.B)
	}
	x0, ym := px(r.X-4), px(r.Y+r.H/2)
	ground := img.RGBAAt(x0, ym)
	same := func(x, y int) bool {
		return image.Pt(x, y).In(img.Bounds()) && dist(img.RGBAAt(x, y), ground) < 12
	}
	left, top := x0, px(r.Y-2)
	for same(left-1, ym) {
		left--
	}
	for same(x0, top-1) {
		top--
	}
	// Right along the foot's padding: a toast over the card's top right
	// casts its shadow into the head's.
	right, bottom := x0, ym
	for same(x0, bottom+1) {
		bottom++
	}
	for same(right+1, bottom-px(4)) {
		right++
	}
	left, top, right, bottom = left-1, top-1, right+1, bottom+1
	c := color.RGBA{col.R, col.G, col.B, 255}
	seen := map[image.Point]bool{}
	var pts []image.Point
	add := func(x, y int) {
		pt := image.Pt(x, y)
		if !pt.In(img.Bounds()) || seen[pt] {
			return
		}
		seen[pt] = true
		if p := img.RGBAAt(x, y); dist(p, c) < dist(p, ground) && dist(p, ground) > 48 {
			pts = append(pts, pt)
		}
	}
	b := px(4)
	for x := left - b; x <= right+b; x++ {
		for d := -b; d <= b; d++ {
			add(x, top+d)
			add(x, bottom+d)
		}
	}
	for y := top - b; y <= bottom+b; y++ {
		for d := -b; d <= b; d++ {
			add(left+d, y)
			add(right+d, y)
		}
	}
	return pts, image.Rect(left, top, right, bottom)
}

// centroid is the middle of pts.
func centroid(pts []image.Point) image.Point {
	var sum image.Point
	for _, p := range pts {
		sum = sum.Add(p)
	}
	return sum.Div(max(len(pts), 1))
}

// pointDist is how far apart a and b are, across and down together.
func pointDist(a, b image.Point) int {
	d := a.Sub(b)
	return max(d.X, -d.X) + max(d.Y, -d.Y)
}

// flowSampleDiff stands for a pull request's diff as the 连廊 plugin hands
// it over.
const flowSampleDiff = `diff --git a/src/main/java/com/guoxinqitong/workrecord/WorkRecordController.java b/src/main/java/com/guoxinqitong/workrecord/WorkRecordController.java
index 1111111..2222222 100644
--- a/src/main/java/com/guoxinqitong/workrecord/WorkRecordController.java
+++ b/src/main/java/com/guoxinqitong/workrecord/WorkRecordController.java
@@ -10,7 +10,8 @@ public class WorkRecordController {
     public void export(HttpServletRequest req) {
-        List<Record> rows = service.all();
+        String status = receiptStatusFilter(req.getParameter("status"));
+        List<Record> rows = service.byStatus(status);
         excel.write(rows);
     }
 }
diff --git a/src/main/webapp/workrecord/list.jsp b/src/main/webapp/workrecord/list.jsp
index 3333333..4444444 100644
--- a/src/main/webapp/workrecord/list.jsp
+++ b/src/main/webapp/workrecord/list.jsp
@@ -1,3 +1,4 @@
 <div class="toolbar">
+  <button id="export">导出 Excel</button>
 </div>
`
