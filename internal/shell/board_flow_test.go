package shell

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/board"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/tasks"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/sidecar"
	alrt "github.com/yiyiSmallti/precinct-alcove/internal/runtime"
	"github.com/yiyiSmallti/precinct-alcove/internal/runtime/events"
)

func boardClick(t *testing.T, tt *ui.Tester, label string) {
	t.Helper()
	if err := tt.Click(label); err != nil {
		t.Fatalf("click %s: %v, frame: %v", label, err, tt.Texts())
	}
	tt.Frame()
}

// Both entry points should land on the same draft, ready for typing. A
// menu choice changes the runtime without starting a task before Enter.
func TestBoardFlowNewTask(t *testing.T) {
	s, tt := newShell(t)
	v := taskPage(t, s, t.TempDir())
	s.mu.Lock()
	s.bots.contacts = []app.Contact{{ID: "code", Home: "here", Name: "Mason"}}
	s.availRuntimes = []alrt.ProviderInfo{
		{Kind: alrt.KindIndex, Title: "Index", Builtin: true, Ready: true},
		{Kind: "claude-code", Title: "Claude Code", Ready: true},
	}
	s.page = PageTasks
	s.mu.Unlock()
	tt.Frame()
	boardClick(t, tt, "新任务")
	tt.Type("本周进度")
	tt.Frame()
	tt.Key(ui.Cmd, ui.Key2)
	tt.Frame()
	boardClick(t, tt, "新建")
	if tt.HasText("交给 Mason") {
		t.Fatalf("a bot is among the runtimes: %v", tt.Texts())
	}
	boardClick(t, tt, "交给 Claude Code")
	tt.Type("和风险")
	tt.Frame()
	s.mu.Lock()
	page, kind, draft := s.page, v.draftRuntime, v.draft
	s.mu.Unlock()
	if page != pageWS+v.ws.ID || kind != "claude-code" || draft != "本周进度和风险" {
		t.Fatalf("page=%q, runtime=%q, draft=%q", page, kind, draft)
	}
	if tt.HasText("或者，从这些开始") || tt.HasText("最近的任务") || tt.HasText("看看最近的改动有没有问题") || tt.HasText("最近的个人任务") {
		t.Fatal(tt.Texts())
	}
	s.mu.Lock()
	prior := s.addTask(v, tasks.Task{ID: "recent", Title: "检查构建结果"})
	prior.session.Entries = []*events.Entry{{Kind: events.User, Text: "检查构建结果"}, {Kind: events.Assistant, Text: "构建成功。下一步：核对安装包签名。"}}
	s.mu.Unlock()
	tt.Frame()
	boardClick(t, tt, "核对安装包签名")
	tt.Key(ui.Cmd, ui.Key2)
	tt.Frame()
	boardClick(t, tt, "新建")
	boardClick(t, tt, "交给 内置执行者")
	s.mu.Lock()
	defer s.mu.Unlock()
	if v.draftRuntime != "" || !strings.HasPrefix(v.draft, draft+"\n\n") || !strings.Contains(v.draft, "核对安装包签名") || len(v.tasks) != 1 || v.current != "" {
		t.Fatalf("unexpected draft or submission: runtime=%q draft=%q tasks=%d", v.draftRuntime, v.draft, len(v.tasks))
	}
}

