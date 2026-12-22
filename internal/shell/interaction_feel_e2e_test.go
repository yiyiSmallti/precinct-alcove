//go:build e2e && !windows

package shell

// How the window answers the hand, on real task runs: where the keyboard
// goes, what stays put under the pointer, what a key does, and how long a
// frame takes. Screenshots do not show any of this.
//
// The ways it can fail, each a row of the report:
//
//	focus   a task just opened (a click, ⌘K, ⇧⌘]) does not take typing
//	focus   the box loses the keyboard after a send, an answered card, a
//	        closed palette, a chosen menu item
//	draft   words typed on one task are gone, or on another task, after a
//	        switch
//	ime     a composition is cut while the turn's state changes around it
//	scroll  reading further up is pulled down by what streams in
//	scroll  a message sent from further up lands out of sight
//	scroll  a fold opened at the foot moves away from the pointer
//	scroll  a task shown again is not where it was left
//	keys    Esc does not stop the turn, or stops it when it meant to close
//	        a menu
//	click   a press is lost because the button moved or was rebuilt
//	        between press and release
//	frame   a long conversation draws so slowly that typing in it lags
//
// Needs ALCOVE_E2E_NODE, ALCOVE_E2E_INDEX_BIN and ALCOVE_RUNTIME_MODULES
// (absolute paths). Writes e2e/report/interaction-feel.md.

import (
	"context"
	"fmt"
	"image/png"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/e2e/fakemodel"
	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/tasks"
	"github.com/yiyiSmallti/precinct-alcove/internal/runtime/events"
)

const (
	feelSteps = "逐个检查三个文件"
	feelLong  = "写一份很长的说明"
	feelHold  = "一直跑着别停"
	feelAsk   = "写到工作区外面去"
	feelShort = "随便说一句"
)

func feelRespond(out string) func([]byte) (*fakemodel.ToolCall, string) {
	bash := func(cmd, desc string) (*fakemodel.ToolCall, string) {
		return &fakemodel.ToolCall{Name: "bash", Input: map[string]any{"command": cmd, "description": desc}}, ""
	}
	long := func(n int) string {
		var b strings.Builder
		for i := 1; i <= n; i++ {
			fmt.Fprintf(&b, "第 %d 段：这里把这一步做了什么、为什么这样做、结果是什么都写清楚，方便以后回来查。\n\n", i)
		}
		return b.String()
	}
	return func(body []byte) (*fakemodel.ToolCall, string) {
		last, step := jLastUser(body)
		switch {
		case strings.Contains(last, feelSteps):
			if step < 3 {
				return bash(fmt.Sprintf("printf 'line %%s\\n' 1 2 3 4 5 6 7 8; echo file %d", step+1), fmt.Sprintf("检查第 %d 个文件", step+1))
			}
			return nil, long(3)
		case strings.Contains(last, feelLong):
			return nil, long(120)
		case strings.Contains(last, feelHold):
			return bash("sleep 300", "跑一个很久的命令")
		case strings.Contains(last, feelAsk):
			if step == 0 {
				return &fakemodel.ToolCall{Name: "bash", Input: map[string]any{
					"command": fmt.Sprintf("echo ok > %q", filepath.Join(out, "外面.txt")), "description": "写到工作区外",
					"sandbox_permissions": "danger-full-access", "justification": "要写到工作区外",
				}}, ""
			}
			return nil, "写好了。"
		}
		return nil, "好。"
	}
}

