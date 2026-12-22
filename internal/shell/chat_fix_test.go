package shell

import (
	"context"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/tasks"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/workspace"
	"github.com/yiyiSmallti/precinct-alcove/internal/runtime/events"
)

// A rewind/restore still in flight keeps Alcove from quitting until it has
// finished or rolled back.
func TestPublishChatPendingOnQuit(t *testing.T) {
	s, _ := newShell(t)
	v := openWorkspace(s, "rt-pending")
	dir := t.TempDir()
	s.mu.Lock()
	v.ws.Dir = dir
	tk := s.addTask(v, tasks.Task{ID: "chat-pending", Title: "任务", Runtime: "index"})
	tk.session.Entries = []*events.Entry{{Kind: events.User, Text: "hi"}}
	s.openTask(v, tk.meta.ID)
	s.mu.Unlock()

	key := v.ws.ID + "\x00" + tk.meta.ID
	s.saves.mu.Lock()
	ch := make(chan struct{})
	if s.saves.removing == nil {
		s.saves.removing = map[string]chan struct{}{}
	}
	s.saves.removing[key] = ch
	s.saves.mu.Unlock()
	var once sync.Once
	release := func() {
		once.Do(func() {
			s.saves.mu.Lock()
			delete(s.saves.removing, key)
			s.saves.mu.Unlock()
			close(ch)
		})
	}
	b := &chatAction{plan: &app.ChatBranch{Rewind: true}, row: tk.session.Entries[0], available: true}
	s.mu.Lock()
	s.publishChat(v, tk, b)
	saving := b.saving
	s.mu.Unlock()
	if !saving {
		release()
		t.Fatal("rewind did not start")
	}
	hung := make(chan struct{})
	go func() {
		s.HangUpTerminals()
		close(hung)
	}()
	select {
	case <-hung:
		release()
		for deadline := time.Now().Add(time.Second); ; {
			s.mu.Lock()
			done := !b.saving
			s.mu.Unlock()
			if done || time.Now().After(deadline) {
				break
			}
			time.Sleep(5 * time.Millisecond)
		}
		t.Fatal("HangUpTerminals returned before the rewind finished")
	case <-time.After(100 * time.Millisecond):
	}
	release()
	select {
	case <-hung:
	case <-time.After(5 * time.Second):
		t.Fatal("HangUpTerminals did not return after the rewind finished")
	}
}

// Another task in a folder that is the same as, contains or is inside this
// one stops a file restore, whichever workspace it belongs to.
func TestChatWorkspaceBusyAcrossWorkspaces(t *testing.T) {
	s, _ := newShell(t)
	root := t.TempDir()
	sub := filepath.Join(root, "sub")
	if err := os.MkdirAll(sub, 0755); err != nil {
		t.Fatal(err)
	}
	sibling := t.TempDir()
	mk := func(id string, dir string, starting bool) (*wsView, *taskView) {
		v := &wsView{ws: workspace.Workspace{ID: id, Dir: dir}, tasks: map[string]*taskView{}}
		tk := &taskView{meta: tasks.Task{ID: "chat-" + id, Runtime: "index"}, session: events.NewSession("chat-" + id), starting: starting}
		v.tasks[tk.meta.ID] = tk
		return v, tk
	}
	v1, t1 := mk("a", root, false)
	v2, _ := mk("b", sub, true)
	s.mu.Lock()
	s.views = map[string]*wsView{v1.ws.ID: v1, v2.ws.ID: v2}
	s.mu.Unlock()
	if !s.chatWorkspaceBusy(v1, t1) {
		t.Fatal("missed a task in a subfolder of another workspace")
	}
	s.mu.Lock()
	v2.ws.Dir = sibling
	s.mu.Unlock()
	if s.chatWorkspaceBusy(v1, t1) {
		t.Fatal("counted an unrelated workspace")
	}
	s.mu.Lock()
	v2.ws.Dir = root
	s.mu.Unlock()
	if !s.chatWorkspaceBusy(v1, t1) {
		t.Fatal("missed a task in the same folder of another workspace")
	}
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(root, link); err == nil {
		s.mu.Lock()
		v2.ws.Dir = link
		s.mu.Unlock()
		if !s.chatWorkspaceBusy(v1, t1) {
			t.Fatal("missed a linked folder")
		}
	}
}

