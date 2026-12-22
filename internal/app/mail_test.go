package app

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/board"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/identity"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/mailbox"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/sched"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/tasks"
	"github.com/yiyiSmallti/precinct-alcove/internal/jsonrpc"
	"github.com/yiyiSmallti/precinct-alcove/internal/mesh"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/sidecar"
	alrt "github.com/yiyiSmallti/precinct-alcove/internal/runtime"
)

// mailHost is one computer with Alcove: it can be shut down and started
// again at the same address, and runs the fake runtime.
type mailHost struct {
	*App
	t                    *testing.T
	name, dir, bin, addr string
	secrets              *memSecrets
	ws                   string
	log, busy            string
	// on, if set, stands between this host and its peers.
	on atomic.Pointer[peerFilter]
}

type peerFilter func(method string, serve func() (any, error)) (any, error)

func (h *mailHost) filter(f peerFilter) { h.on.Store(&f) }

func buildFakeRuntime(t *testing.T) string {
	t.Helper()
	bin := filepath.Join(t.TempDir(), "fakeruntime")
	if runtime.GOOS == "windows" {
		bin += ".exe"
	}
	build := exec.Command("go", "build", "-o", bin, "./e2e/fakeruntime")
	build.Dir = filepath.Join("..", "..")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}
	return bin
}

