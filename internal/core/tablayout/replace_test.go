package tablayout

import "testing"

func TestReplaceTask(t *testing.T) {
	l := New(Tab{Kind: Task, TaskID: "old"})
	l.Open(l.Root, Tab{Kind: File, TaskID: "old", Resource: "a.go"})
	l.Open(l.Root, Tab{Kind: Task, TaskID: "other"})
	l.Open(l.Root, Tab{Kind: Task, TaskID: "old"})
	l.Close(Tab{Kind: File, TaskID: "old", Resource: "a.go"}.Key(), true)
	l.ReplaceTask("old", "new")
	if !l.valid() || l.Root.Selected().TaskID != "new" || l.Root.Owner != "new" || l.Root.Tabs[1].TaskID != "other" || l.Closed[0].Tab.TaskID != "new" || l.Recent[0] != l.Root.Active {
		t.Fatalf("%+v %+v", l, l.Root)
	}
	if g, _ := l.Find(Tab{Kind: Task, TaskID: "old"}.Key()); g != nil {
		t.Fatal("the replaced task is still open")
	}
}
