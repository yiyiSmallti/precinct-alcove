//go:build e2e && !windows

package shell

// A scored journey through the window on one real task run: the new-task
// page, a sent prompt, the model thinking and writing, tools running one
// after another, an approval for a write outside the workspace, the same
// wait on the board, the turn finishing with a file written, a queued
// follow-up, a stopped turn, a failed one, plan mode from the box, and the
// board holding every state at once. Each moment is shot in light and
// dark for the design review.
//
// Needs ALCOVE_E2E_NODE, ALCOVE_E2E_INDEX_BIN and ALCOVE_RUNTIME_MODULES
// (absolute paths), and ALCOVE_SCREENS for the journey-NN-*.png files.
// Writes e2e/report/ux-journey.md.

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
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/e2e/fakemodel"
	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/runtime/events"
)

// Prompts that name their task, so the model script tells one session's
// requests from another's by the last user message.
const (
	jPromptMain  = "帮我把 data/ 下三个月的销售数据汇总成季度总结，写到 季度总结.md"
	jPromptCheck = "再核对一下 data/ 里的数据，看看有没有缺列的行"
	jPromptQueue = "顺便把每个月的平均客单价也算一下"
	jPromptStale = "README.md 里的安装说明是不是过时了，帮我检查一下"
	jPromptPlan  = "先别动手，为这份季度数据做一份核对计划"
	jPromptArch  = "把 data/ 整个备份到工作区外的存档目录"
	jPromptAsk   = "data/ 里一共有几个月的数据？"
)

const jPlan = `## 核对计划

1. 先读 data/ 下三个月的 csv，确认列名和行数一致
2. 逐月合计销售金额，和报表口径对齐
3. 把核对结果写进 季度核对.md，标出不一致的行

**完成后**：给你一份逐月的核对结果`

const jSummaryMD = `# 季度总结

## 三个月合计

- 一月：销售额 128,400 元，订单 96 笔
- 二月：销售额 142,700 元，订单 104 笔
- 三月：销售额 151,200 元，订单 112 笔

**合计销售额 422,300 元，订单 312 笔。** 三月比一月增长约 18%，主要来自华南区的新客户。

## 明细

合并好的三个月原始数据放在工作区外的交付目录，按月合计的口径和 data/ 里一致。`

const jFinalReply = `汇总好了。三个月一共 312 笔订单、销售额 422,300 元，三月比一月增长约 18%，主要来自华南区。

总结写在 季度总结.md 里；合并好的原始数据按你确认的位置导出了。要我按品类再拆一份的话，说一声。`

type jBlock struct {
	Type    string          `json:"type"`
	Text    string          `json:"text"`
	Content json.RawMessage `json:"content"`
}

func jBlocks(raw json.RawMessage) []jBlock {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return []jBlock{{Type: "text", Text: s}}
	}
	var out []jBlock
	json.Unmarshal(raw, &out)
	return out
}

// jLastUser is the last real prompt the model saw (tool results also ride
// in user messages, so a message only counts when it carries text) and the
// tool calls the turn has already made after it.
func jLastUser(body []byte) (last string, step int) {
	var req struct {
		Messages []struct {
			Role    string          `json:"role"`
			Content json.RawMessage `json:"content"`
		} `json:"messages"`
	}
	if json.Unmarshal(body, &req) != nil {
		return "", 0
	}
	at := -1
	for i, m := range req.Messages {
		if m.Role != "user" {
			continue
		}
		var text string
		for _, b := range jBlocks(m.Content) {
			// A system-reminder user message rides after the prompt; it
			// carries no words the person wrote.
			if b.Type == "text" && !strings.HasPrefix(strings.TrimSpace(b.Text), "<system-reminder>") {
				text += b.Text
			}
		}
		if text != "" {
			last, at = text, i
		}
	}
	if at < 0 {
		return "", 0
	}
	for _, m := range req.Messages[at+1:] {
		for _, b := range jBlocks(m.Content) {
			if b.Type == "tool_use" {
				step++
			}
		}
	}
	return last, step
}

// journeyModel scripts every task's turns, keyed on the last user message.
type journeyModel struct {
	mu   sync.Mutex
	held bool
	hold chan struct{} // the first turn's request waits for the shot
	out  string        // the delivery folder outside the workspace
	arch string        // the archive folder outside the workspace
}

func (m *journeyModel) call(name string, in map[string]any) (*fakemodel.ToolCall, string) {
	return &fakemodel.ToolCall{Name: name, Input: in}, ""
}

func (m *journeyModel) bash(cmd, desc string) (*fakemodel.ToolCall, string) {
	return m.call("bash", map[string]any{"command": cmd, "description": desc})
}

func (m *journeyModel) outside(cmd, desc, why string) (*fakemodel.ToolCall, string) {
	return m.call("bash", map[string]any{
		"command":             cmd,
		"description":         desc,
		"sandbox_permissions": "danger-full-access",
		"justification":       why,
	})
}