func newMailHost(t *testing.T, name, bin string) *mailHost {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := l.Addr().String()
	l.Close()
	dir, err := os.MkdirTemp("", "mailhost")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		// Alcove's own late saves may still land here.
		for i := 0; os.RemoveAll(dir) != nil && i < 50; i++ {
			time.Sleep(100 * time.Millisecond)
		}
	})
	h := &mailHost{t: t, name: name, dir: dir, bin: bin, addr: addr, secrets: &memSecrets{m: map[string][]byte{}},
		log: filepath.Join(dir, "runtime.log"), busy: filepath.Join(dir, "busy")}
	h.setBusy("0")
	h.up()
	t.Cleanup(func() { h.down() })
	h.Creds.Add("假模型", "deepseek-official", "http://127.0.0.1:9", "sk-e2e", "")
	repo := filepath.Join(dir, "repo")
	os.MkdirAll(repo, 0o755)
	for _, args := range [][]string{{"init", "-q"}, {"remote", "add", "origin", "https://github.com/acme/app"}, {"-c", "user.email=t@t", "-c", "user.name=t", "commit", "-q", "--allow-empty", "-m", "init"}} {
		if out, err := exec.Command("git", append([]string{"-C", repo}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	w, err := h.Workspaces.Create("应用", repo)
	if err != nil {
		t.Fatal(err)
	}
	h.ws = w.ID
	return h
}

func (h *mailHost) up() {
	h.t.Helper()
	a, err := New(Config{DataDir: filepath.Join(h.dir, "data"), Secrets: h.secrets, MeshListenAddr: h.addr, HandStopWait: time.Second, BotRetry: 100 * time.Millisecond,
		ConfirmTask: func(context.Context, string, sidecar.TaskRequest) (string, bool) { return h.ws, true }})
	if err != nil {
		h.t.Fatal(err)
	}
	a.mail.offline = 300 * time.Millisecond
	if err := a.Runtimes.RegisterProvider(alrt.ProviderSpec{Kind: "fake", Title: "假", Plugin: "@precinct/e2e", Command: h.bin,
		Env: []string{"FAKE_RUNTIME_LOG=" + h.log, "FAKE_RUNTIME_BUSY_FILE=" + h.busy, "FAKE_RUNTIME_STATUS=1"}}); err != nil {
		h.t.Fatal(err)
	}
	a.Mesh.Handler = peerHandler{a, h}
	if err := a.Start(context.Background()); err != nil {
		h.t.Fatal(err)
	}
	a.Mesh.Configure(context.Background(), true, "")
	h.App = a
}

func (h *mailHost) down() {
	if h.App != nil {
		h.App.Close()
		h.App = nil
	}
}

func (h *mailHost) setBusy(ms string) { os.WriteFile(h.busy, []byte(ms), 0o600) }

// session is a conversation on the fake runtime.
func (h *mailHost) session(id, title string) string {
	h.t.Helper()
	now := time.Now()
	if err := h.Tasks.Put(h.ws, tasks.Task{ID: id, Title: title, Runtime: "fake", CreatedAt: now, UpdatedAt: now}); err != nil {
		h.t.Fatal(err)
	}
	return mailbox.SessionAddr(h.ws, id)
}

func (h *mailHost) prompts(has string) int {
	raw, _ := os.ReadFile(h.log)
	n := 0
	for _, line := range strings.Split(string(raw), "\n") {
		if strings.HasPrefix(line, "prompt ") && strings.Contains(line, has) {
			n++
		}
	}
	return n
}

func (h *mailHost) send(in MailInput) mailbox.Message {
	h.t.Helper()
	sent, err := h.SendMail(in)
	if err != nil {
		h.t.Fatal(err)
	}
	return sent[0]
}

func (h *mailHost) msg(id string) mailbox.Message {
	db, err := h.Mail()
	if err != nil {
		h.t.Fatal(err)
	}
	m, _ := db.Get(id)
	return m
}

func (h *mailHost) accept() {
	st, _ := h.Settings()
	st.AcceptRemoteTasks = true
	st.Bots.Allow = "on"
	if err := h.SaveSettings(st); err != nil {
		h.t.Fatal(err)
	}
}

func pairHosts(t *testing.T) (a, b *mailHost) {
	t.Helper()
	bin := buildFakeRuntime(t)
	a, b = newMailHost(t, "a", bin), newMailHost(t, "b", bin)
	code, _, err := b.Mesh.GeneratePairingCode(time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	if _, err = a.Mesh.PairWithCode(ctx, code); err != nil {
		t.Fatal("pair:", err)
	}
	return a, b
}

func atDevice(addr string, h *mailHost) string {
	at, _ := mailbox.ParseAddr(addr)
	return at.On(h.Identity.ID).String()
}

type peerHandler struct {
	a *App
	h *mailHost
}

func (p peerHandler) HandleRemoteRequest(ctx context.Context, peer mesh.TrustedPeer, method string, params json.RawMessage) (any, error) {
	serve := func() (any, error) { return p.a.HandleRemoteRequest(ctx, peer, method, params) }
	if f := p.h.on.Load(); f != nil {
		return (*f)(method, serve)
	}
	return serve()
}

func TestMailWaitsForTheTurnOrInterrupts(t *testing.T) {
	h := newMailHost(t, "a", buildFakeRuntime(t))
	ada, bob := h.session("chat-ada", "Ada"), h.session("chat-bob", "Bob")
	h.setBusy("600000")
	first := h.send(MailInput{From: ada, To: bob, Body: "第一封"}) // wakes it
	eventually(t, "the first message arrives", func() bool { return h.prompts("第一封") == 1 && !h.msg(first.ID).Delivered.IsZero() })
	if !h.msg(first.ID).Read.IsZero() {
		t.Fatal("read while the turn still runs")
	}
	waits := h.send(MailInput{From: ada, To: bob, Body: "第二封", Priority: mailbox.High})
	h.setBusy("0") // the turns after this one end at once
	urgent := h.send(MailInput{From: ada, To: bob, Body: "加急的", Priority: mailbox.Urgent})
	eventually(t, "the urgent one interrupts", func() bool { return !h.msg(urgent.ID).Delivered.IsZero() })
	if h.prompts("第二封") != 0 && h.busySessions()["chat-bob"] {
		t.Fatal("an ordinary message went into a running turn")
	}
	h.Runtimes.StopAll() // whatever still runs ends
	eventually(t, "the waiting one follows", func() bool { return !h.msg(waits.ID).Read.IsZero() && !h.msg(first.ID).Read.IsZero() })
	if n := h.prompts("第二封"); n != 1 {
		t.Fatalf("delivered %d times", n)
	}
	for _, to := range []string{mailbox.SessionAddr(h.ws, "none"), "session:nowhere/x", "bot:none", "card:none"} {
		if _, err := h.SendMail(MailInput{From: ada, To: to, Body: "x"}); err == nil {
			t.Fatal("took mail for nobody:", to)
		}
	}
	// A shell would run the text.
	h.Tasks.Put(h.ws, tasks.Task{ID: "term-1", Runtime: tasks.RuntimeTerminal, Terminal: &tasks.Terminal{Program: "shell"}})
	if _, err := h.SendMail(MailInput{From: ada, To: mailbox.SessionAddr(h.ws, "term-1"), Body: "rm"}); err == nil {
		t.Fatal("mail to a shell")
	}
	// A group is whoever is there: bob's agent may have ended with StopAll.
	back := h.send(MailInput{From: ada, To: bob, Body: "回来"})
	eventually(t, "bob is there again", func() bool { return !h.msg(back.ID).Read.IsZero() })
	if sent, err := h.SendMail(MailInput{From: ada, To: "@fake", Body: "大家好"}); err != nil || len(sent) != 1 || sent[0].To != bob {
		t.Fatal(sent, err)
	}
	if err := h.SetMailOn(false); err != nil {
		t.Fatal(err)
	}
	if _, err := h.SendMail(MailInput{From: ada, To: bob, Body: "x"}); err == nil {
		t.Fatal("sent while the user turned it off")
	}
}

func TestQuestionHoldsACard(t *testing.T) {
	h := newMailHost(t, "a", buildFakeRuntime(t))
	ada := h.session("chat-ada", "Ada")
	q, err := h.Scheduler()
	if err != nil {
		t.Fatal(err)
	}
	card := func(title, parent string) board.Card {
		t.Helper()
		c, err := h.createCard(t.Context(), CardInput{Title: title, Assignee: "code", WorkspaceID: h.ws, ParentID: parent}, "me")
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	c, other := card("发布", ""), card("测试", "")
	ask := h.send(MailInput{From: ada, To: mailbox.User, Type: mailbox.Gate, Body: "发到哪个渠道？", Options: []string{"稳定", "预览"}, Task: "card:" + c.ID})
	if _, err := q.Claim("c1", cardJob(c), "t"); !errors.Is(err, sched.ErrNotReady) {
		t.Fatal("a held card started:", err)
	}
	if qs := h.MailQuestions(); len(qs) != 1 || qs[0].ID != ask.ID {
		t.Fatal(qs)
	}
	h.down()
	h.up() // the question and what it holds outlive a restart
	if q, err = h.Scheduler(); err != nil {
		t.Fatal(err)
	}
	if _, err := q.Claim("c2", cardJob(c), "t"); !errors.Is(err, sched.ErrNotReady) {
		t.Fatal("released by a restart:", err)
	}
	if err := h.AnswerMail(ask.ID, "预览"); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the card may go on", func() bool { _, err := q.Claim(queuedMsgID(), cardJob(c), "t"); return err == nil })
	eventually(t, "the asker hears the answer", func() bool { return h.prompts("预览") == 1 })

	// The card now waits for others: any of them, then all.
	kid := card("子任务", c.ID)
	if _, err := h.WaitMail("card:"+kid.ID, kid.ID, []string{"card:" + c.ID}, false); err != nil {
		t.Fatal(err)
	}
	if _, err := h.WaitMail("card:"+c.ID, c.ID, []string{"children"}, false); err == nil || !strings.Contains(err.Error(), "互相等住") {
		t.Fatal("two cards wait for each other:", err)
	}
	anyOf, err := h.WaitMail(ada, "", []string{"card:" + kid.ID, "card:" + other.ID}, true)
	if err != nil {
		t.Fatal(err)
	}
	all, err := h.WaitMail(ada, "", []string{"card:" + kid.ID, "card:" + other.ID}, false)
	if err != nil {
		t.Fatal(err)
	}
	if !h.mailHolds(kid.ID) || h.mailHolds(c.ID) {
		t.Fatal("wrong card held")
	}
	end := func(id string) {
		t.Helper()
		if _, err := h.homeCardUpdate(id, func(x *board.Card) error { x.State = board.Done; return nil }); err != nil {
			t.Fatal(err)
		}
	}
	end(other.ID)
	eventually(t, "any of them is enough", func() bool { return h.msg("end-"+anyOf.ID).ID != "" })
	if h.msg("end-"+all.ID).ID != "" {
		t.Fatal("told before all ended")
	}
	end(c.ID)
	eventually(t, "the child goes on", func() bool { return !h.mailHolds(kid.ID) })
	end(kid.ID)
	eventually(t, "all ended", func() bool { return h.msg("end-"+all.ID).ID != "" })
}

// Mail to a computer that is off waits here and arrives once, in order,
// when it is back; the answer finds its way to the asker.
func TestMailAcrossDevices(t *testing.T) {
	a, b := pairHosts(t)
	ada, bob := a.session("chat-ada", "Ada"), b.session("chat-bob", "Bob")
	refused := a.send(MailInput{From: ada, To: atDevice(bob, b), Body: "不该到"})
	eventually(t, "B's user did not allow it", func() bool { return strings.Contains(a.msg(refused.ID).Error, "没有打开") })
	b.accept()

	bobAtB := atDevice(bob, b)
	b.down()
	one := a.send(MailInput{From: ada, To: bobAtB, Body: "离线一"})
	ask := a.send(MailInput{From: ada, To: bobAtB, Type: mailbox.Question, Body: "离线二"})
	eventually(t, "A says why it waits", func() bool { return strings.Contains(a.MailWhy(a.msg(one.ID)), "等那台设备") })
	a.down()
	a.up()
	b.up()
	eventually(t, "both arrive", func() bool { return !a.msg(one.ID).Read.IsZero() && !a.msg(ask.ID).Read.IsZero() })
	if b.prompts("离线一") != 1 || b.prompts("离线二") != 1 || b.prompts("不该到") != 0 {
		t.Fatal("delivered wrongly")
	}
	if got := b.msg(ask.ID); got.From != atDevice(ada, a) || !strings.Contains(b.MailSender(got), "Ada") {
		t.Fatalf("sender %+v", got)
	}
	b.send(MailInput{From: bob, ReplyTo: ask.ID, Body: "好的"})
	eventually(t, "the answer", func() bool { return a.msg(ask.ID).Answer == "好的" && a.prompts("好的") == 1 })
	rc, err := a.Mesh.Connect(t.Context(), b.Identity.ID)
	if err != nil {
		t.Fatal(err)
	}
	var list []mesh.MailContact
	if err := rc.Call(t.Context(), mesh.MethodMailDirectory, nil, &list); err != nil || !slices.ContainsFunc(list, func(c mesh.MailContact) bool { return c.Address == bob }) {
		t.Fatal(list, err)
	}
}

// A task handed over while the other computer is off starts there once it
// is back, with what was said meanwhile, whichever side restarts, and even
// when every second answer is lost.
func TestDispatchWhileAway(t *testing.T) {
	a, b := pairHosts(t)
	b.accept()
	b.down()
	req := sidecar.TaskRequest{ID: "t1", Title: "修登录页", Prompt: "先修登录", Executor: "fake", Device: ""}
	peers, _ := a.Mesh.Peers.List()
	req.Device = peers[0].DeviceID
	res, err := a.startTask(t.Context(), "@precinct/daily", req)
	if err != nil || !res.Accepted || !strings.Contains(res.Reason, "排队") {
		t.Fatalf("%+v %v", res, err)
	}
	if _, err := a.startTask(t.Context(), "@precinct/daily", req); err != nil { // asked again
		t.Fatal(err)
	}
	if _, err := a.promptForPlugin(t.Context(), "@precinct/daily", a.ws, res.SessionID, "再改注册"); err != nil {
		t.Fatal(err)
	}
	if f := a.workOn(peers[0].DeviceID); f != 2 {
		t.Fatalf("%d pieces of work in line", f)
	}
	a.down()
	a.up()
	b.up()
	var n atomic.Int32
	b.filter(func(method string, serve func() (any, error)) (any, error) {
		out, err := serve()
		if method == mesh.MethodMailExchange && n.Add(1)%2 == 1 {
			return nil, errors.New("answer lost")
		}
		return out, err
	})
	eventually(t, "both turns ran on B", func() bool { return b.prompts("先修登录") > 0 && b.prompts("再改注册") > 0 })
	eventually(t, "A heard of every turn", func() bool { return a.workOn(req.Device) == 0 && len(a.openWaits()) == 0 })
	if b.prompts("先修登录") != 1 || b.prompts("再改注册") != 1 {
		t.Fatal("ran twice")
	}
	// Taken back before it left: it never runs.
	b.down()
	req.ID, req.Prompt = "t2", "不要做"
	if res, err = a.startTask(t.Context(), "@precinct/daily", req); err != nil || !res.Accepted {
		t.Fatalf("%+v %v", res, err)
	}
	_, err = a.cancelForPlugin(t.Context(), "@precinct/daily", a.ws, res.SessionID)
	b.up()
	eventually(t, "nothing in line", func() bool { return a.workOn(req.Device) == 0 })
	if b.prompts("不要做") != 0 {
		t.Fatal("a withdrawn task ran", err)
	}
}

func (h *mailHost) workOn(device string) int {
	db, _ := h.Mail()
	return h.pendingOps(db)[device]
}

func (h *mailHost) openWaits() []mailbox.Op {
	db, _ := h.Mail()
	return db.Ops(func(o mailbox.Op) bool { return !o.In && o.State != mailbox.OpDone })
}

// An Alcove without a mailbox still takes work, by direct calls; mail for
// it waits until it is updated.
func TestMailToAnOldAlcove(t *testing.T) {
	a, b := pairHosts(t)
	b.accept()
	ada, bob := a.session("chat-ada", "Ada"), b.session("chat-bob", "Bob")
	var old atomic.Bool
	old.Store(true)
	b.filter(func(method string, serve func() (any, error)) (any, error) {
		if old.Load() && (method == mesh.MethodMailExchange || method == mesh.MethodMailDirectory) {
			return nil, &jsonrpc.Error{Code: jsonrpc.CodeMethodNotFound, Message: "unknown remote method"}
		}
		return serve()
	})
	m := a.send(MailInput{From: ada, To: atDevice(bob, b), Body: "给新版的"})
	req := sidecar.TaskRequest{ID: "t1", Title: "x", Prompt: "旧版也做", Executor: "fake", Device: b.Identity.ID}
	res, err := a.startTask(t.Context(), "@precinct/daily", req)
	if err != nil || !res.Accepted || res.Reason != "" {
		t.Fatalf("%+v %v", res, err)
	}
	if _, err := a.promptForPlugin(t.Context(), "@precinct/daily", a.ws, res.SessionID, "接着做"); err != nil {
		t.Fatal(err)
	}
	if b.prompts("旧版也做") != 1 || b.prompts("接着做") != 1 {
		t.Fatal("not run once each")
	}
	if why := a.MailWhy(a.msg(m.ID)); !strings.Contains(why, "还没有信箱") {
		t.Fatal(why)
	}
	old.Store(false)
	a.RetryMail(b.Identity.ID)
	eventually(t, "the mail arrives after the update", func() bool { return b.prompts("给新版的") == 1 })
}

// A card's executor on another computer: the answer to its start is lost,
// and input sent while that computer is cut off still arrives, all once.
func TestHandOverABadLink(t *testing.T) {
	a, b := pairHosts(t)
	b.accept()
	a.accept()
	bot, err := a.Bots.Get("code")
	if err != nil {
		t.Fatal(err)
	}
	bot.Hands.Sandbox, bot.Hands.Executors = false, []string{"fake"}
	if _, err = a.Bots.Put(bot.Def, ""); err != nil {
		t.Fatal(err)
	}
	// The card's workspace is known on both by its id.
	wb, err := b.Workspaces.Find(b.ws)
	if err != nil {
		t.Fatal(err)
	}
	c, err := a.createCard(t.Context(), CardInput{Title: "活", Assignee: "code", WorkspaceID: a.ws}, "me")
	if err != nil {
		t.Fatal(err)
	}
	a.homeCardUpdate(c.ID, func(x *board.Card) error { x.WorkspaceID = wb.ID; return nil })
	q, _ := a.Scheduler()
	if _, err = q.Claim("claim", cardJob(c), "t"); err != nil {
		t.Fatal(err)
	}
	if _, err = a.SandboxOpen(t.Context(), "code", c.ID, b.Identity.ID, "", HandNeeds{Executors: []string{"fake"}}); err != nil {
		t.Fatal(err)
	}
	var cut atomic.Bool
	var n atomic.Int32
	b.filter(func(method string, serve func() (any, error)) (any, error) {
		if method == mesh.MethodMailExchange {
			if cut.Load() {
				return nil, errors.New("cut")
			}
			if n.Add(1)%2 == 1 {
				serve()
				return nil, errors.New("answer lost")
			}
		}
		return serve()
	})
	// The cut is both ways: B's own exchanges with A would otherwise carry
	// A's queued ops to B. Checked after serving too, since an exchange
	// let in just before the cut still picks up what A queued after it.
	a.filter(func(method string, serve func() (any, error)) (any, error) {
		if method != mesh.MethodMailExchange {
			return serve()
		}
		if cut.Load() {
			return nil, errors.New("cut")
		}
		out, err := serve()
		if cut.Load() {
			return nil, errors.New("cut")
		}
		return out, err
	})
	// The bot repeats a call it was told is in line: it is the same one.
	var res mesh.TaskStartResponse
	eventually(t, "the start's outcome", func() bool {
		res, err = a.CardTaskStart(t.Context(), "code", c.ID, CardTaskRequest{Executor: "fake", Brief: "动手", Title: "活"})
		return err == nil
	})
	if b.prompts("动手") != 1 {
		t.Fatal("started", b.prompts("动手"), "times")
	}
	cut.Store(true)
	c, _ = a.homeCardGet(c.ID)
	if len(c.Hand.Executors) != 1 || c.Hand.Executors[0].SessionID != res.SessionID {
		t.Fatalf("%+v", c.Hand)
	}
	raw, err := a.handAsk(t.Context(), c, mesh.MethodTaskStart, mesh.TaskStartRequest{HandRef: mesh.HandRef{BotID: "code", CardID: c.ID}, WorkspaceID: wb.ID, Executor: "fake", Brief: "第二个"})
	if err == nil || !strings.Contains(err.Error(), "排队") {
		t.Fatal(string(raw), err)
	}
	cut.Store(false)
	eventually(t, "the card learns of the late executor", func() bool { c, _ = a.homeCardGet(c.ID); return len(c.Hand.Executors) == 2 })
	if b.prompts("第二个") != 1 {
		t.Fatal("the second executor did not start once")
	}
	eventually(t, "the bot is told", func() bool {
		return slices.ContainsFunc(a.MailOf("card:"+c.ID), func(m mailbox.Message) bool { return strings.Contains(m.Body, "已经在") })
	})
}

func TestMailTools(t *testing.T) {
	h := newMailHost(t, "a", buildFakeRuntime(t))
	ada, bob := h.session("chat-ada", "Ada"), h.session("chat-bob", "Bob")
	call := func(session, tool, args string) (string, bool) {
		t.Helper()
		out, err := h.mailCall(t.Context(), h.ws, "mail.call", json.RawMessage(`{"tool":"`+tool+`","session":"`+session+`","args":`+args+`}`))
		if err != nil {
			t.Fatal(err)
		}
		r := out.(map[string]any)
		return r["text"].(string), r["ok"].(bool)
	}
	if text, ok := call("chat-ada", "alcove_mail_peers", `{}`); !ok || !strings.Contains(text, bob) || !strings.Contains(text, "你的地址："+ada) {
		t.Fatal(text)
	}
	if text, ok := call("", "alcove_mail_check", `{}`); ok || !strings.Contains(text, "self") {
		t.Fatal("guessed who calls:", text)
	}
	if _, ok := call("", "alcove_mail_check", `{"self":"session:other/x"}`); ok {
		t.Fatal("spoke for a session of another workspace")
	}
	go func() {
		for len(h.MailQuestions()) == 0 {
			time.Sleep(10 * time.Millisecond)
		}
		h.AnswerMail(h.MailQuestions()[0].ID, "蓝")
	}()
	if text, ok := call("chat-ada", "alcove_mail_ask", `{"question":"红还是蓝","options":["红","蓝"]}`); !ok || text != "回答：蓝" {
		t.Fatal(text)
	}
	if text, ok := call("chat-ada", "alcove_mail_send", `{"to":"`+bob+`","body":"做完了","type":"worker_done"}`); !ok {
		t.Fatal(text)
	}
	if _, err := h.mailCall(t.Context(), "missing", "mail.call", json.RawMessage(`{}`)); err == nil {
		t.Fatal("served an unknown workspace")
	}
}

func TestPlacementCountsTheQueue(t *testing.T) {
	a := &App{}
	a.Identity = &identity.Identity{ID: "self"}
	a.mail.opened, a.mail.err = true, errors.New("none")
	dev := func(id string, w *mesh.WorkFact) deviceView {
		return deviceView{id: id, facts: &mesh.Placement{Power: "ac", Work: w}}
	}
	for _, tc := range []struct {
		w    *mesh.WorkFact
		busy int
		why  bool
	}{
		{nil, 0, false}, // an older Alcove does not say
		{&mesh.WorkFact{Running: 1, Limit: 2}, 0, false},
		{&mesh.WorkFact{Running: 2, Limit: 2}, 1, true},
		{&mesh.WorkFact{Running: 2, Limit: 2, Queued: 1}, 2, true},
		{&mesh.WorkFact{Queued: 50}, maxBusy, true},
	} {
		if busy, why := a.deviceBusy(dev("x", tc.w)); busy != tc.busy || (why != "") != tc.why {
			t.Errorf("%+v: %d %q", tc.w, busy, why)
		}
	}
}
