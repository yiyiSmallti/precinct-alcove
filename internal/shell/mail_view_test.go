package shell

import (
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/mailbox"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/tasks"
)

// An agent's question is counted and answered in 待处理 like any other; a
// task's detail shows its mail, and whom it waits for.
func TestAgentMailOnTheBoard(t *testing.T) {
	s, tt := newShell(t)
	w, err := s.App.Workspaces.Create("项目", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	add := func(id, title string) string {
		t.Helper()
		if err := s.App.Tasks.Put(w.ID, tasks.Task{ID: id, Title: title, Runtime: "fake", CreatedAt: now, UpdatedAt: now}); err != nil {
			t.Fatal(err)
		}
		return mailbox.SessionAddr(w.ID, id)
	}
	ada, bob := add("chat-ada", "改登录页"), add("chat-bob", "写测试")
	if tt.Frame(); s.App.MailChanged() != nil {
		t.Fatal("drawing the window opened the mailbox")
	}
	db, err := s.App.Mail()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	send := func(in app.MailInput) mailbox.Message {
		t.Helper()
		sent, err := s.App.SendMail(in)
		if err != nil {
			t.Fatal(err)
		}
		return sent[0]
	}
	q := send(app.MailInput{From: ada, To: mailbox.User, Type: mailbox.Question, Body: "按钮用哪种颜色？", Options: []string{"红色", "蓝色"}})
	send(app.MailInput{From: ada, To: bob, Type: mailbox.Handoff, Body: "登录页改好了，补一下测试"})
	if _, err := s.App.WaitMail(ada, "", []string{bob}, false); err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	s.workspaces = append(s.workspaces, *w)
	v := s.view(w.ID)
	for id, title := range map[string]string{"chat-ada": "改登录页", "chat-bob": "写测试"} {
		v.tasks[id] = s.addTask(v, tasks.Task{ID: id, Title: title, Runtime: "fake", CreatedAt: now, UpdatedAt: now})
	}
	s.focus(w.ID)
	s.page = PageTasks
	s.taskSel = "t:" + w.ID + "/chat-ada"
	if got := len(s.inboxEntries()); got != 1 {
		t.Fatalf("%d things wait on the user", got)
	}
	s.mu.Unlock()
	tt.Frame()
	shot := func(name string) {
		if dir := os.Getenv("ALCOVE_SHOT_DIR"); dir != "" {
			f, err := os.Create(filepath.Join(dir, name+".png"))
			if err != nil {
				t.Fatal(err)
			}
			defer f.Close()
			png.Encode(f, tt.Image())
		}
	}
	shot("board")
	has := func(want string) {
		t.Helper()
		if !strings.Contains(strings.Join(tt.Texts(), "\n"), want) {
			t.Fatalf("no %q in %v", want, tt.Texts())
		}
	}
	has("消息往来 · 2")
	has("在等 1 个任务都结束")
	has("交接 · 发给 写测试")

	s.mu.Lock()
	s.showWaiting()
	s.mu.Unlock()
	tt.Frame()
	shot("inbox")
	has("改登录页 想问你")
	boardClick(t, tt, "蓝色")
	for end := time.Now().Add(10 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		if m, _ := db.Get(q.ID); m.Answer == "蓝色" {
			break
		}
		if time.Now().After(end) {
			t.Fatal("the answer was not stored")
		}
	}
	tt.Frame()
	if strings.Contains(strings.Join(tt.Texts(), "\n"), "想问你") {
		t.Fatal("an answered question still waits")
	}
}
