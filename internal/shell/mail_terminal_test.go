package shell

import (
	"context"
	"errors"
	"io"
	"strings"
	"sync"
	"testing"
	"time"

	vterm "github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/mailbox"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/tasks"
	"github.com/yiyiSmallti/precinct-alcove/internal/termsess"
)

// program stands for what runs in a terminal: it keeps what it is sent.
type program struct {
	mu   sync.Mutex
	got  strings.Builder
	done chan struct{}
	once sync.Once
}

func (p *program) Read([]byte) (int, error) { <-p.done; return 0, io.EOF }
func (p *program) Write(b []byte) (int, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.got.Write(b)
}
func (p *program) Close() error { p.once.Do(func() { close(p.done) }); return nil }
func (p *program) sent() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.got.String()
}

// frame draws the window, which must not wait for itself.
func frame(t *testing.T, tt *ui.Tester) string {
	t.Helper()
	drawn := make(chan string, 1)
	go func() { tt.Frame(); drawn <- strings.Join(tt.Texts(), "\n") }()
	select {
	case text := <-drawn:
		return text
	case <-time.After(20 * time.Second):
		t.Fatal("drawing the window waits forever")
		return ""
	}
}

// Mail to and waits for an agent in a terminal, whose state the window
// itself holds, are drawn on 看板 whatever that state is.
func TestBoardShowsMailOfATerminal(t *testing.T) {
	s, tt := newShell(t)
	if s.App.Terminals == nil {
		t.Fatal("the window is not who runs the terminals")
	}
	w, err := s.App.Workspaces.Create("项目", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	ada := tasks.Task{ID: "chat-ada", Title: "改登录页", Runtime: "fake", CreatedAt: now, UpdatedAt: now}
	meta := tasks.Task{ID: "term-1", Title: "终端里的", Runtime: tasks.RuntimeTerminal, CreatedAt: now, UpdatedAt: now, Terminal: &tasks.Terminal{Program: termsess.Claude}}
	for _, x := range []tasks.Task{ada, meta} {
		if err := s.App.Tasks.Put(w.ID, x); err != nil {
			t.Fatal(err)
		}
	}
	db, err := s.App.Mail()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	prog := &program{done: make(chan struct{})}
	draft := &termsess.Draft{}
	term, err := vterm.New(vterm.Options{Conn: tappedProgram{prog, draft}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { term.Close() })
	s.mu.Lock()
	s.workspaces = append(s.workspaces, *w)
	v := s.view(w.ID)
	v.tasks[ada.ID] = s.addTask(v, ada)
	tk := s.addTask(v, meta)
	tk.term = &termState{term: term, draft: draft, sessionStarted: true}
	tk.session.Status = "running"
	v.tasks[meta.ID] = tk
	s.focus(w.ID)
	s.page = PageTasks
	s.taskSel = "t:" + w.ID + "/" + ada.ID
	s.mu.Unlock()

	from, to := mailbox.SessionAddr(w.ID, ada.ID), mailbox.SessionAddr(w.ID, meta.ID)
	if _, err := s.App.SendMail(app.MailInput{From: from, To: to, Body: "看一下测试"}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.App.WaitMail(from, "", []string{to}, false); err != nil {
		t.Fatal(err)
	}
	text := frame(t, tt)
	for _, want := range []string{"对方在忙，等它这一轮结束", "在等 1 个任务都结束"} {
		if !strings.Contains(text, want) {
			t.Fatalf("no %q in %s", want, text)
		}
	}
	// The other end's row, with the user typing there.
	if err := s.RemoteTerminalInput(w.ID, meta.ID, []byte("写到一半")); err != nil {
		t.Fatal(err)
	}
	draft.Write([]byte("写到一半")) // at once; the program gets it a little later
	s.mu.Lock()
	tk.session.Status = "idle"
	s.taskSel = "t:" + w.ID + "/" + meta.ID
	s.mail.at = time.Time{}
	s.mu.Unlock()
	if text := frame(t, tt); !strings.Contains(text, "没发出的内容") {
		t.Fatal(text)
	}

	// What the user typed is sent by the user alone.
	if !s.RemoteTerminalInfos()[0].Draft {
		t.Fatal("the draft is not told")
	}
	if err := s.RemoteTerminalSend(app.Unattended(context.Background()), w.ID, meta.ID, "信"); !errors.Is(err, app.ErrTerminalDraft) {
		t.Fatal(err)
	}
	if err := s.RemoteTerminalSend(context.Background(), w.ID, meta.ID, "用户自己发的"); err != nil {
		t.Fatal(err)
	}
	for end := time.Now().Add(10 * time.Second); !strings.HasSuffix(prog.sent(), "\r") || draft.Held(); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("sent %q", prog.sent())
		}
	}
	if strings.Contains(prog.sent(), "信") {
		t.Fatalf("sent %q", prog.sent())
	}
}

type tappedProgram struct {
	*program
	in io.Writer
}

func (p tappedProgram) Write(b []byte) (int, error) { p.in.Write(b); return p.program.Write(b) }

// The owner can let a card go from its detail, whomever its question was
// asked.
func TestBoardReleasesAHeldCard(t *testing.T) {
	s, tt := newShell(t)
	w, err := s.App.Workspaces.Create("项目", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	for id, title := range map[string]string{"chat-ada": "改登录页", "chat-bob": "写测试"} {
		if err := s.App.Tasks.Put(w.ID, tasks.Task{ID: id, Title: title, Runtime: "fake", CreatedAt: now, UpdatedAt: now}); err != nil {
			t.Fatal(err)
		}
	}
	c, err := s.App.CreateCard(t.Context(), app.CardInput{Title: "发布", Assignee: "code", WorkspaceID: w.ID})
	if err != nil {
		t.Fatal(err)
	}
	db, err := s.App.Mail()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	ada := mailbox.SessionAddr(w.ID, "chat-ada")
	sent, err := s.App.SendMail(app.MailInput{From: ada, To: mailbox.SessionAddr(w.ID, "chat-bob"), Type: mailbox.Gate, Body: "能发吗？", Task: mailbox.KindCard + ":" + c.ID})
	if err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	s.workspaces = append(s.workspaces, *w)
	v := s.view(w.ID)
	v.tasks["chat-ada"] = s.addTask(v, tasks.Task{ID: "chat-ada", Title: "改登录页", Runtime: "fake", CreatedAt: now, UpdatedAt: now})
	s.focus(w.ID)
	s.page = PageTasks
	s.taskSel = "t:" + w.ID + "/chat-ada"
	s.mu.Unlock()
	frame(t, tt)
	boardClick(t, tt, "不等回答，放行")
	for end := time.Now().Add(10 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		if m, _ := db.Get(sent[0].ID); !m.Answered.IsZero() {
			break
		}
		if time.Now().After(end) {
			t.Fatal("not released")
		}
	}
}
