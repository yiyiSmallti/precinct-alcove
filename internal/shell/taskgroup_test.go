package shell

// 「完成」只放真正完成的 (queue-r5-states 5)：已停止、未开始的任务各有自己的
// 分组，不再混进完成里，每行都带着自己的状态图标。

import (
	"testing"
)

// TestGroupOf: only a finished task sits with the finished.
func TestGroupOf(t *testing.T) {
	for _, c := range []struct {
		name  string
		m     mark
		state string
		key   string
	}{
		{"running", markRun, "运行中", "run"},
		{"waiting", markWait, "等你确认", "wait"},
		{"failed", markFail, "出错", "stuck"},
		{"stopped", markRest, "已停止", "stopped"},
		{"not started", markRest, "", "new"},
		{"done", markDone, "已完成", "done"},
	} {
		if got := taskGroups[groupOf(c.m, c.state)].key; got != c.key {
			t.Errorf("%s: group = %q, want %q", c.name, got, c.key)
		}
	}
	// 完成 is the last group, so nothing at rest sorts into it by accident.
	if taskGroups[len(taskGroups)-1].key != "done" {
		t.Errorf("完成 is not the last group: %+v", taskGroups[len(taskGroups)-1])
	}
}

// TestStoppedTaskIsNotDone: a task the user stopped is listed under 已停止,
// with its own state icon, not under 完成.
func TestStoppedTaskIsNotDone(t *testing.T) {
	s, tt := newShell(t)
	tt.SetSize(1280, 900)
	v := taskPage(t, s, t.TempDir())
	openPage(s, v, "chat-stop")
	e := &ev{sid: "chat-stop"}
	e.user(s, "把 9 月的发票按部门汇总")
	e.emit(s, "turn/end", map[string]any{"turn": 1, "reason": map[string]any{"kind": "aborted", "reason": map[string]string{"kind": "user"}}})
	done := &ev{sid: "chat-done"}
	done.user(s, "整理会议纪要")
	done.tool(s, "d1", "write", `{"file_path":"notes/todo.md","content":"- [ ] 交周报"}`, "Created file", true)
	done.say(s, 1, 1, "整理好了。")
	s.mu.Lock()
	v.current = ""
	for _, sid := range []string{"chat-stop", "chat-done"} {
		if tk := v.tasks[sid]; tk != nil {
			tk.meta.Runtime = "index"
		}
	}
	s.page = PageTasks
	s.mu.Unlock()
	tt.Frame()

	// Each row carries its own state word; the two land in different groups.
	if !tt.HasText("已停止") {
		t.Fatalf("the stopped task has no group of its own; texts: %v", tt.Texts())
	}
	s.mu.Lock()
	rows := s.taskRows()
	s.mu.Unlock()
	stopGroup, doneGroup := -1, -1
	for _, r := range rows {
		switch r.key {
		case "t:" + v.ws.ID + "/chat-stop":
			stopGroup = r.group
		case "t:" + v.ws.ID + "/chat-done":
			doneGroup = r.group
		}
	}
	if stopGroup == doneGroup {
		t.Fatalf("the stopped task and the finished one share group %d", stopGroup)
	}
	if taskGroups[stopGroup].key != "stopped" || taskGroups[doneGroup].key != "done" {
		t.Fatalf("groups: stopped %q, done %q", taskGroups[stopGroup].key, taskGroups[doneGroup].key)
	}
}
