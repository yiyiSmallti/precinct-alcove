package app

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/tasks"
	"github.com/yiyiSmallti/precinct-alcove/internal/mesh"
)

func TestRemotePromptBlockedWhileRestoring(t *testing.T) {
	a := desktopTestApp(t)
	dir := t.TempDir()
	w, err := a.Workspaces.Create("ws", dir)
	if err != nil {
		t.Fatal(err)
	}
	a.Terminals = &fakeController{}
	if err := a.Tasks.Put(w.ID, tasks.Task{ID: "chat-restoring", Terminal: &tasks.Terminal{Program: "shell"}}); err != nil {
		t.Fatal(err)
	}
	send := func(wsID, sid string) error {
		raw, err := json.Marshal(mesh.TaskSendRequest{WorkspaceID: wsID, SessionID: sid, Text: "hello"})
		if err != nil {
			t.Fatal(err)
		}
		_, err = a.HandleRemoteRequest(context.Background(), mesh.TrustedPeer{Role: mesh.RoleFull, DeviceID: "phone"}, mesh.MethodTaskSend, raw)
		return err
	}
	end := a.BeginFileRestore(dir)
	if err := send(w.ID, "chat-restoring"); !errors.Is(err, ErrRestoring) {
		t.Fatalf("existing task during restore: %v", err)
	}
	if err := send(w.ID, ""); !errors.Is(err, ErrRestoring) {
		t.Fatalf("new task in restored folder: %v", err)
	}
	end()
	if err := send(w.ID, "chat-restoring"); err != nil {
		t.Fatalf("after restore: %v", err)
	}
}

func TestDirsOverlap(t *testing.T) {
	root := t.TempDir()
	sub := filepath.Join(root, "sub")
	if err := os.MkdirAll(sub, 0755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(root, link); err != nil {
		t.Skip(err)
	}
	if !DirsOverlap(root, sub) || !DirsOverlap(sub, root) || !DirsOverlap(link, sub) {
		t.Fatal("missed nesting or symlink")
	}
	if DirsOverlap(root, t.TempDir()) || DirsOverlap("", root) {
		t.Fatal("unrelated folders overlap")
	}
}
