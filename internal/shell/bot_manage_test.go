package shell

import (
	"testing"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
)

func TestBotManageDialog(t *testing.T) {
	s, tt := newShell(t)
	tt.SetSize(1280, 900)
	autoBot(t, s, "writer", "编辑")
	s.mu.Lock()
	s.loadContacts()
	s.mu.Unlock()
	until(t, tt, s, func() bool { return !s.bots.loading && len(s.bots.profiles) > 0 })
	openBotPage(s, "writer")
	until(t, tt, s, func() bool { _, ok := s.bots.convs[s.page]; return ok && !s.bots.loading })
	click := func(label string) {
		t.Helper()
		if err := tt.Click(label); err != nil {
			t.Fatalf("%s: %v %v", label, err, tt.Texts())
		}
		tt.Frame()
	}
	click("编辑设定与记忆")
	until(t, tt, s, func() bool { return s.bots.dialog != nil && !s.bots.dialog.busy })
	for _, tab := range []string{"技能", "工具与 MCP", "权限", "触发", "巡视", "派任务", "记忆"} {
		click("Bot 管理 · " + tab)
		if s.bots.dialog == nil || s.bots.dialog.section != tab {
			t.Fatalf("未切换到 %s: %v", tab, tt.Texts())
		}
	}
	click("Bot 管理 · 权限")
	click("每个任务自动隔离")
	shot(t, tt, "isolated-task")
	click("保存设定")
	until(t, tt, s, func() bool { return s.bots.dialog == nil && !s.bots.loading })
	b, err := s.App.Bots.Get("writer")
	if err != nil || b.Hands.Workspaces != "isolated" || len(b.Hands.Executors) != 1 || b.Hands.Executors[0] != "index" {
		t.Fatalf("isolation not saved: %+v %v", b.Hands, err)
	}
	click("编辑设定与记忆")
	until(t, tt, s, func() bool { return s.bots.dialog != nil && !s.bots.dialog.busy })
	click("Bot 管理 · 记忆")
	s.mu.Lock()
	s.bots.dialog.note = "周一开会"
	s.mu.Unlock()
	click("添加记忆")
	until(t, tt, s, func() bool { return !s.bots.dialog.busy })
	if !tt.HasText("周一开会") {
		t.Fatal(tt.Texts())
	}
	if err := s.App.SavePatrol("writer", app.Patrol{On: true}); err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	s.bots.dialog.page.Patrol = app.Patrol{On: true, Items: []app.Suggestion{{ID: "x", Title: "复核首页", Ask: "请复核首页"}}}
	s.mu.Unlock()
	click("Bot 管理 · 巡视")
	if !tt.HasText("复核首页") || !tt.HasText("立即巡视") {
		t.Fatal(tt.Texts())
	}
	click("关闭 Bot 管理")
	click("管理 Bot")
	if !tt.HasText("议题分诊") {
		t.Fatal(tt.Texts())
	}
	click("使用依赖升级")
	click("按计划运行 · 每周一 9 点")
	if d := s.bots.dialog; len(d.draft.Schedule) != 1 || d.draft.Schedule[0].Cron != "0 9 * * 1" {
		t.Fatal(d.draft)
	}
	click("返回")
	click("Bot 管理 · 导入目录")
	click("Bot 管理 · 群聊")
	until(t, tt, s, func() bool { return !s.bots.dialog.busy })
	click("新建群聊")
}