func TestBoardFlowSearchAndClear(t *testing.T) {
	s, tt := newShell(t)
	v := taskPage(t, s, t.TempDir())
	s.mu.Lock()
	s.addTask(v, tasks.Task{ID: "chat-137", Title: "整理季度会议纪要", Runtime: "index"})
	s.addTask(v, tasks.Task{ID: "chat-138", Title: "整理另外一场会议", Runtime: "index"})
	s.page = PageTasks
	s.setBoardFilters(boardFilters{States: []string{"new"}, Bots: []string{"内置执行者"}})
	s.mu.Unlock()
	tt.Frame()
	tt.Key(ui.Cmd, ui.KeyF)
	tt.Type("不存在的任务")
	tt.Frame()
	boardClick(t, tt, "清除全部筛选")
	tt.Frame()
	s.mu.Lock()
	active := s.taskFiltersActive()
	s.mu.Unlock()
	if active || tt.HasText("不存在的任务") || tt.HasText("没有符合的任务") {
		t.Fatalf("reset left filters active or stale input: %v", tt.Texts())
	}
	tt.Key(ui.Cmd, ui.KeyF)
	tt.Type("项目 会议")
	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	s.mu.Lock()
	page := s.page
	s.mu.Unlock()
	if page != PageTasks {
		t.Fatal("multiple results opened a task")
	}
	tt.Type(" CHAT-137 内置执行者")
	tt.Frame()
	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.page != pageWS+v.ws.ID || v.current != "chat-137" {
		t.Fatalf("search %q opened %q on %q", s.boardSearch, v.current, s.page)
	}
	for q, want := range map[string]string{"CHAT-138": "task:w1chat-138", "看板": "tasks", "待处理": "waiting", "等你处理": "waiting", "自动化": "automations"} {
		got := matchCommands(s.commands(), q)
		if len(got) == 0 || got[0].key != want {
			t.Errorf("palette %q: want %s, got %v", q, want, got)
		}
	}
}

func TestBoardFlowRenameAndCompactFilters(t *testing.T) {
	s, tt := newShell(t)
	// Narrow enough with the sidebar open that the state filters fold into
	// a menu; the search sits in the title bar.
	tt.SetSize(860, 650)
	v := demo(t, s)
	s.mu.Lock()
	s.page, s.taskSel = PageTasks, "t:w1/chat-today"
	s.mu.Unlock()
	tt.Frame()
	boardClick(t, tt, "展开侧栏")
	boardClick(t, tt, "筛选看板")
	boardClick(t, tt, "已完成 1")
	// The board's own texts: the sidebar's marks say the state words too.
	onBoard := tt.Texts()
	if i := headerIndex(onBoard, "筛选看板"); i >= 0 {
		onBoard = onBoard[i:]
	}
	if slices.Contains(onBoard, "进行中") {
		t.Fatal("compact filter didn't narrow the board")
	}
	if rect, ok := tt.Find("搜索编号或标题"); !ok || rect.X+rect.W > 860 {
		t.Fatalf("search out of bounds: %v", rect)
	}
	// The row carries no hover buttons: its menu is the title's. The row
	// is named 任务：<title> so it stays apart from the sidebar's bare
	// title of the same task.
	if err := tt.RightClick("任务：把会议纪要整理成待办清单"); err != nil {
		t.Fatalf("right-click the row: %v; texts: %v", err, tt.Texts())
	}
	tt.Frame()
	boardClick(t, tt, "重命名")
	if rect, ok := tt.Find("重命名任务"); !ok || rect.X < sideW {
		t.Fatalf("editor is not in the board: %v", rect)
	}
	tt.Type("取消此名称")
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	boardClick(t, tt, "收起侧栏")
	if err := tt.RightClick("任务：把会议纪要整理成待办清单"); err != nil {
		t.Fatalf("right-click the row again: %v; texts: %v", err, tt.Texts())
	}
	tt.Frame()
	boardClick(t, tt, "重命名")
	tt.Type("会议待办")
	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	s.mu.Lock()
	defer s.mu.Unlock()
	if got := v.tasks["chat-today"].meta.Title; got != "会议待办" || s.renamingID != "" {
		t.Fatalf("editor did not replace the selected title: %q", got)
	}
}

func TestBoardFlowWaitingShortcutOnlyAnswersVisibleItem(t *testing.T) {
	s, tt := newShell(t)
	tt.SetSize(1280, 800)
	v := demo(t, s)
	s.mu.Lock()
	s.inboxFilter = "fail"
	s.mu.Unlock()
	tt.Frame()
	boardClick(t, tt, "查看 1 件待处理事项")
	if !tt.HasText("允许") {
		t.Fatal("the count did not open all waiting items")
	}
	clickBetween(t, tt, "提问", "失败") // 通知, a name the rail has too
	tt.Key(ui.Cmd, ui.KeyEnter)
	tt.Frame()
	s.mu.Lock()
	hidden := s.inboxSlip()
	unanswered := len(v.approvals) == 1 && !v.approvals[0].answered
	s.mu.Unlock()
	if hidden != nil || !unanswered {
		t.Fatal("shortcut approved an invisible request")
	}
	boardClick(t, tt, "看全部")
	tt.Key(ui.Cmd, ui.KeyEnter)
	until(t, tt, s, func() bool { return len(v.approvals) == 0 })
}

