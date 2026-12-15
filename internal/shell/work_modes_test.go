package shell

import (
	"strings"
	"testing"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/permission"
	"github.com/yiyiSmallti/precinct-alcove/internal/runtime/events"
	"github.com/yiyiSmallti/precinct-alcove/internal/termsess"
)

func TestWorkModePicker(t *testing.T) {
	s, tt := newShell(t)
	v := openWorkspace(s, "rt1")
	tt.Frame()
	click := func(label string) {
		t.Helper()
		if err := tt.Click(label); err != nil {
			t.Fatalf("%s: %v %v", label, err, tt.Texts())
		}
		tt.Frame()
	}
	runSetting(t, tt, "任务模式")
	clickLine(t, tt, "目标模式 ·")
	tt.Frame()
	click("轮数上限")
	click("3 轮")
	if !tt.HasText("最多 3 轮") || !tt.HasText(workGoal) {
		t.Fatal(tt.Texts())
	}
	runSetting(t, tt, "任务模式")
	clickLine(t, tt, "计划模式 ·")
	tt.Frame()
	if !tt.HasText(workPlan) || tt.HasText(workGoal) {
		t.Fatal(tt.Texts())
	}
	s.mu.Lock()
	if s.taskPermission(v, nil) != permission.Plan {
		t.Error("picker did not set plan permission")
	}
	s.mu.Unlock()
	runSetting(t, tt, "任务模式")
	clickLine(t, tt, "Loop 模式 ·")
	tt.Frame()
	click("循环间隔")
	click("15 分钟")
	click("轮数上限")
	click("10 轮")
	s.mu.Lock()
	if v.work.mode != workLoop || v.work.interval != 15*time.Minute || v.work.limit != 10 || s.taskPermission(v, nil) != permission.Workspace {
		t.Errorf("loop: %+v, permission: %q", v.work, v.draftPermission)
	}
	s.mu.Unlock()
	click("退出模式")
	s.mu.Lock()
	defer s.mu.Unlock()
	if v.work.mode != "" {
		t.Error("not reset")
	}
	s.setPermission(v, nil, permission.Full)
	s.chooseWorkMode(v, nil, workPlan)
	s.chooseWorkMode(v, nil, workGoal)
	if s.taskPermission(v, nil) != permission.Ask {
		t.Fatal("silently restored full permission")
	}
	v.draftRuntime = draftTerminal + termsess.Codex
	if s.showsWorkMode(v, nil) {
		t.Error("terminal")
	}
	v.draftRuntime = ""
	s.remote.activeID = "other"
	if s.showsWorkMode(v, nil) {
		t.Error("remote")
	}
}

