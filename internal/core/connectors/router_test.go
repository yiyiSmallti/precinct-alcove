package connectors

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/credentials"
)

const testToken = "test-long-secret-123"

// fakePlatform keeps what would have gone to a chat.
type fakePlatform struct {
	mu      sync.Mutex
	sent    chan out
	edits   chan out
	removed []string
	fails   []error // what the next posts answer
	n       int
}

func (f *fakePlatform) probe() (string, error) { return "fake", nil }
func (f *fakePlatform) serve() error           { return nil }
func (f *fakePlatform) limit() int             { return 1000 }
func (f *fakePlatform) post(_ context.Context, _ message, o out) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.fails) > 0 {
		err := f.fails[0]
		f.fails = f.fails[1:]
		if err != nil {
			return "", err
		}
	}
	f.n++
	f.sent <- o
	return "out-" + strconv.Itoa(f.n), nil
}
func (f *fakePlatform) edit(_ context.Context, _ message, _ string, o out) error {
	f.edits <- o
	return nil
}
func (f *fakePlatform) remove(_ context.Context, _ message, id string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.removed = append(f.removed, id)
	return nil
}

func testManager(t *testing.T, h Handler) *Manager {
	t.Helper()
	m := New(t.TempDir(), &credentials.MemorySecrets{}, h, nil)
	m.gap = time.Millisecond
	ctx, cancel := context.WithCancel(context.Background())
	m.Start(ctx)
	t.Cleanup(func() { m.Close(); cancel() })
	return m
}

// testLink is a running connection whose platform is fake.
func testLink(t *testing.T, m *Manager, c Config) (*link, *fakePlatform) {
	t.Helper()
	if c.Platform == "" {
		c.Platform = Telegram
	}
	c.Bot, c.Enabled = "index", true
	if c.ID == "" {
		c.ID = "c-0123456789ab"
	}
	if err := m.write(c); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(m.ctx)
	l := newLink(ctx, cancel, c, m)
	f := &fakePlatform{sent: make(chan out, 64), edits: make(chan out, 64)}
	l.p = f
	l.load()
	m.mu.Lock()
	m.running[c.ID] = l
	m.mu.Unlock()
	l.resume()
	go l.outgoing()
	return l, f
}

func await[T any](t *testing.T, ch <-chan T) T {
	t.Helper()
	select {
	case v := <-ch:
		return v
	case <-time.After(20 * time.Second):
		t.Fatal("nothing came")
		panic("unreachable")
	}
}

func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(20 * time.Second); !ok(); time.Sleep(2 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("never: " + what)
		}
	}
}

func verdictCode(t *testing.T, text string) string {
	t.Helper()
	v := regexp.MustCompile(`允许 ([0-9a-f]{4})`).FindStringSubmatch(text)
	if v == nil {
		t.Fatalf("no code in %q", text)
	}
	return v[1]
}

func TestApprovalBelongsToOwnerAndThread(t *testing.T) {
	calls := make(chan Turn, 8)
	m := testManager(t, func(ctx context.Context, turn Turn) (string, error) {
		calls <- turn
		if strings.Contains(turn.Text, "ask") {
			r, err := turn.Ask(ctx, Prompt{Title: "bash", Text: "rm x", Approval: true})
			if err != nil {
				return "refused: " + err.Error(), nil
			}
			return "allowed=" + strconv.FormatBool(r.Allowed), nil
		}
		return "done", nil
	})
	l, f := testLink(t, m, Config{Owner: "42", Allow: []string{"member"}})
	say := func(id, user, thread, text string, want int) {
		t.Helper()
		if got := l.receive(message{ID: id, Sender: user, Chat: "room", Thread: thread, Text: text}); got != want {
			t.Fatalf("%s: %d, want %d", id, got, want)
		}
	}
	say("1", "42", "a", "ask", 202)
	first := await(t, calls)
	say("1", "42", "a", "ask", 200) // delivered twice
	say("2", "42", "a", "second", 202)
	card := await(t, f.sent)
	if len(card.Buttons) != 2 || !strings.Contains(card.Text, "rm x") {
		t.Fatalf("%+v", card)
	}
	code := verdictCode(t, card.Text)
	for who, chat := range map[string]string{"member": "room", "stranger": "room", "42": "elsewhere"} {
		if _, ok := l.press(who, chat, card.Buttons[0].Data); ok {
			t.Fatalf("%s in %s approved", who, chat)
		}
	}
	say("3", "member", "a", "允许 "+code, 409)
	await(t, f.sent)
	say("4", "42", "b", "允许 "+code, 409)
	await(t, f.sent)
	if _, ok := l.press("42", "room", card.Buttons[0].Data); !ok {
		t.Fatal("the owner could not approve")
	}
	if _, ok := l.press("42", "room", card.Buttons[0].Data); ok {
		t.Fatal("approved twice")
	}
	if e := await(t, f.edits); len(e.Buttons) != 0 || !strings.Contains(e.Text, "已允许") {
		t.Fatalf("%+v", e)
	}
	if got := await(t, f.sent); got.Text != "allowed=true" {
		t.Fatalf("%+v", got)
	}
	if got := await(t, calls); got.Text != "second" || got.Session != first.Session {
		t.Fatalf("%+v", got)
	}
	await(t, f.sent)
	say("7", "42", "b", "third", 202)
	other := await(t, calls)
	say("8", "member", "a", "ask", 202)
	guest := await(t, calls)
	if other.Session == first.Session || guest.Session == first.Session || guest.Owner || !first.Owner {
		t.Fatal("sessions are not kept apart")
	}
	await(t, f.sent)
	if got := await(t, f.sent); !strings.HasPrefix(got.Text, "refused") {
		t.Fatalf("a member's turn asked for approval: %+v", got)
	}
}

