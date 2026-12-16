package shell

import (
	"fmt"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/credentials"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/tasks"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/sidecar"
	"github.com/yiyiSmallti/precinct-alcove/internal/runtime/events"
)

const dailyTestPrompt = "你在替用户的助手（Index）执行一个任务。下面是任务材料\n\n```json\n" + `{"ticket_id":"ticket","title":"检查运行记录","assignment":"Routing note (not the source request): 显示真实进度","trigger":{"text":"改一下"}}` + "\n```"

func TestLiveDisplayDispatch(t *testing.T) {
	tk := &taskView{meta: tasks.Task{ID: app.TaskSessionID(dailySource, "run"), Source: dailySource}, session: events.NewSession("run")}
	e := &events.Entry{Kind: events.User, Text: dailyTestPrompt}
	tk.session.Entries = []*events.Entry{e}
	tk.session.Context = 52000
	if taskTokens(tk) != 0 {
		t.Fatal("current usage counted as cumulative")
	}
	p := &app.PanelTask{Plugin: dailySource, PanelTask: sidecar.PanelTask{WorkspaceID: "ws", ID: "ticket"}}
	rows := joinDispatches([]taskRow{{ws: "ws", tk: tk, title: "same"}, {title: "same", panel: p}, {title: "same", ws: "ws"}})
	if len(rows) != 2 || rows[0].panel != p || rows[0].tk != tk {
		t.Fatalf("dispatch %#v", rows)
	}
	s := &Shell{}
	if d := s.previewLines(rows[0]); len(d) != 1 || d[0].text != "显示真实进度" {
		t.Fatal(d)
	}
	tk.meta.Source = ""
	if _, ok := dispatchFor(tk, e); ok {
		t.Fatal("user JSON hidden")
	}
	tk.meta.Source = dailySource
	p.WorkspaceID = "other"
	if len(joinDispatches([]taskRow{{ws: "ws", tk: tk}, {panel: p}})) != 2 {
		t.Fatal("cross-workspace merge")
	}
	if s.previewTakesText(taskRow{tk: tk, term: true, v: &wsView{}}) {
		t.Fatal("terminal used queue")
	}
}

func TestLiveDisplayProgress(t *testing.T) {
	for cmd, want := range map[string]string{`/bin/zsh -c "rg --files | head"`: "运行 rg", `bash -lc 'git status'`: "运行 git status", "go test ./...": "运行 go test"} {
		if got := commandWords(cmd); got != want {
			t.Errorf("%s = %q", cmd, got)
		}
	}
	if got := commandWords("bash -lc 'echo password=hide'"); got != "运行命令" {
		t.Fatal(got)
	}
	if got := commandOutcome(&events.Entry{Done: true, Result: "zsh:1: command not found: rg"}); got != " · 未找到命令" {
		t.Fatal(got)
	}
	screen := "• 正在核对项目\n• password=hide\n• Working (1m • esc to interrupt)\n› Ask Codex\n• 第二步"
	if got := strings.Join(terminalProgress(screen), ","); got != "正在核对项目,第二步" {
		t.Fatal(got)
	}
}