func (m *journeyModel) respond(body []byte) (*fakemodel.ToolCall, string) {
	last, step := jLastUser(body)
	switch {
	case strings.Contains(last, "季度总结"):
		m.gateFirst()
		switch step {
		case 0:
			return m.bash("ls -la data/ && wc -l data/*.csv", "看看 data/ 目录和每个文件的行数")
		case 1:
			return m.bash(`for f in data/*.csv; do echo "── $f ──"; cat "$f"; sleep 1; done`, "逐个读三个月的明细数据")
		case 2:
			return m.bash(`for f in data/*.csv; do printf "%s: " "$f"; awk -F, 'NR>1{s+=$3} END{print s}' "$f"; sleep 1; done`, "按月合计一遍销售额")
		case 3:
			return m.outside(fmt.Sprintf("mkdir -p %q && cat data/*.csv > %q && sleep 2",
				filepath.Join(m.out, "交付"), filepath.Join(m.out, "交付", "季度数据汇总.csv")),
				"把合并好的原始数据导出到工作区外的交付目录", "合并好的原始数据要放到工作区外的交付目录")
		case 4:
			return m.call("write", map[string]any{"file_path": "季度总结.md", "content": jSummaryMD})
		}
		return nil, jFinalReply
	case strings.Contains(last, "核对一下"):
		if step == 0 {
			return m.bash(`for f in data/*.csv; do echo "── $f"; awk -F, 'NF!=3{b++} END{print (b+0) " 行缺列"}' "$f"; sleep 2; done`, "逐文件检查缺列的行")
		}
		return nil, "核对完了：三个月的明细每一行都是三列，没有缺列，也没有空行。"
	case strings.Contains(last, "平均客单价"):
		return m.bash("sleep 300", "逐月汇总后算平均客单价")
	case strings.Contains(last, "核对计划"):
		return nil, jPlan
	case strings.Contains(last, "按计划执行"):
		return m.bash("echo 开始按方案逐项核对 && sleep 300", "按方案逐项核对季度数据")
	case strings.Contains(last, "备份"):
		return m.outside(fmt.Sprintf("mkdir -p %q && cp -R data %q", filepath.Join(m.arch, "存档"), filepath.Join(m.arch, "存档")+"/"),
			"把 data/ 备份到工作区外的存档目录", "备份目录在工作区外")
	case strings.Contains(last, "几个月的数据"):
		return nil, "data/ 里一共有三个月的明细：一月、二月、三月，各一份 csv。"
	}
	return nil, "好，我看看。"
}

// gateFirst holds the very first model request until the test has shot the
// "waiting for the first token" moment.
func (m *journeyModel) gateFirst() {
	m.mu.Lock()
	first := !m.held
	m.held = true
	m.mu.Unlock()
	if first {
		<-m.hold
	}
}

func (m *journeyModel) think(body []byte) string {
	last, step := jLastUser(body)
	if strings.Contains(last, "季度总结") && step == 0 {
		// The thinking streams before respond runs: the gate holds it too,
		// or it can land before the "waiting for the first token" shot.
		m.gateFirst()
		return "用户要汇总三个月的 csv 销售数据成季度总结。先看 data/ 目录结构和每个文件的行数，再逐个读明细，按月合计后写汇总文件，并把合并数据导出到工作区外。"
	}
	return ""
}

func (m *journeyModel) preamble(body []byte) string {
	last, step := jLastUser(body)
	switch {
	case strings.Contains(last, "季度总结"):
		switch step {
		case 0:
			return "好的，我先看一下 data/ 目录的结构和每个文件的行数，再决定怎么汇总。"
		case 1:
			return "目录清楚了。接下来逐个读三个月的明细，核对列和数据范围。"
		case 2:
			return "明细读完了，再按月合计一遍销售额，拿总数做核对。"
		case 3:
			return "合计出来了。把合并好的原始数据导出到工作区外的交付目录——这一步在沙盒外写，需要你确认。"
		case 4:
			return "导出完成，最后把季度总结写到 季度总结.md。"
		}
	case strings.Contains(last, "核对一下"):
		return "我来逐文件检查每行的列数，顺便看看有没有空行。"
	case strings.Contains(last, "平均客单价"):
		return "好，按月汇总后再算平均客单价，这一步要跑一会儿。"
	case strings.Contains(last, "按计划执行"):
		return "开始按方案执行，先跑一遍完整核对。"
	case strings.Contains(last, "备份"):
		return "我来把 data/ 整个备份到工作区外的存档目录，这一步需要你确认。"
	}
	return ""
}

func (m *journeyModel) fail(body []byte) (int, string) {
	last, _ := jLastUser(body)
	if strings.Contains(last, "过时") {
		return 401, `{"type":"error","error":{"type":"authentication_error","message":"invalid api key"}}`
	}
	return 0, ""
}

