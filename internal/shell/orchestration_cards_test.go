package shell

import (
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/board"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/sidecar"
)

// An orchestration card shows only its own actions in the board preview:
// answering a task's question, stopping/cancelling a task, retrying it, or
// cancelling a run. Generic card buttons (delete, reassign, workspace,
// criteria, comments, acceptance, executor edits) are not drawn.
func TestOrchestrationCardActionsOnly(t *testing.T) {
	s, tt := newShell(t)
	until(t, tt, s, func() bool { return !s.bots.loading && !s.bots.again })
	v := taskPage(t, s, t.TempDir())
	now := time.Now().UTC()
	card := func(id, title string, state string, parent, question string) app.BoardItem {
		return app.BoardItem{
			Card: board.Card{ID: id, Title: title, Origin: "编排", Home: s.App.Identity.ID,
				WorkspaceID: v.ws.ID, State: state, ParentID: parent, Question: question, UpdatedAt: now},
			Column: board.Column(state), AssigneeName: tx("编排"), ReadOnly: true,
		}
	}
	panel := func(id, title, state string, actions ...sidecar.PanelAction) app.PanelTask {
		return app.PanelTask{Plugin: app.OrchestrationPlugin, PanelTask: sidecar.PanelTask{
			ID: id, Title: title, State: state, Origin: "编排", WorkspaceID: v.ws.ID, Actions: actions,
		}}
	}
	s.mu.Lock()
	s.bots.board = []app.BoardItem{
		card("run_1", "发版", board.Running, "", ""),
		card("task_1", "写测试", board.Waiting, "run_1", "用哪个库？"),
		card("task_2", "跑着", board.Running, "run_1", ""),
		card("task_3", "失败了", board.Failed, "run_1", ""),
	}
	s.panelTasks = func() []app.PanelTask {
		return []app.PanelTask{
			panel("run_1", "发版", "running", sidecar.PanelAction{ID: "cancel", Label: "取消", Style: "danger"}),
			panel("task_1", "写测试", "waiting",
				sidecar.PanelAction{ID: "answer:0", Label: "甲"},
				sidecar.PanelAction{ID: "answer:1", Label: "乙"}),
			panel("task_2", "跑着", "running", sidecar.PanelAction{ID: "stop", Label: "停止执行者", Style: "danger"}),
			panel("task_3", "失败了", "failed", sidecar.PanelAction{ID: "retry", Label: "再派一次", Style: "primary"}),
		}
	}
	s.page = PageTasks
	s.mu.Unlock()

	rows := map[string]taskRow{}
	s.mu.Lock()
	for _, r := range s.taskRows() {
		if rows[r.id].id != "" {
			t.Fatalf("card %s is listed twice", r.id)
		}
		rows[r.id] = r
	}
	s.mu.Unlock()
	for _, id := range []string{"run_1", "task_1", "task_2", "task_3"} {
		r, ok := rows[id]
		if !ok || !r.card || !r.orch || r.bot != nil {
			t.Fatalf("row %s = %+v", id, r)
		}
	}
	preview := func(r taskRow) *ui.Tester {
		t.Helper()
		part := only(s, func(c *ui.Context, pal *palette) { s.taskPreview(c, pal, r) })
		part.Frame()
		return part
	}
	for _, bad := range []string{"删除", "换项目", "完成标准", "评论", "改派", "验收", "执行者"} {
		for _, id := range []string{"run_1", "task_1", "task_2", "task_3"} {
			for _, text := range preview(rows[id]).Texts() {
				if text == bad || strings.Contains(text, "改"+bad) || strings.Contains(text, "更新"+bad) || strings.Contains(text, "发表"+bad) {
					t.Fatalf("card %s preview shows forbidden %q: %v", id, text, preview(rows[id]).Texts())
				}
			}
		}
	}
	if !preview(rows["task_1"]).HasText("甲") || !preview(rows["task_1"]).HasText("乙") {
		t.Fatalf("task question has no answers: %v", preview(rows["task_1"]).Texts())
	}
	if !preview(rows["task_2"]).HasText("停止执行者") {
		t.Fatalf("running task has no stop: %v", preview(rows["task_2"]).Texts())
	}
	if !preview(rows["task_3"]).HasText("再派一次") {
		t.Fatalf("failed task has no retry: %v", preview(rows["task_3"]).Texts())
	}
	if !preview(rows["run_1"]).HasText("取消") {
		t.Fatalf("running run has no cancel: %v", preview(rows["run_1"]).Texts())
	}

	// Even with a bot attached to the row, the card's own discussion /
	// workspace / criteria / comment controls stay away from orchestration.
	r := rows["task_1"]
	r.bot = &app.Contact{ID: "maker", Name: "Maker"}
	part := only(s, func(c *ui.Context, pal *palette) { s.openCardDiscussion(c, pal, r) })
	part.Frame()
	for _, bad := range []string{"换项目", "完成标准", "评论", "更新完成标准", "发表评论"} {
		if part.HasText(bad) {
			t.Fatalf("orchestration card discussion shows %q: %v", bad, part.Texts())
		}
	}
	// The old task-panel editor is not drawn either, even if Editable were set.
	pt := app.PanelTask{Plugin: app.OrchestrationPlugin, PanelTask: sidecar.PanelTask{
		ID: "task_editable", Title: "改执行者", State: "running", Editable: true,
		Actions: []sidecar.PanelAction{{ID: "stop", Label: "停止执行者", Style: "danger"}},
	}}
	edit := only(s, func(c *ui.Context, pal *palette) { s.panelTaskRow(c, pal, &pt) })
	edit.Frame()
	for _, bad := range []string{"上移", "下移", "确认取消"} {
		if edit.HasText(bad) {
			t.Fatalf("orchestration panel row shows editor %q: %v", bad, edit.Texts())
		}
	}
	if got := strings.Join(edit.Texts(), "|"); !strings.Contains(got, "停止执行者") {
		t.Fatalf("the allowed action went away: %v", edit.Texts())
	}
}