func TestQuestionsAreAnsweredByButtonNumberOrWords(t *testing.T) {
	replies := make(chan Reply, 1)
	m := testManager(t, func(ctx context.Context, turn Turn) (string, error) {
		r, err := turn.Ask(ctx, Prompt{Title: "先跑哪组？", Options: []Option{{"单测", ""}, {"端到端", "慢"}}, Multi: turn.Text == "多选"})
		replies <- r
		return "ok", err
	})
	l, f := testLink(t, m, Config{Owner: "42"})
	n := 0
	ask := func(kind, answer string) Reply {
		t.Helper()
		n++
		l.receive(message{ID: "q" + strconv.Itoa(n), Sender: "42", Chat: "c", Direct: true, Text: kind})
		card := await(t, f.sent)
		if answer == "button" {
			if _, ok := l.press("42", "c", card.Buttons[1].Data); !ok {
				t.Fatal("button refused")
			}
		} else if code := l.receive(message{ID: "a" + strconv.Itoa(n), Sender: "42", Chat: "c", Direct: true, Text: answer}); code != 202 {
			t.Fatal(code)
		}
		r := await(t, replies)
		await(t, f.sent)
		return r
	}
	for _, c := range []struct {
		kind, answer string
		want         []int
	}{{"单选", "button", []int{1}}, {"单选", "2", []int{1}}, {"单选", "单测", []int{0}}, {"单选", "都不跑", nil}, {"单选", "1,2", nil}, {"多选", "2，1", []int{1, 0}}, {"多选", "3", nil}} {
		r := ask(c.kind, c.answer)
		got, _ := json.Marshal(r.Selected)
		want, _ := json.Marshal(c.want)
		if string(got) != string(want) || c.want == nil && r.Text != c.answer {
			t.Fatalf("%s %q: %+v", c.kind, c.answer, r)
		}
	}
}

func TestStrangersAreTurnedAwayOnceAndRemembered(t *testing.T) {
	m := testManager(t, func(context.Context, Turn) (string, error) { return "never", nil })
	l, f := testLink(t, m, Config{Owner: "42"})
	for i := range 3 {
		if code := l.receive(message{ID: strconv.Itoa(i), Sender: "99", Name: "小王", Chat: "room", Text: "hi"}); code != 403 {
			t.Fatal(code)
		}
	}
	if got := await(t, f.sent); !strings.Contains(got.Text, "99") {
		t.Fatalf("%+v", got)
	}
	select {
	case o := <-f.sent:
		t.Fatalf("told again: %+v", o)
	case <-time.After(50 * time.Millisecond):
	}
	if s := m.Status(l.cfg.ID); len(s.People) != 1 || s.People[0] != (Person{"99", "小王"}) || s.PairCode != "" {
		t.Fatalf("%+v", s)
	}
}