// journeyReport is the stage table the run leaves beside its screenshots.
type journeyReport struct {
	t     *testing.T
	lines []string
}

func (r *journeyReport) step(name string, err error, detail string) {
	r.t.Helper()
	status := "PASS"
	if err != nil {
		status = "FAIL"
		detail = strings.TrimSpace(detail + " " + err.Error())
		r.t.Errorf("%s: %v", name, err)
	}
	r.lines = append(r.lines, fmt.Sprintf("| %s | %s | %s |", name, status, strings.ReplaceAll(detail, "|", "/")))
}

func (r *journeyReport) write() {
	dir := os.Getenv("ALCOVE_E2E_REPORT_DIR")
	if dir == "" {
		dir = filepath.Join("..", "..", "e2e", "report")
	}
	env := fmt.Sprintf("%s/%s · %s\n\n复现：`ALCOVE_E2E_NODE=… ALCOVE_E2E_INDEX_BIN=… ALCOVE_RUNTIME_MODULES=… ALCOVE_SCREENS=… go test -tags e2e ./internal/shell -run '^TestUXJourneyEndToEnd$' -count=1 -v`。真实 Index 运行时，模型是按场景脚本作答的假模型；窗口由 ui.Tester 驱动，点击和输入都走界面文字。", runtime.GOOS, runtime.GOARCH, time.Now().UTC().Format(time.RFC3339))
	body := "# 一次真实任务运行里的界面旅程\n\n" + env + "\n\n| 阶段 | 结果 | 截图与断言 |\n| --- | --- | --- |\n" + strings.Join(r.lines, "\n") + "\n"
	if err := os.MkdirAll(dir, 0o755); err != nil {
		r.t.Log(err)
		return
	}
	if err := os.WriteFile(filepath.Join(dir, "ux-journey.md"), []byte(body), 0o644); err != nil {
		r.t.Log(err)
	}
}

