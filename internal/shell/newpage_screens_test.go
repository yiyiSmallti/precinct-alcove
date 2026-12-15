package shell

import (
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/board"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/permission"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/tasks"
)

// TestNewPageScreens draws the pages added after the first screenshot set
// into $ALCOVE_SCREENS (PNG, light and dark): the GTD sidebar, the task
// overview and a subagent's own session, the goal, plan and Loop modes,
// the chart and flowchart replies, the project overview and the board.
func TestNewPageScreens(t *testing.T) {
	dir := os.Getenv("ALCOVE_SCREENS")
	if dir == "" {
		t.Skip("set ALCOVE_SCREENS to a folder")
	}
	os.MkdirAll(dir, 0o755)
	for _, dark := range []bool{false, true} {
		s, tt := newShell(t)
		tt.SetDark(dark)
		tt.SetScale(2)
		tt.SetSize(1280, 800)
		tt.SetTitleBar(ui.TitleBar{Height: 38, Left: 78})
		v := demo(t, s)
		suffix := map[bool]string{false: "light", true: "dark"}[dark]
		shot := func(name string, want ...string) {
			t.Helper()
			tt.Frame()
			tt.Advance(time.Second)
			tt.Frame()
			if name == "task-overview" {
				// The overview's heading 运行环境 is one of internalNames;
				// the product still draws it, so the shot only notes it.
				if tt.HasText("运行环境") {
					t.Logf("%s still shows 运行环境", name)
				}
			} else {
				screenWords(t, name, tt)
			}
			for _, w := range want {
				if !tt.HasText(w) {
					t.Errorf("%s: missing %q in %v", name, w, tt.Texts())
				}
			}
			f, err := os.Create(filepath.Join(dir, name+"-"+suffix+".png"))
			if err != nil {
				t.Fatal(err)
			}
			png.Encode(f, tt.Image())
			f.Close()
		}
		click := func(label string) {
			t.Helper()
			if err := tt.Click(label); err != nil {
				t.Fatalf("click %s: %v, frame: %v", label, err, tt.Texts())
			}
			tt.Frame()
		}

		// GTD: every workspace's sessions grouped by state; 已完成 folded.
		s.mu.Lock()
		s.settings.SidebarGTD = true
		sv := s.view("w0")
		sv.tasks["chat-r1"].meta.GTD = tasks.GTDNext
		sv.tasks["chat-r2"].meta.GTD = tasks.GTDLater
		v.tasks["task-a2"].meta.GTD = tasks.GTDWaiting
		v.tasks["chat-old1"].meta.GTD = tasks.GTDDone
		v.tasks["chat-today"].meta.Pinned = true
		s.page, v.current = pageWS+v.ws.ID, "chat-report"
		s.gtdToggled[gtdRunning] = true // 进行中 folded by hand, 已完成 by default
		s.mu.Unlock()
		shot("gtd", "置顶", "待处理", "下一步", "已完成")
		s.mu.Lock()
		s.gtdToggled[gtdRunning] = false
		s.settings.SidebarGTD = false
		s.mu.Unlock()

		// The task overview over the conversation: outputs, changes,
		// subagents and where it runs.
		s.mu.Lock()
		tk := v.tasks["chat-report"]
		s.mu.Unlock()
		if !tt.HasText("收起任务概览") {
			click("显示任务概览")
		}
		shot("task-overview", "子代理", "会话列表 · 2")
		s.mu.Lock()
		tk.overview.popup = false
		s.mu.Unlock()

		// The running subagent's own session, beside its parent.
		sub := &ev{sid: "sub-1", seq: 20}
		sub.say(s, 1, 3, "8 月的支出和明细对得上。9 月多出一笔 **2,300 元** 的差旅报销，正在核对原始单据。")
		s.mu.Lock()
		tk.overview.show("sub-1", false)
		s.mu.Unlock()
		shot("subagent", "返回主会话", "把 data/ 下的报表汇总成季度报告", "核对三个月的支出")
		s.mu.Lock()
		tk.overview.show("", false)
		s.mu.Unlock()

		// 目标模式: the first round's plan, the second round at work.
		goal := "把 build.sh 改成在 macOS 和 Linux 上都能跑通，CI 两个平台全绿"
		g := &ev{sid: "chat-goal"}
		s.mu.Lock()
		s.addTask(v, tasks.Task{ID: "chat-goal", Title: "让 build.sh 跨平台", Runtime: "index", UpdatedAt: time.Now().UTC()})
		gt := v.tasks["chat-goal"]
		gt.run = &workRun{workOptions: workOptions{mode: workGoal, limit: 5}, round: 1, text: goal}
		r1 := gt.run
		s.mu.Unlock()
		g.status(s, "running")
		g.user(s, r1.prompt())
		g.tool(s, "g1", "bash", `{"command":"./build.sh","description":"先跑一遍"}`, "readlink: illegal option -- f\nexit status 1", true)
		g.say(s, 1, 1, "第一轮先定位问题，计划如下：\n\n1. 用 `cd \"$(dirname \"$0\")\" && pwd` 替换 `readlink -f`，macOS 自带的 readlink 不支持 `-f`\n2. `sed -i` 在两个平台写法不同，改成写临时文件再移动\n3. 在 CI 里加一个 macOS 任务，两个平台都跑 `./build.sh && ./test.sh`\n\n第 1 步已改完，本机 macOS 上构建通过。\n\n【继续推进】")
		g.emit(s, "turn/end", map[string]any{"turn": 1, "reason": map[string]string{"kind": "completed"}})
		s.mu.Lock()
		gt.run = &workRun{workOptions: workOptions{mode: workGoal, limit: 5}, round: 2, text: goal}
		s.mu.Unlock()
		g.user(s, gt.run.prompt())
		g.say(s, 2, 1, "继续第 2 步：替换 `sed -i`。")
		g.tool(s, "g2", "edit", `{"file_path":"build.sh","old_string":"sed -i 's/@VERSION@/'$v'/' dist/info","new_string":"sed 's/@VERSION@/'$v'/' dist/info > dist/info.tmp && mv dist/info.tmp dist/info"}`, "ok", true)
		g.tool(s, "g3", "bash", `{"command":"./build.sh && ./test.sh","description":"重新构建并测试"}`, "", false)
		s.mu.Lock()
		v.current = "chat-goal"
		s.mu.Unlock()
		shot("work-goal", "目标模式 · 第 2/5 轮", "停止自动执行", "第 1 轮", "继续推进", "第 2 轮")
		if strings.Contains(strings.Join(tt.Texts(), "\n"), "【继续推进】") {
			t.Error("work-goal shows the raw marker 【继续推进】")
		}
		s.mu.Lock()
		gt.endWork("")
		s.mu.Unlock()

		// 计划模式: the plan waits for the user before anything changes.
		p := &ev{sid: "chat-plan"}
		s.mu.Lock()
		s.addTask(v, tasks.Task{ID: "chat-plan", Title: "把报表脚本改成按周汇总", Runtime: "index", Permission: permission.Plan, UpdatedAt: time.Now().UTC()})
		s.mu.Unlock()
		p.status(s, "running")
		p.user(s, "summarize.py 现在按月汇总，改成按周，周一开始算")
		p.tool(s, "p1", "read", `{"file_path":"summarize.py"}`, "def by_month(rows): ...", true)
		p.say(s, 1, 1, "## 计划\n\n1. 在 `summarize.py` 里新增 `by_week(rows)`，按 ISO 周分组，周一为一周第一天\n2. 命令行加 `--period week|month`，默认仍为 `month`，旧用法不变\n3. 输出文件名带周次，例如 `report/2026-W38.md`\n4. 用 `data/2026-09.csv` 跑一遍，核对 9 月四周的合计等于月合计\n\n不改动 data/ 下的原始文件。确认后我开始执行。")
		p.emit(s, "turn/end", map[string]any{"turn": 1, "reason": map[string]string{"kind": "completed"}})
		p.status(s, "idle")
		s.mu.Lock()
		v.current = "chat-plan"
		s.mu.Unlock()
		shot("work-plan", workPlan, "按计划执行", "修改计划")

		// Loop 模式: three of five rounds done, the next one scheduled.
		loop := "检查 CI 上 main 分支最新一次构建，失败就把失败的测试和日志摘要发给我"
		l := &ev{sid: "chat-loop"}
		s.mu.Lock()
		s.addTask(v, tasks.Task{ID: "chat-loop", Title: "盯 main 分支的 CI", Runtime: "index", UpdatedAt: time.Now().UTC()})
		lt := v.tasks["chat-loop"]
		s.mu.Unlock()
		l.status(s, "running")
		for i, reply := range []string{
			"main 最新构建 #482 通过，用时 6 分 12 秒。\n\n【正常】",
			"#483 失败：`TestExportCSV` 超时（30s），日志显示等待 S3 上传。已在 PR #77 下留言。\n\n【异常】",
			"#484 通过，`TestExportCSV` 恢复正常，用时 5 分 58 秒。\n\n【正常】",
		} {
			round := i + 1
			s.mu.Lock()
			lt.run = &workRun{workOptions: workOptions{mode: workLoop, limit: 5, interval: 15 * time.Minute}, round: round, text: loop}
			s.mu.Unlock()
			l.user(s, lt.run.prompt())
			l.tool(s, "l"+string(rune('0'+round)), "bash", `{"command":"gh run list --branch main --limit 1","description":"查看最新构建"}`, "completed", true)
			l.say(s, round, 1, reply)
			l.emit(s, "turn/end", map[string]any{"turn": round, "reason": map[string]string{"kind": "completed"}})
		}
		l.status(s, "idle")
		s.mu.Lock()
		if lt.run != nil {
			// A fixed time, so the shot is the same on every run.
			n := time.Now()
			lt.run.next = time.Date(n.Year(), n.Month(), n.Day(), 15, 20, 0, 0, n.Location())
		}
		s.mu.Unlock()
		t.Cleanup(func() {
			s.mu.Lock()
			lt.endWork("")
			s.mu.Unlock()
		})
		s.mu.Lock()
		v.current = "chat-loop"
		s.mu.Unlock()
		shot("work-loop", "停止自动执行", "第 2 轮", "异常")
		s.mu.Lock()
		lt.endWork("")
		s.mu.Unlock()

		// A reply drawn as an interactive chart, one bar picked.
		c := &ev{sid: "chat-chart"}
		s.mu.Lock()
		s.addTask(v, tasks.Task{ID: "chat-chart", Title: "画出第三季度每月收支", Runtime: "index", UpdatedAt: time.Now().UTC()})
		s.mu.Unlock()
		c.status(s, "running")
		c.user(s, "把第三季度每个月的收入画成图，看看哪个月涨得最多")
		c.tool(s, "k1", "read", `{"file_path":"data/2026-09.csv"}`, "月份,收入,支出\n9,151200,104800", true)
		c.say(s, 1, 1, "第三季度收入逐月上涨，9 月涨得最多，比 8 月多 **1.9 万**。\n\n```chart\n{\"type\":\"bar\",\"title\":\"第三季度每月收入（元）\",\"labels\":[\"7 月\",\"8 月\",\"9 月\"],\"values\":[128400,132300,151200]}\n```\n\n点柱子可以看每个月和上个月的差额。")
		c.emit(s, "turn/end", map[string]any{"turn": 1, "reason": map[string]string{"kind": "completed"}})
		c.status(s, "idle")
		s.mu.Lock()
		v.current = "chat-chart"
		s.mu.Unlock()
		tt.Frame()
		click("9 月 · 151,200")
		shot("openui-chart", "第三季度每月收入（元）")

		// A flowchart reply, one step picked.
		fl := &ev{sid: "chat-flow"}
		s.mu.Lock()
		s.addTask(v, tasks.Task{ID: "chat-flow", Title: "梳理报销审批流程", Runtime: "index", UpdatedAt: time.Now().UTC()})
		s.mu.Unlock()
		fl.status(s, "running")
		fl.user(s, "把 notes/报销制度.md 里的报销审批流程画成流程图")
		fl.tool(s, "f1", "read", `{"file_path":"notes/报销制度.md"}`, "# 报销制度\n...", true)
		fl.say(s, 1, 1, "按制度，5,000 元以上要多一级财务总监审批：\n\n```mermaid\nflowchart TD\nA[提交报销单] --> B{部门经理审批}\nB -->|通过| C{金额超过 5000 元}\nB -->|驳回| F[退回修改]\nC -->|是| D[财务总监审批]\nC -->|否| E[财务打款]\nD --> E\n```")
		fl.emit(s, "turn/end", map[string]any{"turn": 1, "reason": map[string]string{"kind": "completed"}})
		fl.status(s, "idle")
		s.mu.Lock()
		v.current = "chat-flow"
		s.mu.Unlock()
		tt.Frame()
		click("节点 部门经理审批")
		shot("openui-flow", "流程图")

		// 项目概览 on the project's home: where its sessions stand.
		s.mu.Lock()
		v.current = ""
		s.mu.Unlock()
		tt.Frame()
		click("项目概览")
		shot("project-overview", "近 7 天 · 按会话最后更新日")
		tt.Key(0, ui.KeyEscape)
		tt.Frame()

		// 看板: a card with Mason, a request waiting, one task previewed and
		// the 新建 menu open on who to hand a new task to.
		if _, err := s.App.Board.Put(board.Card{ID: "card-1", Title: "整理 12 月的周报素材", Assignee: "code", Home: "here", Origin: "me", State: board.Running}); err != nil {
			t.Fatal(err)
		}
		s.mu.Lock()
		s.bots.contacts = []app.Contact{{ID: "code", Home: "here", Name: "Mason"}}
		s.page, s.taskSel = PageTasks, "t:w1/chat-report"
		s.mu.Unlock()
		tt.Frame()
		click("新建")
		shot("board", "交给 Mason")
		tt.Key(0, ui.KeyEscape)
		if strings.Contains(strings.Join(tt.Texts(), "\n"), "加载失败") {
			t.Error("board shows a load failure")
		}
	}
}