func TestPairingCodeClaimsTheBotOnce(t *testing.T) {
	m := testManager(t, func(context.Context, Turn) (string, error) { return "done", nil })
	l, f := testLink(t, m, Config{})
	code := m.Status(l.cfg.ID).PairCode
	if !regexp.MustCompile(`^配对 \d{6}$`).MatchString(code) || m.Status(l.cfg.ID).PairCode != code {
		t.Fatal(code)
	}
	n := 0
	say := func(user, text string, direct bool) {
		n++
		if got := l.receive(message{ID: strconv.Itoa(n), Sender: user, Chat: user, Text: text, Direct: direct}); got != 403 {
			t.Fatal(got)
		}
	}
	say("42", "hello", true)
	say("42", code, false) // in a group anyone could have read it
	say("13", "配对 1", true)
	if m.Status(l.cfg.ID).Owner != "" {
		t.Fatal("claimed without the code")
	}
	say("42", code, true)
	if got := await(t, f.sent); !strings.Contains(got.Text, "绑定成功") {
		t.Fatalf("%+v", got)
	}
	say("13", code, true)
	if c, err := m.Load(l.cfg.ID); err != nil || c.Owner != "42" {
		t.Fatal(c, err)
	}
	if got := l.receive(message{ID: "x", Sender: "42", Chat: "42", Text: "hi", Direct: true}); got != 202 {
		t.Fatal(got)
	}

	var p pairing
	now := time.Now()
	live := p.current(now)
	for range pairingTries {
		p.check("配对 1", now)
	}
	if p.check(live, now) {
		t.Fatal("guessing is not limited")
	}
	if !p.check(p.current(now.Add(2*time.Hour)), now.Add(2*time.Hour)) {
		t.Fatal("the limit never ends")
	}
}

func TestSecretsStayHome(t *testing.T) {
	m := testManager(t, nil)
	l, f := testLink(t, m, Config{Owner: "42"})
	m.tokens.Store(testToken, true)
	secret := []string{"api_key: unintended", "密码：hunter2000", "Authorization: Bearer abcdef123456", `"password":"hunter2000"`, "用 sk-abcdefgh1234 连接", "x " + testToken}
	for i, text := range secret {
		l.deliver("s", message{ID: strconv.Itoa(i), Chat: "c"}, text)
		if got := await(t, f.sent); got.Text != blockedText {
			t.Fatalf("%q went out as %q", text, got.Text)
		}
	}
	raw, _ := os.ReadFile(m.statePath(l.cfg.ID))
	if strings.Contains(string(raw), "unintended") || strings.Contains(string(raw), testToken) {
		t.Fatal("the outbox file holds a secret")
	}
	for _, text := range []string{"token 用完了，换一个模型。", "密码：请在设置里改", "interface X { token: string; password?: string }"} {
		if _, blocked := l.guard(text); blocked {
			t.Errorf("ordinary words blocked: %q", text)
		}
	}
	l.cfg.AllowSensitive = true
	if _, blocked := l.guard(secret[0]); blocked {
		t.Fatal("the switch does nothing")
	}
	if _, blocked := l.guard(testToken); !blocked {
		t.Fatal("the connection's own token went out")
	}
}

func TestApprovalWithSecretIsRefused(t *testing.T) {
	m := testManager(t, func(ctx context.Context, turn Turn) (string, error) {
		_, err := turn.Ask(ctx, Prompt{Title: "bash", Text: "curl -H 'token: abcdef123456'", Approval: true})
		if err == nil {
			return "approved", nil
		}
		return "refused", nil
	})
	l, f := testLink(t, m, Config{Owner: "42"})
	l.receive(message{ID: "1", Sender: "42", Chat: "c", Text: "go"})
	got := await(t, f.sent).Text + await(t, f.sent).Text
	if !strings.Contains(got, "refused") || strings.Contains(got, "abcdef") {
		t.Fatal(got)
	}
}