func TestUXJourneyEndToEnd(t *testing.T) {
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
	// The window's computer has a person's name, as in the static set,
	// not whatever the machine running the scenario is called.
	if err := os.MkdirAll(cfg.DataDir, 0o700); err != nil {
		t.Fatal(err)
	}
	id, _ := json.Marshal(map[string]any{"id": "journey-device", "createdAt": time.Now().UTC(), "device": "小林的Mac mini"})
	if err := os.WriteFile(filepath.Join(cfg.DataDir, "identity.json"), id, 0o600); err != nil {
		t.Fatal(err)
	}

	rep := &journeyReport{t: t}
	defer rep.write()

	model, err := fakemodel.Start(0)
	if err != nil {
		t.Fatal(err)
	}
	defer model.Close()
	// The delivery and archive folders sit beside the project, outside its
	// workspace, where a person keeps them.
	out, arch := work, work
	jm := &journeyModel{hold: make(chan struct{}), out: out, arch: arch}
	model.Respond, model.Preamble, model.Think, model.Fail = jm.respond, jm.preamble, jm.think, jm.fail
	model.Pace = 200 * time.Millisecond

	s := New(nil)
	cfg.Answerer = s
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
	// The project: a folder of quarterly sales data that reads like real work.
	dir := filepath.Join(work, "季度报表")
	dataDir := filepath.Join(dir, "data")
	os.MkdirAll(dataDir, 0o755)
	csvs := map[string]string{
		"一月.csv": "日期,品类,金额\n2026-01-05,硬件,42800\n2026-01-12,软件,39600\n2026-01-20,服务,46000\n",
		"二月.csv": "日期,品类,金额\n2026-02-03,硬件,45200\n2026-02-11,软件,48900\n2026-02-24,服务,48600\n",
		"三月.csv": "日期,品类,金额\n2026-03-04,硬件,48300\n2026-03-16,软件,51200\n2026-03-27,服务,51700\n",
	}
	for name, content := range csvs {
		if err := os.WriteFile(filepath.Join(dataDir, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	os.WriteFile(filepath.Join(dir, "README.md"), []byte("# 季度报表\n\n2026 年第一季度的销售明细在 data/ 下，按月一份 csv：日期、品类、金额三列。\n\n## 使用\n\n- 汇总：`cat data/*.csv`\n- 按月合计金额用第三列\n"), 0o644)
	ws, err := a.Workspaces.Create("季度报表", dir)
	if err != nil {
		t.Fatal(err)
	}
	s.Load()
	tt := ui.NewTester(s.View, 1280, 800)
	tt.SetScale(2)
	tt.SetTitleBar(ui.TitleBar{Height: 38, Left: 78})

	screens := os.Getenv("ALCOVE_SCREENS")
	shot := func(name string) {
		for _, dark := range []bool{false, true} {
			tt.SetDark(dark)
			tt.Move(-10, -10)
			tt.Frame()
			tt.Advance(300 * time.Millisecond)
			tt.Frame()
			suffix := "light"
			if dark {
				suffix = "dark"
			}
			if screens != "" {
				os.MkdirAll(screens, 0o755)
				if f, err := os.Create(filepath.Join(screens, name+"-"+suffix+".png")); err == nil {
					png.Encode(f, tt.Image())
					f.Close()
				}
			}
		}
		tt.SetDark(false)
		tt.Frame()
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
	fatal := func(name string, err error) {
		t.Helper()
		if err != nil {
			rep.step(name, err, "")
			t.FailNow()
		}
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
	var v *wsView
	s.mu.Lock()
	s.newTask(ws.ID)
	v = s.view(ws.ID)
	s.mu.Unlock()
	fatal("项目页打开", wait("项目的新任务页", func() bool {
		return v != nil && s.page == pageWS+ws.ID && v.current == ""
	}))
	tt.Frame()

	// 01. The project's new-task page, nothing sent yet.
	shot("journey-01-newtask-empty")
	rep.step("01 项目的新任务页", jErr(!tt.HasText("要做什么？")), "journey-01；页面是空的输入框")

	// 02. The prompt typed, not yet sent.
	fatal("点输入框", tt.Click("消息"))
	tt.Type(jPromptMain)
	tt.Frame()
	shot("journey-02-prompt-typed")
	s.mu.Lock()
	typed := v != nil && strings.Contains(v.draft, "季度总结")
	s.mu.Unlock()
	rep.step("02 打好提示词还没发", jErr(!typed), "journey-02；输入框里是完整提示词")

	// 03. Just sent: the turn waits on the first token.
	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	var tkA *taskView
	fatal("第 1 轮开始等第一个 token", wait("等待模型第一个回复", func() bool {
		tkA = v.tasks[v.current]
		return tkA != nil && (tkA.starting || tkA.session.Running()) && len(tkA.session.Entries) == 0
	}))
	shot("journey-03-sent-waiting")
	_, bubble := jFindExact(tt, jPromptMain)
	_, stopShown := tt.Find("停止")
	live03, okLive03 := tt.Find(wordThinking)
	_, okClock03 := tt.Find(wordRunning + " ·")
	rep.step("03 发出后等第一个 token", jErr(!bubble || !stopShown || !okLive03 || !okClock03),
		"journey-03；用户的消息已经在对话里，下面一行是回复的头：执行者的头像和名字、「"+wordThinking+"」和秒数；标题旁「进行中 · N 秒」从第一帧就有计时；发出那一刻就有停止")
	close(jm.hold)

	// 04. The model thinking, mid-stream.
	errThinking := wait("思考在写", func() bool {
		for _, e := range tkA.session.Entries {
			if e.Kind == events.Reasoning && e.Streaming && len(strings.TrimSpace(e.Text)) > 8 {
				return true
			}
		}
		return false
	})
	shot("journey-04-thinking")
	if errThinking == nil {
		// The head row keeps its place: 正在思考 became 思考 N 秒 where it
		// stood.
		live04, ok := jFind(tt, "思考 ")
		errThinking = jErr(!ok || live04.X != live03.X || live04.Y != live03.Y || tt.HasText(wordThinking))
	}
	rep.step("04 模型思考中（流式）", errThinking, "journey-04；同一行原地变成「思考 N 秒 ›」，头像、名字和位置不动")

	// 05. Reply text streaming mid-sentence: the step's preamble.
	errStream := wait("回复文字在写", func() bool {
		for _, e := range tkA.session.Entries {
			if e.Kind == events.Assistant && e.Streaming && len(strings.TrimSpace(e.Text)) > 5 {
				return true
			}
		}
		return false
	})
	shot("journey-05-text-streaming")
	rep.step("05 回复文字流到一半", errStream, "journey-05；步骤前的说明文字出现在对话里")

	// 06. A shell step running: reading the csv files takes a moment.
	errBash := wait("读明细的命令在跑", func() bool {
		for _, e := range tkA.session.Entries {
			if e.Kind == events.Tool && e.ToolName == "bash" && e.Busy() && !e.Streaming {
				return strings.Contains(e.Args, "逐个读")
			}
		}
		return false
	})
	shot("journey-06-shell-running")
	if errBash == nil {
		errBash = jErr(!tt.HasText("逐个读三个月的明细数据") || tt.HasText("运行命令"))
	}
	rep.step("06 一个命令步骤正在运行", errBash, "journey-06；从开始就是「逐个读三个月的明细数据」一行（不是「运行命令」），转圈和这一步的计时")

	// 07. Several steps done, the next running.
	errNext := wait("下一步在跑，前面已完成", func() bool {
		done, busy := 0, false
		for _, e := range tkA.session.Entries {
			if e.Kind != events.Tool {
				continue
			}
			if e.Busy() && !e.Streaming {
				busy = true
			} else if e.Done {
				done++
			}
		}
		return done >= 2 && busy
	})
	shot("journey-07-steps-next-running")
	rep.step("07 已完成几步，下一个在跑", errNext, "journey-07；做完的步骤按意图折成一行，当前这一步转圈")

	// 08. The approval card: a command writing outside the workspace under 工作区内放行.
	fatal("写工作区外的确认出现", wait("批准卡", func() bool { return len(v.approvals) == 1 }))
	if !tt.HasText("允许") {
		rep.step("08 写工作区外的批准卡", fmt.Errorf("没看到允许：%v", tt.Texts()), "")
	} else {
		shot("journey-08-approval-card")
		plumbing := false
		for _, x := range tt.Texts() {
			plumbing = plumbing || strings.Contains(x, "sleep 2") || strings.Contains(x, "002")
		}
		_, dest := tt.Find("季度数据汇总.csv")
		_, place := tt.Find("交付 文件夹 · 工作区外")
		_, whole := tt.Find("完整命令")
		_, stopShown := tt.Find("停止")
		rep.step("08 写工作区外的批准卡", jErr(!tt.HasText("写到") || !dest || !place || tt.HasText("写到 ../") || plumbing || whole),
			"journey-08；标题说在工作区外，「写到 季度数据汇总.csv 交付 文件夹 · 工作区外」说一次去哪（不是 ../交付/…）；命令摘要不带 sleep，整条显示时没有「完整命令」；⌘↵ 在允许上")
		rep.step("08 等确认时侧栏和输入框说同一个状态", jErr(!tt.HasText(wordPending+" · 1") || stopShown),
			"journey-08；Index 一行是「"+wordPending+" · 1」，和看板的徽标同一个数；输入框没有停止按钮（没有在跑的东西）")
	}

	// 09. The same wait from the board, and the sidebar's mark.
	tt.Key(ui.Cmd, ui.Key2)
	fatal("看板打开", wait("看板页", func() bool { return s.page == PageTasks }))
	fatal("看板上有等你的任务", wait("等你行", func() bool {
		for _, r := range s.taskRows() {
			if r.group == groupWait {
				return true
			}
		}
		return false
	}))
	var titleA string
	s.mu.Lock()
	titleA = tkA.meta.Title
	s.mu.Unlock()
	fatal("选中等你的任务", tt.Click("任务："+titleA))
	fatal("预览里有批准", wait("预览显示批准", func() bool { return s.taskSel != "" }))
	shot("journey-09-board-waiting")
	rep.step("09 同一个等待在看板和侧栏标上", jErr(!tt.HasText("允许")), "journey-09；行有「去处理」，预览里是批准卡")

	// 10. After 允许 the run goes on.
	fatal("回到任务", tt.Click("打开"))
	fatal("任务页打开", wait("回到任务页", func() bool { return s.page == pageWS+ws.ID && v.current == tkA.meta.ID }))
	// The user's path: a click on the card's 允许.
	fatal("点允许", tt.Click("允许"))
	tt.Frame()
	errGo := wait("批准后继续跑", func() bool {
		if len(v.approvals) != 0 {
			return false
		}
		for _, e := range tkA.session.Entries {
			if e.Kind == events.Tool && e.Busy() {
				return true
			}
		}
		return tkA.session.Running()
	})
	shot("journey-10-approved-continuing")
	rep.step("10 允许后这一轮继续", errGo, "journey-10；点了允许，批准卡消失，原位留下选择，下一步在跑")

	// 11. The turn finished: the final reply and the written file.
	fatal("第 1 轮结束", wait("这一轮结束", func() bool {
		return tkA.session.TurnEnded() && !tkA.session.Running() && !tkA.starting
	}))
	exists := func(name string) bool {
		_, err := os.Stat(filepath.Join(dir, name))
		return err == nil
	}
	exported := func() bool {
		_, err := os.Stat(filepath.Join(out, "交付", "季度数据汇总.csv"))
		return err == nil
	}
	rep.step("11 这一轮完成，文件写进工作区", jErr(!exists("季度总结.md") || !exported() || !tt.HasText("汇总好了")), "journey-11；最终回复 + 写了 季度总结.md + 导出了工作区外的 csv")
	// The turn's line stands over its answer and its work stays open under
	// it until the next turn starts; the answer and the files it changed
	// (the csv written outside with the user's leave among them) are one
	// block under it, and what the user allowed is a line of its own over
	// them, not a tag on the step it let through.
	footText := jText(tt, "共 5 步")
	foot, okFoot := tt.Find(footText)
	answer, okAnswer := jFind(tt, "汇总好了")
	_, okMD := tt.Find("季度总结.md")
	_, okCSV := tt.Find("季度数据汇总.csv")
	_, okPlace := tt.Find("交付 文件夹 · 工作区外")
	after, okAfter := jFind(tt, "导出完成")
	rep.step("11 这一轮的一行在答案上方，做完的步骤留着，结果带改动的文件", jErr(!okFoot || !okAnswer || foot.Y > answer.Y || !okAfter || after.Y > answer.Y || !okMD || !okCSV || !okPlace),
		fmt.Sprintf("journey-11；「%s」y=%.0f 在答案 y=%.0f 上方；这一轮刚做完，步骤还展开着（「导出完成」y=%.0f）；改动的文件里有 季度总结.md 和 季度数据汇总.csv（交付 文件夹 · 工作区外）", footText, foot.Y, answer.Y, after.Y))
	s.mu.Lock()
	ds := append([]decision(nil), tkA.decided...)
	s.mu.Unlock()
	const exportStep = "把合并好的原始数据导出到工作区外的交付目录"
	okChoice := len(ds) == 1 && ds[0].choice == "允许" && strings.Contains(ds[0].doing, "季度数据汇总.csv")
	receipt, okReceipt := jFind(tt, "你允许了：写到")
	tags := 0
	for _, x := range tt.Texts() {
		if strings.HasPrefix(x, "已允许") {
			tags++
		}
	}
	rep.step("11 允许过的写入留成一行「你允许了：写到 …」", jErr(!okChoice || !okReceipt || receipt.Y < after.Y || receipt.Y > answer.Y || tags != 0),
		fmt.Sprintf("journey-11；「%s」y=%.0f 在步骤之后、答案之前；步骤上不再另挂「已允许」（%d 处）", ds[0].text, receipt.Y, tags))
	shot("journey-11-turn-finished")
	// The step opens to the command it was allowed to run.
	if okChoice {
		fatal("展开放行的那一步", tt.Click(exportStep))
		tt.Frame()
		cmdShown := false
		for _, x := range tt.Texts() {
			cmdShown = cmdShown || strings.Contains(x, "季度数据汇总.csv") && strings.Contains(x, "cat ")
		}
		if !cmdShown {
			t.Logf("放行的那一步展开后：%v", tt.Texts())
		}
		rep.step("11 放行的那一步能展开看到命令", jErr(!cmdShown), "journey-11；点开这一步，下面是它放行的完整命令")
		fatal("收起放行的那一步", tt.Click(exportStep))
	}
	tt.Frame()

	// 12. The task's overview beside it: files changed and what the run did.
	fatal("打开任务概览", tt.Click("显示任务概览"))
	fatal("概览出现", wait("任务概览", func() bool { return tt.HasText("收起任务概览") }))
	shot("journey-12-task-overview")
	files := 0
	for _, x := range tt.Texts() {
		if strings.HasPrefix(x, "2 个文件") {
			files++
		}
	}
	rep.step("12 任务概览（改动和步骤）", jErr(!tt.HasText("本任务改动") || files < 2 || tt.HasText("1 个文件")),
		fmt.Sprintf("journey-12；概览和这一轮的改动的文件数的是同一组文件（「2 个文件」%d 处，工作区外的 csv 在内）", files))
	fatal("收起概览", tt.Click("收起任务概览"))

	// 13. A follow-up typed and sent while the next turn runs: queued.
	fatal("发第 2 条", send(jPromptCheck))
	fatal("第 2 轮在跑", wait("第 2 轮开始", func() bool { return tkA.session.Running() }))
	fatal("第 2 轮的命令在跑", wait("核对命令", func() bool {
		for _, e := range tkA.session.Entries {
			if e.Kind == events.Tool && e.Busy() {
				return true
			}
		}
		return false
	}))
	fatal("点输入框", tt.Click("消息"))
	tt.Type(jPromptQueue)
	tt.Frame()
	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	fatal("追问排上队", wait("排队的追问", func() bool { return len(tkA.queued) == 1 }))
	shot("journey-13-queued-followup")
	_, firstFiles := tt.Find("季度总结.md")
	_, firstReceipt := jFind(tt, "你允许了：写到")
	rep.step("13 运行中发追问进了队列", jErr(!tt.HasText("排队") || !firstFiles), "journey-13；输入框上一条「排队」的追问；第 1 轮的改动的文件还留在第 1 轮下面")
	rep.step("13 下一轮开始，上一轮收成一行", jErr(tt.HasText("导出完成") || !firstReceipt || !tt.HasText(footText)),
		"journey-13；第 2 轮一开始，第 1 轮的步骤收进「"+footText+"」（有收起的过渡），「你允许了：写到 …」那一行还在")

	// 14. Stop the queued turn mid-run with the stop button.
	fatal("追问的轮开始跑", wait("第 3 轮开始", func() bool {
		return len(tkA.queued) == 0 && tkA.session.Running()
	}))
	fatal("第 3 轮的命令在跑", wait("长命令在跑", func() bool {
		for _, e := range tkA.session.Entries {
			if e.Kind == events.Tool && e.Busy() && !e.Streaming && strings.Contains(e.Args, "sleep 300") {
				return true
			}
		}
		return false
	}))
	fatal("点停止", tt.Click("停止"))
	fatal("这一轮停下", wait("已停止", func() bool { return endedShort(tkA.session) != nil }))
	shot("journey-14-stopped")
	_, oneStepFold := jFind(tt, "共 1 步")
	_, resume := tt.Find("继续")
	s.mu.Lock()
	hint14 := followUpHint(v, tkA)
	s.mu.Unlock()
	rep.step("14 停止按钮停下一轮", jErr(!tt.HasText("你停下了这一轮") || tt.HasText("中断了") || oneStepFold || !resume || tt.HasText("已中断") || hint14 != stopFollowUp),
		"journey-14；停下只说一次：一行淡色的「你停下了这一轮」带次要按钮「继续」，不再重复被停下的那一步，那一步只用标记；只有一步的轮直接显示那一步，没有「共 1 步」折叠行；输入框提示「"+stopFollowUp+"」")

	// 15. A turn that ends in a model error.
	fatal("新任务", tt.Click("侧栏新任务"))
	fatal("新任务页", wait("新任务页", func() bool { return s.page == pageWS+ws.ID && v.current == "" }))
	fatal("发会失败的消息", send(jPromptStale))
	var tkB *taskView
	errFail := wait("模型错误", func() bool {
		tkB = v.tasks[v.current]
		if tkB == nil || tkB == tkA {
			return false
		}
		if e := endedShort(tkB.session); e != nil && e.IsError {
			return true
		}
		return false
	})
	shot("journey-15-model-error")
	if errFail == nil {
		_, toSettings := tt.Find("去设置")
		_, retry := tt.Find("重试")
		_, otherModel := tt.Find("换模型")
		s.mu.Lock()
		hint := followUpHint(v, tkB)
		s.mu.Unlock()
		errFail = jErr(!toSettings || !retry || !otherModel || !tt.HasText("这一轮没有开始") || hint != keyFollowUp)
	}
	rep.step("15 一轮以模型错误结束", errFail, "journey-15；一句原因和后果，主按钮「去设置」，旁边「重试」和「换模型」；输入框提示「"+keyFollowUp+"」")
	// 重试 sends the same message again: the turn never began, so there is
	// nothing to go on from.
	if errFail == nil {
		errRetry := tt.Click("重试")
		if errRetry == nil {
			errRetry = wait("重试又发了一遍同一条消息", func() bool {
				n := 0
				for _, e := range tkB.session.Entries {
					if e.Kind == events.User && e.Text == jPromptStale {
						n++
					}
				}
				return n == 2 && !tkB.session.Running() && !tkB.starting && endedShort(tkB.session) != nil
			})
		}
		rep.step("15 点「重试」重发同一条消息", errRetry, "journey-15；对话里第二条一样的消息「"+jPromptStale+"」，模型又收到它（密钥还是无效，这一轮照样出错）")
	}
	rep.step("15 没有别的任务在跑时，Index 一行说密钥无效", jErr(!tt.HasText(wordPending+" · 1 · API 密钥无效")), "journey-15；Index 一行「"+wordPending+" · 1 · API 密钥无效」，数和看板的徽标一样")

	// 16. Plan mode from the composer: the plan waits for confirmation.
	fatal("新任务", tt.Click("侧栏新任务"))
	fatal("新任务页", wait("新任务页", func() bool { return s.page == pageWS+ws.ID && v.current == "" }))
	fatal("打开任务模式", openRunSetting(tt, "任务模式"))
	tt.Frame()
	clickLine(t, tt, "计划模式 ·")
	tt.Frame()
	fatal("发计划任务", send(jPromptPlan))
	var tkC *taskView
	errPlan := wait("计划等人确认", func() bool {
		tkC = v.tasks[v.current]
		return tkC != nil && tkC != tkB && s.planPending(v, tkC)
	})
	shot("journey-16-plan-pending")
	plans := 0
	for _, x := range tt.Texts() {
		if x == "核对计划" {
			plans++
		}
	}
	rep.step("16 计划模式：计划写好了等确认", jErr(errPlan != nil || !tt.HasText("按计划执行") || plans != 1 || !tt.HasText(wordPending+" · 2")),
		"journey-16；计划在「计划写好了，等你确认」的卡片里，只画一次；按计划执行带 ⌘↵；Index 一行「"+wordPending+" · 2」（计划和出错的那个任务），和看板的徽标同一个数")

	// 17. After 按计划执行 the work runs.
	fatal("按计划执行", tt.Click("按计划执行"))
	errExec := wait("按计划在跑", func() bool {
		for _, e := range tkC.session.Entries {
			if e.Kind == events.Tool && e.Busy() {
				return true
			}
		}
		return false
	})
	shot("journey-17-plan-executing")
	if errExec == nil {
		_, bubble := jFindExact(tt, planGoText)
		_, item := tt.Find("先读 data/ 下三个月的 csv，确认列名和行数一致")
		errExec = jErr(bubble || !tt.HasText(wordPlanOK) || tt.HasText("已切回") || !item ||
			tt.HasText("API 密钥无效") || !tt.HasText(wordPending+" · 1"))
	}
	rep.step("17 按计划执行后在跑", errExec, "journey-17；没有「按计划执行」的用户气泡；「计划已确认」下面计划还在，做到的一项亮着；切回的权限只由输入框的模式 chip 说，没有「已切回」那行小字；Index 一行「"+wordPending+" · 1」（出错的那个任务），没有别的任务的密钥错误")

	// Two more tasks so the board holds every state at once: one waits on
	// an approval it never gets, one answered and done.
	fatal("新任务", tt.Click("侧栏新任务"))
	fatal("新任务页", wait("新任务页", func() bool { return s.page == pageWS+ws.ID && v.current == "" }))
	fatal("发备份任务", send(jPromptArch))
	var tkD *taskView
	errWait := wait("备份任务等批准", func() bool {
		tkD = v.tasks[v.current]
		return tkD != nil && v.waiting(tkD)
	})
	rep.step("备份任务留在等批准", errWait, "它的确认不回答，看板上是「"+wordWaits+"」")
	fatal("新任务", tt.Click("侧栏新任务"))
	fatal("新任务页", wait("新任务页", func() bool { return s.page == pageWS+ws.ID && v.current == "" }))
	fatal("发问句任务", send(jPromptAsk))
	var tkE *taskView
	fatal("问句任务开始", wait("问句任务开始", func() bool {
		tkE = v.tasks[v.current]
		return tkE != nil && tkE != tkD
	}))
	// The user goes to the board at once: the answer comes in out of sight,
	// and the task's row in the sidebar says it is done until it is opened.
	tt.Key(ui.Cmd, ui.Key2)
	errDone := wait("问句任务完成", func() bool {
		return tkE.session.TurnEnded() && !tkE.session.Running()
	})
	if errDone == nil {
		errDone = wait("侧栏标出做完没看", func() bool { return tkE.meta.Unread })
	}
	rep.step("问答任务在看板时做完", errDone, "看板上是「已完成」，侧栏这一行标「已完成」")

	// 18. The board: running, waiting, stopped, done (and the failed one).
	tt.Key(ui.Cmd, ui.Key2)
	errBoard := wait("看板集齐各状态", func() bool {
		if s.page != PageTasks {
			return false
		}
		var have [6]bool
		for _, r := range s.taskRows() {
			have[r.group] = true
		}
		return have[groupRun] && have[groupWait] && have[groupStop] && have[groupDone]
	})
	if errBoard == nil {
		errBoard = jErr(!tt.HasText("进行中") || !tt.HasText(wordWaits) || !tt.HasText("已完成") || tt.HasText("API 密钥无效"))
	}
	shot("journey-18-board-states")
	rep.step("18 看板：进行中、"+wordWaits+"、已停止、已完成（和出错）同在", errBoard, "journey-18；五个任务五种状态；后来有一轮做完了，Index 一行不再说别的任务的密钥错误")

	// Stop the tasks still live — the plan task running its check, the
	// backup task waiting on its approval — and let their runtimes exit
	// before the temp dirs go away.
	s.mu.Lock()
	for _, tk := range []*taskView{tkC, tkD} {
		if tk != nil && (tk.session.Running() || v.waiting(tk)) {
			s.stop(v, tk)
		}
	}
	s.mu.Unlock()
	fatal("收尾停干净", wait("任务停下", func() bool {
		for _, tk := range []*taskView{tkC, tkD} {
			if tk != nil && tk.session.Running() {
				return false
			}
		}
		return len(v.approvals) == 0
	}))
	// Sessions over: let the runtimes' own writes settle before the temp
	// dirs go away.
	a.Runtimes.StopAll()
}

// jFind is the box of the first text on screen that starts with prefix.
func jFind(tt *ui.Tester, prefix string) (ui.Rect, bool) {
	for _, x := range tt.Texts() {
		if strings.HasPrefix(x, prefix) {
			return tt.Find(x)
		}
	}
	return ui.Rect{}, false
}

// jText is the first text on screen that starts with prefix and is no
// row's accessible label (which says what its click does), "" for none.
func jText(tt *ui.Tester, prefix string) string {
	for _, x := range tt.Texts() {
		if strings.HasPrefix(x, prefix) && !strings.HasSuffix(x, "步骤") {
			return x
		}
	}
	return ""
}

// jFindExact is the box of the text on screen that reads exactly text, laid
// out whole (a title cut short by its width does not count).
func jFindExact(tt *ui.Tester, text string) (ui.Rect, bool) {
	r, ok := tt.Find(text)
	return r, ok && r.W > 0
}

func jErr(fail bool) error {
	if fail {
		return fmt.Errorf("断言失败")
	}
	return nil
}
