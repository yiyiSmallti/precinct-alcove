package shell

// The review of PR 186: the approval card fits the window, a recalled
// message keeps the draft, a task that just started says what it is doing,
// the answers to approvals sit in their turn, the changes stay reachable
// under the 分工 rail, old folder titles are taken again, the rail names the
// forge it read, an org workspace keeps its own model, and 后台 is commands.

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/credentials"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/tasks"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/workspace"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/worktree"
	alrt "github.com/yiyiSmallti/precinct-alcove/internal/runtime"
	"github.com/yiyiSmallti/precinct-alcove/internal/runtime/events"
	"github.com/yiyiSmallti/precinct-alcove/internal/termsess"
)

// TestReviewApprovalCommandFits: a command of more lines than the card
// shows can be opened in full, and 允许/拒绝 stay in the window under it.
func TestReviewApprovalCommandFits(t *testing.T) {
	s, tt := newShell(t)
	tt.SetSize(760, 700)
	v := taskPage(t, s, t.TempDir())
	r := &ev{sid: "chat-long"}
	r.status(s, "running")
	r.user(s, "跑一下")
	openPage(s, v, "chat-long")
	cmd := "echo " + strings.Repeat("a", 60) + "\n" + strings.Repeat("b", 60) + "\n" + strings.Repeat("c", 60) + "\n" + strings.Repeat("d", 60) + "\n" + strings.Repeat("e", 60) + "\necho done"
	r.tool(s, "c1", "bash", `{"command":`+quote(cmd)+`}`, "", false)
	done := make(chan string, 1)
	go func() {
		out, _ := s.Approve(context.Background(), "rt1", alrt.ApprovalRequest{RequestID: "r1", SessionID: "chat-long", ToolName: "bash",
			CallID: "c1", Reason: "write outside", DisplayReason: alrt.LocalText{"zh": "命令要写工作区外"}})
		done <- out
	}()
	until(t, tt, s, func() bool { return len(v.approvals) == 1 })
	tt.Frame()
	if err := tt.Click("完整命令"); err != nil {
		t.Fatalf("no 完整命令 for a six-line command: %v; texts: %v", err, tt.Texts())
	}
	tt.Frame()
	if !tt.HasText("收起命令") {
		t.Fatalf("the expanded card has no 收起命令; texts: %v", tt.Texts())
	}
	if err := tt.Click("允许"); err != nil {
		t.Fatalf("允许 is not in the window after opening the command: %v", err)
	}
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("允许 did not answer")
	}
}