func TestRateQueueAndStop(t *testing.T) {
	started := make(chan struct{}, 64)
	m := testManager(t, func(ctx context.Context, turn Turn) (string, error) {
		started <- struct{}{}
		if turn.Text == "long" {
			<-ctx.Done()
			return "", ctx.Err()
		}
		return "done", nil
	})
	l, f := testLink(t, m, Config{Owner: "42"})
	say := func(id, text string) int {
		return l.receive(message{ID: id, Sender: "42", Chat: "c", Text: text})
	}
	say("0", "long")
	await(t, started)
	working := await(t, f.sent)
	if len(working.Buttons) != 1 {
		t.Fatalf("%+v", working)
	}
	for i := 1; i <= queueLength; i++ {
		if code := say(strconv.Itoa(i), "x"); code != 202 {
			t.Fatal(i, code)
		}
	}
	if code := say("full", "x"); code != 429 {
		t.Fatal(code)
	}
	await(t, f.sent)
	if _, ok := l.press("99", "c", working.Buttons[0].Data); ok {
		t.Fatal("a stranger stopped it")
	}
	if code := say("stop", "停止"); code != 202 {
		t.Fatal(code)
	}
	if got := await(t, f.sent); got.Text != "已停止。" {
		t.Fatalf("%+v", got)
	}
	for range queueLength {
		await(t, f.sent)
	}
	f.mu.Lock()
	removed := len(f.removed)
	f.mu.Unlock()
	if removed != 1 {
		t.Fatal("the working note stayed")
	}
	code := 0
	for i := 0; i < perMinute; i++ {
		code = say("r"+strconv.Itoa(i), "停止")
	}
	if code != http.StatusTooManyRequests {
		t.Fatal("no rate limit:", code)
	}
}

func TestAnswersSurviveFailuresAndRestarts(t *testing.T) {
	started := make(chan struct{}, 1)
	m := testManager(t, func(ctx context.Context, turn Turn) (string, error) {
		if turn.Text == "long" {
			started <- struct{}{}
			<-ctx.Done()
			return "", ctx.Err()
		}
		return strings.Repeat("一行文字\n", 400), nil
	})
	l, f := testLink(t, m, Config{Owner: "42"})
	f.fails = []error{nil, fail(temporary, "断网")}
	l.receive(message{ID: "1", Sender: "42", Chat: "c", Thread: "root", Text: "go"})
	parts := []string{}
	for range split(strings.Repeat("一行文字\n", 400), 1000) {
		parts = append(parts, await(t, f.sent).Text)
	}
	if strings.Count(strings.Join(parts, ""), "一行文字") != 400 {
		t.Fatal("a part was lost or sent twice")
	}
	eventually(t, "the outbox empties", func() bool { l.mu.Lock(); defer l.mu.Unlock(); return len(l.st.Outbox) == 0 && l.trouble == "" })

	f.fails = []error{fail(refused, "没有权限")}
	l.deliver("s", message{ID: "2", Chat: "c"}, "gone")
	eventually(t, "the refusal shows", func() bool { return strings.Contains(m.Status(l.cfg.ID).Text, "没有权限") })

	l.receive(message{ID: "3", Sender: "42", Chat: "c", Thread: "root", Text: "long"})
	await(t, started)
	l.stop()
	next, nf := testLink(t, m, Config{Owner: "42"})
	if got := await(t, nf.sent); !strings.Contains(got.Text, "重新发送") || !strings.Contains(got.Text, "long") {
		t.Fatalf("%+v", got)
	}
	if next.bound("", "c", "out-1") != "root" {
		t.Fatal("the thread was forgotten")
	}
	if code := next.receive(message{ID: "3", Sender: "42", Chat: "c", Thread: "root", Text: "long"}); code != 200 {
		t.Fatal("a redelivered message ran again", code)
	}
}

func TestHandlerErrorIsTold(t *testing.T) {
	m := testManager(t, func(context.Context, Turn) (string, error) { return "", errors.New("Bot 没有正常结束") })
	l, f := testLink(t, m, Config{Owner: "42"})
	l.receive(message{ID: "1", Sender: "42", Chat: "c", Text: "go"})
	if got := await(t, f.sent); !strings.Contains(got.Text, "没有正常结束") {
		t.Fatalf("%+v", got)
	}
}

