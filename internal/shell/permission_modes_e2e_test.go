//go:build e2e && darwin

package shell

// Index's permission modes from the window, end to end with a real Index
// and a scripted model: the composer's chip puts a new task in 计划模式;
// there Index refuses edits, runs commands read-only and hands its plan
// over as a question card; picking 开始做，自动接受编辑 switches the
// session, the chip and the saved task; later prompts carry the task's
// mode; a switch made while a turn runs reaches its next tool call.
//
// Failure modes, each checked below:
//  1. The chip's mode never reaches Index (no permissionMode on the
//     prompt): plan mode writes, or 确认每一步 does not ask.
//  2. Plan mode leaks: the write tool refuses but a command writes the
//     workspace (it lies in the temporary folder, which commands may
//     otherwise write).
//  3. The plan card shows raw Markdown, or no plan; approved, the chip or
//     the saved task stays in plan mode, or the next steps still carry the
//     plan note and exit_plan_mode; the switch's line reads as a turn that
//     stopped.
//  4. 自动接受编辑 asks for edits, or runs commands without asking.
//  5. A switch made while a turn runs waits for the next message.
//  6. Asked and declined, the edit happens anyway.
//  7. Another device (the phone) changes the task's mode and the window
//     keeps showing the old one until it reloads.
//  8. A new task's mode changed while its runtime starts, with no session
//     yet to take it, is lost: the first prompt carries the mode the
//     message was sent with.
//  9. While the window mirrors another device, the phone changes one of
//     this device's tasks: the change lands on the mirrored device's view
//     of a task with the same id, and the local task keeps the old mode
//     (to be saved back over the phone's by its next status change).
//  10. On another device's task, a change from 完全放行 to 工作区内放行
//     that does not get there leaves the chip on 工作区内放行 while the
//     task still runs in 完全放行 there.
//
// Needs ALCOVE_E2E_NODE, ALCOVE_E2E_INDEX_BIN and ALCOVE_RUNTIME_MODULES
// (absolute paths). Writes e2e/report/permission-modes.md; with
// ALCOVE_PERMISSION_SCREENS set, screenshots there too.

import (
	"context"
	"encoding/json"
	"fmt"
	"image/png"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/e2e/fakemodel"
	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/permission"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/tasks"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/workspace"
	"github.com/yiyiSmallti/precinct-alcove/internal/mesh"
	alrt "github.com/yiyiSmallti/precinct-alcove/internal/runtime"
	"github.com/yiyiSmallti/precinct-alcove/internal/runtime/events"
)

var modeTurnRe = regexp.MustCompile(`【第(\d)轮】`)

// modeRequest is what the model saw at one step of a turn.
type modeRequest struct {
	turn, step int
	tools      []string
	planNote   bool
	results    []string // tool results since the turn's prompt; errors start with "ERR "
}

func (r modeRequest) hasTool(name string) bool {
	for _, t := range r.tools {
		if t == name {
			return true
		}
	}
	return false
}

// modeModel scripts each turn by its 【第N轮】 marker and step.
type modeModel struct {
	mu    sync.Mutex
	reqs  []modeRequest
	gated chan struct{} // closed when turn 3 asks for its first step
	gate  chan struct{} // turn 3's first step waits for it
}

type modeBlock struct {
	Type    string          `json:"type"`
	Text    string          `json:"text"`
	Content json.RawMessage `json:"content"`
	IsError bool            `json:"is_error"`
}

func modeBlocks(raw json.RawMessage) []modeBlock {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return []modeBlock{{Type: "text", Text: s}}
	}
	var out []modeBlock
	json.Unmarshal(raw, &out)
	return out
}

func blockText(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	var parts []string
	for _, b := range modeBlocks(raw) {
		parts = append(parts, b.Text)
	}
	return strings.Join(parts, "\n")
}

const modePlan = "## 改动\n\n1. 新建 hello.txt，写一行 hello\n2. 跑 `echo ok` 确认\n\n**检查**：hello.txt 的内容是 hello"

