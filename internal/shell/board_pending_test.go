package shell

import (
	"encoding/json"
	"testing"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/tasks"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/sidecar"
)

func TestPluginRailUpdates(t *testing.T) {
	s, tt := newShell(t)
	market := json.RawMessage(`{"id":"market","type":"settings_page","sections":[{"display":"card","fields":[{"type":"button","label":"更新"}]}]}`)
	if err := s.Register(marketPlugin, sidecar.Contribution{ID: "market", Type: "settings_page", Raw: market}); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("插件有更新") {
		t.Error("missing update dot before visiting plugin page")
	}
	if err := s.Update(marketPlugin, "market", json.RawMessage(`{"sections":[{"display":"card","fields":[{"type":"button","label":"安装"}]}]}`)); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if tt.HasText("插件有更新") {
		t.Error("install-only card left update dot")
	}
}

func TestBoardPendingActions(t *testing.T) {
	s, tt := newShell(t)
	tt.SetSize(1280, 832)
	v := taskPage(t, s, t.TempDir())
	s.mu.Lock()
	s.page = PageTasks
	s.settings.SidebarGTD = true
	for _, meta := range []tasks.Task{
		{ID: "chat-1", Title: "检查构建日志", Runtime: "index"},
		{ID: "chat-2", Title: "更新设计文档", Runtime: "index"},
	} {
		s.index[v.ws.ID] = append(s.index[v.ws.ID], meta)
		s.addTask(v, meta)
	}
	v.tasks["chat-1"].err = "构建失败"
	s.taskAsks = []*taskAsk{{plugin: "@precinct/daily", req: sidecar.TaskRequest{ID: "ask1", Title: "整理本周报告"}}}
	s.panelTasks = func() []app.PanelTask {
		return []app.PanelTask{{Plugin: "@precinct/daily", PanelTask: sidecar.PanelTask{ID: "sync", Title: "确认同步计划", State: "waiting", Actions: []sidecar.PanelAction{{ID: "a", Label: "确认"}}}}}
	}
	s.mu.Unlock()
	tt.Frame()
	tt.Frame()
	for _, label := range []string{"查看 3 件待处理事项", "处理：整理本周报告", "处理：确认同步计划", "处理：检查构建日志"} {
		if !tt.HasText(label) {
			t.Fatalf("missing %s: %v", label, tt.Texts())
		}
	}
	if tt.HasText("处理：更新设计文档") {
		t.Fatal("ordinary task marked pending")
	}
	boardClick(t, tt, "处理：检查构建日志")
	s.mu.Lock()
	if s.page != PageWaiting || s.inboxSel != "fail:"+v.ws.ID+"/chat-1" {
		t.Errorf("opened %q, %q", s.page, s.inboxSel)
	}
	s.page = PageTasks
	v.tasks["chat-1"].err = ""
	s.mu.Unlock()
	tt.Frame()
	if tt.HasText("处理：检查构建日志") || !tt.HasText("查看 2 件待处理事项") {
		t.Error("resolved marker or count is stale")
	}
	boardClick(t, tt, "处理：整理本周报告")
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.page != PageWaiting || s.inboxSel != "ask:0@precinct/dailyask1" {
		t.Errorf("wrong standalone selection %q", s.inboxSel)
	}
}
