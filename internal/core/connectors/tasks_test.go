package connectors

import (
	"context"
	"errors"
	"os"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/fsutil"
)

// The settings page asks for the status on every frame, so a slow disk must
// not hold it up; and what the platform was told is kept has to be.
func TestASlowDiskHoldsUpNeitherStatusNorLosesMessages(t *testing.T) {
	m := testManager(t, func(ctx context.Context, _ Turn) (string, error) { <-ctx.Done(); return "", ctx.Err() })
	l, _ := testLink(t, m, Config{Owner: "42"})
	path := m.statePath(l.cfg.ID)
	writing, release := make(chan struct{}, 8), make(chan struct{})
	m.writeState = func(path string, raw []byte) error {
		writing <- struct{}{}
		<-release
		return fsutil.WriteFile(path, raw, 0o600)
	}
	code := make(chan int, 1)
	go func() { code <- l.receive(message{ID: "1", Sender: "42", Chat: "c", Text: "记住这句"}) }()
	await(t, writing)
	asked := make(chan Status, 1)
	go func() { asked <- m.Status(l.cfg.ID) }()
	await(t, asked)
	stopped := make(chan struct{})
	go func() { m.halt(l.cfg.ID); close(stopped) }()
	eventually(t, "the link leaves the list", func() bool { return m.Status(l.cfg.ID).Text == "未启用" })
	select {
	case c := <-code:
		t.Fatal("accepted before it was on disk:", c)
	case <-stopped:
		t.Fatal("stopped in the middle of a write")
	default:
	}
	close(release)
	if c := await(t, code); c != 202 {
		t.Fatal(c)
	}
	await(t, stopped)
	raw, err := os.ReadFile(path)
	if err != nil || !strings.Contains(string(raw), "记住这句") {
		t.Fatalf("%v %s", err, raw)
	}
	// Its successor owns the file now.
	l.bind(message{Chat: "c"}, "late", "root")
	if again, _ := os.ReadFile(path); string(again) != string(raw) {
		t.Fatal("a stopped link wrote")
	}
}

func TestAStateThatCannotBeWrittenIsTriedAgain(t *testing.T) {
	m := testManager(t, func(context.Context, Turn) (string, error) { return "done", nil })
	l, f := testLink(t, m, Config{Owner: "42"})
	var full atomic.Bool
	full.Store(true)
	m.writeState = func(path string, raw []byte) error {
		if full.Load() {
			return errors.New("disk full")
		}
		return fsutil.WriteFile(path, raw, 0o600)
	}
	l.bind(message{Chat: "c"}, "a", "root")
	if s := m.Status(l.cfg.ID); !strings.Contains(s.Text, "无法保存") {
		t.Fatal(s)
	}
	full.Store(false)
	l.receive(message{ID: "1", Sender: "42", Chat: "c", Text: "go"})
	await(t, f.sent)
	l.stop()
	next, _ := testLink(t, m, Config{Owner: "42"})
	if next.bound("", "c", "a") != "root" {
		t.Fatal("what the full disk refused was never written")
	}
}