// Messages are held during a restore in this or a related folder in any
// workspace, through the registry the remote side uses too.
func TestChatRestoringAcrossWorkspaces(t *testing.T) {
	s, _ := newShell(t)
	root := t.TempDir()
	sub := filepath.Join(root, "sub")
	if err := os.MkdirAll(sub, 0755); err != nil {
		t.Fatal(err)
	}
	sibling := t.TempDir()
	mk := func(id, dir string) (*wsView, *taskView) {
		v := &wsView{ws: workspace.Workspace{ID: id, Dir: dir}, tasks: map[string]*taskView{}}
		tk := &taskView{meta: tasks.Task{ID: "chat-" + id, Runtime: "index"}, session: events.NewSession("chat-" + id)}
		v.tasks[tk.meta.ID] = tk
		return v, tk
	}
	v1, t1 := mk("a", root)
	v2, t2 := mk("b", sub)
	t2.branch = &chatAction{plan: &app.ChatBranch{Rewind: true}, saving: true, restore: true}
	s.mu.Lock()
	s.views = map[string]*wsView{v1.ws.ID: v1, v2.ws.ID: v2}
	s.mu.Unlock()
	if !s.chatRestoring(v1, t1) {
		t.Fatal("missed a restore in another workspace's subfolder")
	}
	s.mu.Lock()
	v2.ws.Dir = sibling
	s.mu.Unlock()
	if s.chatRestoring(v1, t1) {
		t.Fatal("counted an unrelated workspace")
	}
	s.mu.Lock()
	v2.ws.Dir = sub
	t2.branch = nil
	s.mu.Unlock()
	end := s.App.BeginFileRestore(sub)
	if !s.chatRestoring(v1, t1) {
		end()
		t.Fatal("did not consult the app's restoring folders")
	}
	end()
	if s.chatRestoring(v1, t1) {
		t.Fatal("still restoring after it ended")
	}
}

// The confirmation card says when large files were left out of the snapshot.
func TestChatRestoreCardNotesLargeFiles(t *testing.T) {
	s, tt := newShell(t)
	dir := t.TempDir()
	small := filepath.Join(dir, "small")
	if err := os.WriteFile(small, []byte("before"), 0644); err != nil {
		t.Fatal(err)
	}
	big, err := os.Create(filepath.Join(dir, "big"))
	if err != nil {
		t.Fatal(err)
	}
	if err := big.Truncate(50<<20 + 1); err != nil {
		big.Close()
		t.Fatal(err)
	}
	big.Close()
	if !s.App.CaptureChatFiles(dir, "snap") {
		t.Fatal("capture failed")
	}
	if err := os.WriteFile(small, []byte("after"), 0644); err != nil {
		t.Fatal(err)
	}
	r, err := s.App.ChatFiles(dir).Prepare(context.Background(), "snap")
	if err != nil {
		t.Fatal(err)
	}
	if !r.SkippedLarge {
		t.Fatal("snapshot did not record the large file")
	}
	v := openWorkspace(s, "rt-large")
	s.mu.Lock()
	v.ws.Dir = dir
	tk := s.addTask(v, tasks.Task{ID: "chat-large", Title: "任务", Runtime: "index"})
	tk.branch = &chatAction{
		plan:      &app.ChatBranch{Rewind: true},
		files:     r,
		restore:   true,
		available: true,
		row:       &events.Entry{Kind: events.User, Text: "原话"},
		text:      "原话",
	}
	s.openTask(v, tk.meta.ID)
	s.mu.Unlock()
	tt.Frame()
	if !tt.HasText("超过 50 MB 的文件不会还原") {
		t.Fatalf("missing large-file note: %v", tt.Texts())
	}
}
