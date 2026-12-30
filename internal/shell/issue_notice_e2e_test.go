//go:build e2e && !windows

package shell

// 组织的一件 Issue 走到同一个节点，系统通知只弹一条，由最贴近的那一方来发，
// end to end with a real Index and a scripted model.
//
// The messages, cards and panel rows of one Issue come in the order and at
// the distances recorded on 2026-12-20 (an Issue of the todo app, taken by
// 阿桂), through the host's own handlers: inbox.post (Shell.Inbox), bots.post,
// tasks.upsert and cards.update, as the daily plugin calls them. 阿桂's card
// has a real hand: its executor runs in Index on the scripted model. The app
// and the window read one clock, which the test moves between the nodes as
// the hours passed there. What is counted is what the window hands to the
// system (Shell.DesktopNotify) and what 通知记录 keeps.
//
// Ways this could pass while the product is wrong, each checked:
//   - a node tells nobody: every node must give exactly one notification,
//     not at most one, and it names the Issue or the bot;
//   - the wrong side tells: from the card on it must be 阿桂's;
//   - the messages are dropped with their notification: all of them must be
//     in 阿桂's and Index's conversations, and count as unread;
//   - Index's words that no card tells are swallowed: said alone next to a
//     working card they must reach the person after the hold, and an Issue
//     no bot has (no card) is told by Index at once;
//   - something to click is swallowed: a card with buttons that comes right
//     after 阿桂 told a node must still notify, and so must a plan waiting
//     for 开工 after the receipt;
//   - the card and the panel both ask the same question: one notification;
//   - two different Issues at once are taken for one: each tells its own;
//   - a click goes nowhere: the receipt's opens 阿桂's conversation.
//
// The start the main bot approves (主 Bot 代审) and the card the engine makes
// need the real plugins: e2e/orgcode_memberbot_test.go counts those.
//
// Needs ALCOVE_E2E_NODE, ALCOVE_E2E_INDEX_BIN and ALCOVE_RUNTIME_MODULES
// (absolute paths). Writes e2e/report/issue-notice.md; with ALCOVE_SCREENS
// set, screenshots there too.

import (
	"context"
	"encoding/json"
	"fmt"
	"image/png"
	"os"
	"path/filepath"
	"runtime"
	"slices"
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
)

type issueNoticeReport struct {
	t     *testing.T
	lines []string
}

func (r *issueNoticeReport) node(name string, want int, got []DesktopNotification, err error) {
	r.t.Helper()
	var said []string
	for _, n := range got {
		said = append(said, "["+n.Title+"] "+strings.TrimSpace(n.Subtitle+" "+n.Body))
	}
	if err == nil && len(got) != want {
		err = fmt.Errorf("弹了 %d 条，要 %d 条", len(got), want)
	}
	status := "PASS"
	if err != nil {
		status = "FAIL " + err.Error()
		r.t.Errorf("%s: %v：%s", name, err, strings.Join(said, " ‖ "))
	}
	clean := func(s string) string { return strings.NewReplacer("|", "/", "\n", " ").Replace(s) }
	r.lines = append(r.lines, fmt.Sprintf("| %s | %d | %s | %s |", name, len(got), clean(strings.Join(said, "；")), clean(status)))
}

func (r *issueNoticeReport) write() {
	dir := os.Getenv("ALCOVE_E2E_REPORT_DIR")
	if dir == "" {
		dir = filepath.Join("..", "..", "e2e", "report")
	}
	env := fmt.Sprintf("%s/%s · %s\n\n复现：`ALCOVE_E2E_NODE=… ALCOVE_E2E_INDEX_BIN=… ALCOVE_RUNTIME_MODULES=… go test -tags e2e ./internal/shell -run '^TestIssueNoticesEndToEnd$' -count=1 -v`（三个路径写绝对路径）。真实 Index 运行时，模型是假模型；消息、卡片和面板按 2026-12-20 记录的顺序与间隔走宿主的 inbox.post、bots.post、tasks.upsert、cards.update；数的是交给系统的通知。", runtime.GOOS, runtime.GOARCH, time.Now().UTC().Format(time.RFC3339))
	body := "# 组织 Issue 的系统通知：每个节点一条\n\n" + env + "\n\n| 节点 | 系统通知条数 | 通知内容 | 结果 |\n| --- | --- | --- | --- |\n" + strings.Join(r.lines, "\n") + "\n"
	if err := os.WriteFile(filepath.Join(dir, "issue-notice.md"), []byte(body), 0o644); err != nil {
		r.t.Log(err)
	}
}