func TestInteractionFeelEndToEnd(t *testing.T) {
	cfg := app.Config{AlcoveVersion: "0.1.0", MeshListenAddr: "-", Secrets: &memSecrets{m: map[string][]byte{}}}
	for _, setting := range []struct {
		env  string
		path *string
	}{{"ALCOVE_E2E_NODE", &cfg.Node}, {"ALCOVE_E2E_INDEX_BIN", &cfg.IndexBin}, {"ALCOVE_RUNTIME_MODULES", &cfg.RuntimeModules}} {
		if *setting.path = os.Getenv(setting.env); *setting.path == "" {
			t.Skipf("set %s to run Index e2e", setting.env)
		}
	}
	work := t.TempDir()
	cfg.DataDir, cfg.ScratchDir = filepath.Join(work, "data"), filepath.Join(work, "scratch")
	model, err := fakemodel.Start(0)
	if err != nil {
		t.Fatal(err)
	}
	defer model.Close()
	model.Respond = feelRespond(work)

	s := New(nil)
	cfg.Answerer, cfg.TaskChanged = s, s.TaskChanged
	a, err := app.New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	s.App = a
	a.OnEvent, a.OnRuntimeExit = s.OnEvent, s.OnExit
	t.Cleanup(a.Close)
	t.Cleanup(s.inboxSaves.Wait)
	t.Cleanup(s.saves.pending.Wait)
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
	dir := filepath.Join(work, "手感")
	os.MkdirAll(dir, 0o755)
	os.WriteFile(filepath.Join(dir, "README.md"), []byte("# 手感\n"), 0o644)
	ws, err := a.Workspaces.Create("手感", dir)
	if err != nil {
		t.Fatal(err)
	}
	s.Load()
	tt := ui.NewTester(s.View, 1280, 800)
	tt.SetTitleBar(ui.TitleBar{Height: 52, Left: 74})

	var rows []string
	check := func(name string, ok bool, detail string) {
		t.Helper()
		status := "PASS"
		if !ok {
			status = "FAIL"
			t.Errorf("%s: %s", name, detail)
		} else {
			t.Logf("ok %s: %s", name, detail)
		}
		rows = append(rows, fmt.Sprintf("| %s | %s | %s |", name, status, strings.ReplaceAll(detail, "|", "/")))
	}
	defer func() {
		out := os.Getenv("ALCOVE_E2E_REPORT_DIR")
		if out == "" {
			out = filepath.Join("..", "..", "e2e", "report")
		}
		os.MkdirAll(out, 0o755)
		body := "# 窗口的手感\n\n真实 Index 运行时加脚本模型；窗口由 ui.Tester 驱动，点击和按键都走界面。\n\n| 检查 | 结果 | 实测 |\n| --- | --- | --- |\n" + strings.Join(rows, "\n") + "\n"
		os.WriteFile(filepath.Join(out, "interaction-feel.md"), []byte(body), 0o644)
	}()
	shot := func(name string) {
		if d := os.Getenv("ALCOVE_SCREENS"); d != "" {
			os.MkdirAll(d, 0o755)
			if f, err := os.Create(filepath.Join(d, name+".png")); err == nil {
				png.Encode(f, tt.Image())
				f.Close()
			}
		}
	}
	settle := func() { tt.Frame(); tt.Advance(400 * time.Millisecond); tt.Frame() }
	wait := func(what string, cond func() bool) {
		t.Helper()
		deadline := time.Now().Add(60 * time.Second)
		for {
			s.mu.Lock()
			ok := cond()
			s.mu.Unlock()
			tt.Advance(50 * time.Millisecond)
			tt.Frame()
			if ok {
				return
			}
			if time.Now().After(deadline) {
				shot("timeout")
				t.Fatalf("等「%s」超时；界面：%v", what, tt.Texts())
			}
			time.Sleep(15 * time.Millisecond)
		}
	}
	click := func(label string) {
		t.Helper()
		if err := tt.Click(label); err != nil {
			shot("no-" + label)
			t.Fatalf("点「%s」: %v；界面：%v", label, err, tt.Texts())
		}
		tt.Frame()
	}
	s.mu.Lock()
	s.openPersonalWorkspace(ws.ID)
	v := s.view(ws.ID)
	s.mu.Unlock()
	settle()
	cur := func() *taskView { s.mu.Lock(); defer s.mu.Unlock(); return v.tasks[v.current] }
	idle := func(tk *taskView) func() bool {
		return func() bool {
			return len(tk.session.Entries) > 1 && !tk.session.Running() && !tk.starting && !tk.stopping
		}
	}
	// typed is what a key pressed now puts in box, taken out again.
	typed := func(box func() *string, probe string) (bool, string) {
		s.mu.Lock()
		before := *box()
		s.mu.Unlock()
		tt.Type(probe)
		tt.Frame()
		s.mu.Lock()
		after := *box()
		s.mu.Unlock()
		for range []rune(probe) {
			if after != before {
				tt.Key(0, ui.KeyBackspace)
			}
		}
		tt.Frame()
		return strings.Contains(after, probe), fmt.Sprintf("键入「%s」后输入框是「%s」", probe, after)
	}
	taskBox := func(tk *taskView) func() *string { return func() *string { return &tk.input } }
	newTask := func(prompt string) *taskView {
		t.Helper()
		tt.Key(ui.Cmd, ui.KeyN)
		settle()
		click("消息")
		tt.Type(prompt)
		tt.Key(0, ui.KeyEnter)
		wait("任务建好", func() bool { tk := v.tasks[v.current]; return tk != nil && len(tk.session.Entries) > 0 })
		return cur()
	}

	// 1. A new task's page takes typing at once, and goes on taking it as
	// the page turns into the task's.
	tt.Key(ui.Cmd, ui.KeyN)
	settle()
	ok, d := typed(func() *string { return &v.draft }, "a")
	check("focus ⌘N 后直接打字", ok, d)
	first := newTask(feelShort)
	ok, d = typed(taskBox(first), "b")
	check("focus 发出第一条后接着打字", ok, d)
	wait("第一条做完", idle(first))
	second := newTask(feelSteps)
	wait("第二条做完", idle(second))
	settle()

	// 2. Opening a task.
	click(taskTitle(first))
	settle()
	ok, d = typed(taskBox(first), "c")
	check("focus 点侧栏任务后直接打字", ok, d)
	click("消息")
	tt.Type("写到一半的话")
	tt.Key(ui.Cmd|ui.Shift, ui.KeyBracketLeft)
	settle()
	if cur() == first {
		tt.Key(ui.Cmd|ui.Shift, ui.KeyBracketRight)
		settle()
	}
	other := cur()
	check("keys ⇧⌘[ ] 换任务", other != nil && other != first, fmt.Sprintf("换到了 %v", other != nil && other != first))
	if other != nil && other != first {
		ok, d = typed(taskBox(other), "d")
		check("focus ⇧⌘[ ] 后直接打字", ok, d)
	}
	tt.Key(ui.Cmd, ui.KeyK)
	settle()
	tt.Type("随便")
	tt.Frame()
	tt.Key(0, ui.KeyEnter)
	settle()
	check("draft 换走再回来草稿还在", cur() == first && first.input == "写到一半的话", first.input)
	ok, d = typed(taskBox(first), "e")
	check("focus ⌘K 打开任务后直接打字", ok, d)
	click("消息")
	tt.Key(ui.Cmd, ui.KeyK)
	settle()
	tt.Key(0, ui.KeyEscape)
	settle()
	ok, d = typed(taskBox(first), "f")
	check("focus ⌘K 再 Esc 后接着打字", ok, d)
	tt.Key(ui.Cmd, ui.KeyComma)
	settle()
	s.mu.Lock()
	on := s.page
	s.mu.Unlock()
	tt.Key(0, ui.KeyEscape)
	settle()
	s.mu.Lock()
	back := s.page
	s.mu.Unlock()
	check("keys 设置里按 Esc 回到任务", on == PageSettings && back == pageWS+ws.ID, "Esc 后在 "+back)
	// 4. Long text streaming in.
	model.Pace = 60 * time.Millisecond
	long := newTask(feelLong)
	wait("长回复开始并超出一屏", func() bool { return long.scroll.MaxY > 300 })
	tt.Wheel(760, 400, 0, -200)
	tt.Advance(300 * time.Millisecond)
	tt.Frame()
	y0, m0 := long.scroll.Y, long.scroll.MaxY
	wait("又来了一段", func() bool { return long.scroll.MaxY > m0+150 || !long.session.Running() })
	check("scroll 往上看时不被拉回底部", abs32(long.scroll.Y-y0) < 2 && y0 < m0-1 && long.scroll.MaxY > m0+1, fmt.Sprintf("停在 %.0f，之后 %.0f；底部 %.0f → %.0f", y0, long.scroll.Y, m0, long.scroll.MaxY))
	click("消息")
	tt.Compose("zhong", 5)
	wait("组字中回复写完", idle(long))
	tt.Compose("", 0)
	tt.Type("中")
	tt.Frame()
	check("ime 组字时一轮结束，字还在", strings.Contains(long.input, "中"), "输入框是「"+long.input+"」")
	model.Pace = 0
	tt.Wheel(760, 400, 0, -900)
	settle()
	up, upMax := long.scroll.Y, long.scroll.MaxY
	click("消息")
	tt.Type(feelShort)
	tt.Key(0, ui.KeyEnter)
	wait("追问做完", idle(long))
	settle()
	shot("sent-from-above")
	check("scroll 往上看时发消息，会看到它", up < upMax-1 && long.scroll.Y >= long.scroll.MaxY-1, fmt.Sprintf("发送前 %.0f/%.0f，发送后 %.0f/%.0f", up, upMax, long.scroll.Y, long.scroll.MaxY))
	tt.Wheel(760, 400, 0, -300)
	settle()
	left := long.scroll.Y
	s.mu.Lock()
	s.openTask(v, first.meta.ID)
	s.mu.Unlock()
	settle()
	s.mu.Lock()
	s.openTask(v, long.meta.ID)
	s.mu.Unlock()
	settle()
	check("scroll 切走再回来停在原处", left < long.scroll.MaxY-1 && abs32(long.scroll.Y-left) < 2, fmt.Sprintf("离开时 %.0f，回来 %.0f", left, long.scroll.Y))

	// A fold opened at the foot of a conversation that scrolls stays
	// under the pointer.
	click("消息")
	tt.Type(feelSteps)
	tt.Key(0, ui.KeyEnter)
	wait("步骤做完", func() bool { return long.session.Running() })
	wait("步骤做完", idle(long))
	settle()
	fold := ""
	for _, x := range tt.Texts() {
		if strings.HasPrefix(x, "共 ") && strings.Contains(x, "步") {
			fold = x
		}
	}
	if fold == "" {
		check("scroll 有可展开的步骤", false, fmt.Sprint(tt.Texts()))
	} else {
		// The latest turn's work is open: the first click folds it, the
		// second opens it again, and the line stays under the pointer.
		was, _ := tt.Find(fold)
		for _, act := range []string{"折叠", "展开"} {
			tt.ClickAt(was.X+was.W/2, was.Y+was.H/2)
			settle()
			now, seen := tt.Find(fold)
			shot("fold-" + act)
			check("scroll "+act+"步骤后那一行不动", seen && abs32(now.Y-was.Y) < 2, fmt.Sprintf("y 从 %.0f 到 %.0f，看得见=%v", was.Y, now.Y, seen))
			if seen {
				was = now
			}
		}
	}

	// 5. A card answered.
	ask := newTask(feelAsk)
	wait("要确认", func() bool { as, _ := v.pending(ask); return len(as) > 0 })
	settle()
	click("消息")
	click("允许")
	ok, d = typed(taskBox(ask), "g")
	check("focus 点「允许」后接着打字", ok, d)
	wait("写好了", idle(ask))
	click("消息")
	click("运行设置")
	tt.Key(0, ui.KeyEscape)
	tt.CloseMenu()
	settle()
	ok, d = typed(taskBox(ask), "h")
	check("focus 打开又关掉运行设置菜单后接着打字", ok, d)

	// 6. Esc.
	hold := newTask(feelHold)
	wait("在跑命令", func() bool { return hold.session.Running() && len(hold.session.Entries) > 1 })
	settle()
	click("消息")
	tt.Type("/")
	settle()
	tt.Key(0, ui.KeyEscape)
	settle()
	s.mu.Lock()
	stopped := hold.stopping || !hold.session.Running()
	s.mu.Unlock()
	check("keys Esc 先关「/」菜单，不停任务", !stopped, fmt.Sprintf("停了=%v，输入框「%s」", stopped, hold.input))
	for hold.input != "" {
		tt.Key(0, ui.KeyBackspace)
		tt.Frame()
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	s.mu.Lock()
	stopped = hold.stopping || !hold.session.Running()
	s.mu.Unlock()
	check("keys Esc 停下正在跑的一轮", stopped, fmt.Sprintf("停了=%v", stopped))
	if !stopped {
		s.mu.Lock()
		s.stop(v, hold)
		s.mu.Unlock()
	}
	wait("停下", idle(hold))

	// 7. How long a frame takes as a conversation grows.
	frame := func(n int) (time.Duration, time.Duration) {
		s.mu.Lock()
		big := s.addTask(v, tasks.Task{ID: fmt.Sprintf("chat-big-%d", n), Title: fmt.Sprintf("长对话 %d 轮", n), Runtime: "index"})
		for i := range n {
			big.session.Entries = append(big.session.Entries,
				&events.Entry{Key: fmt.Sprintf("u%d", i), Kind: events.User, Text: fmt.Sprintf("第 %d 个问题：帮我看看这个文件", i)})
			for k := range 4 {
				big.session.Entries = append(big.session.Entries, &events.Entry{Key: fmt.Sprintf("t%d-%d", i, k), Kind: events.Tool, ToolName: "bash",
					Args: fmt.Sprintf(`{"command":"go test ./pkg%d","description":"跑第 %d 组测试"}`, k, k), Text: strings.Repeat("ok  pkg 0.1s\n", 20)})
			}
			big.session.Entries = append(big.session.Entries,
				&events.Entry{Key: fmt.Sprintf("a%d", i), Kind: events.Assistant, Text: "看完了。\n\n- 第一点：**重点**在这里\n- 第二点：`code` 也要改\n\n```go\nfunc main() { println(1) }\n```\n"})
		}
		s.openTask(v, big.meta.ID)
		s.mu.Unlock()
		settle()
		click("消息")
		var key []time.Duration
		for range 15 {
			t0 := time.Now()
			tt.Type("x")
			key = append(key, time.Since(t0))
		}
		slices.Sort(key)
		return key[len(key)/2], key[len(key)-1]
	}
	m10, x10 := frame(10)
	m200, x200 := frame(200)
	m600, x600 := frame(600)
	check("frame 长对话里打字跟手", m600 < 50*time.Millisecond, fmt.Sprintf("每个键：10 轮 %v（最慢 %v），200 轮 %v（%v），600 轮 %v（%v）",
		m10.Round(100*time.Microsecond), x10.Round(100*time.Microsecond), m200.Round(100*time.Microsecond), x200.Round(100*time.Microsecond), m600.Round(100*time.Microsecond), x600.Round(100*time.Microsecond)))
}