func TestLiveDisplayManaged(t *testing.T) {
	s, tt := newShell(t)
	tt.SetSize(1280, 800)
	v := taskPage(t, s, t.TempDir())
	r := &ev{sid: app.TaskSessionID(dailySource, "run")}
	openPage(s, v, r.sid)
	tk := v.tasks[r.sid]
	tk.meta.Source, tk.meta.Runtime, tk.meta.Title = dailySource, "codex", "检查运行记录"
	r.status(s, "running")
	r.user(s, dailyTestPrompt)
	r.emit(s, "assistant/live-chunk", map[string]any{"turn": 1, "step": 1, "chunk": map[string]any{"type": "text-delta", "index": 0, "text": "开始处理"}})
	r.say(s, 1, 2, "开始处理")
	if len(tk.session.Entries) != 2 || tk.session.Entries[1].Streaming {
		t.Fatal("first reply duplicated or streaming", len(tk.session.Entries))
	}
	s.creds = []credentials.Credential{{ID: "c1", Label: "DeepSeek", Provider: "deepseek-official", Model: "deepseek-v4-pro"}}
	for i, cmd := range []string{"rg files", "go version", "git diff", "go test", "git status"} {
		r.tool(s, fmt.Sprint(i), "bash", fmt.Sprintf(`{"command":"/bin/zsh -c '%s'"}`, cmd), "ok", true)
	}
	tk.session.Context = 600000 // past half: the foot shows the ring
	shot := func(name string) {
		t.Helper()
		tt.Frame()
		tt.Advance(time.Second)
		tt.Frame()
		if tt.HasText("ticket_id") || tt.HasText("Routing note") {
			t.Fatal("raw dispatch rendered")
		}
		if dir := os.Getenv("ALCOVE_LIVE_SCREENS"); dir != "" {
			f, err := os.Create(filepath.Join(dir, name+".png"))
			if err != nil {
				t.Fatal(err)
			}
			defer f.Close()
			if err := png.Encode(f, tt.Image()); err != nil {
				t.Fatal(err)
			}
		}
	}
	shot("managed")
	if !tt.HasText("显示真实进度") {
		t.Fatal(tt.Texts())
	}
	if !tt.HasText(wordThinking) || tt.HasText("本段已运行") {
		t.Fatal(tt.Texts())
	}
	if err := tt.Click("最近 3 条 · 展开全部 5 条"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("运行 rg files") {
		t.Fatal(tt.Texts())
	}
	if err := tt.Click("只看最近 3 条"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("显示任务概览"); err != nil {
		t.Fatal(err, tt.Texts())
	}
	shot("progress")
	if !tt.HasText("Codex · 托管") || tt.HasText("完成 5/5") || !tt.HasText("进行中 · 已执行 5 步") {
		t.Fatal(tt.Texts())
	}
	if err := tt.Click("收起任务概览"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	s.page = PageTasks
	s.taskSel = "t:" + v.ws.ID + "/" + r.sid
	for _, width := range []int{960, 1024, 1280, 1440} {
		tt.SetSize(width, 800)
		tt.SetDark(width == 1024)
		shot(fmt.Sprintf("board-%d", width))
		if !tt.HasText("运行 git status") {
			t.Fatal(tt.Texts())
		}
		stop, ok := tt.Find("停止")
		if !ok {
			t.Fatalf("missing stop %v", tt.Texts())
		}
		for _, label := range []string{"运行设置", "模型与思考强度", "上下文", "运行时"} {
			b, ok := tt.Find(label)
			if !ok {
				t.Fatal("missing "+label, tt.Texts())
			}
			if b.X < stop.X+stop.W && b.X+b.W > stop.X && b.Y < stop.Y+stop.H && b.Y+b.H > stop.Y {
				t.Fatalf("overlap %s %v %v", label, b, stop)
			}
		}
	}
	before := len(tk.session.Entries)
	r.say(s, 1, 3, "开始处理")
	if len(tk.session.Entries) != before+1 {
		t.Fatal("separate equal messages collapsed")
	}
}

func TestLiveDisplayCardSizes(t *testing.T) {
	s, _ := newShell(t)
	v := taskPage(t, s, t.TempDir())
	r := &ev{sid: "sizes"}
	openPage(s, v, r.sid)
	tk := v.tasks[r.sid]
	tk.meta.Runtime = "codex"
	r.status(s, "running")
	r.user(s, "演示")
	s.creds = []credentials.Credential{{ID: "c1", Label: "DeepSeek", Provider: "deepseek-official", Model: "deepseek-v4-pro"}}
	tk.session.Context = 600000 // past half: the foot shows the ring
	for _, width := range []int{280, 320, 376, 400, 480, 600} {
		var draft string
		stops := 0
		tt := ui.NewTester(func(c *ui.Context) {
			pal := useTheme(c, s.settings.Appearance)
			ui.Column(c).Width(float32(width)).Children(func() {
				s.composerRunning(c, pal, v, tk, &draft, "preview:sizes", "补充要求", 1, false, func(string) {}, nil, func() { stops++ }, true)
			})
		}, 1280, 400)
		for frame := 0; frame < 3; frame++ {
			if frame == 1 {
				draft = "补充"
			}
			tt.Frame()
			var prev []ui.Rect
			for _, label := range []string{"运行设置", "运行时", "模型与思考强度", "上下文", "停止", "发送"} {
				if label == "发送" && draft == "" {
					continue
				}
				b, ok := tt.Find(label)
				if !ok || b.X < 0 || b.W <= 0 || b.X+b.W > float32(width)+1 {
					t.Errorf("%d frame %d: %s outside card %v (%v)", width, frame, label, b, tt.Texts())
				}
				for _, p := range prev {
					if b.X < p.X+p.W && b.X+b.W > p.X && b.Y < p.Y+p.H && b.Y+b.H > p.Y {
						t.Errorf("%d frame %d: overlap %s %v with %v", width, frame, label, b, p)
					}
				}
				prev = append(prev, b)
			}
		}
		if err := tt.Click("停止"); err != nil || stops != 1 {
			t.Fatalf("%d stop=%d %v", width, stops, err)
		}
	}
}

func TestLiveDisplayPendingTitle(t *testing.T) {
	s, _ := newShell(t)
	e := s.cardEntry(waitingCard{plugin: "org", item: &inboxItem{ID: "a", Card: &card{Title: "组织", Body: "**审核项目 #24**\n确认成员权限"}}})
	if e.title != "审核项目 #24" || e.who != "组织" || e.sum != "确认成员权限" {
		t.Fatalf("pending title %q / %q / %q", e.title, e.who, e.sum)
	}
}

func TestLiveDisplayReceiptAndJump(t *testing.T) {
	s, _ := newShell(t)
	v := taskPage(t, s, t.TempDir())
	r := &ev{sid: app.TaskSessionID(dailySource, "run")}
	openPage(s, v, r.sid)
	tk := v.tasks[r.sid]
	tk.meta.Source, tk.meta.Title, tk.meta.Runtime = dailySource, "测试派单", "codex"
	r.user(s, dailyTestPrompt)
	s.page = PageTasks
	tk.scroll.MaxY, tk.scroll.Y = 150, 10
	run := "missing"
	tt := ui.NewTester(func(c *ui.Context) {
		pal := useTheme(c, s.settings.Appearance)
		ui.Column(c).Width(400).Children(func() {
			s.dispatchReceipt(c, pal, dailySource, "task-started-"+run, "已在工作区「项目」开始：测试派单。进展在那个工作区的任务里看", time.Time{})
			jumpToLatest(c, tk)
		})
	}, 480, 600)
	tt.Frame()
	if !tt.HasText("暂无关联任务") || tt.HasText("打开任务") {
		t.Fatal(tt.Texts())
	}
	run = "run"
	r.say(s, 1, 1, "检查中")
	tt.Frame()
	if !tt.HasText("1 条新进展") || !tt.HasText("Codex · 托管") || tk.scroll.Y != 10 {
		t.Fatal(tt.Texts())
	}
	if err := tt.Click("回到最新"); err != nil || tk.scroll.Y < tk.scroll.MaxY {
		t.Fatal(err, tk.scroll.Y)
	}
	if err := tt.Click("打开任务"); err != nil || s.page == PageTasks || v.current != r.sid {
		t.Fatal(err, s.page, v.current)
	}
}

func TestLiveDisplayTerminalPreview(t *testing.T) {
	s, _ := newShell(t)
	tk := &taskView{meta: tasks.Task{Terminal: &tasks.Terminal{Program: "codex"}}, term: &termState{screenEntries: []*events.Entry{{Kind: events.Tool, ToolName: "bash", Args: `{"command":"git status"}`, Done: true}}}, session: events.NewSession("term")}
	if name := s.taskWho(tk); name != "Codex · 终端" {
		t.Fatal(name)
	}
	r := taskRow{tk: tk, term: true}
	if got := s.previewLines(r); len(got) != 1 || got[0].step == nil {
		t.Fatal(got)
	} else if brief, _ := stepBrief(got[0].step); !strings.Contains(brief, "运行 git status") {
		t.Fatal(got)
	}
	tk.meta.Terminal.AgentSession = "known"
	if len(s.previewLines(r)) != 0 {
		t.Fatal("stale fallback after identity established")
	}
}