func TestBoardFlowSourcesAndReplies(t *testing.T) {
	s, tt := newShell(t)
	taskPage(t, s, t.TempDir())
	// Load fetches contacts and board items together. Let that read
	// finish before installing the two synthetic sources.
	until(t, tt, s, func() bool { return !s.bots.loading })
	card := board.Card{ID: "same", Title: "整理发票", Assignee: "code", Home: "second", WorkspaceID: "w1", State: "running"}
	plugin := app.PanelTask{Plugin: "other", PanelTask: sidecar.PanelTask{ID: "same", Title: "核对发票", State: "waiting", Detail: "是否保留原件？", Actions: []sidecar.PanelAction{{ID: "keep", Label: "保留原件"}}}}
	mirror := app.PanelTask{Plugin: app.BoardPlugin, PanelTask: sidecar.PanelTask{ID: card.ID, Title: card.Title, State: card.State}}
	s.mu.Lock()
	s.bots.contacts = []app.Contact{{Home: "first", ID: "code", Name: "Mason"}, {Home: "second", ID: "code", Name: "Mason"}}
	s.bots.board = []app.BoardItem{{Card: card}, {Card: board.Card{ID: plugin.ID, Title: plugin.Title}, ReadOnly: true, Plugin: plugin.Plugin}}
	s.panelTasks = func() []app.PanelTask { return []app.PanelTask{mirror, plugin} }
	rows := s.taskRows()
	s.page, s.taskSel = PageTasks, "p:other/same"
	s.mu.Unlock()
	if len(rows) != 2 || rows[0].bot == nil || rows[0].bot.Home != "second" || rows[0].wsName != "项目" || rows[1].bot != nil {
		t.Fatalf("wrong sources or recipient: %+v", rows)
	}
	tt.Frame()
	if _, ok := tt.Find("保留原件"); !ok {
		t.Fatal("plugin action missing from preview")
	}
	if _, ok := tt.Find("消息"); ok {
		t.Fatal("plugin offers a reply it cannot send")
	}
	s.mu.Lock()
	s.taskSel = rows[0].key
	s.botChatState(botPage("second", "code")).sending = true
	s.mu.Unlock()
	tt.Frame()
	boardClick(t, tt, "消息")
	tt.Type("保留这一行")
	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	s.mu.Lock()
	defer s.mu.Unlock()
	if got := *s.previewDraft(rows[0].key); got != "保留这一行" {
		t.Fatalf("busy bot lost draft: %q", got)
	}
}

func TestBoardFlowSortByInstant(t *testing.T) {
	s := &Shell{}
	now := time.Now()
	rows := s.filterTaskRows([]taskRow{
		{title: "yesterday", updated: now.AddDate(0, 0, -1)},
		{title: "unknown"},
		{title: "today", updated: now},
	})
	if rows[0].title != "today" || rows[1].title != "yesterday" {
		t.Fatalf("out of order: %v", rows)
	}
}

// openRunSetting opens 权限 or 任务模式 by the start of its line.
func openRunSetting(tt *ui.Tester, section string) error {
	if err := tt.Click("运行设置"); err != nil {
		return err
	}
	tt.Frame()
	for _, s := range tt.Texts() {
		if strings.HasPrefix(s, section+" · ") {
			if err := tt.Click(s); err != nil {
				return err
			}
			tt.Frame()
			return nil
		}
	}
	return fmt.Errorf("no %s in 运行设置: %v", section, tt.Texts())
}

func runSetting(t *testing.T, tt *ui.Tester, section string) {
	t.Helper()
	if err := openRunSetting(tt, section); err != nil {
		t.Fatal(err)
	}
}