func TestSaveValidatesPreservesAndSeparatesKeys(t *testing.T) {
	m := testManager(t, nil)
	m.bases = map[string]string{Slack: "http://127.0.0.1:1"}
	keys := Keys{Token: testToken, Aux: "xapp-app-secret"}
	c, err := m.Save(Config{Platform: Slack, Bot: "index", Owner: "42", Enabled: true}, keys)
	if err != nil || !connectionID.MatchString(c.ID) {
		t.Fatal(c, err)
	}
	path := m.path(c.ID)
	raw, _ := os.ReadFile(path)
	if strings.Contains(string(raw), "secret") {
		t.Fatal("a credential is in the settings file")
	}
	var fields map[string]any
	_ = json.Unmarshal(raw, &fields)
	fields["future"] = 3
	raw, _ = json.Marshal(fields)
	if err = os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err = m.Save(Config{Platform: Slack, Bot: "index", Owner: "7", Enabled: true}, keys); err == nil {
		t.Fatal("one account, two connections")
	}
	c.Allow = []string{"8"}
	if c, err = m.Save(c, Keys{}); err != nil { // blank keeps the saved keys
		t.Fatal(err)
	}
	after, _ := os.ReadFile(path)
	bak, _ := os.ReadFile(path + ".bak")
	if !strings.Contains(string(after), "future") || string(bak) != string(raw) {
		t.Fatal(string(after), string(bak))
	}
	for _, bad := range []Config{{ID: c.ID, Platform: Slack, Owner: "42", Enabled: true}, {ID: c.ID, Platform: Slack, Bot: "index", Owner: "小 王", Enabled: true},
		{ID: c.ID, Platform: Slack, Bot: "index", Allow: []string{"8"}, Enabled: true}, {ID: c.ID, Platform: Telegram, Bot: "index", Enabled: true},
		{ID: "../x", Platform: Slack, Bot: "index", Enabled: true}, {Platform: Webhook, Bot: "index", Enabled: true, Port: 20000}} {
		if _, err := m.Save(bad, Keys{}); err == nil {
			t.Errorf("saved %+v", bad)
		}
	}
	off, err := m.Save(Config{ID: c.ID, Platform: Slack}, Keys{})
	if err != nil || off.Enabled || off.Owner != "42" || m.Status(c.ID).Text != "未启用" {
		t.Fatal(off, err)
	}
	if err = m.Remove(c.ID); err != nil {
		t.Fatal(err)
	}
	if _, err = m.secrets.Get(secretKey(c.ID)); !errors.Is(err, credentials.ErrNotFound) || len(m.List()) != 0 {
		t.Fatal("something is left", err)
	}
	if left, _ := os.ReadDir(m.dir); len(left) != 0 {
		t.Fatal(left)
	}
}

func TestSplitAndTelegramMarkup(t *testing.T) {
	long := "开头\n```go\n" + strings.Repeat("x := \"😀\"\n", 60) + "```\n结尾"
	var lines int
	for _, p := range split(long, 300) {
		n := 0
		for _, r := range p {
			n += width(r)
		}
		if n > 300 || strings.Count(p, "```")%2 != 0 {
			t.Fatalf("%d units: %q", n, p)
		}
		lines += strings.Count(p, "x :=")
	}
	if lines != 60 {
		t.Fatal(lines)
	}
	if got := strings.Join(split(strings.Repeat("a", 1000), 300), ""); len(got) != 1000 {
		t.Fatal(len(got))
	}
	for md, want := range map[string]string{
		"# 标题 **重**":                       "<b>标题 重</b>",
		"**粗** 和 *斜* 和 `a<b`":              "<b>粗</b> 和 <i>斜</i> 和 <code>a&lt;b</code>",
		"- 一\n- 二":                         "• 一\n• 二",
		"a < b & 2 * 3 * 4":                "a &lt; b &amp; 2 * 3 * 4",
		"[看](https://e.com/?a=1&b=2)":      `<a href="https://e.com/?a=1&amp;b=2">看</a>`,
		"[坏](javascript:alert)":            "[坏](javascript:alert)",
		"```go\nif a < b {}\n```":          `<pre><code class="language-go">if a &lt; b {}</code></pre>`,
		"> 引\n> 用\n后":                      "<blockquote>引\n用</blockquote>\n后",
		"snake_case_name 和 __init__.py 不变": "snake_case_name 和 __init__.py 不变",
	} {
		if got := telegramHTML(md); got != want {
			t.Errorf("%q\n got %q\nwant %q", md, got, want)
		}
	}
	if got := slackMarkdown("<!channel> <@U1> a<b"); strings.Contains(got, "<!") || strings.Contains(got, "<@") || !strings.Contains(got, "a<b") {
		t.Error(got)
	}
	if got := feishuMarkdown(`<at id=all></at>`); strings.Contains(got, "<at") || strings.Contains(got, "</at") {
		t.Error(got)
	}
}