func TestWorkModeStopAndStaleTimer(t *testing.T) {
	s, tt := newShell(t)
	v := openWorkspace(s, "rt1")
	openPage(s, v, "chat-loop")
	e := &ev{sid: v.current}
	s.mu.Lock()
	tk := v.tasks[v.current]
	tk.meta.Runtime = "index"
	r := &workRun{workOptions: workOptions{mode: workLoop, limit: 3, interval: time.Hour}, round: 1, text: "检查进展"}
	tk.run = r
	s.mu.Unlock()
	e.status(s, "running")
	e.user(s, r.prompt())
	e.say(s, 1, 1, "进展正常")
	e.emit(s, "turn/end", map[string]any{"reason": map[string]string{"kind": "completed"}})
	e.status(s, "idle")
	tt.Frame()
	s.mu.Lock()
	st, _ := s.statusOf(v, tk)
	s.mu.Unlock()
	if st.mark != markRun || !strings.Contains(strings.Join(tt.Texts(), " "), "下轮") {
		t.Fatalf("%+v %v", st, tt.Texts())
	}
	if err := tt.Click("停止自动执行"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	s.mu.Lock()
	defer s.mu.Unlock()
	if tk.run != nil || r.timer == nil || r.timer.Stop() {
		t.Fatal("did not cancel timer")
	}
	s.nextWorkRound(v, tk, r)
	if tk.starting || tk.run != nil {
		t.Fatal("stale timer dispatched")
	}
}

func TestWorkModeTurnBoundary(t *testing.T) {
	for _, tc := range []struct {
		reason, reply string
		round         int
		note          string
	}{
		{"completed", "已验证\n【目标达成】", 1, "目标达成"},
		{"completed", "缺少信息\n【需要协助】", 1, "需要你协助"},
		{"completed", "【继续推进】只是一段引用", 1, "未收到明确进度"},
		{"completed", "还剩一步\n【继续推进】", 2, "上限"},
		{"error", "【继续推进】", 1, "停止"},
		{"aborted", "【继续推进】", 1, "停止"},
		{"", "【继续推进】", 1, "停止"},
		{"completed", "还剩一步\n【继续推进】", 1, ""},
	} {
		t.Run(tc.reason+tc.reply, func(t *testing.T) {
			s, _ := newShell(t)
			v := openWorkspace(s, "rt1")
			openPage(s, v, "chat-goal")
			e := &ev{sid: v.current}
			s.mu.Lock()
			tk := v.tasks[v.current]
			r := &workRun{workOptions: workOptions{mode: workGoal, limit: 2}, round: tc.round, text: "跑测试"}
			tk.run = r
			s.mu.Unlock()
			e.status(s, "running")
			e.user(s, r.prompt())
			e.say(s, 1, 1, tc.reply)
			if tc.reason != "" {
				e.emit(s, "turn/end", map[string]any{"reason": map[string]string{"kind": tc.reason}})
			}
			e.status(s, "idle")
			s.mu.Lock()
			defer s.mu.Unlock()
			defer tk.endWork("")
			if (tk.run != nil) != (tc.note == "") || !strings.Contains(tk.workNote, tc.note) {
				t.Fatalf("run=%+v note=%q", tk.run, tk.workNote)
			}
			if tk.session.Entries[0].Text != r.text {
				t.Fatal("goal instructions in transcript")
			}
			if tk.run != nil {
				if tk.run.timer == nil {
					t.Error("not scheduled")
				}
				tk.queued = []queuedMsg{{text: "新任务"}}
				s.nextWorkRound(v, tk, r)
				if tk.starting || tk.run != nil {
					t.Error("queued input lost priority")
				}
			}
		})
	}
}

func TestWorkModeSuperseded(t *testing.T) {
	tk := &taskView{run: &workRun{text: "检查", workOptions: workOptions{mode: workLoop}}}
	tk.observeWork([]*events.Entry{{Kind: events.User, Text: "检查"}, {Kind: events.User, Text: "换个任务"}})
	if tk.run != nil {
		t.Fatal("new input did not interrupt loop")
	}
}

func TestWorkModeTimerGuards(t *testing.T) {
	s, _ := newShell(t)
	v := openWorkspace(s, "rt1")
	openPage(s, v, "chat-guards")
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, tc := range []struct {
		name   string
		change func(*taskView)
	}{
		{"permission", func(tk *taskView) { s.applyPermission(v, tk, permission.Plan) }},
		{"held", func(tk *taskView) { tk.meta.HeldBy = "term-1" }},
		{"handover", func(tk *taskView) { tk.meta.HandedTo = "other" }},
		{"removed", func(tk *taskView) { delete(v.tasks, tk.meta.ID) }},
		{"busy", func(tk *taskView) { tk.session.Status = "running" }},
		{"exit", func(tk *taskView) { tk.runtimeExited("interrupted") }},
		{"shutdown", func(tk *taskView) { s.quitting.Store(true) }},
	} {
		tk := &taskView{meta: v.tasks[v.current].meta, session: events.NewSession(v.current)}
		tk.meta.Runtime = "codex"
		tk.meta.Permission = ""
		v.tasks[v.current] = tk
		r := &workRun{workOptions: workOptions{mode: workLoop, limit: 3}, round: 1, timer: time.AfterFunc(time.Hour, func() {})}
		tk.run = r
		tc.change(tk)
		s.nextWorkRound(v, tk, r)
		if tk.run != nil || tk.starting {
			t.Fatalf("timer dispatched after %s", tc.name)
		}
		v.tasks[v.current] = tk
	}
}