func TestIssueNoticesEndToEnd(t *testing.T) {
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
	rep := &issueNoticeReport{t: t}
	defer rep.write()

	model, err := fakemodel.Start(0)
	if err != nil {
		t.Fatal(err)
	}
	defer model.Close()
	model.Respond = func([]byte) (*fakemodel.ToolCall, string) { return nil, "筛选加好了。" }

	// The hold is what a message of Index's waits for the card; here the
	// card follows within a frame or two.
	const hold = 1500 * time.Millisecond
	issueHold = hold

	var ahead atomic.Int64
	clock := func() time.Time { return time.Now().Add(time.Duration(ahead.Load())) }
	pass := func(d time.Duration) { ahead.Add(int64(d)) }
	cfg.Clock = clock
	s := New(nil)
	s.clock = clock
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
	dir := filepath.Join(work, "todo")
	os.MkdirAll(dir, 0o755)
	ws, err := a.Workspaces.Create("待办", dir)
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

	var mu sync.Mutex
	var told []DesktopNotification
	s.Active = func() bool { return false } // the window is in the background
	s.DesktopNotify = func(req DesktopNotification) error {
		mu.Lock()
		told = append(told, req)
		mu.Unlock()
		return nil
	}
	s.Load()
	// No daily sidecar runs here, so the host greys its tasks as offline;
	// the window reads them as from a running one.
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
	tt := ui.NewTester(s.View, 1280, 900)
	frame := func() { tt.Advance(50 * time.Millisecond); tt.Frame() }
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
	until := func(what string, cond func() bool) {
		t.Helper()
		for deadline := time.Now().Add(30 * time.Second); ; time.Sleep(20 * time.Millisecond) {
			frame()
			s.mu.Lock()
			ok := cond()
			s.mu.Unlock()
			if ok {
				return
			}
			if time.Now().After(deadline) {
				t.Fatalf("等「%s」超时；界面：%v", what, tt.Texts())
			}
		}
	}
	// node runs one node of an Issue and gives what reached the system.
	// Nothing more can come once the hold of the last message is over.
	node := func(run func()) []DesktopNotification {
		t.Helper()
		mu.Lock()
		told = nil
		mu.Unlock()
		run()
		for end := time.Now().Add(hold + 700*time.Millisecond); time.Now().Before(end); time.Sleep(30 * time.Millisecond) {
			frame()
		}
		mu.Lock()
		defer mu.Unlock()
		return slices.Clone(told)
	}

	const issueID, title = "7076eac0", "待办列表加「本周到期」筛选"
	issue := func(id, title, step string) map[string]any {
		m := map[string]any{"id": id}
		if title != "" {
			m["title"] = title
		}
		if step != "" {
			m["step"] = step
		}
		return m
	}
	var aguiSaid, indexSaid []string
	// index is inbox.post: a message in Index's conversation.
	index := func(item map[string]any) {
		t.Helper()
		raw, _ := json.Marshal(item)
		if err := s.Inbox(dailySource, raw); err != nil {
			t.Fatal(err)
		}
		id := item["id"].(string)
		indexSaid = append(indexSaid, id)
		until("Index 的对话里有 "+id, func() bool { c := s.chats[dailySource]; return c != nil && c.byID[id] != nil })
	}
	// says is how the cloister plugin has Index pass on an organisation
	// message: a card titled 组织.
	says := func(id, text string, about map[string]any) {
		t.Helper()
		index(map[string]any{"id": "org-msg-" + id, "kind": "card", "card": map[string]any{"title": "组织", "body": text, "actions": []any{}}, "issue": about})
	}
	// agui is bots.post: a message in 阿桂's conversation.
	agui := func(item map[string]any) {
		t.Helper()
		raw, _ := json.Marshal(item)
		if err := a.Sidecars.Services.Bots.Post(ctx, dailySource, "agui", raw); err != nil {
			t.Fatal(err)
		}
		aguiSaid = append(aguiSaid, item["id"].(string))
	}
	receipt := func(trigger string, about map[string]any) map[string]any {
		return map[string]any{"id": "org-issue-plan-" + trigger, "kind": "card", "issue": about, "card": map[string]any{
			"title": "组织 · 收到新 Issue", "body": "组织把 Issue「" + about["title"].(string) + "」交给了阿桂（仓库 rc001/gxqt-todo）。", "actions": []any{}}}
	}
	row := func(t2 map[string]any) {
		t.Helper()
		raw, _ := json.Marshal(t2)
		var p sidecar.PanelTask
		if err := json.Unmarshal(raw, &p); err != nil {
			t.Fatal(err)
		}
		if err := a.Sidecars.Services.UpsertTask(dailySource, p); err != nil {
			t.Fatal(err)
		}
	}
	ticket := func(id, title, state, executor string, about map[string]any, actions ...any) map[string]any {
		return map[string]any{"id": id, "title": title, "state": state, "origin": "daily", "executor": executor, "issue": about, "actions": actions}
	}
	card := func(u sidecar.CardUpdate) {
		t.Helper()
		if _, err := a.Sidecars.Services.Bots.UpdateCard(ctx, dailySource, u); err != nil {
			t.Fatal(err)
		}
		until("看板读到卡片 "+u.ID, func() bool {
			return slices.ContainsFunc(s.bots.board, func(it app.BoardItem) bool { return it.ID == u.ID && it.State == u.State })
		})
	}
	yes, question := true, "一周从哪天开始算？"
	pr := json.RawMessage(`{"kind":"pr","summary":"PR #24","url":"https://gitea.example/rc001/gxqt-todo/pulls/24"}`)
	byAgui := func(got []DesktopNotification) error {
		for _, n := range got {
			if !strings.HasPrefix(n.Title, "阿桂 · "+title) {
				return fmt.Errorf("不是阿桂发的：%q", n.Title)
			}
		}
		return nil
	}

	// 1. 接单: the receipt, Index's 已接单, the row, the card and its start.
	const cardID, run = "card-b98972f5332c", "code-5f2a-owner"
	got := node(func() {
		agui(receipt("trg_project_1", issue(issueID, title, "received")))
		row(ticket("tkt-1", title, "planning", "", issue(issueID, title, "")))
		pass(4 * time.Second)
		says("ack-1", "已接单：「"+title+"」，我先拟方案。", issue(issueID, "", "accepted"))
		pass(70 * time.Second)
		row(ticket("tkt-1", title, "queued", "bot:agui", issue(issueID, title, "")))
		now := clock().UTC()
		// Kept as the user's Index's card: an organisation's needs its
		// repository's workspace, whose plugin this test leaves out.
		if _, err := a.Board.Put(board.Card{ID: cardID, Title: title, Assignee: "agui", Home: home, Origin: "index", WorkspaceID: ws.ID, Device: home,
			State: board.Running, Delivered: true, CreatedAt: now, UpdatedAt: now,
			Project: &board.Project{ProjectID: "p-todo", IssueID: issueID, Repo: "rc001/gxqt-todo", TicketID: "tkt-1"}}); err != nil {
			t.Fatal(err)
		}
		if _, err := a.SandboxOpen(ctx, "agui", cardID, home, "本机有工作区", app.HandNeeds{Executors: []string{"index"}}); err != nil {
			t.Fatal(err)
		}
		if _, err := a.CardTaskStart(ctx, "agui", cardID, app.CardTaskRequest{Executor: "index", TaskID: run, Title: "编码：" + title, Brief: "给待办列表加「本周到期」筛选。"}); err != nil {
			t.Fatal(err)
		}
		agui(map[string]any{"id": "task-started-" + run, "kind": "message", "text": "已在工作区「待办」开始：编码：" + title + "。做完我会告诉你。"})
		s.mu.Lock()
		s.loadContacts()
		s.mu.Unlock()
		row(ticket("tkt-1", title, "running", "bot:agui", issue(issueID, title, "")))
		until("看板上有阿桂的卡片", func() bool {
			return slices.ContainsFunc(s.bots.board, func(it app.BoardItem) bool { return it.ID == cardID })
		})
	})
	rep.node("接单", 1, got, byAgui(got))
	if len(got) > 0 && got[0].OnClick != nil {
		got[0].OnClick()
		opened := func() bool {
			s.mu.Lock()
			defer s.mu.Unlock()
			return s.page == botPage(home, "agui")
		}
		for end := time.Now().Add(5 * time.Second); !opened() && time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
			frame()
		}
		if !opened() {
			t.Error("点接单通知没有打开阿桂的对话")
		}
		shot("01-receipt-opens-agui")
		s.mu.Lock()
		s.page = PageTasks
		s.mu.Unlock()
	} else if len(got) > 0 {
		t.Error("接单通知点不开")
	}

	// 2. PR 开好: 阿桂's card, 连廊's 请评审 to the creator, Index's summary.
	delivered := func(n string) {
		card(sidecar.CardUpdate{ID: cardID, State: board.Waiting, Review: &yes, Deliverable: pr})
		row(ticket("tkt-1", title, "running", "bot:agui", issue(issueID, title, "")))
		pass(700 * time.Millisecond)
		says("review-"+n, title+"：请评审", issue(issueID, "", ""))
		pass(12 * time.Second)
		says("reply-"+n, "「"+title+"」的 PR 开好了，等评审。", issue(issueID, "", ""))
	}
	pass(25 * time.Minute)
	got = node(func() { delivered("1") })
	rep.node("PR 开好", 1, got, byAgui(got))

	// 3. 需要修改: 连廊 speaks before the card moves.
	rework := func(n string) {
		says("changes-"+n, title+"：需要修改", issue(issueID, "", ""))
		pass(1400 * time.Millisecond)
		card(sidecar.CardUpdate{ID: cardID, State: board.Running, Review: new(bool)})
		row(ticket("tkt-1", title, "running", "bot:agui", issue(issueID, title, "")))
	}
	pass(9 * time.Minute)
	got = node(func() { rework("1") })
	rep.node("需要修改", 1, got, byAgui(got))

	// 4. 再推送.
	pass(14 * time.Minute)
	got = node(func() { delivered("2") })
	rep.node("再推送", 1, got, byAgui(got))

	// 5. 需要修改 right after the push (a review bot answers within the
	// minute): still a node of its own.
	pass(40 * time.Second)
	got = node(func() { rework("2") })
	rep.node("刚推完 40 秒又要修改", 1, got, byAgui(got))

	// 6. The bot cannot go on: its card and the panel ask the same thing.
	pass(6 * time.Minute)
	got = node(func() {
		row(ticket("tkt-1", title, "waiting", "bot:agui", issue(issueID, title, ""), map[string]any{"id": "gate-1-0", "label": "按周一算"}, map[string]any{"id": "gate-1-1", "label": "按周日算"}))
		card(sidecar.CardUpdate{ID: cardID, State: board.Waiting, Question: &question})
		pass(8 * time.Second)
		says("ask-1", "「"+title+"」要你定一件事：一周从哪天开始算？", issue(issueID, "", ""))
	})
	rep.node("要主人决定", 1, got, nil)

	// 7. Index says something of its own about the Issue while 阿桂 works:
	// no card tells it, so it comes after the hold.
	pass(5 * time.Minute)
	card(sidecar.CardUpdate{ID: cardID, State: board.Running})
	row(ticket("tkt-1", title, "running", "bot:agui", issue(issueID, title, "")))
	pass(5 * time.Minute)
	got = node(func() {
		says("alone-1", "组织把「"+title+"」的截止时间提前到了明天。", issue(issueID, "", ""))
	})
	rep.node("只有 Index 说的事（阿桂没说）", 1, got, nil)

	// 8. 完成, and a moment later a card with a button of the same Issue.
	pass(30 * time.Minute)
	got = node(func() {
		card(sidecar.CardUpdate{ID: cardID, State: board.Done})
		row(ticket("tkt-1", title, "done", "bot:agui", issue(issueID, title, "")))
		pass(700 * time.Millisecond)
		says("done-1", title+"：已完成", issue(issueID, "", ""))
		pass(10 * time.Second)
		says("reply-3", "「"+title+"」合并了。", issue(issueID, "", ""))
	})
	rep.node("完成", 1, got, byAgui(got))
	pass(20 * time.Second)
	got = node(func() {
		index(map[string]any{"id": "org-msg-button-1", "kind": "card", "issue": issue(issueID, "", ""), "card": map[string]any{
			"title": "组织", "body": "要把「" + title + "」写进周报吗？", "actions": []any{map[string]any{"id": "ok", "label": "写进去", "style": "primary"}}}})
	})
	rep.node("刚通知完又来一张要点按钮的卡片", 1, got, nil)

	// 9. An Issue no bot has: Index tells it, each step once.
	const docID, docTitle = "i-docs", "整理接口文档"
	pass(10 * time.Minute)
	got = node(func() {
		index(receipt("trg_project_2", issue(docID, docTitle, "received")))
		pass(3 * time.Second)
		says("ack-2", "已接单：「"+docTitle+"」。", issue(docID, "", "accepted"))
	})
	rep.node("没有 bot 接的 Issue：接单", 1, got, nil)
	pass(20 * time.Minute)
	got = node(func() {
		says("review-9", docTitle+"：请评审", issue(docID, "", ""))
		pass(9 * time.Second)
		says("reply-9", "「"+docTitle+"」整理好了，等评审。", issue(docID, "", ""))
		row(ticket("tkt-2", docTitle, "running", "code", issue(docID, docTitle, "")))
	})
	rep.node("没有 bot 接的 Issue：请评审", 1, got, nil)

	// 10. A plan the person starts themself is a node after the receipt.
	const planID, planTitle = "i-dark", "管理后台加暗色主题"
	pass(10 * time.Minute)
	got = node(func() { agui(receipt("trg_project_3", issue(planID, planTitle, "received"))) })
	rep.node("自己审方案的 Issue：接单", 1, got, nil)
	pass(50 * time.Second)
	got = node(func() {
		row(ticket("tkt-3", planTitle, "awaiting_start", "bot:agui", issue(planID, planTitle, ""), map[string]any{"id": "start", "label": "开工", "style": "primary"}, map[string]any{"id": "return", "label": "退回", "style": "danger"}))
	})
	rep.node("自己审方案的 Issue：等开工", 1, got, nil)

	// 11. Two Issues handed over at the same moment are two.
	pass(10 * time.Minute)
	got = node(func() {
		agui(receipt("trg_project_4", issue("i-a", "首页加载慢", "received")))
		agui(receipt("trg_project_5", issue("i-b", "导出报表乱码", "received")))
	})
	rep.node("同时来两件 Issue", 2, got, nil)

	// Every message is in its conversation, told or not.
	conv, err := a.Chats.Get(home, "agui")
	if err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	c := s.chats[dailySource]
	unread, kept := c.unread, 0
	for _, id := range indexSaid {
		if c.byID[id] != nil {
			kept++
		}
	}
	s.mu.Unlock()
	lost := []string{}
	for _, id := range aguiSaid {
		if !slices.ContainsFunc(conv.Messages, func(m bots.Message) bool { return m.ID == id }) {
			lost = append(lost, id)
		}
	}
	for _, text := range []string{"做好了，已开 PR", "改好了，已更新交付", "收到修改意见，我接着改", "组织评审通过，完成了"} {
		if !slices.ContainsFunc(conv.Messages, func(m bots.Message) bool { return strings.Contains(m.Text, text) }) {
			lost = append(lost, "「"+text+"」")
		}
	}
	status := "PASS"
	if kept != len(indexSaid) || unread != len(indexSaid) || len(lost) > 0 {
		status = "FAIL"
		t.Errorf("Index 的对话：发了 %d 条，留下 %d 条，未读 %d 条；阿桂的对话里没有 %v", len(indexSaid), kept, unread, lost)
	}
	rep.lines = append(rep.lines, fmt.Sprintf("| 聊天记录 | — | Index 的对话 %d 条全在、都算未读；阿桂的对话 %d 条全在，外加卡片自己说的四种进展 | %s |", kept, len(aguiSaid), status))
	s.mu.Lock()
	if ct, ok := s.contact(botPage(home, "agui")); ok {
		s.openBotHistory(ct)
	}
	s.mu.Unlock()
	shot("02-agui-chat-keeps-all")
	bell := "通知记录" // the bell's name carries the unread count
	for _, text := range tt.Texts() {
		if strings.HasPrefix(text, bell+" · ") {
			bell = text
			break
		}
	}
	if err := tt.Click(bell); err != nil {
		t.Error(err)
	}
	shot("03-notification-history")
}