func (m *modeModel) respond(body []byte) (*fakemodel.ToolCall, string) {
	var req struct {
		Messages []struct {
			Role    string          `json:"role"`
			Content json.RawMessage `json:"content"`
		} `json:"messages"`
		Tools []struct {
			Name string `json:"name"`
		} `json:"tools"`
	}
	if json.Unmarshal(body, &req) != nil {
		return nil, "好"
	}
	turn, at := 0, -1
	for i, msg := range req.Messages {
		if msg.Role != "user" {
			continue
		}
		for _, b := range modeBlocks(msg.Content) {
			if mm := modeTurnRe.FindStringSubmatch(b.Text); b.Type == "text" && mm != nil {
				turn, at = int(mm[1][0]-'0'), i
			}
		}
	}
	if turn == 0 {
		return nil, "好"
	}
	r := modeRequest{turn: turn, planNote: strings.Contains(string(body), "Plan mode is on")}
	for _, t := range req.Tools {
		r.tools = append(r.tools, t.Name)
	}
	for _, msg := range req.Messages[at+1:] {
		for _, b := range modeBlocks(msg.Content) {
			switch b.Type {
			case "tool_use":
				r.step++
			case "tool_result":
				res := blockText(b.Content)
				if b.IsError {
					res = "ERR " + res
				}
				r.results = append(r.results, res)
			}
		}
	}
	m.mu.Lock()
	m.reqs = append(m.reqs, r)
	m.mu.Unlock()
	call := func(name string, in map[string]any) (*fakemodel.ToolCall, string) {
		return &fakemodel.ToolCall{Name: name, Input: in}, ""
	}
	switch turn {
	case 1: // plan mode: try to write, both ways; hand the plan over; then do it
		switch r.step {
		case 0:
			return call("write", map[string]any{"file_path": "plan.txt", "content": "x\n"})
		case 1:
			return call("bash", map[string]any{"command": "echo hi > bash.txt; echo done"})
		case 2:
			return call("exit_plan_mode", map[string]any{"plan": modePlan})
		case 3:
			return call("write", map[string]any{"file_path": "hello.txt", "content": "hello\n"})
		case 4:
			return call("bash", map[string]any{"command": "echo ok"})
		}
		return nil, "第 1 轮做完了"
	case 2: // 确认每一步, declined
		if r.step == 0 {
			return call("write", map[string]any{"file_path": "hello.txt", "content": "hello2\n"})
		}
		return nil, "第 2 轮：你没同意，没改"
	case 3: // switched to 确认每一步 while this turn runs
		if r.step == 0 {
			close(m.gated)
			<-m.gate
			return call("write", map[string]any{"file_path": "hello.txt", "content": "hello3\n"})
		}
		return nil, "第 3 轮做完了"
	case 5:
		if !strings.Contains(string(body), "【目标模式】") {
			return nil, "缺少目标说明"
		}
		if strings.Count(string(body), "【第5轮】") == 1 {
			return nil, "已检查第一项。\n【继续推进】"
		}
		return nil, "两项都检查过了。\n【目标达成】"
	case 6:
		return nil, "本轮检查完成。"
	case 4: // a new task, put in 计划模式 while its runtime starts
		if r.step == 0 {
			return call("write", map[string]any{"file_path": "turn4.txt", "content": "x\n"})
		}
		return nil, "第 4 轮做完了"
	}
	return nil, "好"
}

// at returns the request of turn at step, if the model saw it.
func (m *modeModel) at(turn, step int) (modeRequest, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for i := len(m.reqs) - 1; i >= 0; i-- {
		if r := m.reqs[i]; r.turn == turn && r.step == step {
			return r, true
		}
	}
	return modeRequest{}, false
}

// modeAnswerer is the shell, counting what it is asked.
type modeAnswerer struct {
	*Shell
	mu        sync.Mutex
	approvals []alrt.ApprovalRequest
	questions []alrt.QuestionRequest
}

func (a *modeAnswerer) Approve(ctx context.Context, rt string, req alrt.ApprovalRequest) (string, error) {
	a.mu.Lock()
	a.approvals = append(a.approvals, req)
	a.mu.Unlock()
	return a.Shell.Approve(ctx, rt, req)
}

func (a *modeAnswerer) AnswerQuestions(ctx context.Context, rt string, req alrt.QuestionRequest) ([]alrt.Answer, error) {
	a.mu.Lock()
	a.questions = append(a.questions, req)
	a.mu.Unlock()
	return a.Shell.AnswerQuestions(ctx, rt, req)
}

