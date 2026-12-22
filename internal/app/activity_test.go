package app

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/activity"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/tasks"
	"github.com/yiyiSmallti/precinct-alcove/internal/mesh"
)

// The feed's lines are read and unread by the task's own Unread flag, the
// one the snapshot gives phones, and a phone reads and clears them.
func TestActivityReadStateIsTheTasks(t *testing.T) {
	a, ws, _ := mobileTestApp(t)
	at := time.Now().UTC()
	for _, tk := range []tasks.Task{{ID: "a", Title: "甲", Unread: true}, {ID: "b", Title: "乙"}} {
		if err := a.Tasks.Put(ws, tk); err != nil {
			t.Fatal(err)
		}
	}
	for _, e := range []activity.Entry{
		{ID: "a1", Workspace: ws, Task: "a", Outcome: activity.Done, At: at},
		{ID: "b1", Workspace: ws, Task: "b", Outcome: activity.Failed, At: at.Add(time.Second)},
		{ID: "a2", Workspace: ws, Task: "a", Outcome: activity.Stopped, At: at.Add(2 * time.Second)},
	} {
		if _, err := a.Activity().Add(e); err != nil {
			t.Fatal(err)
		}
	}
	call := func(role, method string, r mesh.ActivityRequest) (any, error) {
		raw, _ := json.Marshal(r)
		return a.HandleRemoteRequest(context.Background(), mesh.TrustedPeer{Role: role}, method, raw)
	}
	unread := func() map[string]bool {
		out, err := call(mesh.RoleReadOnly, mesh.MethodActivityList, mesh.ActivityRequest{})
		if err != nil {
			t.Fatal(err)
		}
		got := map[string]bool{}
		for _, it := range out.(mobileResult)["entries"].([]ActivityItem) {
			got[it.ID] = it.Unread
		}
		return got
	}
	if got := unread(); len(got) != 3 || !got["a2"] || got["a1"] || got["b1"] {
		t.Fatalf("only the newest line of the unread task is unread: %v", got)
	}
	if _, err := call(mesh.RoleReadOnly, mesh.MethodActivityRead, mesh.ActivityRequest{All: true}); !errors.Is(err, errMobileRole) {
		t.Fatal("a read-only device marked lines read:", err)
	}
	// Marked unread in the task's menu: its newest line is news again.
	changed := 0
	a.SetActivityHandler(func() { changed++ })
	if _, err := call(mesh.RoleFull, mesh.MethodActivityRead, mesh.ActivityRequest{WorkspaceID: ws, TaskID: "a"}); err != nil {
		t.Fatal(err)
	}
	if tk, _ := a.Tasks.Get(ws, "a"); tk.Unread || unread()["a2"] || changed != 1 {
		t.Fatalf("reading the line did not read the task: %+v, %d", tk, changed)
	}
	if err := a.Tasks.SetUnread(ws, "b", true); err != nil {
		t.Fatal(err)
	}
	if !unread()["b1"] {
		t.Fatal("the task marked unread has no unread line")
	}
	// Clearing what is read keeps the news.
	if _, err := call(mesh.RoleFull, mesh.MethodActivityClear, mesh.ActivityRequest{Read: true}); err != nil {
		t.Fatal(err)
	}
	if got := unread(); len(got) != 1 || !got["b1"] {
		t.Fatal(got)
	}
	// Clearing the news reads the task too.
	if _, err := call(mesh.RoleFull, mesh.MethodActivityClear, mesh.ActivityRequest{IDs: []string{"b1"}}); err != nil {
		t.Fatal(err)
	}
	if tk, _ := a.Tasks.Get(ws, "b"); tk.Unread || len(unread()) != 0 {
		t.Fatalf("%+v", tk)
	}
	// 全部已读 from the phone.
	if err := a.Tasks.SetUnread(ws, "b", true); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Activity().Add(activity.Entry{ID: "b2", Workspace: ws, Task: "b", Outcome: activity.Done, At: at}); err != nil {
		t.Fatal(err)
	}
	if _, err := call(mesh.RoleFull, mesh.MethodActivityRead, mesh.ActivityRequest{All: true}); err != nil {
		t.Fatal(err)
	}
	if tk, _ := a.Tasks.Get(ws, "b"); tk.Unread {
		t.Fatal("全部已读 left the task unread")
	}
}
