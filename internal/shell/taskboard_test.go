package shell

// The task page, structure v2 (multi-bot): the list grouped by how each task
// is going (进行中, 等你, 出错, 完成), each row naming the bot that does it,
// the tokens it took and when it last moved; clicking anywhere on a row
// previews its latest progress beside it; 打开 in the preview opens the task. The
// head filters by state and the list says so. Failure modes, written before
// the code:
//   - a task lands in the wrong group, so a run reads as a wait;
//   - a row does not name the bot that does it;
//   - a click opens the task instead of previewing it, losing the list;
//   - 打开 does not go to the task.

import (
	"context"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/board"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/bots"
	alrt "github.com/yiyiSmallti/precinct-alcove/internal/runtime"
)

// headerIndex is where a group's exact name sits in the frame's texts, -1
// for none.
func headerIndex(texts []string, name string) int {
	for i, t := range texts {
		if t == name {
			return i
		}
	}
	return -1
}

// inGroup reports whether title shows between group head and the next one.
func inGroup(texts []string, head, title string, heads []string) bool {
	at := headerIndex(texts, head)
	if at < 0 {
		return false
	}
	end := len(texts)
	for _, h := range heads {
		if i := headerIndex(texts, h); i > at && i < end {
			end = i
		}
	}
	for j := at; j < end; j++ {
		if texts[j] == title {
			return true
		}
	}
	return false
}

// TestTasksV2GroupsByStatus: four tasks in the four states read off the
// list in the right group, the groups' heads there, each row naming the built-in executor.
func TestTasksV2GroupsByStatus(t *testing.T) {
	s, tt := newShell(t)
	tt.SetSize(1280, 900)
	withAssistant(s)
	v := taskPage(t, s, t.TempDir())

	r := &ev{sid: "chat-run"}
	r.status(s, "running")
	r.user(s, "跑着的活")
	d := &ev{sid: "chat-done"}
	d.user(s, "做完的活")
	d.tool(s, "call-1", "bash", `{"command":"ls"}`, "a.txt", true)
	d.say(s, 1, 1, "好了。")
	f := &ev{sid: "chat-fail"}
	f.user(s, "出错的活")
	f.emit(s, "turn/end", map[string]any{"turn": 1, "reason": map[string]any{"kind": "error",
		"error": map[string]any{"message": "529 overloaded", "code": "OVERLOADED"}}})
	openPage(s, v, "chat-wait")
	done := make(chan string, 1)
	go func() {
		out, _ := s.Approve(context.Background(), "rt1", alrt.ApprovalRequest{RequestID: "r-w", SessionID: "chat-wait", ToolName: "bash",
			CallID: "c1", Reason: "write outside"})
		done <- out
	}()
	until(t, tt, s, func() bool { return len(v.approvals) == 1 })

	s.mu.Lock()
	s.page = PageTasks
	s.mu.Unlock()
	tt.Frame()

	// The board's own texts: the sidebar's marks say the same state words.
	texts := tt.Texts()
	if i := headerIndex(texts, "筛选看板"); i >= 0 {
		texts = texts[i:]
	}
	heads := []string{"进行中", wordWaits, "出错", "已完成"}
	for _, h := range heads {
		if headerIndex(texts, h) < 0 {
			t.Fatalf("no %q group head; texts: %v", h, texts)
		}
	}
	cases := []struct{ head, title string }{
		{"进行中", "跑着的活"},
		{wordWaits, "改问候"},
		{"出错", "出错的活"},
		{"已完成", "做完的活"},
	}
	for _, c := range cases {
		if !inGroup(texts, c.head, c.title, heads) {
			t.Errorf("%q is not under %q; texts: %v", c.title, c.head, texts)
		}
	}
	// Each row names the executor that does it.
	s.mu.Lock()
	rows := s.filterTaskRows(s.boardRows())
	s.mu.Unlock()
	for _, r := range rows {
		if r.tk != nil && r.botName != "内置执行者" {
			t.Fatalf("row %q names %q, not 内置执行者", r.title, r.botName)
		}
	}
	done <- ""
}

