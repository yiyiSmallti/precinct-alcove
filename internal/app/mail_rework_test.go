package app

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/board"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/mailbox"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/sched"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/tasks"
	"github.com/yiyiSmallti/precinct-alcove/internal/jsonrpc"
	"github.com/yiyiSmallti/precinct-alcove/internal/mesh"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/sidecar"
)

// noMailbox makes h an Alcove from before the mailbox; calls counts what
// arrives by method, and hold, if set, keeps a call of that method waiting.
func (h *mailHost) noMailbox(calls *sync.Map, hold string, release chan struct{}) {
	h.filter(func(method string, serve func() (any, error)) (any, error) {
		if method == mesh.MethodMailExchange || method == mesh.MethodMailDirectory {
			return nil, &jsonrpc.Error{Code: jsonrpc.CodeMethodNotFound, Message: "unknown remote method"}
		}
		n, _ := calls.LoadOrStore(method, new(atomic.Int32))
		n.(*atomic.Int32).Add(1)
		if method == hold {
			<-release
		}
		return serve()
	})
}

func callsOf(calls *sync.Map, method string) int {
	n, ok := calls.Load(method)
	if !ok {
		return 0
	}
	return int(n.(*atomic.Int32).Load())
}

// Alcove quits while an older device starts an executor and takes input for
// one: that device did not restart, so neither is asked of it again. The
// bot hears that it is unknown. A plugin's task is known there by its ID.
func TestRestartDoesNotRepeatDirectCalls(t *testing.T) {
	a, b := pairHosts(t)
	b.accept()
	var calls sync.Map
	release := make(chan struct{})
	defer close(release)
	b.noMailbox(&calls, mesh.MethodTaskStart, release)
	dev := b.Identity.ID
	db, err := a.Mail()
	if err != nil {
		t.Fatal(err)
	}
	c, err := a.createCard(t.Context(), CardInput{Title: "活", Assignee: "code", WorkspaceID: a.ws}, "me")
	if err != nil {
		t.Fatal(err)
	}
	note, _ := json.Marshal(opNote{Card: c.ID, Executor: "fake"})
	if _, err := db.Ask(mailbox.Op{ID: "start", Peer: dev, Method: mesh.MethodTaskStart, Params: json.RawMessage(`{}`), Note: note}); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the start is under way", func() bool { return callsOf(&calls, mesh.MethodTaskStart) == 1 })
	a.down()
	a.up()
	db, _ = a.Mail()
	eventually(t, "the start is given up as unknown", func() bool { o, _ := db.Op("start"); return o.Code == mailbox.CodeInterrupted })
	eventually(t, "the bot is told", func() bool {
		return slices.ContainsFunc(a.MailOf("card:"+c.ID), func(m mailbox.Message) bool { return strings.Contains(m.Body, "不知道有没有启动") })
	})
	if n := callsOf(&calls, mesh.MethodTaskStart); n != 1 {
		t.Fatal("started", n, "times")
	}
	for _, tc := range []struct {
		method string
		note   opNote
		want   bool
	}{
		{mesh.MethodTaskStart, opNote{}, false},
		{mesh.MethodTaskInput, opNote{}, false},
		{mesh.MethodTaskInput, opNote{Cancel: true}, true},
		{mesh.MethodDispatchPrompt, opNote{}, false},
		{mesh.MethodDispatchStart, opNote{}, true},
		{mesh.MethodDispatchWait, opNote{}, true},
	} {
		raw, _ := json.Marshal(tc.note)
		if got := mailRecallable(mailbox.Op{Method: tc.method, Note: raw}); got != tc.want {
			t.Errorf("%s %+v: %v", tc.method, tc.note, got)
		}
	}
}

// An older device that goes away while it is known to have no mailbox: its
// work waits as one item however long, runs once when it is back, and then
// nothing is left in line for it.
func TestNoMailboxAndAway(t *testing.T) {
	a, b := pairHosts(t)
	b.accept()
	var calls sync.Map
	b.noMailbox(&calls, "", nil)
	dev := b.Identity.ID
	req := sidecar.TaskRequest{ID: "t1", Title: "x", Prompt: "第一件", Executor: "fake", Device: dev}
	res, err := a.startTask(t.Context(), "@precinct/daily", req)
	if err != nil || !res.Accepted {
		t.Fatalf("%+v %v", res, err)
	}
	db, _ := a.Mail()
	eventually(t, "nothing in line", func() bool { p := db.Peers()[dev]; return p.Queued+p.Awaiting == 0 })
	if links := a.MailLinks(); len(links) != 0 {
		t.Fatalf("the board still says it waits: %+v", links)
	}
	b.down()
	writes := func() int {
		raw, err := os.ReadFile(MailLog(a.Layout.Root))
		if err != nil {
			t.Fatal(err)
		}
		return strings.Count(string(raw), "\n")
	}
	before := writes()
	if _, err := a.promptForPlugin(t.Context(), "@precinct/daily", a.ws, res.SessionID, "第二件"); err != nil {
		t.Fatal(err)
	}
	time.Sleep(3 * time.Second)
	if p := db.Peers()[dev]; p.Queued != 1 {
		t.Fatalf("%+v in line", p)
	}
	if n := writes() - before; n > 20 {
		t.Fatalf("%d writes while it is away", n)
	}
	b.up()
	eventually(t, "it runs once it is back", func() bool { return b.prompts("第二件") == 1 })
	eventually(t, "and leaves nothing", func() bool { p := db.Peers()[dev]; return p.Queued+p.Awaiting == 0 })
	if b.prompts("第一件") != 1 {
		t.Fatal("ran twice")
	}
}

