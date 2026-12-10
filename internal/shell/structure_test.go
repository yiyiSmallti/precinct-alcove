package shell

// The task page's structure: one thing said once. A turn's work is one line
// that opens into its steps, the thinking stays behind it, a confirmation
// waits above the box it was typed in, queued words stay above the box, and
// the rail says each fact once, in one column.
//
// The failure modes, written before the code:
//   - every command and every paragraph of thinking takes a line of its own,
//     so the reply is buried;
//   - the approval floats over the work, or only shows after the 等你处理
//     page has been visited;
//   - the composer carries a button per choice, and a queued message is lost
//     or replaces the one being typed;
//   - the rail stacks a pull request's whole checklist and the repository's
//     tree above the task's own changes;
//   - a task's name is its folder, so five of them read the same.

import (
	"context"
	"encoding/json"
	"fmt"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/credentials"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/forge"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/worktree"
	alrt "github.com/yiyiSmallti/precinct-alcove/internal/runtime"
	"github.com/yiyiSmallti/precinct-alcove/internal/runtime/events"
)

// countText is how many of the frame's texts contain s.
func countText(tt *ui.Tester, s string) int {
	n := 0
	for _, t := range tt.Texts() {
		if strings.Contains(t, s) {
			n++
		}
	}
	return n
}

// TestStructureTurnIsOneLine: five commands and a long reasoning in one turn
// are one line that opens into each of them; the thinking is not on screen
// until the line is open.
func TestStructureTurnIsOneLine(t *testing.T) {
	s, tt := newShell(t)
	tt.SetSize(1280, 860)
	v := taskPage(t, s, t.TempDir())
	r := &ev{sid: "chat-fold"}
	r.status(s, "running")
	r.user(s, "把 data/ 下的报表汇总")
	openPage(s, v, "chat-fold")

	// A reasoning as it streams, then the five commands it planned.
	live, _ := json.Marshal(map[string]any{"sessionId": "chat-fold", "kind": "chunk", "turn": 1, "step": 1, "attempt": "a1",
		"chunk": map[string]any{"type": "reasoning-delta", "index": 0, "text": "第 1 步：先看报表。"}})
	s.OnEvent("rt1", alrt.Event{Method: "session.live", Params: live})
	descs := []string{"列出报表", "汇总 7 月", "汇总 8 月", "汇总 9 月", "写报告"}
	for i, d := range descs {
		r.tool(s, fmt.Sprintf("c%d", i), "bash", fmt.Sprintf(`{"command":"echo %d","description":%q}`, i, d), "ok", true)
	}
	r.status(s, "idle")
	tt.Frame()

	if !tt.HasText("运行了 5 条命令") {
		t.Fatalf("the turn is not one line; texts: %v", tt.Texts())
	}
	for _, gone := range append([]string{"第 1 步：先看报表"}, descs...) {
		if tt.HasText(gone) {
			t.Fatalf("%q is on screen with the line closed; texts: %v", gone, tt.Texts())
		}
	}
	clickLine(t, tt, "运行了 5 条命令")
	tt.Frame()
	for _, want := range append([]string{"第 1 步：先看报表"}, descs...) {
		if !tt.HasText(want) {
			t.Errorf("the opened line does not show %q; texts: %v", want, tt.Texts())
		}
	}
}

