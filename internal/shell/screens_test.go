package shell

import (
	"context"
	"encoding/json"
	"fmt"
	"image/png"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/board"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/bots"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/catalog"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/credentials"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/tasks"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/host"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/pkg"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/sidecar"
	alrt "github.com/yiyiSmallti/precinct-alcove/internal/runtime"
)

// TestScreens draws the main pages with example content into
// $ALCOVE_SCREENS (PNG, light and dark), for reviewing the look.
func TestScreens(t *testing.T) {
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
		tt.SetTitleBar(ui.TitleBar{Height: 52, Left: 74})
		v := demo(t, s)
		screenBots(t, s, tt)
		s.mu.Lock()
		s.settings.Interface.TasksOpen = false // as a user first sees it
		s.mu.Unlock()
		suffix := "light"
		if dark {
			suffix = "dark"
		}
		shot := func(name string) {
			// Let transitions (row highlights) finish.
			// The pointer leaves the window: a shot shows no hover or
			// tooltip left over from the last click.
			tt.Move(-10, -10)
			tt.Frame()
			tt.Advance(time.Second)
			tt.Frame()
			screenWords(t, name, tt)
			f, err := os.Create(filepath.Join(dir, name+"-"+suffix+".png"))
			if err != nil {
				t.Fatal(err)
			}
			png.Encode(f, tt.Image())
			f.Close()
		}
		s.mu.Lock()
		v.current = "chat-report"
		s.mu.Unlock()
		shot("task")
		// The commands that finished, the file read and the edit, opened (and
		// the finished runs folded round them); then the top of the
		// conversation, where they are.
		s.mu.Lock()
		tk := v.tasks["chat-report"]
		for _, e := range tk.session.Entries {
			tk.open["fold:"+e.Key] = true
			if e.ToolName == "edit" || e.ToolName == "read" || e.ToolName == "bash" && !e.Busy() {
				tk.open["step:"+e.Key] = true
			}
		}
		s.mu.Unlock()
		shot("task-open")
		s.mu.Lock()
		tk.scroll.Y = 0
		s.mu.Unlock()
		shot("task-open-top")
		s.mu.Lock()
		tk.scroll.Y = math.MaxFloat32
		tk.open = map[string]bool{}
		tk.side.tab(sideTab{kind: tabChanges, id: "changes"})
		s.mu.Unlock()
		shot("task-files")
		// The browser on its own sheet, beside the task.
		s.mu.Lock()
		tk.side = sideState{}
		// The pane on its way to a page: the address it is going to shows in
		// the bar, and one spinner in the body.
		tk.side.tab(sideTab{kind: tabBrowser, id: tabIDBrowser(""), url: "https://example.com/q3-report"})
		s.mu.Unlock()
		shot("task-browser")
		s.mu.Lock()
		tk.side = sideState{}
		v.current = ""
		s.mu.Unlock()
		shot("home")
		s.mu.Lock()
		s.panels.open = map[string]bool{filepath.Join(v.ws.Dir, "data"): true}
		v.homeSide.treeOn = true
		s.mu.Unlock()
		shot("home-files")
		time.Sleep(100 * time.Millisecond)
		shot("home-files")
		// A narrow window.
		s.mu.Lock()
		v.current = "chat-report"
		s.mu.Unlock()
		tt.SetSize(1000, 720)
		shot("narrow-task")
		tt.SetSize(1280, 800)
		// A turn that ended in an error: the notice and why, in full.
		s.mu.Lock()
		v.current = "chat-old2"
		s.mu.Unlock()
		shot("task-notice")
		s.mu.Lock()
		v.current = "chat-old1"
		s.mu.Unlock()
		shot("task-stopped")
		s.mu.Lock()
		v.current = ""
		s.mu.Unlock()
		s.mu.Lock()
		s.page = PageSettings
		s.mu.Unlock()
		shot("settings")
		time.Sleep(300 * time.Millisecond)
		shot("settings")
		s.mu.Lock()
		s.settings.Appearance = app.Appearance{Accent: "#5A3F8E"}
		s.mu.Unlock()
		shot("settings-daizi")
		s.mu.Lock()
		s.page, v.current = pageWS+v.ws.ID, "chat-report"
		s.mu.Unlock()
		// The task in each institution color.
		for _, in := range institutions {
			s.mu.Lock()
			s.settings.Appearance = app.Appearance{Accent: in.hex}
			s.mu.Unlock()
			shot("accent-" + strings.ToLower(strings.TrimPrefix(in.hex, "#")))
		}
		// 松烟, the institution color that is ink: the window in black and
		// white, on each kind of page.
		s.mu.Lock()
		s.settings.Appearance = app.Appearance{Accent: "#172027"}
		for _, e := range tk.session.Entries {
			tk.open["fold:"+e.Key] = true
			if e.ToolName == "edit" || e.ToolName == "read" {
				tk.open["step:"+e.Key] = true
			}
		}
		tk.scroll.Y = 0
		s.mu.Unlock()
		shot("bw-task-open")
		s.mu.Lock()
		tk.open, tk.scroll.Y = map[string]bool{}, math.MaxFloat32
		v.current = "chat-today"
		s.mu.Unlock()
		shot("bw-done")
		s.mu.Lock()
		v.current = ""
		s.mu.Unlock()
		shot("bw-home")
		s.mu.Lock()
		s.page = PageWaiting
		s.mu.Unlock()
		shot("bw-waiting")
		s.mu.Lock()
		s.page, s.prefs.tab = PageSettings, tabLook
		s.mu.Unlock()
		shot("bw-settings")
		s.mu.Lock()
		s.prefs.tab = tabModel
		s.mu.Unlock()
		shot("bw-model")
		s.mu.Lock()
		s.page, v.current = pageWS+v.ws.ID, "chat-report"
		s.mu.Unlock()
		// Index at the foot of the conversation, in each mood: ready on the
		// new-task page, at work, waiting on the user, done, and stuck.
		s.mu.Lock()
		s.settings.Appearance = app.Appearance{}
		s.page, v.current = pageWS+v.ws.ID, ""
		s.mu.Unlock()
		for _, m := range []struct{ name, task, err string }{
			{"idle", "", ""}, {"working", "task-c", ""}, {"asking", "chat-report", ""},
			{"done", "chat-today", ""}, {"oops", "chat-today", "运行时断开了"},
		} {
			s.mu.Lock()
			v.current = m.task
			if tk := v.tasks[m.task]; tk != nil {
				if got := s.moodOf(v, tk); m.err == "" && string(got) != m.name {
					t.Errorf("%s shows %s", m.task, got)
				}
				tk.err = m.err
			}
			s.mu.Unlock()
			shot("mood-" + m.name)
		}
		s.mu.Lock()
		v.tasks["chat-today"].err = ""
		s.page, v.current = pageWS+v.ws.ID, "chat-report"
		s.mu.Unlock()
		// The agent's questions, on the task at work.
		var asks []alrt.Question
		if err := json.Unmarshal([]byte(`[
			{"id":"scope","header":"范围","question":"README 里的哪些部分要分析？","options":[
				{"label":"全部","description":"从头到尾通读，给出整体评价"},
				{"label":"只看安装和使用","description":"跳过背景介绍和贡献指南"}]},
			{"id":"out","question":"结果写到哪里？","multiSelect":true,"options":[
				{"label":"对话里"},{"label":"notes/readme-review.md","description":"新建这个文件"}]}]`), &asks); err != nil {
			t.Fatal(err)
		}
		qctx, cancelQ := context.WithCancel(context.Background())
		go s.AnswerQuestions(qctx, "rt1", alrt.QuestionRequest{RequestID: "q1", SessionID: "task-c", Questions: asks})
		until(t, tt, s, func() bool { return len(v.questions) == 1 })
		s.mu.Lock()
		v.current = "task-c"
		v.questions[0].multi[1][0] = true
		s.mu.Unlock()
		shot("question")
		cancelQ()
		until(t, tt, s, func() bool { return len(v.questions) == 0 })
		s.mu.Lock()
		s.page, s.prefs.tab, s.prefs.picking = PageSettings, tabLook, true
		s.prefs.custom = ui.Hex("#7c3aed")
		s.prefs.hex = "#7c3aed"
		s.settings.Appearance = app.Appearance{Accent: "#7c3aed"}
		s.mu.Unlock()
		shot("picker")
		s.mu.Lock()
		s.settings.Appearance = app.Appearance{}
		s.prefs.picking = false
		s.mu.Unlock()
		shot("settings-look")
		// The looks of the effort control, in 模型服务 › 高级设置.
		s.mu.Lock()
		s.prefs.tab = tabModel
		if s.prefs.open == nil {
			s.prefs.open = map[string]bool{}
		}
		s.prefs.open["model:advanced"] = true
		s.mu.Unlock()
		shot("settings-look-effort")
		tt.Scroll(700, 500, 0, 4000)
		shot("settings-look-effort-bottom")
		tt.Scroll(700, 500, 0, -4000)
		s.mu.Lock()
		delete(s.prefs.open, "model:advanced")
		s.mu.Unlock()
		s.mu.Lock()
		s.prefs.tab = tabOther
		s.mu.Unlock()
		shot("settings-other")
		s.mu.Lock()
		s.prefs.tab = tabRuntimes
		s.mu.Unlock()
		shot("settings-runtimes")
		s.mu.Lock()
		s.prefs.tab = tabModel
		s.settings.ReasoningEffort = "high"
		// Model facts from the runtime's catalog, when one is given.
		if modules := os.Getenv("ALCOVE_RUNTIME_MODULES"); modules != "" {
			s.App.Catalog = catalog.FromModules(modules)
		}

		s.form = credForm{open: true, provider: "Kimi（月之暗面）", protocol: credentials.Protocols[0].Name}
		s.mu.Unlock()
		shot("settings-model")
		s.mu.Lock()
		s.form = credForm{}
		s.picks = map[string]*modelPick{"c1": {remote: []string{"deepseek-v4-flash", "deepseek-v4-pro", "deepseek-v4-pro-thinking", "deepseek-v3.2", "deepseek-coder-v4"}, picked: []string{"deepseek-v4-flash", "deepseek-v4-pro"}}}
		s.mu.Unlock()
		shot("settings-model-pick")
		s.mu.Lock()
		s.picks = nil
		s.page = pageWS + s.scratchID
		if sv := s.view(s.scratchID); sv != nil {
			sv.current = ""
		}
		s.mu.Unlock()
		// A new task ready to run, then its model and effort open.
		shot("new-run")
		s.mu.Lock()
		s.runMenu = true
		s.mu.Unlock()
		shot("new-model")
		// The same model, its thinking effort turned up: the slider.
		s.mu.Lock()
		s.settings.SetEffortFor("c2", "gpt-6.1-sol", "xhigh")
		s.mu.Unlock()
		shot("new-run-effort")
		// The control's other looks (外观 › 思考强度).
		for _, look := range []string{"orbit", "stream", "embers"} {
			s.mu.Lock()
			s.settings.Appearance.EffortStyle = look
			s.mu.Unlock()
			shot("new-run-effort-" + look)
		}
		s.mu.Lock()
		s.settings.Appearance.EffortStyle = ""
		s.mu.Unlock()
		// A task on the personal credentials that took some context, at work
		// in 默认文件夹, a folder of the user's own: an organization's folder
		// runs with what the organization gives it (orgModelChip). No folder
		// changes kind for the shot, so the sidebar keeps its order, its marks
		// and its 组织文件夹 head whichever task is open.
		s.mu.Lock()
		s.settings.DefaultCredential = "c2"
		s.runMenu = false
		dv := s.view(s.scratchID)
		dv.runtimeID = "rt0"
		s.byRuntime["rt0"] = s.scratchID
		s.addTask(dv, tasks.Task{ID: "chat-run", Title: "读一遍合同，标出要改的条款", Runtime: "index"})
		s.page, dv.current = pageWS+s.scratchID, "chat-run"
		s.mu.Unlock()
		run := &ev{sid: "chat-run", rt: "rt0"}
		run.status(s, "running")
		run.user(s, "读一遍 合同.docx，标出要改的条款，等我补充要求")
		s.mu.Lock()
		dv.tasks["chat-run"].session.Context = 712400
		s.mu.Unlock()
		shot("task-run")
		s.mu.Lock()
		s.runMenu = true
		s.mu.Unlock()
		shot("task-run-panel")
		s.mu.Lock()
		s.runMenu = false
		delete(dv.tasks, "chat-run")
		dv.current, dv.runtimeID = "", ""
		delete(s.byRuntime, "rt0")
		s.mu.Unlock()
		s.mu.Lock()
		s.page = PageSettings
		s.mu.Unlock()
		s.mu.Lock()
		s.creds = append(s.creds, credentials.Credential{ID: "c3", Label: "公司网关", Provider: credentials.Custom, BaseURL: "https://llm.example.com/v1", API: "openai-completions", Model: "qwen3-coder"})
		s.form = credForm{open: true, provider: "自定义（兼容接口）", protocol: credentials.Protocols[0].Name}
		s.mu.Unlock()
		shot("settings-model-custom")
		s.mu.Lock()
		s.creds = nil
		s.mu.Unlock()
		s.mu.Lock()
		s.openPlugins()
		s.mu.Unlock()
		shot("plugins")
		market := `{"id":"market","type":"settings_page","title":"插件市场","submit":false,"sections":[
			{"fields":[
				{"id":"index","type":"text","label":"索引地址","help":"3 个插件 · 11月3日 07:15 读取","placeholder":"https://…/index.json 或本机文件夹","value":"https://plugins.example.com/"},
				{"id":"refresh","type":"button","label":"刷新"}]},
			{"title":"dovetail","caption":"@precinct/dovetail\n最新 0.1.1 · 已安装 0.1.0","description":"浏览、安装和更新插件，也能从离线包导入","display":"card","icon":"puzzle","fields":[{"id":"install:@precinct/dovetail","type":"button","label":"更新","style":"primary"}]},
			{"title":"cloister","caption":"@precinct/cloister\n最新 0.1.0","description":"在组织里干活：加入组织、看策略和事件流、和组织里的 bot 一起做事、同步工作区","display":"card","icon":"puzzle","fields":[{"id":"install:@precinct/cloister","type":"button","label":"安装","style":"primary"}]},
			{"title":"daily","caption":"@precinct/daily\n最新 0.1.0","description":"个人日常助手：在对话里跟你说事、定时提醒、管待办","display":"card","icon":"puzzle","fields":[{"id":"install:@precinct/daily","type":"button","label":"安装","style":"primary"}]}]}`
		if draft := os.Getenv("ALCOVE_SCREENS_MARKET"); draft != "" {
			data, err := os.ReadFile(draft)
			if err != nil {
				t.Fatal(err)
			}
			if !json.Valid(data) {
				t.Fatal("invalid market contribution JSON")
			}
			market = string(data)
		}
		s.Register("@precinct/dovetail", sidecar.Contribution{ID: "market", Type: "settings_page", Raw: json.RawMessage(market)})
		s.Register("@precinct/dovetail", sidecar.Contribution{ID: "market-nav", Type: "sidebar_item", Raw: json.RawMessage(`{"id":"market-nav","type":"sidebar_item","title":"插件市场 · 1 个更新","icon":"puzzle","viewId":"market"}`)})
		// The daily assistant is what she is from install: Index's
		// assistant plugin, with her package's picture, so the rail carries
		// no extra chat bubble on the plugin pages.
		logo, _ := os.ReadFile("testdata/daily-avatar.png")
		face, _ := ui.DecodeBitmap(logo)
		s.mu.Lock()
		s.plugins = []host.Installed{
			{Name: "@precinct/dovetail", Version: "0.1.0", Sidecar: "bin/dovetail", Capabilities: []string{"settings_page", "sidebar_item", "plugin_install"}},
			{Name: "@precinct/cloister", Version: "0.1.0", Sidecar: "bin/cloister", Capabilities: []string{"settings_page", "provider_endpoint", "workspace_hook"}},
			{Name: "@precinct/daily", Version: "0.1.0", Title: "日常助手", Assistant: true, Sidecar: "bin/daily", Capabilities: []string{"inbox", "background"}},
		}
		s.sidecars = map[string]sidecar.Status{
			"@precinct/dovetail": {State: sidecar.Running},
			"@precinct/cloister": {State: sidecar.Running},
			"@precinct/daily":    {State: sidecar.Crashed, Crashes: 3, LastError: "exit status 2", Stderr: "panic: open bot/state.db: permission denied"},
		}
		s.avatars = map[string]*ui.Bitmap{"@precinct/daily": face}
		s.mu.Unlock()
		shot("plugins-list")
		s.mu.Lock()
		s.page = pagePlugin + "@precinct/dovetail"
		s.mu.Unlock()
		shot("plugin-detail")
		s.mu.Lock()
		s.page = pageView + "@precinct/dovetail#market"
		s.mu.Unlock()
		shot("plugin-market")
		s.mu.Lock()
		s.plan = &host.Plan{Package: &pkg.Package{Name: "@precinct/dovetail", Version: "0.1.1", Description: "浏览、安装和更新插件",
			Alcove: &pkg.Alcove{Capabilities: []string{"settings_page", "sidebar_item", "plugin_install"}}},
			Replaces: &host.Installed{Name: "@precinct/dovetail", Version: "0.1.0"}}
		s.planFrom = "@precinct/dovetail"
		s.mu.Unlock()
		shot("plugin-plan")
		s.mu.Lock()
		s.plan, s.planFrom = nil, ""
		s.page = pagePlugin + "@precinct/daily"
		s.mu.Unlock()
		shot("plugin-crashed")
		// The daily assistant, Index's (alcove.assistant): its
		// introduction, a workspace task request and its reminders page.
		// Her face is the one the plugin list shows too, whatever picture
		// her package carries.
		intro := `{"id":"intro","type":"inbox_intro","title":"你好，我是 Index","body":"我帮你记事、定提醒，每天早上给你一份简报。需要改文件或跑命令的事，我会先问你在哪个工作区里做，你同意了才开始。\n\n已经定好的提醒和我记住的事，随时可以在上方的「提醒与日程」「记忆」里查看和删除。","suggestions":[
			{"label":"定个提醒","text":"明天早上 9 点提醒我交周报"},{"label":"每天重复","text":"每个工作日下午 6 点提醒我写日报"},
			{"label":"记住一件事","text":"记住：我每周三下午固定开组会"},{"label":"今天有什么","text":"今天我有哪些提醒和要跟进的事？"},
			{"label":"在项目里做事","text":"帮我把项目 README 里的待办事项整理成清单"}]}`
		reminders := `{"id":"reminders","type":"settings_page","title":"提醒与日程","submit":false,"sections":[
			{"title":"每日简报","description":"到点后我把今天的提醒、还在进行的事和要跟进的事整理好发到对话里。","fields":[
				{"id":"on","type":"toggle","label":"每天给我简报","value":true},
				{"id":"time","type":"select","label":"时间","value":"08:30","options":[{"value":"08:00","label":"每天 08:00"},{"value":"08:30","label":"每天 08:30"}]},
				{"id":"briefing","type":"button","label":"保存","style":"primary"}]},
			{"title":"交周报","description":"下次 明天 09:00 · 提醒","fields":[{"id":"cancel:s1","type":"button","label":"取消","style":"danger"}]},
			{"title":"写日报","description":"下次 今天 18:00 · 提醒 · 每个工作日","fields":[{"id":"cancel:s2","type":"button","label":"取消","style":"danger"}]}]}`
		memory := `{"id":"memory","type":"settings_page","title":"记忆","submit":false,"sections":[]}`
		todos := `{"id":"todos","type":"settings_page","title":"待办","submit":false,"sections":[
			{"title":"添加待办","fields":[{"id":"text","type":"text","label":"待办","placeholder":"比如：周五前交报销单"},{"id":"add","type":"button","label":"添加","style":"primary"}]},
			{"title":"周五前交报销单","status":"overdue","description":"截止 昨天 18:00","fields":[{"id":"done:t1","type":"button","label":"完成","display":"check"},{"id":"remove:t1","type":"button","label":"删除","style":"danger"}]},
			{"title":"买牛奶","status":"done","description":"已完成 · 今天 09:12","fields":[{"id":"reopen:t2","type":"button","label":"重新打开","display":"check"},{"id":"remove:t2","type":"button","label":"删除","style":"danger"}]}]}`
		s.Register("@precinct/daily", sidecar.Contribution{ID: "intro", Type: "inbox_intro", Raw: json.RawMessage(intro)})
		s.Register("@precinct/daily", sidecar.Contribution{ID: "todos", Type: "settings_page", Raw: json.RawMessage(todos)})
		s.Register("@precinct/daily", sidecar.Contribution{ID: "reminders", Type: "settings_page", Raw: json.RawMessage(reminders)})
		s.Register("@precinct/daily", sidecar.Contribution{ID: "memory", Type: "settings_page", Raw: json.RawMessage(memory)})
		persona := `{"id":"persona","type":"settings_page","title":"人设与风格","sections":[
			{"title":"它是谁","fields":[{"id":"name","type":"text","label":"它的名字","value":"小月"},{"id":"call","type":"text","label":"怎么称呼你","value":"老王"}]},
			{"title":"人设全文（SOUL.md）","description":"想写得更细就写在这里：性格、口头禅、背景……最多 8000 个字。也可以直接编辑 ~/Library/Application Support/Alcove/bot/SOUL.md。",
			 "fields":[{"id":"soul","type":"textarea","label":"人设全文","value":"你是一个耐心、有点话痨的助手，说话像老朋友。\n遇到我拖延时会温和地催一下，但不说教。\n口头禅：「妥妥的」。"}]}]}`
		s.Register("@precinct/daily", sidecar.Contribution{ID: "persona", Type: "settings_page", Raw: json.RawMessage(persona)})
		for _, pg := range [][2]string{{"skills", "技能"}, {"channels", "消息通道"}} {
			s.Register("@precinct/daily", sidecar.Contribution{ID: pg[0], Type: "settings_page", Raw: json.RawMessage(`{"id":"` + pg[0] + `","type":"settings_page","title":"` + pg[1] + `","sections":[]}`)})
		}
		s.mu.Lock()
		s.plugins[2] = host.Installed{Name: "@precinct/daily", Version: "0.1.1", Title: "日常助手", Assistant: true, Sidecar: "bin/daily", Capabilities: []string{"settings_page", "inbox", "background", "workspace_session", "workspace_task"}}
		s.sidecars["@precinct/daily"] = sidecar.Status{State: sidecar.Running}
		s.avatars = map[string]*ui.Bitmap{"@precinct/daily": face}
		s.page = pageInbox + "@precinct/daily"
		s.mu.Unlock()
		shot("daily-intro")
		s.mu.Lock()
		ch := s.chat("@precinct/daily")
		ch.entries = append(ch.entries, &chatEntry{out: &outgoing{id: "o1", text: "帮我把项目 README 里的待办事项整理成清单", ts: time.Now(), state: outDelivered}},
			&chatEntry{item: &inboxItem{ID: "m1", Kind: "message", Text: "好的，我去整理 README 待办。"}})
		s.taskAsks = []*taskAsk{{plugin: "@precinct/daily", answer: make(chan string, 1), req: sidecar.TaskRequest{ID: "a1", Title: "整理 README 待办", Detail: "起因：帮我把项目 README 里的待办事项整理成清单"}}}
		s.mu.Unlock()
		shot("daily-ask")
		s.mu.Lock()
		s.taskAsks = nil
		ch.entries = append(ch.entries, &chatEntry{item: &inboxItem{ID: "r1", Kind: "card", Card: &card{Title: "提醒", Body: "交周报",
			Actions: []cardAction{{ID: "done", Label: "完成", Style: "primary"}, {ID: "snooze:10m", Label: "10 分钟后"}, {ID: "snooze:1h", Label: "1 小时后"}, {ID: "snooze:tomorrow", Label: "明天早上"}}}}})
		s.mu.Unlock()
		shot("daily-reminder-card")
		s.mu.Lock()
		s.taskAsks = []*taskAsk{{plugin: "@precinct/daily", answer: make(chan string, 1), req: sidecar.TaskRequest{ID: "a1", Title: "整理 README 待办", Detail: "起因：帮我把项目 README 里的待办事项整理成清单"}}}
		s.mu.Unlock()
		// A question the agent asks on a task at work, chosen on 待处理: the
		// shot is of the question, not the approvals listed over it.
		var ask []alrt.Question
		if err := json.Unmarshal([]byte(`[{"id":"scope","question":"README 里的哪些部分要分析？","options":[
			{"label":"全部","description":"从头到尾通读，给出整体评价"},
			{"label":"只看安装和使用","description":"跳过背景介绍和贡献指南"}]}]`), &ask); err != nil {
			t.Fatal(err)
		}
		askCtx, cancelAsk := context.WithCancel(context.Background())
		go s.AnswerQuestions(askCtx, "rt1", alrt.QuestionRequest{RequestID: "q-ask", SessionID: "task-c", Questions: ask})
		until(t, tt, s, func() bool { return len(v.questions) == 1 })
		s.mu.Lock()
		s.page = PageWaiting
		s.inboxSel = "q:q-ask"
		s.mu.Unlock()
		shot("waiting-ask")
		cancelAsk()
		until(t, tt, s, func() bool { return len(v.questions) == 0 })
		s.mu.Lock()
		s.taskAsks = nil
		s.inboxSel = ""
		s.page = pageView + "@precinct/daily#reminders"
		ch.unread = 3
		s.mu.Unlock()
		shot("daily-reminders")
		s.mu.Lock()
		s.page = pageView + "@precinct/daily#todos"
		s.mu.Unlock()
		shot("daily-todos")
		s.mu.Lock()
		s.page = pageView + "@precinct/daily#persona"
		s.mu.Unlock()
		shot("daily-persona")
		s.mu.Lock()
		s.page = pagePlugin + "@precinct/daily"
		s.mu.Unlock()
		// The pointer rests in the title bar: no row of the page is under it,
		// so the shot shows the page and not a row's hover.
		tt.Move(640, 8)
		shot("daily-detail")
		// The foot of a plugin's page: 卸载 on its own, in red.
		tt.Scroll(900, 600, 0, 4000)
		shot("daily-detail-bottom")
		tt.Scroll(900, 600, 0, -4000)
		// Index's tasks on the task panel. No sidecar runs here, so they
		// show as 来源离线.
		for i, tk := range [][2]string{{"整理 README 待办", "running"}, {"每周五提醒交周报", "done"}} {
			s.App.Sidecars.Services.UpsertTask("@precinct/daily", sidecar.PanelTask{ID: fmt.Sprint("p", i), Title: tk[0], State: tk[1], Order: i})
		}
		s.mu.Lock()
		s.page = PageTasks
		s.mu.Unlock()
		tt.SetSize(1280, 1280) // tall enough for the plugin groups under the user's tasks
		shot("tasks-index")
		tt.SetSize(1280, 800)
		for i := range 2 {
			s.App.Sidecars.Services.RemoveTask("@precinct/daily", fmt.Sprint("p", i))
		}
		// The other bots under Index in 助手: 编码 with a conversation and
		// a card at work, 造 bot as Alcove ships it.
		home := s.App.Identity.ID
		now := time.Now()
		s.App.Chats.Upsert(home, "code", bots.Message{ID: "u1", From: "me", Kind: "message", Text: "帮我给 precinct-alcove 的侧栏加上其它 bot", TS: now.Add(-3 * time.Minute), Status: "sent"})
		s.App.Chats.Upsert(home, "code", bots.Message{ID: "b1", From: "bot", Kind: "message", Text: "好的。这是个编码任务，我先确认在哪台设备、哪个工作区做。", TS: now.Add(-2 * time.Minute)})
		s.App.Chats.Upsert(home, "code", bots.Message{ID: "b2", From: "bot", Kind: "card", TS: now.Add(-time.Minute),
			Card: json.RawMessage(`{"title":"开工：侧栏列出其它 bot","body":"在 **precinct-alcove** 上开一个新分支，用 Claude Code 做，完成后开 PR。","actions":[{"id":"start","label":"开工","style":"primary"},{"id":"reject","label":"先不做","style":"secondary"}]}`)})
		if _, err := s.App.Board.Put(board.Card{ID: "card-1", Title: "整理 12 月的周报素材", Assignee: "maker", Home: home, Origin: "me", State: board.Running}); err != nil {
			t.Fatal(err)
		}
		s.mu.Lock()
		s.loadContacts()
		s.mu.Unlock()
		until(t, tt, s, func() bool { return len(s.otherContacts()) >= 2 && !s.bots.loading })
		// One executor this device has (Codex) and one it has not (Claude
		// Code): the panel shows a tick, and says what is missing and how to
		// get it, on the card that asks for it.
		s.mu.Lock()
		s.availRuntimes = []alrt.ProviderInfo{
			{Kind: alrt.KindIndex, Title: "Index", Builtin: true, Ready: true},
			{Kind: "codex", Title: "Codex", Ready: true},
		}
		s.loadContacts()
		s.mu.Unlock()
		s.mu.Lock()
		for _, ct := range s.bots.contacts {
			if ct.ID == "code" {
				s.page = botPage(ct.Home, ct.ID)
			}
		}
		s.loadContacts()
		s.mu.Unlock()
		until(t, tt, s, func() bool { return len(s.bots.convs[s.page].Messages) == 3 && !s.bots.loading })
		shot("bot-chat")
		s.mu.Lock()
		for _, ct := range s.bots.contacts {
			if ct.ID == "maker" {
				s.page = botPage(ct.Home, ct.ID)
			}
		}
		s.mu.Unlock()
		until(t, tt, s, func() bool { _, ok := s.bots.convs[s.page]; return ok && !s.bots.loading })
		shot("bot-intro")
		// 新建 bot: Loom's conversation opens with the owner's first line
		// sent; Loom's interview question and the add-contact page of what
		// it made, as it would show them.
		s.mu.Lock()
		s.newBot()
		s.mu.Unlock()
		until(t, tt, s, func() bool {
			conv := s.bots.convs[s.page]
			return len(conv.Messages) > 0 && conv.Messages[len(conv.Messages)-1].Text == newBotWords && !s.bots.loading
		})
		s.App.Chats.Upsert(home, "maker", bots.Message{ID: "ask-1", From: "bot", Kind: "question", TS: time.Now(),
			Text: "（1/5）你想让这个新 bot 帮你做什么？\n1. 每天整理新闻\n2. 盯着网页变化\n3. 帮我回邮件",
			Card: json.RawMessage(`{"kind":"choice","question":"你想让这个新 bot 帮你做什么？","options":["每天整理新闻","盯着网页变化","帮我回邮件"],"round":1,"of":5}`)})
		s.mu.Lock()
		s.loadContacts()
		s.mu.Unlock()
		until(t, tt, s, func() bool {
			ct, _ := s.contact(s.page)
			return len(s.bots.convs[s.page].Messages) >= 2 && ct.Unread == 0 && len(s.bots.marking) == 0 && !s.bots.loading
		})
		s.mu.Lock()
		s.bots.drafts = []bots.Page{{Stamp: "r1.1.", Draft: "news", ID: "news", Name: "晨报", Signature: "每天早上 8 点把你关心的新闻整理成一页", Avatar: "builtin:sky", Source: bots.SourceSelf, Version: 1,
			Items: []bots.PermItem{{Key: "triggers", Label: "什么时候干活", Value: "每天 08:00（Asia/Shanghai）；你找它聊天时"}, {Key: "network", Label: "能上哪些网站", Value: "所有网站", Tick: bots.TickNetworkAll}, {Key: "send", Label: "能往外发什么", Value: "不往外发，结果发在和你的对话里"}},
			Check: bots.CheckResult{OK: true}, Trial: &bots.TrialReport{Round: 1, Passed: 2, Cases: make([]bots.TrialCase, 2)}}}
		s.mu.Unlock()
		shot("bot-new")
		// An avatar the owner uploaded, on Mason.
		if err := s.App.SetBotAvatar("code", "", "testdata/daily-avatar.png"); err != nil {
			t.Fatal(err)
		}
		s.mu.Lock()
		s.loadContacts()
		s.mu.Unlock()
		until(t, tt, s, func() bool { return len(s.bots.faces) == 1 && !s.bots.loading })
		shot("bot-uploaded-face")
		s.App.SetBotAvatar("code", "", "")
		s.mu.Lock()
		s.bots.drafts = nil
		s.page = PageTasks
		s.mu.Unlock()
		tt.SetSize(1280, 1280)
		shot("tasks-bots")
		tt.SetSize(1280, 800)
		s.mu.Lock()
		s.taskAsks = []*taskAsk{{plugin: "@precinct/daily", answer: make(chan string, 1), req: sidecar.TaskRequest{ID: "a1", Title: "整理 README 待办", Detail: "起因：帮我把项目 README 里的待办事项整理成清单"}}}
		s.page = PageWaiting
		s.inboxSel = ""
		s.mu.Unlock()
		tt.SetSize(1280, 1100)
		shot("waiting-groups")
		tt.SetSize(1280, 800)
		s.mu.Lock()
		s.taskAsks = nil
		s.plugins, s.sidecars, s.avatars = nil, nil, nil
		s.mu.Unlock()
	}
}