// A call its caller gives up: work that has not left is taken back and the
// caller told so; work that may have left counts as handed over.
func TestCallerGivesUp(t *testing.T) {
	a, b := pairHosts(t)
	b.accept()
	dev := b.Identity.ID
	a.mail.mu.Lock()
	a.mail.offline = time.Hour // only the caller's context ends the wait
	a.mail.mu.Unlock()
	start := func(id, prompt string, when func() bool) sidecar.TaskStart {
		t.Helper()
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		go func() {
			for !when() {
				time.Sleep(5 * time.Millisecond)
			}
			cancel()
		}()
		res, err := a.startTask(ctx, "@precinct/daily", sidecar.TaskRequest{ID: id, Title: "x", Prompt: prompt, Executor: "fake", Device: dev})
		if err != nil {
			t.Fatal(err)
		}
		return res
	}
	db, _ := a.Mail()
	b.down()
	if res := start("t1", "没走成", func() bool { return len(a.openWaits()) == 1 }); res.Accepted {
		t.Fatalf("%+v", res)
	}
	if ops := db.Ops(nil); len(ops) != 1 || ops[0].Code != mailbox.CodeWithdrawn {
		t.Fatalf("%+v", ops)
	}
	b.up()
	var cut atomic.Bool
	cut.Store(true)
	var got atomic.Int32
	b.filter(func(method string, serve func() (any, error)) (any, error) {
		out, err := serve()
		if method == mesh.MethodMailExchange && cut.Load() {
			got.Add(1)
			return nil, errors.New("answer lost")
		}
		return out, err
	})
	a.RetryMail(dev)
	eventually(t, "they talk again", func() bool { return got.Load() > 0 })
	a.RetryMail(dev)
	if res := start("t2", "已经走了", func() bool { return b.prompts("已经走了") == 1 }); !res.Accepted {
		t.Fatalf("it runs, but: %+v", res)
	}
	cut.Store(false)
	eventually(t, "its end comes back", func() bool { return len(a.openWaits()) == 0 })
	if b.prompts("没走成") != 0 || b.prompts("已经走了") != 1 {
		t.Fatal("ran wrongly")
	}
}

// Whom a card's question was asked stops without an answer: the owner is
// shown it and can let the card go, with the agents' mail off too.
func TestUnansweredGateReachesTheOwner(t *testing.T) {
	h := newMailHost(t, "a", buildFakeRuntime(t))
	ada, bob := h.session("chat-ada", "Ada"), h.session("chat-bob", "Bob")
	q, err := h.Scheduler()
	if err != nil {
		t.Fatal(err)
	}
	gate := func(title string) (board.Card, mailbox.Message) {
		t.Helper()
		c, err := h.createCard(t.Context(), CardInput{Title: title, Assignee: "code", WorkspaceID: h.ws}, "me")
		if err != nil {
			t.Fatal(err)
		}
		return c, h.send(MailInput{From: ada, To: bob, Type: mailbox.Gate, Body: title, Task: "card:" + c.ID})
	}
	shown := func(id string) bool {
		return slices.ContainsFunc(h.MailQuestions(), func(m mailbox.Message) bool { return m.ID == id })
	}
	h.setBusy("600000")
	c, m := gate("先等回答")
	eventually(t, "Bob has it", func() bool { return !h.msg(m.ID).Delivered.IsZero() })
	if shown(m.ID) {
		t.Fatal("shown while Bob works on it")
	}
	c2, late := gate("还在排队")
	if err := h.SetMailOn(false); err != nil {
		t.Fatal(err)
	}
	if !shown(m.ID) || !shown(late.ID) {
		t.Fatal("nobody can answer, and the owner is not told")
	}
	if err := h.DismissMail(late.ID); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the card goes on", func() bool { _, err := q.Claim(queuedMsgID(), cardJob(c2), "t"); return err == nil })
	h.SetMailOn(true)
	h.setBusy("0")
	h.Runtimes.StopAll() // Bob's turn ends, without an answer
	eventually(t, "the owner is shown it", func() bool { return shown(m.ID) })
	if _, err := q.Claim("early", cardJob(c), "t"); !errors.Is(err, sched.ErrNotReady) {
		t.Fatal(err)
	}
	if err := h.DismissMail(m.ID); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the card goes on", func() bool { _, err := q.Claim(queuedMsgID(), cardJob(c), "t"); return err == nil })
	if shown(m.ID) {
		t.Fatal("still shown")
	}
}