func (a *modeAnswerer) asked() []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	var out []string
	for _, r := range a.approvals {
		out = append(out, r.DisplayReason["zh"])
	}
	return out
}

func TestPermissionModesEndToEnd(t *testing.T) {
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

	rep := &modeReport{t: t}
	defer rep.write()

	model, err := fakemodel.Start(0)
	if err != nil {
		t.Fatal(err)
	}
	defer model.Close()
	mm := &modeModel{gated: make(chan struct{}), gate: make(chan struct{})}
	model.Respond = mm.respond
	gateOpen := false
	defer func() {
		if !gateOpen {
			close(mm.gate)
		}
	}()

	s := New(nil)
	ans := &modeAnswerer{Shell: s}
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
	if err := a.Start(context.Background()); err != nil {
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
	dir := filepath.Join(work, "proj")
	os.MkdirAll(dir, 0o755)
	ws, err := a.Workspaces.Create("模式", dir)
	if err != nil {
		t.Fatal(err)
	}
	s.Load()
	tt := ui.NewTester(s.View, 1280, 900)
	shot := func(name string) {
		tt.Advance(time.Second)
		tt.Frame()
		if d := os.Getenv("ALCOVE_PERMISSION_SCREENS"); d != "" {
			os.MkdirAll(d, 0o755)
			if f, err := os.Create(filepath.Join(d, name+".png")); err == nil {
				png.Encode(f, tt.Image())
				f.Close()
			}
		}
	}
	wait := func(what string, cond func() bool) error {
		deadline := time.Now().Add(90 * time.Second)
		for {
			s.mu.Lock()
			ok := cond()
			s.mu.Unlock()
			// The window's clock moves only when told: slips fade in.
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
	fatal := func(name string, err error) {
		t.Helper()
		if err != nil {
			rep.step(name, err, "")
			t.FailNow()
		}
	}
	pick := func(label string) error {
		if err := openRunSetting(tt, "权限"); err != nil {
			return err
		}
		tt.Frame()
		// The chip's menu is drawn in the window (PopoverMenuButton).
		for _, text := range tt.Texts() {
			if strings.HasPrefix(text, label+" · ") {
				label = text
				break
			}
		}
		if err := tt.Click(label); err != nil {
			return fmt.Errorf("%v；界面：%v", err, tt.Texts())
		}
		tt.Frame()
		return nil
	}
	send := func(text string) error {
		if err := tt.Click("消息"); err != nil {
			return err
		}
		tt.Type(text)
		tt.Frame()
		tt.Key(0, ui.KeyEnter)
		tt.Frame()
		return nil
	}
	read := func(name string) string {
		b, _ := os.ReadFile(filepath.Join(dir, name))
		return string(b)
	}
	exists := func(name string) bool {
		_, err := os.Stat(filepath.Join(dir, name))
		return err == nil
	}
	var v *wsView
	var tk *taskView
	s.mu.Lock()
	s.newTask(ws.ID)
	v = s.view(ws.ID)
	s.mu.Unlock()
	tt.Frame()

	// 1. A new task in 计划模式 from the chip.
	fatal("输入框旁的权限菜单列出 Index 的五个模式", func() error {
		if err := openRunSetting(tt, "权限"); err != nil {
			return err
		}
		tt.Frame()
		got := strings.Join(tt.Texts(), "、")
		// Escape closes one level: the submenu, then the menu.
		for range 2 {
			tt.Key(0, ui.KeyEscape)
			tt.Frame()
		}
		for _, l := range []string{"确认每一步", "自动接受编辑", "计划模式", "工作区内放行（默认）", "完全放行"} {
			if !strings.Contains(got, l) {
				return fmt.Errorf("菜单缺「%s」：%s", l, got)
			}
		}
		return nil
	}())
	rep.step("输入框旁的权限菜单列出 Index 的五个模式", nil, "确认每一步、自动接受编辑、计划模式、工作区内放行（默认）、完全放行")
	fatal("打开任务模式", openRunSetting(tt, "任务模式"))
	tt.Frame()
	shot("modes")
	clickLine(t, tt, "计划模式 ·")
	tt.Frame()
	fatal("选计划模式", func() error {
		if !tt.HasText("计划模式") {
			return fmt.Errorf("芯片没显示计划模式：%v", tt.Texts())
		}
		return nil
	}())
	fatal("发第 1 条消息", send("【第1轮】给项目加一个 hello.txt"))
	fatal("计划卡片出现", wait("计划卡片", func() bool { return len(v.questions) == 1 }))
	s.mu.Lock()
	tk = v.tasks[v.current]
	s.mu.Unlock()
	shot("plan-card")
	{
		r0, _ := mm.at(1, 0)
		r1, _ := mm.at(1, 1)
		var errs []string
		if tk == nil || tk.meta.Permission != permission.Plan {
			errs = append(errs, "任务没存成计划模式")
		}
		if !r0.planNote || !r0.hasTool("exit_plan_mode") {
			errs = append(errs, "计划模式的请求里没有计划提示或 exit_plan_mode")
		}
		if len(r1.results) < 1 || !strings.Contains(r1.results[0], "计划模式下不能改文件") {
			errs = append(errs, fmt.Sprintf("write 没被拒：%q", r1.results))
		}
		if exists("plan.txt") || exists("bash.txt") {
			errs = append(errs, "计划模式下工作区被写了")
		}
		rep.step("计划模式：write 被拒、命令写不进工作区", joinErr(errs), fmt.Sprintf("write 结果「%s」；bash 结果「%s」；工作区在临时目录下", firstLine(r1.results, 0), lastResult(mm, 1, 2)))
	}
	{
		var errs []string
		if !tt.HasText("按这个计划开始做吗？") || !tt.HasText("新建 hello.txt，写一行 hello") || !tt.HasText("开始做，自动接受编辑") {
			errs = append(errs, "卡片缺问题、计划或选项")
		}
		if tt.HasText("## 改动") || tt.HasText("**检查**") {
			errs = append(errs, "计划按原文显示，没渲染 Markdown")
		}
		if len(ans.asked()) != 0 {
			errs = append(errs, fmt.Sprintf("计划模式下弹了确认：%v", ans.asked()))
		}
		rep.step("计划以问题卡片交给人，Markdown 渲染", joinErr(errs), "标题「改动」、编号列表、加粗「检查」；选项三个")
	}
	fatal("批准计划", tt.Click("开始做，自动接受编辑"))
	tt.Frame()
	fatal("批准计划", tt.Click("提交"))
	// 自动接受编辑: the write goes through; the command asks.
	fatal("命令弹确认", wait("运行命令的确认", func() bool { return len(v.approvals) == 1 }))
	shot("accept-edits-ask")
	{
		var errs []string
		asked := ans.asked()
		if len(asked) != 1 || !strings.Contains(asked[0], "运行命令：echo ok") {
			errs = append(errs, fmt.Sprintf("确认不对：%q", asked))
		}
		if read("hello.txt") != "hello\n" {
			errs = append(errs, "写文件没直接通过")
		}
		r3, ok := mm.at(1, 3)
		if !ok || r3.planNote || r3.hasTool("exit_plan_mode") {
			errs = append(errs, "批准后下一步仍带计划提示或 exit_plan_mode")
		}
		if !ok || len(r3.results) < 3 || !strings.Contains(r3.results[2], "自动接受编辑") {
			errs = append(errs, fmt.Sprintf("exit_plan_mode 的结果不对：%q", r3.results))
		}
		rep.step("批准「开始做，自动接受编辑」：同一轮接着做，改文件不问、跑命令问", joinErr(errs), fmt.Sprintf("弹出的确认：%q", asked))
	}
	fatal("允许命令", tt.Click("允许"))
	fatal("第 1 轮结束", wait("第 1 轮结束", func() bool {
		_, done := mm.at(1, 5)
		return done && !tk.starting && !tk.session.Running()
	}))
	shot("plan-approved")
	{
		var errs []string
		stored, _ := a.Tasks.Get(ws.ID, tk.meta.ID)
		if tk.meta.Permission != permission.AcceptEdits || stored.Permission != permission.AcceptEdits {
			errs = append(errs, fmt.Sprintf("任务的模式：窗口 %q，存盘 %q", tk.meta.Permission, stored.Permission))
		}
		if !tt.HasText("计划已批准，切到「自动接受编辑」") {
			errs = append(errs, "对话里没有切换提示")
		}
		// The failed tool's explanation still mentions planning. Inspect
		// the actual labels and the status used by the sidebar.
		_, active := tt.Find("自动接受编辑")
		_, plan := tt.Find("计划模式")
		if !active || plan {
			errs = append(errs, "芯片或顶栏还显示计划模式")
		}
		s.mu.Lock()
		st, _ := s.statusOf(v, tk)
		short := endedShort(tk.session)
		s.mu.Unlock()
		if st.mark != markDone || short != nil {
			errs = append(errs, "切换提示让做完的一轮显示成已停止")
		}
		rep.step("批准后窗口跟着切：芯片、顶栏、存盘的任务、对话里的提示", joinErr(errs), "任务存成 accept-edits；对话显示「计划已批准，切到「自动接受编辑」」，这一轮显示已完成")
	}

	// 2. 确认每一步, picked between turns: the next prompt carries it.
	fatal("选确认每一步", pick("确认每一步"))
	fatal("发第 2 条消息", send("【第2轮】把 hello 改成 hello2"))
	fatal("改文件弹确认", wait("改文件的确认", func() bool { return len(v.approvals) == 1 }))
	{
		asked := ans.asked()
		var err error
		if len(asked) != 2 || !strings.Contains(asked[1], "改文件") {
			err = fmt.Errorf("确认不对：%q", asked)
		}
		rep.step("切到确认每一步：下一条消息带上模式，改文件先问", err, fmt.Sprintf("「%s」", strings.ReplaceAll(strings.ReplaceAll(asked[len(asked)-1], "/private"+dir, "<工作区>"), dir, "<工作区>")))
	}
	fatal("拒绝", tt.Click("拒绝"))
	fatal("第 2 轮结束", wait("第 2 轮结束", func() bool {
		_, done := mm.at(2, 1)
		return done && !tk.starting && !tk.session.Running()
	}))
	{
		r, _ := mm.at(2, 1)
		var errs []string
		if read("hello.txt") != "hello\n" {
			errs = append(errs, "拒绝后文件还是被改了")
		}
		if len(r.results) != 1 || !strings.HasPrefix(r.results[0], "ERR ") {
			errs = append(errs, fmt.Sprintf("模型拿到的结果：%q", r.results))
		}
		stored, _ := a.Tasks.Get(ws.ID, tk.meta.ID)
		if stored.Permission != permission.Ask {
			errs = append(errs, "存盘的模式不是 ask："+stored.Permission)
		}
		rep.step("拒绝后不改，模型拿到错误", joinErr(errs), "hello.txt 仍是 hello")
	}

	// 3. 工作区内放行, switched to 确认每一步 while the turn runs.
	fatal("选工作区内放行", pick("工作区内放行（默认）"))
	fatal("发第 3 条消息", send("【第3轮】把 hello 改成 hello3"))
	fatal("第 3 轮开始", wait("第 3 轮的第一次请求", func() bool {
		select {
		case <-mm.gated:
			return true
		default:
			return false
		}
	}))
	fatal("运行中切到确认每一步", pick("确认每一步"))
	// The switch goes out on its own goroutine; give it the time a local
	// pipe takes, then say whether it failed.
	time.Sleep(time.Second)
	s.mu.Lock()
	switchErr := tk.err
	s.mu.Unlock()
	close(mm.gate)
	gateOpen = true
	fatal("运行中的切换生效", wait("改文件的确认", func() bool { return len(v.approvals) == 1 || !tk.session.Running() }))
	{
		asked := ans.asked()
		var errs []string
		if switchErr != "" {
			errs = append(errs, switchErr)
		}
		if len(asked) != 3 || !strings.Contains(asked[2], "改文件") {
			errs = append(errs, fmt.Sprintf("切换后没先问：%q", asked))
		}
		rep.step("运行中切到确认每一步：本轮下一个工具调用就生效", joinErr(errs), "这一轮按工作区内放行开始，切换后 write 弹确认")
	}
	if len(v.approvals) == 1 {
		fatal("允许", tt.Click("允许"))
	}
	fatal("第 3 轮结束", wait("第 3 轮结束", func() bool {
		_, done := mm.at(3, 1)
		return done && !tk.starting && !tk.session.Running()
	}))
	{
		var err error
		if read("hello.txt") != "hello3\n" {
			err = fmt.Errorf("允许后文件是 %q", read("hello.txt"))
		}
		rep.step("允许后照做", err, "hello.txt 改成 hello3")
	}
	shot("done")

	// 4. The phone puts the task in 计划模式: the window shows it at once.
	fatal("另一台设备改模式", a.SetTaskPermission(ws.ID, tk.meta.ID, permission.Plan))
	{
		err := wait("窗口显示计划模式", func() bool { return tk.meta.Permission == permission.Plan })
		if err == nil && !tt.HasText("计划模式") {
			err = fmt.Errorf("芯片没跟着变：%v", tt.Texts())
		}
		s.mu.Lock()
		var indexed string
		for _, m := range s.index[ws.ID] {
			if m.ID == tk.meta.ID {
				indexed = m.Permission
			}
		}
		s.mu.Unlock()
		if err == nil && indexed != permission.Plan {
			err = fmt.Errorf("侧栏的任务记录还是 %q", indexed)
		}
		rep.step("另一台设备改模式：窗口不用重开就跟着变", err, "SetTaskPermission(plan) 后芯片显示计划模式")
	}
	shot("remote-switch")

	// 5. A new task's mode changed before its runtime took the message.
	// Sent and changed under one hold of the lock: the send's goroutine
	// needs it to record the runtime, so no session can be there yet.
	var tk4 *taskView
	early := false
	s.mu.Lock()
	s.newTask(ws.ID)
	s.send(v, nil, "【第4轮】新建 turn4.txt")
	if tk4 = v.tasks[v.current]; tk4 != nil && tk4 != tk {
		early = tk4.runtimeID != ""
		s.setPermission(v, tk4, permission.Plan)
	} else {
		tk4 = nil
	}
	s.mu.Unlock()
	tt.Frame()
	if tk4 == nil {
		fatal("新任务发出第 4 条消息", fmt.Errorf("没有新任务；界面：%v", tt.Texts()))
	}
	fatal("第 4 轮结束", wait("第 4 轮结束", func() bool {
		_, done := mm.at(4, 1)
		return done && !tk4.starting && !tk4.session.Running()
	}))
	{
		r0, _ := mm.at(4, 0)
		r1, _ := mm.at(4, 1)
		var errs []string
		if early {
			errs = append(errs, "改模式前运行时已接上，没测到启动期间")
		}
		if !r0.planNote || !r0.hasTool("exit_plan_mode") {
			errs = append(errs, "第一次请求没有计划提示或 exit_plan_mode：消息带的是发出时的模式")
		}
		if len(r1.results) < 1 || !strings.Contains(r1.results[0], "计划模式下不能改文件") {
			errs = append(errs, fmt.Sprintf("write 没被拒：%q", r1.results))
		}
		if exists("turn4.txt") {
			errs = append(errs, "turn4.txt 被写了")
		}
		if stored, _ := a.Tasks.Get(ws.ID, tk4.meta.ID); stored.Permission != permission.Plan {
			errs = append(errs, "存盘的模式不是 plan："+stored.Permission)
		}
		rep.step("新任务刚发出、运行时还没接上就切到计划模式：这条消息按计划模式跑", joinErr(errs), "按工作区内放行发出，同一时刻切到计划模式；write 被拒，turn4.txt 没写")
	}

	// 6. The window mirrors another device that has a task of the same id
	// (in 计划模式) when the phone puts this device's task in 确认每一步.
	// No frame is drawn meanwhile: there is no real device behind it.
	{
		s.mu.Lock()
		s.saveLocalLocked()
		s.applyRemoteSnapshotLocked(&mesh.RemoteClient{DeviceID: "e2e-mirrored"}, &mesh.Snapshot{
			Workspaces: []workspace.Workspace{*ws},
			Tasks:      map[string][]tasks.Task{ws.ID: {tk.meta}},
		})
		s.remote.activeID = "e2e-mirrored"
		s.mu.Unlock()
		err := a.SetTaskPermission(ws.ID, tk.meta.ID, permission.Ask)
		s.mu.Lock()
		var errs []string
		if err != nil {
			errs = append(errs, err.Error())
		}
		if mv := s.views[ws.ID]; mv != nil && mv.tasks[tk.meta.ID] != nil && mv.tasks[tk.meta.ID].meta.Permission != permission.Plan {
			errs = append(errs, "改动落到了镜像设备的同名任务上："+mv.tasks[tk.meta.ID].meta.Permission)
		}
		s.restoreLocalLocked()
		if tk.meta.Permission != permission.Ask {
			errs = append(errs, "本机任务还是 "+tk.meta.Permission)
		}
		for _, m := range s.index[ws.ID] {
			if m.ID == tk.meta.ID && m.Permission != permission.Ask {
				errs = append(errs, "本机侧栏的任务记录还是 "+m.Permission)
			}
		}
		s.mu.Unlock()
		tt.Frame()
		rep.step("正在看另一台设备时，手机改了本机任务的模式：改到本机任务上，镜像设备的同名任务不动", joinErr(errs), "镜像设备有同 id 的任务（计划模式）；SetTaskPermission(ask) 后本机任务和侧栏是确认每一步")
	}

	// 7. The window controls a real paired device whose task is in 完全放行
	// and lowers it to 工作区内放行; that device has no such task, so the
	// change fails there and the chip goes back to 完全放行. No frame is
	// drawn: the snapshot is made up, the device and the call are real.
	{
		ctx := context.Background()
		other, err := app.New(app.Config{AlcoveVersion: "0.1.0", MeshListenAddr: "127.0.0.1:0", Secrets: &memSecrets{m: map[string][]byte{}},
			DataDir: filepath.Join(work, "other-data"), ScratchDir: filepath.Join(work, "other-scratch")})
		fatal("另一台设备启动", err)
		t.Cleanup(other.Close)
		fatal("另一台设备启动", other.Mesh.Start(ctx))
		code, _, err := other.Mesh.GeneratePairingCode(5 * time.Minute)
		fatal("另一台设备的配对码", err)
		rc, err := a.Mesh.PairWithCode(ctx, code)
		fatal("与另一台设备配对", err)
		far := tk.meta
		far.ID, far.Permission = "only-in-the-snapshot", permission.Full
		s.mu.Lock()
		s.applyRemoteSnapshotLocked(rc, &mesh.Snapshot{
			Workspaces: []workspace.Workspace{*ws},
			Tasks:      map[string][]tasks.Task{ws.ID: {far}},
		})
		s.remote.activeID = rc.DeviceID
		var ft *taskView
		if mv := s.views[ws.ID]; mv != nil {
			if ft = mv.tasks[far.ID]; ft != nil {
				s.applyPermission(mv, ft, permission.Workspace)
			}
		}
		s.mu.Unlock()
		var errs []string
		if ft == nil {
			errs = append(errs, "镜像里没有这个任务")
		} else {
			deadline := time.Now().Add(30 * time.Second)
			for {
				s.mu.Lock()
				failed, now := ft.err, ft.meta.Permission
				s.mu.Unlock()
				if failed != "" {
					if permission.Norm(now) != permission.Full {
						errs = append(errs, "芯片停在 "+permission.Norm(now)+"，那台设备上仍是完全放行；"+failed)
					}
					break
				}
				if time.Now().After(deadline) {
					errs = append(errs, "30 秒内没有失败提示")
					break
				}
				time.Sleep(50 * time.Millisecond)
			}
		}
		s.mu.Lock()
		detail := ""
		if ft != nil {
			detail = ft.err
		}
		s.restoreLocalLocked()
		s.mu.Unlock()
		rep.step("改另一台设备上任务的模式（完全放行→工作区内放行）没送到：芯片退回完全放行", joinErr(errs), "真实配对的另一台设备上没有这个任务，remote.task.permission.set 失败；"+detail)
	}
	// The same runtime and model, this time from the work mode menu.
	for _, test := range []struct{ mode, prompt, want, detail string }{
		{workGoal, "【第5轮】检查两项", "目标达成", "新任务首轮请求继续，第二轮确认达成，提前停止。"},
		{workLoop, "【第6轮】重复检查", "循环已跑完 2 轮", "在已有任务中执行两轮，到达上限后停止。测试间隔缩短到 500 毫秒。"},
	} {
		if test.mode == workGoal {
			s.mu.Lock()
			s.newTask(ws.ID)
			s.mu.Unlock()
			tt.Frame()
		}
		fatal(test.mode, openRunSetting(tt, "任务模式"))
		tt.Frame()
		clickLine(t, tt, test.mode+" ·")
		tt.Frame()
		if test.mode == workLoop {
			fatal(test.mode, tt.Click("轮数上限"))
			tt.Frame()
			fatal(test.mode, tt.Click("2 轮"))
			tt.Frame()
		}
		shot(test.mode)
		if test.mode == workLoop {
			s.mu.Lock()
			v.tasks[v.current].work.interval = 500 * time.Millisecond
			s.mu.Unlock()
		}
		fatal(test.mode, send(test.prompt))
		fatal(test.mode, wait(test.mode, func() bool {
			tk := v.tasks[v.current]
			return tk != nil && !tk.starting && !tk.session.Running() && tk.run == nil
		}))
		s.mu.Lock()
		tk := v.tasks[v.current]
		var prompts []string
		for _, e := range tk.session.Entries {
			if e.Kind == events.User && e.WorkMode == test.mode {
				prompts = append(prompts, e.Text)
			}
		}
		note, why := tk.workNote, tk.err
		s.mu.Unlock()
		var check error
		if tt.HasText(wordIdle) || !hasExact(tt, "第 1 轮") || !hasExact(tt, "第 2 轮") || note != test.want || why != "" || len(prompts) != 2 || prompts[0] != test.prompt || prompts[1] != test.prompt {
			check = fmt.Errorf("%s: note=%q error=%q prompts=%q；界面：%v", test.mode, note, why, prompts, tt.Texts())
		}
		rep.step(test.mode, check, test.detail)
		shot(test.mode + "-done")
	}
}

func joinErr(errs []string) error {
	if len(errs) == 0 {
		return nil
	}
	return fmt.Errorf("%s", strings.Join(errs, "；"))
}

func firstLine(results []string, i int) string {
	if i >= len(results) {
		return ""
	}
	line, _, _ := strings.Cut(strings.TrimSpace(results[i]), "\n")
	return line
}

func lastResult(m *modeModel, turn, step int) string {
	r, ok := m.at(turn, step)
	if !ok || len(r.results) == 0 {
		return ""
	}
	return strings.Join(strings.Fields(r.results[len(r.results)-1]), " ")
}

type modeReport struct {
	t     *testing.T
	lines []string
}

func (r *modeReport) step(name string, err error, detail string) {
	r.t.Helper()
	status := "PASS"
	if err != nil {
		status = "FAIL"
		detail = strings.TrimSpace(detail + " " + err.Error())
		r.t.Errorf("%s: %v", name, err)
	}
	r.lines = append(r.lines, fmt.Sprintf("| %s | %s | %s |", name, status, strings.ReplaceAll(detail, "|", "/")))
}

func (r *modeReport) write() {
	dir := os.Getenv("ALCOVE_E2E_REPORT_DIR")
	if dir == "" {
		dir = filepath.Join("..", "..", "e2e", "report")
	}
	env := fmt.Sprintf("%s/%s · %s\n\n复现：`ALCOVE_E2E_NODE=… ALCOVE_E2E_INDEX_BIN=… ALCOVE_RUNTIME_MODULES=… go test -tags e2e ./internal/shell -run '^TestPermissionModesEndToEnd$' -count=1 -v`（三个路径写绝对路径；Index 用 stage-runtime.sh 打好的）。真实 Index 运行时，模型是按「第 N 轮」脚本作答的假模型；窗口由 ui.Tester 驱动，确认卡片和问题卡片都由窗口自己回答。", runtime.GOOS, runtime.GOARCH, time.Now().UTC().Format(time.RFC3339))
	body := "# Index 任务模式和权限模式的端到端验证\n\n" + env + "\n\n| 步骤 | 结果 | 说明 |\n| --- | --- | --- |\n" + strings.Join(r.lines, "\n") + "\n"
	if err := os.WriteFile(filepath.Join(dir, "permission-modes.md"), []byte(body), 0o644); err != nil {
		r.t.Log(err)
	}
}
