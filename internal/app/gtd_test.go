package app

import (
	"encoding/json"
	"path/filepath"
	"testing"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/tasks"
	"github.com/yiyiSmallti/precinct-alcove/internal/mesh"
)

func TestGTDRemote(t *testing.T) {
	a := &App{Tasks: &tasks.Store{Path: filepath.Join(t.TempDir(), "tasks.json")}}
	task := tasks.Task{ID: "same"}
	for _, ws := range []string{"a", "b"} {
		if err := a.Tasks.Put(ws, task); err != nil {
			t.Fatal(err)
		}
	}
	update := func(role string, status tasks.GTDStatus) error {
		raw, _ := json.Marshal(mesh.TaskGTDRequest{WorkspaceID: "a", TaskID: "same", Status: status})
		_, err := a.HandleRemoteRequest(t.Context(), mesh.TrustedPeer{Role: role}, mesh.MethodTaskGTD, raw)
		return err
	}
	if update(mesh.RoleReadOnly, tasks.GTDNext) == nil || update(mesh.RoleFull, "bad") == nil {
		t.Fatal("accepted invalid update")
	}
	if err := update(mesh.RoleFull, tasks.GTDWaiting); err != nil {
		t.Fatal(err)
	}
	if err := a.Tasks.Put("a", task); err != nil {
		t.Fatal(err)
	}
	one, _ := a.Tasks.Get("a", "same")
	two, _ := a.Tasks.Get("b", "same")
	if one.GTD != tasks.GTDWaiting || two.GTD != "" {
		t.Fatalf("wrong metadata %v %v", one, two)
	}
}