// TestStructureApprovalSitsAboveTheInput: a task opened with a confirmation
// waiting shows it at once, above the box, and 等你确认 only in the sidebar;
// allowing it takes the block away and leaves the line of what was chosen.
func TestStructureApprovalSitsAboveTheInput(t *testing.T) {
	s, tt := newShell(t)
	tt.SetSize(1280, 860)
	v := taskPage(t, s, t.TempDir())
	taskWithSubagents(t, s, v, "chat-appr", []struct{ child, task string }{
		{"sub-a", "把报告转到桌面"},
	}, true)
	openPage(s, v, "chat-other")

	done := make(chan string, 1)
	go func() {
		out, _ := s.Approve(context.Background(), "rt1", alrt.ApprovalRequest{RequestID: "r1", SessionID: "chat-appr", ToolName: "bash",
			CallID: "c1", Reason: "write outside", DisplayReason: alrt.LocalText{"zh": "命令要写工作区外的桌面"}})
		done <- out
	}()
	until(t, tt, s, func() bool { return len(v.approvals) == 1 })

	// Opening the task shows the block at once: no trip through 等你处理.
	s.mu.Lock()
	v.current = "chat-appr"
	s.mu.Unlock()
	tt.Frame()
	if !tt.HasText("要在工作区外运行命令") || !tt.HasText("命令要写工作区外的桌面") {
		t.Fatalf("the confirmation is not on the page it belongs to; texts: %v", tt.Texts())
	}
	if n := countText(tt, "等你确认"); n != 1 {
		t.Fatalf("等你确认 is said %d times; texts: %v", n, tt.Texts())
	}
	card, ok := tt.Find("要在工作区外运行命令")
	box, okBox := tt.Find("消息")
	if !ok || !okBox {
		t.Fatalf("no card or no box; texts: %v", tt.Texts())
	}
	if card.Y > box.Y {
		t.Fatalf("the confirmation is at %v, the box at %v: not above the input", card.Y, box.Y)
	}

	if err := tt.Click("允许"); err != nil {
		t.Fatal(err)
	}
	select {
	case out := <-done:
		if out != alrt.AllowedOnce {
			t.Fatalf("allowed %q", out)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("允许 did not answer the request")
	}
	until(t, tt, s, func() bool { return len(v.approvals) == 0 })
	tt.Frame()
	if tt.HasText("要在工作区外运行命令") {
		t.Fatalf("the answered confirmation still shows; texts: %v", tt.Texts())
	}
	if n := countText(tt, "等你确认"); n != 0 {
		t.Fatalf("等你确认 stays after the answer: %d; texts: %v", n, tt.Texts())
	}
	if !tt.HasText("你选了允许") {
		t.Fatalf("the conversation keeps no line of the choice; texts: %v", tt.Texts())
	}
}

// TestStructureQueueSitsAboveTheInput: Enter while the task runs queues the
// message above the box, not in the conversation; 撤回编辑 takes it back to
// the box, and 插入 hands it to the turn. The thinking effort is under the
// box, in the picker the old composer had.
func TestStructureQueueSitsAboveTheInput(t *testing.T) {
	s, tt := newShell(t)
	tt.SetSize(1280, 860)
	s.creds = []credentials.Credential{{ID: "c1", Label: "DeepSeek", Provider: "deepseek-official", Model: "deepseek-v4-pro"}}
	// What a goroutine posts to the window runs at once, unless hold is
	// set: then it waits in held until the test lets it run.
	var hold atomic.Bool
	var heldMu sync.Mutex
	var held []func()
	s.Post = func(fn func()) {
		if hold.Load() {
			heldMu.Lock()
			held = append(held, fn)
			heldMu.Unlock()
			return
		}
		fn()
	}
	v := taskPage(t, s, t.TempDir())
	r := &ev{sid: "chat-q"}
	r.status(s, "running")
	r.user(s, "整理待办")
	openPage(s, v, "chat-q")
	s.mu.Lock()
	tk := v.tasks["chat-q"]
	tk.meta.Runtime = alrt.KindIndex
	// The conversation took half of what its model holds: the foot says so.
	_, limit := s.runModel(*s.defaultCred())
	tk.session.Context = limit / 2
	s.mu.Unlock()
	tt.Frame()

	// The model and its thinking effort stand under the box, and open there.
	chip, ok := tt.Find("deepseek-v4-pro")
	box, okBox := tt.Find("消息")
	if !ok || !okBox {
		t.Fatalf("no run controls or no box; texts: %v", tt.Texts())
	}
	if chip.Y < box.Y {
		t.Fatalf("the run controls at %v are above the box at %v", chip.Y, box.Y)
	}
	// The whole foot: the thinking effort and the context usage are there,
	// under the box, not only the executor and the permission.
	effort, okEffort := tt.Find("默认")
	context, okContext := tt.Find("上下文 50%")
	if !okEffort || !okContext || effort.Y < box.Y || context.Y < box.Y {
		t.Fatalf("the foot is missing the thinking effort or the context: effort %v, context %v; texts: %v", okEffort, okContext, tt.Texts())
	}
	if !tt.HasText("工作区内放行") {
		t.Fatalf("the foot has no permission; texts: %v", tt.Texts())
	}
	if err := tt.Click("deepseek-v4-pro"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("思考强度") {
		t.Fatalf("the run panel has no thinking effort; texts: %v", tt.Texts())
	}
	if err := tt.Click("deepseek-v4-pro"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()

	// Enter queues it above the box; the conversation does not take it.
	if err := tt.Click("消息"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	tt.Type("先看发票")
	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	if n := countText(tt, "先看发票"); n != 1 {
		t.Fatalf("the queued message is shown %d times; texts: %v", n, tt.Texts())
	}
	row, ok := tt.Find("先看发票")
	if !ok || row.Y > box.Y {
		t.Fatalf("the queued message is not above the box; texts: %v", tt.Texts())
	}
	if !tt.HasText("撤回编辑") || !tt.HasText("插入") {
		t.Fatalf("the queue has no 撤回编辑 or 插入; texts: %v", tt.Texts())
	}

	// 撤回编辑 takes it out of the queue and puts it back in the box.
	if err := tt.Click("撤回编辑"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	s.mu.Lock()
	back, queued := tk.input, len(tk.queued)
	s.mu.Unlock()
	if back != "先看发票" || queued != 0 {
		t.Fatalf("after 撤回编辑: input %q, queued %d", back, queued)
	}
	if tt.HasText("撤回编辑") {
		t.Fatalf("the recalled message still has its queue row; texts: %v", tt.Texts())
	}

	// It goes back to the queue, and 插入 hands it to the running turn at
	// once: out of the queue, into the turn's own lines. The send runs off
	// the UI thread; with no runtime behind it, it fails and its answer is
	// held back until the check is made, so the check never races it.
	tt.Frame()
	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	hold.Store(true)
	if err := tt.Click("插入"); err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	queued, steer := len(tk.queued), append([]string(nil), tk.steering...)
	s.mu.Unlock()
	if queued != 0 || len(steer) != 1 || steer[0] != "先看发票" {
		t.Fatalf("插入 left queued %d, steering %v", queued, steer)
	}
	hold.Store(false)
	heldMu.Lock()
	later := held
	held = nil
	heldMu.Unlock()
	for _, fn := range later {
		fn()
	}
	// The runtime takes it: the message is the conversation's own user line.
	// (With no workspace behind the send it fails and restores the text to
	// the queue; what 插入 does is empty the queue into the turn at once.)
	r.user(s, "先看发票")
	tt.Frame()
	s.mu.Lock()
	in := false
	for _, e := range tk.session.Entries {
		if e.Kind == events.User && e.Text == "先看发票" {
			in = true
		}
	}
	s.mu.Unlock()
	if !in || !tt.HasText("先看发票") {
		t.Fatalf("the inserted message did not reach the conversation; texts: %v", tt.Texts())
	}

	// A read-only task (its runtime is not there) says the same four things
	// under its box.
	s2, tt2 := newShell(t)
	tt2.SetSize(1280, 860)
	s2.creds = []credentials.Credential{{ID: "c1", Label: "DeepSeek", Provider: "deepseek-official", Model: "deepseek-v4-pro"}}
	v2 := taskPage(t, s2, t.TempDir())
	openPage(s2, v2, "chat-ro")
	s2.mu.Lock()
	v2.tasks["chat-ro"].meta.Runtime = "dsh"
	_, limit2 := s2.runModel(*s2.defaultCred())
	v2.tasks["chat-ro"].session.Context = limit2 / 2
	s2.mu.Unlock()
	tt2.Frame()
	if !tt2.HasText("只读") {
		t.Fatalf("the task is not read-only; texts: %v", tt2.Texts())
	}
	box2, okBox2 := tt2.Find("消息")
	model2, okModel2 := tt2.Find("deepseek-v4-pro")
	effort2, okEffort2 := tt2.Find("默认")
	context2, okContext2 := tt2.Find("上下文 50%")
	if !okBox2 || !okModel2 || !okEffort2 || !okContext2 ||
		model2.Y < box2.Y || effort2.Y < box2.Y || context2.Y < box2.Y {
		t.Fatalf("a read-only task's foot is missing the model, the effort or the context; texts: %v", tt2.Texts())
	}
	if !tt2.HasText("工作区内放行") {
		t.Fatalf("a read-only task's foot has no permission; texts: %v", tt2.Texts())
	}
}

// twoFailures is a stand-in forge answering one folder with a pull request
// whose two checks failed.
type twoFailures struct{ dir string }

func (f *twoFailures) lookup(ctx context.Context, dir, known string, o forge.Options) (*forge.PR, error) {
	if dir != f.dir {
		return nil, nil
	}
	return &forge.PR{Forge: "gitea", URL: "https://gitea.test/acme/app/pulls/7", Number: 7,
		Title: "给问候加上名字", State: "open", Branch: "feat/greet", Base: "main",
		Checks: []forge.Check{{Name: "ci / test", State: "failure"}, {Name: "lint", State: "failure"}}}, nil
}

// TestStructureRailSaysEachThingOnce: the rail is one column, 环境 first,
// the pull request in a line that opens its checks, the files the task
// changed, and no 上下文 of its own; a task without a pull request has no
// 拉取请求 section.
func TestStructureRailSaysEachThingOnce(t *testing.T) {
	dir := t.TempDir()
	f := &twoFailures{dir: dir}
	old := app.LookupPR
	app.LookupPR = f.lookup
	t.Cleanup(func() { app.LookupPR = old })

	s, tt := newShell(t)
	tt.SetSize(1280, 860)
	v := taskPage(t, s, dir)
	r := &ev{sid: "chat-rail"}
	r.status(s, "running")
	r.user(s, "改问候")
	openPage(s, v, "chat-rail")
	s.mu.Lock()
	v.tasks["chat-rail"].meta.Worktree = &worktree.Info{Name: "wt", Path: dir, Branch: "feat/greet", Base: "main"}
	s.mu.Unlock()
	r.tool(s, "c1", "write", `{"file_path":"greet.go","content":"package greet\n"}`, "ok", true)
	until(t, tt, s, func() bool { return v.tasks["chat-rail"].pr.pr != nil })
	r.status(s, "idle")
	tt.Frame()

	// 摘要 says where the task runs and what its pull request is.
	if err := tt.Click("摘要"); err != nil {
		t.Fatalf("the column's menu has no 摘要: %v; texts: %v", err, tt.Texts())
	}
	tt.Frame()
	env, ok := tt.Find("环境")
	pr, okPR := tt.Find("拉取请求")
	if !ok || !okPR {
		t.Fatalf("the 摘要 panel is missing 环境 or 拉取请求; texts: %v", tt.Texts())
	}
	if !(env.Y < pr.Y) {
		t.Fatalf("the panel runs 环境 %v, 拉取请求 %v", env.Y, pr.Y)
	}
	if tt.HasText("上下文") {
		t.Fatalf("a 上下文 section in the rail; texts: %v", tt.Texts())
	}
	if !tt.HasText("2 项失败") {
		t.Fatalf("the pull request does not say 2 项失败; texts: %v", tt.Texts())
	}
	if err := tt.Click("2 项失败"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	for _, want := range []string{"ci / test", "lint", "在 Gitea 打开"} {
		if !tt.HasText(want) {
			t.Errorf("the opened pull request does not show %q; texts: %v", want, tt.Texts())
		}
	}
	// 改动 is a panel of its own, with the way into the tree.
	if err := tt.Click("打开面板"); err != nil {
		t.Fatalf("no way to open another panel: %v; texts: %v", err, tt.Texts())
	}
	tt.Frame()
	if err := tt.Click("改动"); err != nil {
		t.Fatalf("the 打开面板 menu has no 改动: %v; texts: %v", err, tt.Texts())
	}
	tt.Frame()
	if !tt.HasText("浏览全部文件") {
		t.Fatalf("the 改动 panel has no way into the tree; texts: %v", tt.Texts())
	}

	// No pull request, no section.
	s2, tt2 := newShell(t)
	tt2.SetSize(1280, 860)
	v2 := taskPage(t, s2, t.TempDir())
	openPage(s2, v2, "chat-none")
	tt2.Frame()
	if err := tt2.Click("摘要"); err != nil {
		t.Fatalf("the column's menu has no 摘要: %v; texts: %v", err, tt2.Texts())
	}
	tt2.Frame()
	if tt2.HasText("拉取请求") {
		t.Fatalf("a 拉取请求 section on a task that has none; texts: %v", tt2.Texts())
	}
}

// TestStructureTaskNameFromTheFirstSentence: the first message names the
// task, short, the same in the sidebar and the title bar, never the folder.
func TestStructureTaskNameFromTheFirstSentence(t *testing.T) {
	s, tt := newShell(t)
	v := openWorkspace(s, "rt1")
	s.OnEvent("rt1", alrt.Event{Method: "session.event", Params: json.RawMessage(`{"sessionId":"chat-name","event":{"type":"user/message","seq":1,"data":{"id":"u1","role":"user","source":{"kind":"user"},"content":[{"type":"text","text":"修一下 PR 175 的 CI"}]}}}`)})
	tt.Frame()
	if !tt.HasText("修一下 PR 175 的 CI") {
		t.Fatalf("the sidebar does not name the task; texts: %v", tt.Texts())
	}
	if tt.HasText("新任务，在") {
		t.Fatalf("the task is named after its folder; texts: %v", tt.Texts())
	}
	if err := tt.Click("修一下 PR 175 的 CI"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	s.mu.Lock()
	title := taskTitle(v.tasks["chat-name"])
	s.mu.Unlock()
	if len([]rune(title)) > 16 || strings.Contains(title, "新任务，在") {
		t.Fatalf("the task's name is %q", title)
	}
}

// TestStructureScreens draws the task page the structure changed into
// $ALCOVE_SCREENS: the folded turns and the rail, the confirmation above the
// box, and the narrow window with the rail folded, light and dark.
func TestStructureScreens(t *testing.T) {
	dir := os.Getenv("ALCOVE_SCREENS")
	if dir == "" {
		t.Skip("set ALCOVE_SCREENS to a folder")
	}
	os.MkdirAll(dir, 0o755)
	for _, dark := range []bool{false, true} {
		s, tt := newShell(t)
		tt.SetDark(dark)
		tt.SetScale(2)
		tt.SetSize(1280, 860)
		tt.SetTitleBar(ui.TitleBar{Height: 38, Left: 78})
		v := demo(t, s)
		suffix := "light"
		if dark {
			suffix = "dark"
		}
		shot := func(name string) {
			tt.Frame()
			tt.Advance(time.Second)
			tt.Frame()
			f, err := os.Create(filepath.Join(dir, name+"-"+suffix+".png"))
			if err != nil {
				t.Fatal(err)
			}
			png.Encode(f, tt.Image())
			f.Close()
		}
		s.mu.Lock()
		v.current = "chat-today"
		s.mu.Unlock()
		shot("task-structure")
		s.mu.Lock()
		v.current = "chat-report"
		s.mu.Unlock()
		shot("task-structure-approval")
	}
	// A narrow window: the rail folded away, its count on the title bar.
	s, tt := newShell(t)
	tt.SetScale(2)
	tt.SetSize(1000, 860)
	tt.SetTitleBar(ui.TitleBar{Height: 38, Left: 78})
	v := demo(t, s)
	s.mu.Lock()
	v.current = "chat-report"
	v.tasks["chat-report"].side.folded = true
	s.mu.Unlock()
	tt.Frame()
	tt.Advance(time.Second)
	tt.Frame()
	f, err := os.Create(filepath.Join(dir, "task-structure-narrow.png"))
	if err != nil {
		t.Fatal(err)
	}
	png.Encode(f, tt.Image())
	f.Close()
}
