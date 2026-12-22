package shell

import (
	"testing"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/tablayout"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/tasks"
)

func TestReplaceTaskInWindow(t *testing.T) {
	s, _ := newShell(t)
	v := openWorkspace(s, "rt1")
	s.mu.Lock()
	defer s.mu.Unlock()
	ws := v.ws.ID
	child := s.addTask(v, tasks.Task{ID: "chat-child", Runtime: "index", Placement: tasks.Placement{Parent: tasks.Ref{Workspace: ws, ID: "chat-old"}}})
	v.desk.layout = tablayout.New(deskTask("chat-old"))
	draft := "草稿"
	s.previewDrafts = map[string]*string{"t:" + ws + "/chat-old": &draft}
	s.replaceTask(v, "chat-old", "chat-new")
	want := tasks.Ref{Workspace: ws, ID: "chat-new"}
	if child.meta.Placement.Parent != want {
		t.Fatal("subtask lost its parent")
	}
	for _, m := range s.index[ws] {
		if m.ID == "chat-child" && m.Placement.Parent != want {
			t.Fatal("list lost the parent")
		}
	}
	if v.desk.selected().TaskID != "chat-new" || s.previewDrafts["t:"+ws+"/chat-new"] != &draft || len(s.previewDrafts) != 1 {
		t.Fatal("tab or draft left behind")
	}
}