// TestTasksV2PreviewAndOpen: a click previews the row's latest progress
// beside the list, and 打开 goes to the task.
func TestTasksV2PreviewAndOpen(t *testing.T) {
	s, tt := newShell(t)
	tt.SetSize(1280, 900)
	v := taskPage(t, s, t.TempDir())
	d := &ev{sid: "chat-done"}
	d.user(s, "做完的活")
	d.tool(s, "call-1", "write", `{"path":"report/Q3.md"}`, "report/Q3.md", true)
	d.say(s, 1, 1, "报告写好了，放在 report/Q3.md。")
	s.mu.Lock()
	s.page = PageTasks
	// Fold the workspace in the sidebar so clicking the title hits the task
	// board row rather than the sidebar entry.
	s.wsFolded = map[string]bool{v.ws.ID: true}
	s.mu.Unlock()
	tt.Frame()

	// Clicking the title itself only selects for preview: the task's own page
	// is not opened, its latest progress shows beside the list.
	if err := tt.Click("做完的活"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("报告写好了") {
		t.Fatalf("clicking the title did not show the preview; texts: %v", tt.Texts())
	}
	s.mu.Lock()
	page, sel := s.page, s.taskSel
	s.mu.Unlock()
	if page != PageTasks || sel == "" {
		t.Fatalf("clicking the title left PageTasks or did not select: page=%q sel=%q", page, sel)
	}
	// Clicking another part of the row also only previews.
	if err := tt.Click("已完成"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	s.mu.Lock()
	page, sel = s.page, s.taskSel
	s.mu.Unlock()
	if page != PageTasks || sel == "" {
		t.Fatalf("clicking the row left PageTasks or cleared selection: page=%q sel=%q", page, sel)
	}
	// 打开 goes to the task.
	if err := tt.Click("打开"); err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	cur := v.current
	s.mu.Unlock()
	if cur != "chat-done" {
		t.Fatalf("打开 opened %q, not the task", cur)
	}
}

// TestTasksV2StateFilter: the state filter narrows the list to one group.
func TestTasksV2StateFilter(t *testing.T) {
	s, tt := newShell(t)
	tt.SetSize(1280, 900)
	taskPage(t, s, t.TempDir())
	r := &ev{sid: "chat-run"}
	r.status(s, "running")
	r.user(s, "跑着的活")
	d := &ev{sid: "chat-done"}
	d.user(s, "做完的活")
	d.say(s, 1, 1, "好了。")
	s.mu.Lock()
	s.page = PageTasks
	s.mu.Unlock()
	tt.Frame()

	if err := tt.Click("筛选看板"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("进行中 1"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	texts := tt.Texts()
	if headerIndex(texts, "已完成") >= 0 {
		t.Fatalf("the 完成 group is still there under the 进行中 filter; texts: %v", texts)
	}
	if !tt.HasText("跑着的活") {
		t.Fatalf("the running task is gone under its own filter; texts: %v", texts)
	}
}

// TestTasksV2NewTaskMenu: 新任务 offers the built-in executor to hand the
// work out, and picking it starts a new task page.
func TestTasksV2NewTaskMenu(t *testing.T) {
	s, tt := newShell(t)
	tt.SetSize(1280, 900)
	v := taskPage(t, s, t.TempDir())
	d := &ev{sid: "chat-done"}
	d.user(s, "做完的活")
	d.say(s, 1, 1, "好了。")
	s.mu.Lock()
	s.bots.contacts = []app.Contact{{ID: bots.IndexID, Name: "Index"}, {ID: "loom", Name: "Loom", Home: "h1"}}
	s.page = PageTasks
	s.mu.Unlock()
	tt.Frame()

	if err := tt.Click("新建"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("交给 内置执行者") {
		t.Fatalf("新任务 does not offer 内置执行者 to hand it out; texts: %v", tt.Texts())
	}
	if err := tt.Click("交给 内置执行者"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	s.mu.Lock()
	page, cur := s.page, v.current
	s.mu.Unlock()
	if cur != "" || !strings.HasPrefix(page, pageWS) {
		t.Fatalf("新任务 did not start a new task; page %q, current %q", page, cur)
	}
}

// TestTasksV2PolishAndPreview verifies collapsible groups and inline approval
// actions inside the task preview pane, and optionally captures screenshots
// when ALCOVE_SCREENS is set.
func TestTasksV2PolishAndPreview(t *testing.T) {
	s, tt := newShell(t)
	tt.SetScale(2)
	tt.SetSize(1440, 1000)
	tt.SetTitleBar(ui.TitleBar{Height: 52, Left: 74})
	v := demo(t, s)

	s.mu.Lock()
	s.bots.contacts = []app.Contact{
		{ID: bots.IndexID, Name: "Index"},
		{ID: "loom", Name: "Loom", Home: "h1"},
		{ID: "mason", Name: "Mason", Home: "h1"},
	}
	s.page = PageTasks
	s.mu.Unlock()
	tt.Frame()
	tt.Advance(time.Second)
	tt.Frame()

	shot := func(name string) {
		dir := os.Getenv("ALCOVE_SCREENS")
		if dir == "" {
			return
		}
		os.MkdirAll(dir, 0o755)
		tt.Frame()
		tt.Advance(time.Second)
		tt.Frame()
		f, err := os.Create(filepath.Join(dir, name+".png"))
		if err != nil {
			t.Fatal(err)
		}
		png.Encode(f, tt.Image())
		f.Close()
	}

	shot("tasks-light")

	// Select the waiting task ("chat-report") to preview its inline approval card.
	s.mu.Lock()
	s.taskSel = "t:" + v.ws.ID + "/chat-report"
	s.mu.Unlock()
	tt.Frame()
	shot("tasks-preview-light")

	if !tt.HasText("允许") {
		t.Fatalf("waiting task preview should expose inline approval action; texts: %v", tt.Texts())
	}

	// Every group folds under its head, which counts the rows it lists.
	s.mu.Lock()
	s.taskSel = ""
	per := map[int][]string{}
	for _, r := range s.filterTaskRows(s.boardRows()) {
		per[r.group] = append(per[r.group], r.title)
	}
	s.mu.Unlock()
	tt.Frame()
	countOf := func(want string) int {
		n := 0
		for _, tx := range tt.Texts() {
			if tx == want {
				n++
			}
		}
		return n
	}
	gi := -1
	for g := range taskGroups {
		if len(per[g]) >= 2 {
			gi = g
			break
		}
	}
	if gi < 0 {
		t.Fatalf("the demo has no group of two rows: %v", per)
	}
	row := per[gi][0]
	before := countOf(row)
	if before < 1 {
		t.Fatalf("expected %q in the task list; texts: %v", row, tt.Texts())
	}
	if err := tt.Click(taskGroups[gi].title); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if after := countOf(row); after != before-1 {
		t.Fatalf("expected %q hidden from the list after folding %s (before=%d, after=%d)", row, taskGroups[gi].title, before, after)
		t.Fatalf("expected completed task hidden from list after folding 完成 (before=%d, after=%d)", before, after)
	}
}

// The whole row takes the click, its empty end as much as its title; the
// button in it does its own thing and leaves the row alone.
func TestBoardRowClicksAsAWhole(t *testing.T) {
	s, tt := newShell(t)
	tt.SetSize(1280, 900)
	v := demo(t, s)
	s.mu.Lock()
	s.page = PageTasks
	s.mu.Unlock()
	tt.Frame()
	tt.Frame()
	row, ok := tt.Find("任务：把会议纪要整理成待办清单")
	if !ok {
		t.Fatalf("no row: %v", tt.Texts())
	}
	tt.ClickAt(row.X+row.W-4, row.Y+row.H/2)
	tt.Frame()
	s.mu.Lock()
	sel := s.taskSel
	s.taskSel = ""
	s.mu.Unlock()
	if sel != "t:"+v.ws.ID+"/chat-today" {
		t.Fatalf("the row's end selected %q", sel)
	}
	tt.Frame()
	boardClick(t, tt, "去处理")
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.page != PageWaiting || s.taskSel != "" {
		t.Fatalf("去处理 went to %q and selected %q", s.page, s.taskSel)
	}
}

// The context-free itemMark (callers with no shell contacts) says 等群里的活
// for a card waiting on cards it handed on, as the shell's does: under
// way, never a check's or the organisation review's word.
func TestItemMarkWaitingOnHandsWithoutShell(t *testing.T) {
	it := app.BoardItem{Card: board.Card{ID: "card-w", State: board.Waiting, WaitHand: true, Held: []string{"card-b"}, Delivered: true}}
	it.Review = false
	m, word := itemMark(it)
	if m != markRun || word != wordHandWait || word == wordInReview {
		t.Fatalf("waiting on hands without shell: %v %q", m, word)
	}
	// A card waiting for its checker keeps that word; one under the
	// organisation's review keeps its own.
	it.WaitHand = false
	it.Checker, it.Review = "index", true
	if m, _ := itemMark(it); m != markRun {
		t.Fatalf("check waiting: %v", m)
	}
	it.Checker = ""
	if m, word := itemMark(it); m != markRun || word != wordInReview {
		t.Fatalf("organisation review: %v %q", m, word)
	}
	// An ordinary waiting card still waits on the user.
	it.Review = false
	if m, word := itemMark(it); m != markWait || word != wordWaits {
		t.Fatalf("ordinary wait: %v %q", m, word)
	}
}