// What a task comes to reaches the thread it was handed on from, once, also
// after a restart, and past the same guard as an answer.
func TestTasksReportToTheirThread(t *testing.T) {
	tasks := make(chan []string, 4)
	m := testManager(t, func(_ context.Context, turn Turn) (string, error) {
		if strings.HasPrefix(turn.Text, "t-") {
			turn.Follow(turn.Text)
		}
		tasks <- turn.Tasks()
		return "done", nil
	})
	c := Config{Owner: "42"}
	l, f := testLink(t, m, c)
	say := func(l *link, id, thread, text string) []string {
		t.Helper()
		if code := l.receive(message{ID: id, Sender: "42", Chat: "room", Thread: thread, Text: text}); code != 202 {
			t.Fatal(code)
		}
		return await(t, tasks)
	}
	if got := say(l, "1", "a", "t-1"); len(got) != 1 || got[0] != "t-1" {
		t.Fatal(got)
	}
	await(t, f.sent)
	if got := say(l, "2", "b", "hello"); len(got) != 0 {
		t.Fatal("another thread sees the task:", got)
	}
	await(t, f.sent)
	m.Report("t-1", "q1", "需要你回答：哪个分支？", false)
	if got := await(t, f.sent); !strings.Contains(got.Text, "哪个分支") {
		t.Fatalf("%+v", got)
	}
	m.Report("t-1", "q1", "需要你回答：哪个分支？", false) // nothing new
	eventually(t, "the outbox empties", func() bool { l.mu.Lock(); defer l.mu.Unlock(); return len(l.st.Outbox) == 0 })
	l.stop()

	l, f = testLink(t, m, c)
	if got := m.Waiting(); len(got) != 1 || got[0] != "t-1" {
		t.Fatal("the task was forgotten:", got)
	}
	m.Report("t-1", "q1", "需要你回答：哪个分支？", false)
	m.Report("t-1", "done", "完成了，password: hunter2hunter2", true)
	if got := await(t, f.sent); got.Text != blockedText {
		t.Fatalf("said again, or let a password out: %+v", got)
	}
	if got := m.Waiting(); len(got) != 0 {
		t.Fatal(got)
	}
	// The session can still look back on it.
	if got := say(l, "3", "a", "结果呢"); len(got) != 1 {
		t.Fatal(got)
	}
}

// Taking a connection from the wrong person leaves them nothing: no session,
// no task, no answer still on its way. The next owner starts afresh.
func TestUnbindStartsOver(t *testing.T) {
	sessions := make(chan string, 4)
	m := testManager(t, func(_ context.Context, turn Turn) (string, error) {
		turn.Follow("t-" + turn.Sender)
		sessions <- turn.Session
		return "done", nil
	})
	m.bases = map[string]string{Telegram: "http://127.0.0.1:1"} // nobody listens
	l, f := testLink(t, m, Config{Owner: "wrong", Allow: []string{"friend"}})
	l.receive(message{ID: "1", Sender: "wrong", Chat: "room", Thread: "a", Text: "hi"})
	first := await(t, sessions)
	await(t, f.sent)
	f.mu.Lock()
	for range 50 {
		f.fails = append(f.fails, fail(temporary, "断网"))
	}
	f.mu.Unlock()
	l.deliver("s", message{ID: "2", Chat: "room"}, "给前一个人的回答")

	c, err := m.Unbind(l.cfg.ID)
	if err != nil || c.Owner != "" || len(c.Allow) != 0 {
		t.Fatal(c, err)
	}
	if saved, _ := m.Load(c.ID); saved.Owner != "" || !saved.Enabled {
		t.Fatalf("%+v", saved)
	}
	s := m.Status(c.ID)
	if s.Owner != "" || s.PairCode == "" {
		t.Fatalf("no new pairing code: %+v", s)
	}
	if len(m.Waiting()) != 0 {
		t.Fatal("the old owner's task is still followed")
	}
	m.halt(c.ID)
	l, f = testLink(t, m, Config{})
	l.mu.Lock()
	left := len(l.st.Outbox) + len(l.st.Open) + len(l.st.Tasks)
	l.mu.Unlock()
	if left != 0 {
		t.Fatal("kept for someone else:", left)
	}
	if code := l.receive(message{ID: "3", Sender: "wrong", Chat: "room", Thread: "a", Text: "hi"}); code != 403 {
		t.Fatal(code)
	}
	l.receive(message{ID: "4", Sender: "me", Chat: "dm", Direct: true, Text: s.PairCode})
	if got := await(t, f.sent); !strings.Contains(got.Text, "绑定成功") {
		t.Fatalf("%+v", got)
	}
	l.receive(message{ID: "5", Sender: "me", Chat: "room", Thread: "a", Text: "hi"})
	if await(t, sessions) == first {
		t.Fatal("the new owner reads the old one's conversation")
	}
	if _, err := m.Unbind("c-000000000000"); err == nil {
		t.Fatal("unbound nothing")
	}
}