// A child that reported before its parent began to wait ends the wait; a
// report of earlier work does not.
func TestReportBeforeTheWait(t *testing.T) {
	h := newMailHost(t, "a", buildFakeRuntime(t))
	ada, bob := h.session("chat-ada", "Ada"), h.session("chat-bob", "Bob")
	wait := func() string {
		t.Helper()
		w, err := h.WaitMail(ada, "", []string{bob}, false)
		if err != nil {
			t.Fatal(err)
		}
		return "end-" + w.ID
	}
	done := func() { h.send(MailInput{From: bob, To: ada, Type: mailbox.Done, Body: "好了"}) }
	ended := func(id string) func() bool { return func() bool { return h.msg(id).ID != "" } }
	h.send(MailInput{From: ada, To: bob, Type: mailbox.Handoff, Body: "第一件"})
	done()
	time.Sleep(5 * time.Millisecond)
	eventually(t, "the quick report counts", ended(wait()))
	again := wait()
	time.Sleep(1500 * time.Millisecond)
	if ended(again)() {
		t.Fatal("a report already told ended a second wait")
	}
	done()
	eventually(t, "the next report ends it", ended(again))
	done()
	h.send(MailInput{From: ada, To: bob, Type: mailbox.Handoff, Body: "第二件"})
	time.Sleep(5 * time.Millisecond)
	second := wait()
	time.Sleep(1500 * time.Millisecond)
	if ended(second)() {
		t.Fatal("a report from before the handoff ended the wait")
	}
	done()
	eventually(t, "the second work's report", ended(second))
}

// A group is the agents that run, not every conversation kept.
func TestGroupsLeaveOldConversations(t *testing.T) {
	h := newMailHost(t, "a", buildFakeRuntime(t))
	ada, bob := h.session("chat-ada", "Ada"), h.session("chat-bob", "Bob")
	h.session("chat-old", "旧对话")
	for _, to := range []string{"@all", "@idle", "@fake"} {
		if sent, err := h.SendMail(MailInput{From: ada, To: to, Body: "x"}); err == nil {
			t.Fatalf("%s woke %+v", to, sent)
		}
	}
	m := h.send(MailInput{From: ada, To: bob, Body: "醒醒"})
	eventually(t, "Bob dealt with it", func() bool { return !h.msg(m.ID).Read.IsZero() })
	for _, to := range []string{"@all", "@idle", "@fake"} {
		if sent, err := h.SendMail(MailInput{From: ada, To: to, Body: "x"}); err != nil || len(sent) != 1 || sent[0].To != bob {
			t.Fatal(to, sent, err)
		}
	}
	if h.prompts("旧对话") != 0 {
		t.Fatal("an old conversation was woken")
	}
}

type draftTerminals struct {
	fakeTerminals
	mu    sync.Mutex
	info  mesh.TerminalSessionInfo
	typed bool // typed since info was told
	sent  []string
}

func (f *draftTerminals) RemoteTerminalInfos() []mesh.TerminalSessionInfo {
	f.mu.Lock()
	defer f.mu.Unlock()
	return []mesh.TerminalSessionInfo{f.info}
}

func (f *draftTerminals) RemoteTerminalSend(ctx context.Context, _, _, text string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if IsUnattended(ctx) && (f.typed || f.info.Draft) {
		return ErrTerminalDraft
	}
	f.sent = append(f.sent, text)
	return nil
}

// Mail does not go out with what the user typed into a terminal.
func TestMailWaitsForATerminalDraft(t *testing.T) {
	h := newMailHost(t, "a", buildFakeRuntime(t))
	ada := h.session("chat-ada", "Ada")
	h.Tasks.Put(h.ws, tasks.Task{ID: "term-1", Title: "终端", Runtime: tasks.RuntimeTerminal, Terminal: &tasks.Terminal{Program: "claude"}})
	term := &draftTerminals{info: mesh.TerminalSessionInfo{WorkspaceID: h.ws, SessionID: "term-1", Alive: true, Ready: true, Status: "idle", Draft: true}}
	h.Terminals = term
	to := mailbox.SessionAddr(h.ws, "term-1")
	m := h.send(MailInput{From: ada, To: to, Body: "一封信"})
	urgent := h.send(MailInput{From: ada, To: to, Body: "急信", Priority: mailbox.Urgent})
	time.Sleep(1500 * time.Millisecond)
	if why := h.MailWhy(h.msg(m.ID)); !strings.Contains(why, "没发出的内容") {
		t.Fatal(why)
	}
	term.mu.Lock()
	n := len(term.sent)
	term.info.Draft, term.typed = false, true // typed just after the look
	term.mu.Unlock()
	if n != 0 {
		t.Fatal("sent over a draft")
	}
	eventually(t, "the refusal is told", func() bool { return strings.Contains(h.MailWhy(h.msg(m.ID)), "没发出的内容") })
	term.mu.Lock()
	term.typed = false
	term.mu.Unlock()
	eventually(t, "both arrive", func() bool { return !h.msg(m.ID).Delivered.IsZero() && !h.msg(urgent.ID).Delivered.IsZero() })
}