// TestReviewRecallKeepsTheDraft: 撤回编辑 puts a queued message after what
// the box already holds, losing neither.
func TestReviewRecallKeepsTheDraft(t *testing.T) {
	s, tt := newShell(t)
	v := taskPage(t, s, t.TempDir())
	r := &ev{sid: "chat-draft"}
	r.status(s, "running")
	r.user(s, "整理待办")
	openPage(s, v, "chat-draft")
	s.mu.Lock()
	tk := v.tasks["chat-draft"]
	tk.input = "草稿"
	tk.queued = append(tk.queued, queuedMsg{id: "q1", text: "排队的话"})
	s.mu.Unlock()
	tt.Frame()
	if err := tt.Click("撤回编辑"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	s.mu.Lock()
	got, n := tk.input, len(tk.queued)
	s.mu.Unlock()
	if n != 0 || got != "草稿\n\n排队的话" {
		t.Fatalf("after 撤回编辑: queued %d, input %q", n, got)
	}
}

// TestReviewStartingTaskSaysSo: a task that just started, before anything
// came back, says it is starting instead of asking for input.
func TestReviewStartingTaskSaysSo(t *testing.T) {
	s, tt := newShell(t)
	v := taskPage(t, s, t.TempDir())
	openPage(s, v, "chat-start")
	s.mu.Lock()
	v.tasks["chat-start"].starting = true
	s.mu.Unlock()
	tt.Frame()
	if !tt.HasText(wordThinking) {
		t.Fatalf("no line of what is going on; texts: %v", tt.Texts())
	}
	if tt.HasText("在下面输入") {
		t.Fatalf("a task at work still asks for input; texts: %v", tt.Texts())
	}
}

// TestReviewKeyboardAnswerKeepsItsLine: ⌘↵ on a slip writes the same line
// its button does.
func TestReviewKeyboardAnswerKeepsItsLine(t *testing.T) {
	s, tt := newShell(t)
	v := taskPage(t, s, t.TempDir())
	r := &ev{sid: "chat-key"}
	r.status(s, "running")
	r.user(s, "跑一下")
	openPage(s, v, "chat-key")
	r.tool(s, "c1", "bash", `{"command":"echo hi"}`, "", false)
	go s.Approve(context.Background(), "rt1", alrt.ApprovalRequest{RequestID: "r1", SessionID: "chat-key", ToolName: "bash",
		CallID: "c1", Reason: "write outside", DisplayReason: alrt.LocalText{"zh": "命令要写工作区外"}})
	until(t, tt, s, func() bool { return len(v.approvals) == 1 })
	s.mu.Lock()
	s.slipTarget = v.approvals[0]
	s.mu.Unlock()
	s.answerTarget()
	tt.Frame()
	// The step it let through carries the answer in its own row.
	if ds := answers(s, v.tasks["chat-key"]); len(ds) != 1 || ds[0].choice != "允许" || ds[0].doing != "echo hi" || countText(tt, "已允许") != 1 {
		t.Fatalf("the line ⌘↵ keeps is not the one the button keeps: %+v; texts: %v", ds, tt.Texts())
	}
}

// TestReviewAnswerOnTheCallKeepsItsTurn: the answer sits after the turn whose
// call it answers, even when a message came in before it, and it carries the
// command ⌘↵ ran, not a stand-in.
func TestReviewAnswerOnTheCallKeepsItsTurn(t *testing.T) {
	s, tt := newShell(t)
	v := taskPage(t, s, t.TempDir())
	r := &ev{sid: "chat-turn"}
	r.status(s, "running")
	r.user(s, "跑一下")
	openPage(s, v, "chat-turn")
	r.tool(s, "c1", "bash", `{"command":"echo hi"}`, "", false)
	go s.Approve(context.Background(), "rt1", alrt.ApprovalRequest{RequestID: "r1", SessionID: "chat-turn", ToolName: "bash",
		CallID: "c1", Reason: "write outside", DisplayReason: alrt.LocalText{"zh": "命令要写工作区外"}})
	until(t, tt, s, func() bool { return len(v.approvals) == 1 })
	// The user says something else before answering: the line still belongs
	// to the turn of the call it answers.
	r.user(s, "顺便说一句")
	s.mu.Lock()
	s.slipTarget = v.approvals[0]
	s.mu.Unlock()
	s.answerTarget()
	tt.Frame()
	ds := answers(s, v.tasks["chat-turn"])
	if len(ds) != 1 || ds[0].choice != "允许" || ds[0].doing != "echo hi" {
		t.Fatalf("the answer does not carry the command ⌘↵ ran: %+v", ds)
	}
	line, okLine := tt.Find(ds[0].text)
	said, okSaid := tt.Find("顺便说一句")
	if !okLine || !okSaid || line.Y > said.Y {
		t.Fatalf("the answer is not in the turn of its call; texts: %v", tt.Texts())
	}
}

// TestReviewAnswerOnASubagentKeepsItsLine: ⌘↵ on a subagent's approval writes
// the line in the task that owns it.
func TestReviewAnswerOnASubagentKeepsItsLine(t *testing.T) {
	s, tt := newShell(t)
	v := taskPage(t, s, t.TempDir())
	taskWithSubagents(t, s, v, "chat-sub-key", []struct{ child, task string }{
		{"sub-key", "改 build.sh 的路径解析"},
	}, false)
	go s.Approve(context.Background(), "rt1", alrt.ApprovalRequest{RequestID: "r9", SessionID: "sub-key", ToolName: "bash",
		CallID: "c9", Reason: "write outside", DisplayReason: alrt.LocalText{"zh": "命令要写工作区外"}})
	until(t, tt, s, func() bool { return len(v.approvals) == 1 })
	s.mu.Lock()
	s.slipTarget = v.approvals[0]
	s.mu.Unlock()
	s.answerTarget()
	tt.Frame()
	if ds := answers(s, v.tasks["chat-sub-key"]); len(ds) != 1 || ds[0].choice != "允许" || !tt.HasText(ds[0].text) {
		t.Fatalf("⌘↵ on a subagent's approval left no line: %+v; texts: %v", ds, tt.Texts())
	}
}

// TestReviewAnswerTwiceInATurn: two answers in one turn, reading alike, each
// keep their own line.
func TestReviewAnswerTwiceInATurn(t *testing.T) {
	s, tt := newShell(t)
	v := taskPage(t, s, t.TempDir())
	r := &ev{sid: "chat-twice"}
	r.status(s, "running")
	r.user(s, "跑两下")
	openPage(s, v, "chat-twice")
	r.tool(s, "c1", "bash", `{"command":"echo hi"}`, "", false)
	r.tool(s, "c2", "bash", `{"command":"echo hi"}`, "", false)
	a1 := &approval{runtimeID: "rt1", answer: make(chan string, 1),
		req: alrt.ApprovalRequest{RequestID: "r1", SessionID: "chat-twice", ToolName: "bash", CallID: "c1"}}
	a2 := &approval{runtimeID: "rt1", answer: make(chan string, 1),
		req: alrt.ApprovalRequest{RequestID: "r2", SessionID: "chat-twice", ToolName: "bash", CallID: "c2"}}
	for _, a := range []*approval{a1, a2} {
		s.mu.Lock()
		v.approvals = append(v.approvals, a)
		s.slipTarget = a
		s.mu.Unlock()
		s.answerTarget()
	}
	tt.Frame()
	ds := answers(s, v.tasks["chat-twice"])
	for _, d := range ds {
		if d.choice != "允许" || d.doing != "echo hi" {
			t.Fatalf("an answer lost what it let through: %+v", ds)
		}
	}
	if len(ds) != 2 || ds[0].text != ds[1].text {
		t.Fatalf("want two answers reading alike: %+v", ds)
	}
	if n := countText(tt, "已允许"); n != 2 {
		t.Fatalf("%d steps carry the same answer, want 2; texts: %v", n, tt.Texts())
	}
}

// TestReviewAnswerBeforeAnyMessage: an approval answered before the user said
// anything keeps one line, not two.
func TestReviewAnswerBeforeAnyMessage(t *testing.T) {
	s, tt := newShell(t)
	v := taskPage(t, s, t.TempDir())
	r := &ev{sid: "chat-bare"}
	r.status(s, "running")
	openPage(s, v, "chat-bare")
	r.tool(s, "c1", "bash", `{"command":"echo hi"}`, "", false)
	a := &approval{runtimeID: "rt1", answer: make(chan string, 1),
		req: alrt.ApprovalRequest{RequestID: "r1", SessionID: "chat-bare", ToolName: "bash", CallID: "c1"}}
	s.mu.Lock()
	v.approvals = append(v.approvals, a)
	s.slipTarget = a
	s.mu.Unlock()
	s.answerTarget()
	tt.Frame()
	ds := answers(s, v.tasks["chat-bare"])
	if len(ds) != 1 || ds[0].choice != "允许" || ds[0].doing != "echo hi" {
		t.Fatalf("the answer does not say what it let through: %+v", ds)
	}
	if n := countText(tt, "已允许"); n != 1 {
		t.Fatalf("%d lines of the answer, want 1; texts: %v", n, tt.Texts())
	}
}

// TestReviewLongCommandInANarrowWindow: with the side panel open and little
// room, a 300-character command still offers 完整命令, and the whole of it
// shows once opened.
func TestReviewLongCommandInANarrowWindow(t *testing.T) {
	s, tt := newShell(t)
	// The narrowest window that still keeps both sides side by side: the
	// conversation is 520 wide, no more than the column beside it leaves.
	tt.SetSize(1180, 800)
	v := taskPage(t, s, t.TempDir())
	r := &ev{sid: "chat-narrow"}
	r.status(s, "running")
	r.user(s, "跑一下")
	openPage(s, v, "chat-narrow")
	cmd := "echo " + strings.Repeat("a", 290) + " done"
	r.tool(s, "c1", "bash", `{"command":`+quote(cmd)+`}`, "", false)
	go s.Approve(context.Background(), "rt1", alrt.ApprovalRequest{RequestID: "r1", SessionID: "chat-narrow", ToolName: "bash",
		CallID: "c1", Reason: "write outside", DisplayReason: alrt.LocalText{"zh": "命令要写工作区外"}})
	until(t, tt, s, func() bool { return len(v.approvals) == 1 })
	// The column is folded away with nothing in it: the switch opens it, so
	// the conversation is as narrow as a window with both sides has it.
	openRail(t, tt)
	until(t, tt, s, func() bool { return tt.HasText("完整命令") })
	// Both sides stand open: the sidebar's 新任务 and the right column.
	if !sidebarDrawn(tt) || !tt.HasText("收起右栏") {
		t.Fatalf("the sidebar or the rail is not open; texts: %v", tt.Texts())
	}
	before, ok := tt.Find(cmd)
	if !ok {
		t.Fatalf("the command is not drawn; texts: %v", tt.Texts())
	}
	if err := tt.Click("完整命令"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("收起命令") {
		t.Fatalf("the opened card has no 收起命令; texts: %v", tt.Texts())
	}
	after, ok := tt.Find(cmd)
	if !ok || after.H <= before.H || after.H < 30 {
		t.Fatalf("the whole command did not open: %v then %v", before, after)
	}
	// Its end, 「done」, is on screen: the opened box is in the window.
	if after.Y < 0 || after.Y+after.H > 800 {
		t.Fatalf("the opened command runs out of the window: %v", after)
	}
}

// TestReviewChangesUnderTheDivisionRail: a task with subagents and room for
// the 分工 rail still reaches its changes, and a row of them opens that
// file's diff, at that file, even when the call named it by its absolute
// path.
func TestReviewChangesUnderTheDivisionRail(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	s, tt := newShell(t)
	tt.SetSize(1280, 900)
	dir := t.TempDir()
	git := func(args ...string) {
		t.Helper()
		if out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
	}
	write := func(name, body string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	// A long change in a file before it, so that the diff opens far from
	// notes.md unless it goes there.
	var long, longer strings.Builder
	for i := 0; i < 120; i++ {
		fmt.Fprintf(&long, "line %d\n", i)
		fmt.Fprintf(&longer, "line %d changed\n", i)
	}
	git("init", "-q", "-b", "main")
	git("config", "user.email", "t@example.com")
	git("config", "user.name", "t")
	write("aaa.txt", long.String())
	write("notes.md", "one\n")
	git("add", "-A")
	git("commit", "-q", "-m", "init")
	write("aaa.txt", longer.String())
	write("notes.md", "one\nsecond line of notes\n")

	v := taskPage(t, s, dir)
	taskWithSubagents(t, s, v, "chat-fg-ch", []struct{ child, task string }{
		{"sub-a", "改 build.sh 的路径解析"},
	}, true)
	s.mu.Lock()
	tk := v.tasks["chat-fg-ch"]
	tk.meta.Worktree = &worktree.Info{Name: "wt", Path: dir, Branch: "main", Base: "HEAD"}
	tk.session.Entries = append(tk.session.Entries,
		&events.Entry{Key: "w0", Kind: events.Tool, ToolName: "write", Args: `{"file_path":"aaa.txt","content":"x"}`, Result: "ok", Done: true},
		&events.Entry{Key: "w1", Kind: events.Tool, ToolName: "write", Args: `{"file_path":` + quote(filepath.Join(dir, "notes.md")) + `,"content":"one\n"}`, Result: "ok", Done: true})
	s.mu.Unlock()
	tt.Frame()
	// v2 has no 分工 tab: subagents live in the conversation.
	if tt.HasText("分工") {
		t.Fatalf("a 分工 tab is back; texts: %v", tt.Texts())
	}
	// The changes are a panel of their own; its way into the tree opens the
	// 文件 panel beside it.
	railOpen(t, tt, "改动")
	for _, want := range []string{"浏览全部文件", "查看全部改动"} {
		if !tt.HasText(want) {
			t.Fatalf("no %q in the 改动 panel; texts: %v", want, tt.Texts())
		}
	}
	if err := tt.Click("rail:notes.md"); err != nil {
		t.Fatalf("no row for the changed file: %v; texts: %v", err, tt.Texts())
	}
	// The diff loads, with notes.md's own change, and it is in view.
	until(t, tt, s, func() bool { return s.diff != nil && s.diff.res != nil })
	for i := 0; i < 4; i++ {
		tt.Frame()
	}
	line, ok := tt.Find("second line of notes")
	if !ok {
		t.Fatalf("the diff does not show the file's change; texts: %v", tt.Texts())
	}
	if line.Y < 0 || line.Y > 900 {
		t.Fatalf("the diff did not open at the file: its change is at y=%v", line.Y)
	}
	if s.previewOf(v) != nil {
		t.Fatalf("the row opened the file, not its diff")
	}
}

// TestReviewChangeRowWithoutADiffOpensTheFile: a task that edited the
// workspace in place has no diff to open; its row opens the file.
func TestReviewChangeRowWithoutADiffOpensTheFile(t *testing.T) {
	s, tt := newShell(t)
	tt.SetSize(1280, 900)
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "notes.md"), []byte("one\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	v := taskPage(t, s, dir)
	r := &ev{sid: "chat-inplace"}
	r.status(s, "running")
	r.user(s, "记一笔")
	r.tool(s, "w1", "write", `{"file_path":"notes.md","content":"one\n"}`, "ok", true)
	r.status(s, "idle")
	openPage(s, v, "chat-inplace")
	tt.Frame()
	railOpen(t, tt, "改动")
	if err := tt.Click("rail:notes.md"); err != nil {
		t.Fatalf("no row for the changed file: %v; texts: %v", err, tt.Texts())
	}
	until(t, tt, s, func() bool { return s.previewOf(v) != nil })
	if s.previewOf(v).path != filepath.Join(dir, "notes.md") {
		t.Fatalf("the row opened %q", s.previewOf(v).path)
	}
	if s.diff != nil {
		t.Fatalf("a diff opened for a task with none")
	}
}

// TestReviewNoChangesKeepsTheTree: a task that changed nothing keeps the way
// to its tree, and has no button for a diff it has none of.
func TestReviewNoChangesKeepsTheTree(t *testing.T) {
	s, tt := newShell(t)
	tt.SetSize(1280, 900)
	v := taskPage(t, s, t.TempDir())
	taskWithSubagents(t, s, v, "chat-fg-tree", []struct{ child, task string }{
		{"sub-b", "看看这些文件"},
	}, true)
	tt.Frame()
	if tt.HasText("查看全部改动") {
		t.Fatalf("a way into a diff the task has none of; texts: %v", tt.Texts())
	}
	// 文件 is the way to its tree; the column is folded with nothing in it,
	// so its switch in the title bar opens it there.
	openRailFiles(t, tt)
	if st := s.sideOf(v); !st.treeOn {
		t.Fatalf("the file tree did not open in the column; texts: %v", tt.Texts())
	}
}

// TestReviewWorkingLineIsOne: a task at work whose last message is the
// user's own says what it is going on in one line, not two.
func TestReviewWorkingLineIsOne(t *testing.T) {
	s, tt := newShell(t)
	v := taskPage(t, s, t.TempDir())
	r := &ev{sid: "chat-live"}
	r.status(s, "running")
	r.user(s, "跑一下")
	openPage(s, v, "chat-live")
	r.tool(s, "c1", "bash", `{"command":"sleep 30"}`, "", false)
	r.user(s, "顺便说一句")
	tt.Frame()
	if n := workingLines(tt); n != 1 {
		t.Fatalf("%d lines of what is going on, want 1; texts: %v", n, tt.Texts())
	}
}

// TestReviewTerminalWorkingLineIsOne: a terminal session whose program is
// not running, while the session is, says it too, in one line.
func TestReviewTerminalWorkingLineIsOne(t *testing.T) {
	s, tt := newShell(t)
	dir := t.TempDir()
	v := taskPage(t, s, dir)
	const sid = "term-live"
	s.mu.Lock()
	tk := s.addTask(v, tasks.Task{ID: sid, Runtime: tasks.RuntimeTerminal, Title: "跑一下",
		Terminal: &tasks.Terminal{Program: termsess.Claude, Exited: true}})
	s.attachTerminal(v, tk)
	s.page, v.current = pageWS+v.ws.ID, sid
	s.mu.Unlock()
	(&ev{sid: sid}).status(s, "running")
	tt.Frame()
	if n := workingLines(tt); n != 1 {
		t.Fatalf("%d lines of what is going on, want 1; texts: %v", n, tt.Texts())
	}
}

// TestReviewOldFolderTitleOnRestore: a task the old build named from its
// folder is named again as it comes back, before any new event.
func TestReviewOldFolderTitleOnRestore(t *testing.T) {
	s, tt := newShell(t)
	v := taskPage(t, s, t.TempDir())
	const sid = "chat-restored"
	snap := events.Snapshot{Seq: 1, Entries: []events.Entry{
		{Kind: events.User, Text: "修一下 PR 186 的 CI"},
	}}
	if err := s.App.Tasks.SaveTranscript(v.ws.ID, sid, snap); err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	tk := s.addTask(v, tasks.Task{ID: sid, Title: "新任务，在 /Users/liuliu/Projects/x"})
	s.mu.Unlock()
	if title := taskTitle(tk); strings.Contains(title, "新任务，在") {
		t.Fatalf("the restored task is still called %q", title)
	}
	openPage(s, v, sid)
	tt.Frame()
	if tt.HasText("新任务，在") {
		t.Fatalf("the list still says 新任务，在; texts: %v", tt.Texts())
	}
}

// TestReviewOldFolderTitleIsTakenAgain: a title the old build made from the
// folder is replaced by the first sentence.
func TestReviewOldFolderTitleIsTakenAgain(t *testing.T) {
	s, tt := newShell(t)
	v := openWorkspace(s, "rt1")
	const sid = "chat-old-title"
	s.mu.Lock()
	s.addTask(v, tasks.Task{ID: sid, Title: "新任务，在 /Users/liuliu/Projects/x"})
	s.mu.Unlock()
	r := &ev{sid: sid}
	r.user(s, "修一下 PR 186 的 CI")
	tt.Frame()
	s.mu.Lock()
	title := taskTitle(v.tasks[sid])
	s.mu.Unlock()
	if title != "修一下 PR 186 的 CI" {
		t.Fatalf("the old folder title stayed: %q", title)
	}
}

// TestReviewRailNamesItsForge: the way out says Gitea on a Gitea request,
// and the section can be read again.
func TestReviewRailNamesItsForge(t *testing.T) {
	dir := t.TempDir()
	f := &twoFailures{dir: dir}
	old := app.LookupPR
	app.LookupPR = f.lookup
	t.Cleanup(func() { app.LookupPR = old })
	s, tt := newShell(t)
	tt.SetSize(1280, 860)
	v := taskPage(t, s, dir)
	openPage(s, v, "chat-forge")
	s.mu.Lock()
	v.tasks["chat-forge"].meta.Worktree = &worktree.Info{Name: "wt", Path: dir, Branch: "feat/greet", Base: "main"}
	s.mu.Unlock()
	until(t, tt, s, func() bool { return v.tasks["chat-forge"].pr.pr != nil })
	tt.Frame()
	if err := tt.Click("显示任务概览"); err != nil {
		t.Fatalf("cannot open task overview: %v; texts: %v", err, tt.Texts())
	}
	tt.Frame()
	if !tt.HasText("在浏览器里打开") {
		t.Fatalf("the way out does not name the forge; texts: %v", tt.Texts())
	}
	if !tt.HasText("刷新") {
		t.Fatalf("no way to read the request again; texts: %v", tt.Texts())
	}
}

// TestReviewOrgFootKeepsItsModel: an org workspace does not show the
// personal default model and effort under the box.
func TestReviewOrgFootKeepsItsModel(t *testing.T) {
	s, tt := newShell(t)
	s.creds = []credentials.Credential{{ID: "c1", Label: "DeepSeek", Provider: "deepseek-official", Model: "deepseek-v4-pro"}}
	s.mu.Lock()
	s.workspaces = append(s.workspaces, workspace.Workspace{ID: "w9", Name: "组织项目", Dir: t.TempDir(), Profile: "ws-w9", Owner: "@acme/org"})
	v := s.view("w9")
	s.focus("w9")
	s.mu.Unlock()
	openPage(s, v, "chat-org")
	tt.Frame()
	if tt.HasText("deepseek-v4-pro") {
		t.Fatalf("an org task shows the personal default model; texts: %v", tt.Texts())
	}
}

// TestReviewOrgRailKeepsItsModel: the cards of an org workspace's 分工 rail
// name the device they run on, not the personal default model.
func TestReviewOrgRailKeepsItsModel(t *testing.T) {
	s, tt := newShell(t)
	tt.SetSize(1280, 900)
	s.creds = []credentials.Credential{{ID: "c1", Label: "DeepSeek", Provider: "deepseek-official", Model: "deepseek-v4-pro"}}
	s.mu.Lock()
	s.workspaces = append(s.workspaces, workspace.Workspace{ID: "w9", Name: "组织项目", Dir: t.TempDir(), Profile: "ws-w9", Owner: "@acme/org"})
	v := s.view("w9")
	v.runtimeID = "rt1"
	s.byRuntime["rt1"] = "w9"
	s.focus("w9")
	s.mu.Unlock()
	taskWithSubagents(t, s, v, "chat-org-rail", []struct{ child, task string }{
		{"sub-org", "改 build.sh 的路径解析"},
	}, true)
	tt.Frame()
	if tt.HasText("deepseek-v4-pro") {
		t.Fatalf("an org workspace names the personal model; texts: %v", tt.Texts())
	}
}

// TestReviewWaitingCommandIsNotBackground: a command that waits for the
// user's answer is not one running in the background, and another runtime's
// command tool is one.
func TestReviewWaitingCommandIsNotBackground(t *testing.T) {
	s, tt := newShell(t)
	tt.SetSize(1280, 860)
	v := taskPage(t, s, t.TempDir())
	r := &ev{sid: "chat-bg-wait"}
	r.status(s, "running")
	r.user(s, "跑一下")
	openPage(s, v, "chat-bg-wait")
	r.tool(s, "b1", "bash", `{"command":"touch /tmp/x"}`, "", false)
	go s.Approve(context.Background(), "rt1", alrt.ApprovalRequest{RequestID: "r1", SessionID: "chat-bg-wait", ToolName: "bash",
		CallID: "b1", Reason: "write outside", DisplayReason: alrt.LocalText{"zh": "命令要写工作区外"}})
	until(t, tt, s, func() bool { return len(v.approvals) == 1 })
	tt.Frame()
	// A command that waits on the user is not one running in the background.
	openRail(t, tt)
	if err := tt.Click("打开"); err != nil {
		t.Fatalf("no ＋ menu: %v; texts: %v", err, tt.Texts())
	}
	tt.Frame()
	if tt.HasText("个运行中") {
		t.Fatalf("a command waiting on the user is listed in 后台; texts: %v", tt.Texts())
	}
	r.tool(s, "c1", "exec_command", `{"command":"sleep 30"}`, "", false)
	// Time moves on the window's clock: past bgMinAge the command counts.
	s.mu.Lock()
	base := time.Now()
	now := base
	s.clock = func() time.Time { return now }
	tk := v.tasks["chat-bg-wait"]
	tk.stepAt = map[string]time.Time{}
	for _, e := range tk.session.Entries {
		if e.Busy() {
			tk.stepAt[e.Key] = base
		}
	}
	now = base.Add(2 * time.Second)
	s.mu.Unlock()
	tt.Frame()
	if !tt.HasText("后台任务 · 1 个运行中") {
		t.Fatalf("exec_command is not a command in 后台; texts: %v", tt.Texts())
	}
}

// TestReviewBackgroundIsCommands: 后台 lists running commands only, not a
// read or an edit.
func TestReviewBackgroundIsCommands(t *testing.T) {
	s, tt := newShell(t)
	tt.SetSize(1280, 860)
	v := taskPage(t, s, t.TempDir())
	r := &ev{sid: "chat-bg"}
	r.status(s, "running")
	r.user(s, "看看文件")
	openPage(s, v, "chat-bg")
	r.tool(s, "r1", "read", `{"file_path":"data.csv"}`, "", false)
	tt.Frame()
	openRail(t, tt)
	if err := tt.Click("打开"); err != nil {
		t.Fatalf("no ＋ menu: %v; texts: %v", err, tt.Texts())
	}
	tt.Frame()
	if tt.HasText("个运行中") {
		t.Fatalf("a read is listed in 后台; texts: %v", tt.Texts())
	}
	r.tool(s, "b1", "bash", `{"command":"sleep 30"}`, "", false)
	s.mu.Lock()
	base := time.Now()
	now := base
	s.clock = func() time.Time { return now }
	tk := v.tasks["chat-bg"]
	tk.stepAt = map[string]time.Time{}
	for _, e := range tk.session.Entries {
		if e.Busy() {
			tk.stepAt[e.Key] = base
		}
	}
	now = base.Add(2 * time.Second)
	s.mu.Unlock()
	tt.Frame()
	if !tt.HasText("后台任务 · 1 个运行中") {
		t.Fatalf("a running command is not in 后台; texts: %v", tt.Texts())
	}
}

// quote is a JSON string literal for a command in a test.
func quote(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

// workingLines is how many lines on screen say what is going on: the texts
// that start with 正在, less a row's own name that a text of it repeats
// (「正在回复」 beside 「正在回复…」 is one line).
func workingLines(tt *ui.Tester) int {
	var lines []string
	for _, t := range tt.Texts() {
		if strings.HasPrefix(t, "正在") {
			lines = append(lines, t)
		}
	}
	n := 0
	for i, a := range lines {
		name := false
		for j, b := range lines {
			if i != j && len(b) > len(a) && strings.HasPrefix(b, a) {
				name = true
			}
		}
		if !name {
			n++
		}
	}
	return n
}

// answers are the answers on approvals a task keeps, read under the lock.
func answers(s *Shell, tk *taskView) []decision {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]decision(nil), tk.decided...)
}

// TestReviewAnswerBeforeTheCall: an approval answered before its call is in
// the transcript shows what the user chose at once, not at the next reply.
func TestReviewAnswerBeforeTheCall(t *testing.T) {
	s, tt := newShell(t)
	v := taskPage(t, s, t.TempDir())
	r := &ev{sid: "chat-early"}
	r.status(s, "running")
	r.user(s, "跑一下")
	openPage(s, v, "chat-early")
	a := &approval{runtimeID: "rt1", answer: make(chan string, 1),
		req: alrt.ApprovalRequest{RequestID: "r1", SessionID: "chat-early", ToolName: "bash", CallID: "c-not-yet"}}
	s.mu.Lock()
	v.approvals = append(v.approvals, a)
	s.slipTarget = a
	s.mu.Unlock()
	s.answerTarget()
	tt.Frame()
	ds := answers(s, v.tasks["chat-early"])
	if len(ds) != 1 || ds[0].choice != "允许" {
		t.Fatalf("the answer is not kept: %+v", ds)
	}
	if n := countText(tt, ds[0].text); n != 1 {
		t.Fatalf("%d lines of the answer, want 1; texts: %v", n, tt.Texts())
	}
}

// TestReviewAnswerAfterRestore: a task restored from its snapshot (the app
// restarted, or a live session resynced) still finds an approval's call: the
// line names its command, and the command waiting is not in 后台.
func TestReviewAnswerAfterRestore(t *testing.T) {
	s, tt := newShell(t)
	tt.SetSize(1280, 860)
	v := taskPage(t, s, t.TempDir())
	r := &ev{sid: "chat-back"}
	r.status(s, "running")
	r.user(s, "跑一下")
	openPage(s, v, "chat-back")
	r.tool(s, "c1", "bash", `{"command":"echo restored"}`, "", false)
	s.mu.Lock()
	tk := v.tasks["chat-back"]
	tk.session.RestoreLive(tk.session.Snapshot())
	a := &approval{runtimeID: "rt1", answer: make(chan string, 1),
		req: alrt.ApprovalRequest{RequestID: "r1", SessionID: "chat-back", ToolName: "bash", CallID: "c1"}}
	v.approvals = append(v.approvals, a)
	s.mu.Unlock()
	tt.Frame()
	if tt.HasText("后台") {
		t.Fatalf("a command waiting for its answer is in 后台; texts: %v", tt.Texts())
	}
	s.mu.Lock()
	s.slipTarget = a
	s.mu.Unlock()
	s.answerTarget()
	tt.Frame()
	if ds := answers(s, tk); len(ds) != 1 || ds[0].doing != "echo restored" || countText(tt, "已允许") != 1 {
		t.Fatalf("the line lost its command after a restore: %+v; texts: %v", ds, tt.Texts())
	}
}
