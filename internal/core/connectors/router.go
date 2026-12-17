package connectors

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Turn is the only capability granted to a bot. There is no "send to
// arbitrary channel" operation and no access to platform credentials.
type Turn struct {
	Bot, Session, MessageID, Text string
	// Sender and Name are who wrote Text; Owner is whether that is the
	// person this device belongs to.
	Sender, Name string
	Owner        bool
	// Files came with the message. Past is what others said in the group
	// before it, and PastNote why that is not all; both are material.
	Files    []File
	Past     []Line
	PastNote string
	// Mixed says the session holds what other people of a group said or sent.
	Mixed bool
	// Ask puts a question or an approval in the thread and waits for it.
	Ask func(context.Context, Prompt) (Reply, error)
	// Follow has Manager.Report tell the thread how a task goes, also after
	// the turn; Tasks are those this session follows, oldest first.
	Follow func(task string)
	Tasks  func() []string
}

// Prompt is something the bot waits for a person to decide.
type Prompt struct {
	Title, Text string
	Options     []Option
	// Approval offers 允许 and 拒绝, for this once.
	Approval, Multi bool
}

type Option struct{ Label, Detail string }

// Reply is what the person chose, or wrote.
type Reply struct {
	Allowed  bool
	Selected []int
	Text     string
}

const (
	perMinute   = 20 // messages one person may send
	queueLength = 8  // messages waiting in one thread
	maxSessions = 32 // threads working at once
	turnLimit   = 4 * time.Hour
	askLimit    = 2 * time.Hour
	noticeEvery = time.Hour
)

// out is a message for the chat. Buttons carry the data press gets back.
type out struct {
	Text    string
	Buttons []choice
	// Markdown says Text is a bot's answer; everything else is our own plain
	// wording.
	Markdown bool
	// Key is the same for every try at the same message.
	Key string
}
type choice struct{ Label, Data, Look string } // Look: "", "primary" or "danger"

// platform is what differs between chat services.
type platform interface {
	// probe checks the credentials and names the account.
	probe() (string, error)
	// serve receives until the connection ends.
	serve() error
	post(context.Context, message, out) (string, error)
	// edit and remove change a message of ours; a platform that cannot
	// returns errNoEdit.
	edit(context.Context, message, string, out) error
	remove(context.Context, message, string) error
	limit() int // characters (UTF-16) of one message
}

var errNoEdit = errors.New("此平台不能修改消息")

type pending struct {
	prompt  Prompt
	session string
	chat    string
	owner   bool // asked in the owner's session
	answer  chan Reply
}

type turn struct {
	code    string // names it on its stop button
	chat    string
	owner   bool
	cancel  context.CancelFunc
	stopped atomic.Bool
}

type link struct {
	ctx     context.Context
	cancel  context.CancelFunc
	cfg     Config
	keys    Keys
	manager *Manager
	p       platform
	base    string
	http    atomic.Pointer[http.Client]
	proxy   ProxyFunc
	kick    chan struct{} // the outbox has something new
	up      time.Time     // since when serve receives; its goroutine's own
	pacing  pacer

	disk sync.Mutex // held while the state is written; taken before mu

	mu        sync.Mutex
	unsaved   bool // st changed since it was last written
	closed    bool // a successor may have read the file: write no more
	owner     string
	connected bool
	text      string // how the connection is
	trouble   string // the last answer that could not be delivered
	st        state
	rates     map[string][]time.Time
	notices   map[string]time.Time
	heard     map[string]time.Time // by session, up to when Past was given
	queues    map[string]chan message
	waiting   map[string]*pending
	turns     map[string]*turn // by session
}

func newLink(ctx context.Context, cancel context.CancelFunc, c Config, m *Manager) *link {
	l := &link{ctx: ctx, cancel: cancel, manager: m, cfg: c, owner: c.Owner, text: "正在连接",
		kick: make(chan struct{}, 1), rates: map[string][]time.Time{}, notices: map[string]time.Time{}, heard: map[string]time.Time{},
		queues: map[string]chan message{}, waiting: map[string]*pending{}, turns: map[string]*turn{}}
	l.pacing.gap = m.gap
	l.st.init()
	switch c.Platform {
	case Telegram:
		l.base, l.p = "https://api.telegram.org", &telegram{link: l}
	case Slack:
		l.base, l.p = "https://slack.com/api", &slack{link: l}
	case Discord:
		l.base, l.p = "https://discord.com/api/v10", &discord{link: l}
	case Feishu:
		l.base, l.p = "https://open.feishu.cn", &feishu{link: l}
		if c.Lark {
			l.base = "https://open.larksuite.com"
		}
	case Webhook:
		l.p = &webhook{link: l}
	}
	if b := m.bases[c.Platform]; b != "" {
		l.base = b
	}
	return l
}

// stop ends the link. Once it returns the link's state is on disk and the
// link writes no more.
func (l *link) stop() {
	l.mu.Lock()
	l.cancel()
	l.mu.Unlock()
	l.save()
	l.disk.Lock()
	defer l.disk.Unlock()
	l.mu.Lock()
	defer l.mu.Unlock()
	l.closed = true
}

func (l *link) status(connected bool, text string) {
	l.mu.Lock()
	same := l.connected == connected && l.text == text
	l.connected, l.text = connected, text
	l.mu.Unlock()
	if !same && l.ctx.Err() == nil {
		l.manager.changed()
	}
}

func (l *link) snapshot() Status {
	l.mu.Lock()
	defer l.mu.Unlock()
	s := Status{Connected: l.connected, Text: l.text, Owner: l.owner}
	if l.trouble != "" {
		s.Text += "。" + l.trouble
	}
	for _, p := range l.st.People {
		if l.role(p.ID) == "" {
			s.People = append(s.People, p)
		}
	}
	return s
}

func digest(parts ...string) string {
	b, _ := json.Marshal(parts)
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:16])
}

// role is "owner", "member" or "" for someone who may not use the bot; l.mu
// is held.
func (l *link) role(sender string) string {
	switch {
	case sender == "" || l.owner == "":
		return ""
	case sender == l.owner:
		return "owner"
	case slices.Contains(l.cfg.Allow, sender):
		return "member"
	}
	return ""
}

func (l *link) allowed(sender string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.role(sender) != ""
}

// session is the bot session of a thread. Members talk to one of their own in
// the same thread: the owner's session may read this computer's files, and
// nothing another person wrote should be standing in it. A connection that
// changes hands starts over for the same reason. l.mu is held.
func (l *link) session(m message, role string) string {
	return "connector-" + digest(l.cfg.ID, l.cfg.Bot, l.owner, m.Account, m.Chat, m.Thread, role)
}

var textVerdict = regexp.MustCompile(`^(允许|拒绝)\s*([0-9a-f]{4})$`)

// receive takes one message addressed to the bot. The result is an HTTP
// status, which is also what the webhook answers.
func (l *link) receive(m message) int {
	m.Text = strings.TrimSpace(m.Text)
	if m.ID == "" || m.Chat == "" || m.Sender == "" || m.Text == "" && !m.Files || len(m.Text) > 32000 {
		return http.StatusBadRequest
	}
	key := digest(m.Account, m.Chat, m.ID)
	now := time.Now()
	defer l.save() // after l.mu is released, before the platform is answered
	l.mu.Lock()
	if l.ctx.Err() != nil {
		l.mu.Unlock()
		return http.StatusServiceUnavailable
	}
	if _, ok := l.st.Seen[key]; ok {
		l.mu.Unlock()
		return http.StatusOK
	}
	role := l.role(m.Sender)
	if role == "" {
		unclaimed := l.owner == ""
		l.st.Seen[key] = now
		if !unclaimed {
			l.met(Person{m.Sender, m.Name})
		}
		l.persist()
		l.mu.Unlock()
		if unclaimed {
			l.pair(m)
		} else {
			l.manager.changed()
			l.turnAway(m, now)
		}
		return http.StatusForbidden
	}
	defer l.mu.Unlock()
	recent := l.rates[m.Sender]
	for len(recent) > 0 && now.Sub(recent[0]) >= time.Minute {
		recent = recent[1:]
	}
	if len(recent) >= perMinute {
		l.rates[m.Sender] = recent
		l.notice(m, "rate", "消息太快了，请过一分钟再发。", time.Minute, now)
		return http.StatusTooManyRequests
	}
	l.rates[m.Sender] = append(recent, now)

	code := l.accept(m, role)
	if code != http.StatusTooManyRequests {
		l.st.Seen[key] = now
		l.persist()
	}
	return code
}

// accept decides what an allowed message does; l.mu is held.
func (l *link) accept(m message, role string) int {
	session := l.session(m, role)
	if m.Text == "停止" || strings.EqualFold(m.Text, "/stop") {
		t := l.turns[session]
		if t == nil {
			l.send(m, "现在没有正在处理的任务。")
			return http.StatusAccepted
		}
		t.stopped.Store(true)
		t.cancel()
		return http.StatusAccepted
	}
	if v := textVerdict.FindStringSubmatch(m.Text); v != nil {
		p := l.waiting[v[2]]
		if p == nil || p.session != session || !p.prompt.Approval {
			l.send(m, "这个审批已经处理过或已失效。")
			return http.StatusConflict
		}
		delete(l.waiting, v[2])
		p.answer <- Reply{Allowed: v[1] == "允许", Text: v[1]}
		return http.StatusAccepted
	}
	if m.Text == "" && !l.readable(m) {
		l.send(m, "这条消息里没有能读的内容。能读的是"+l.kinds())
		return http.StatusAccepted
	}
	// What is written while the bot waits for an answer is the answer.
	for code, p := range l.waiting {
		if p.session == session && !p.prompt.Approval {
			if m.Text == "" {
				l.send(m, "Bot 在等你的回答，请先用文字回复，再发文件。")
				return http.StatusAccepted
			}
			if len(m.attach) > 0 {
				l.send(m, "这条消息当作回答收下了，附件没有传给 Bot。")
			}
			delete(l.waiting, code)
			p.answer <- parseReply(p.prompt, m.Text)
			return http.StatusAccepted
		}
	}
	if m.Files && (!l.cfg.ReadFiles || len(m.attach) == 0) {
		m.Text += "\n（这条消息还带了附件，附件没有传过来。）"
	}
	q := l.queues[session]
	if q == nil {
		if len(l.queues) >= maxSessions {
			l.notice(m, "busy", "同时处理的对话太多了，请稍后再发。", time.Minute, time.Now())
			return http.StatusTooManyRequests
		}
		q = make(chan message, queueLength)
		l.queues[session] = q
		go l.drain(session, role == "owner", q)
	}
	select {
	case q <- m:
	default:
		l.notice(m, "busy", "前面的消息还没处理完，请稍后再发。", time.Minute, time.Now())
		return http.StatusTooManyRequests
	}
	l.st.Open[digest(session, m.ID)] = m
	return http.StatusAccepted
}

// kinds names what the bot can read here.
func (l *link) kinds() string {
	if !l.cfg.ReadFiles {
		return "文字，这个连接没有打开读附件。"
	}
	return "文字、图片、PDF 和文本文件。"
}

// parseReply reads a written answer: option numbers, an option's own words,
// or an answer of the person's own.
func parseReply(p Prompt, text string) Reply {
	r := Reply{Text: text}
	for _, part := range strings.FieldsFunc(text, func(c rune) bool { return strings.ContainsRune(",，、 ", c) }) {
		n, err := strconv.Atoi(part)
		if err != nil || n < 1 || n > len(p.Options) || slices.Contains(r.Selected, n-1) {
			r.Selected = nil
			break
		}
		r.Selected = append(r.Selected, n-1)
	}
	if len(r.Selected) > 1 && !p.Multi {
		r.Selected = nil
	}
	if r.Selected == nil {
		for i, o := range p.Options {
			if o.Label == text {
				r.Selected = []int{i}
			}
		}
	}
	return r
}

// press is a click on one of our buttons. It returns what to tell whoever
// clicked; ok is false when nothing came of it.
func (l *link) press(sender, chat, data string) (say string, ok bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	kind, rest, _ := strings.Cut(data, ":")
	code, index, _ := strings.Cut(rest, ":")
	role := l.role(sender)
	may := func(owners bool) bool { return role == "owner" || role == "member" && !owners }
	switch kind {
	case "s":
		for _, t := range l.turns {
			if t.chat != chat || t.code != code {
				continue
			}
			if !may(t.owner) {
				return "只有本人可以停止。", false
			}
			t.stopped.Store(true)
			t.cancel()
			return "正在停止…", true
		}
		return "这一轮已经结束。", false
	case "a":
		p := l.waiting[code]
		if p == nil || p.chat != chat {
			return "已经处理过或已失效。", false
		}
		if !may(p.owner) || p.prompt.Approval && role != "owner" {
			return "只有本人可以操作。", false
		}
		n, err := strconv.Atoi(index)
		if err != nil || n < 0 {
			return "选项无效。", false
		}
		var r Reply
		if p.prompt.Approval {
			r = Reply{Allowed: n == 0}
		} else if n < len(p.prompt.Options) {
			r = Reply{Selected: []int{n}}
		} else {
			return "选项无效。", false
		}
		delete(l.waiting, code)
		p.answer <- r
		return "已收到。", true
	}
	return "选项无效。", false
}

// pair lets the sender of the pairing code own the connection.
func (l *link) pair(m message) {
	if !m.Direct || !l.manager.pairs(l.cfg.ID, m.Text) {
		return
	}
	text := "绑定成功。现在只有你能使用这个 Bot，直接发消息就行。"
	if err := l.manager.claim(l, Person{m.Sender, m.Name}); err != nil {
		text = "绑定没有保存，请在 Alcove 的设置里重试。"
	}
	l.mu.Lock()
	l.send(m, text)
	l.mu.Unlock()
	l.manager.changed()
}

// turnAway tells someone who may not use the bot, once an hour. The id is
// there to be passed on to the owner.
func (l *link) turnAway(m message, now time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.notice(m, "away", "这个 Bot 只对本人和白名单成员开放。需要使用时，请把你的用户 ID 发给 Bot 的主人："+m.Sender, noticeEvery, now)
}

// notice sends text unless the same kind went to the same person in the same
// chat within every; l.mu is held.
func (l *link) notice(m message, kind, text string, every time.Duration, now time.Time) {
	if l.cfg.Platform == Webhook {
		return // the HTTP status has said it
	}
	for k, at := range l.notices {
		if now.Sub(at) >= noticeEvery {
			delete(l.notices, k)
		}
	}
	key := digest(kind, m.Chat, m.Sender)
	if at, ok := l.notices[key]; ok && now.Sub(at) < every || len(l.notices) >= 500 {
		return
	}
	l.notices[key] = now
	l.send(m, text)
}

// send posts a short line of our own, without holding up the caller.
func (l *link) send(m message, text string) {
	go func() {
		ctx, cancel := context.WithTimeout(l.ctx, time.Minute)
		defer cancel()
		_, _ = l.post(ctx, m, out{Text: text})
	}()
}

func (l *link) drain(session string, owner bool, q chan message) {
	for {
		m := <-q
		if l.ctx.Err() == nil {
			l.process(session, owner, m)
		}
		l.mu.Lock()
		if len(q) == 0 {
			delete(l.queues, session)
			l.mu.Unlock()
			return
		}
		l.mu.Unlock()
	}
}

func (l *link) process(session string, owner bool, m message) {
	ctx, cancel := context.WithTimeout(l.ctx, turnLimit)
	defer cancel()
	t := &turn{code: digest("stop", session)[:16], chat: m.Chat, owner: owner, cancel: cancel}
	l.mu.Lock()
	l.turns[session] = t
	l.mu.Unlock()
	done := make(chan struct{})
	shown := make(chan struct{})
	go func() { defer close(shown); l.working(t.code, m, done) }()

	files, past, note := l.material(ctx, session, m)
	l.mu.Lock()
	_, mixed := l.st.Mixed[session]
	l.mu.Unlock()
	text, err := l.manager.handle(ctx, Turn{Bot: l.cfg.Bot, Session: session, MessageID: digest(session, m.ID), Text: m.Text,
		Sender: m.Sender, Name: m.Name, Owner: owner, Files: files, Past: past, PastNote: note, Mixed: mixed,
		Ask:    func(call context.Context, p Prompt) (Reply, error) { return l.ask(ctx, call, session, owner, m, p) },
		Follow: func(id string) { l.follow(id, session, m) },
		Tasks:  func() []string { return l.following(session) }})
	l.mu.Lock()
	delete(l.turns, session)
	l.mu.Unlock()
	close(done)
	<-shown
	if l.ctx.Err() != nil {
		return // the next start says the turn was cut
	}
	switch {
	case t.stopped.Load():
		text = "已停止。"
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		text = "这一轮用时太长，已停止。"
	case err != nil:
		text = "本轮未能完成：" + err.Error()
	case strings.TrimSpace(text) == "":
		text = "本轮已完成，没有文字回复。"
	}
	l.deliver(session, m, text)
}

// working shows that the bot is on it, with a way to stop it. A quick answer
// needs neither.
func (l *link) working(code string, m message, done chan struct{}) {
	wait := time.NewTimer(1500 * time.Millisecond)
	defer wait.Stop()
	select {
	case <-done:
		return
	case <-wait.C:
	}
	if l.cfg.Platform == Webhook {
		return
	}
	id, err := l.post(l.ctx, m, out{Text: "正在处理…", Buttons: []choice{{"停止", "s:" + code, ""}}})
	<-done
	if err == nil && id != "" {
		_ = l.p.remove(l.ctx, m, id)
	}
}

// ask shows p in the thread of m and waits for an answer from someone allowed
// to give it. ctx is the turn's, call the model's own request.
func (l *link) ask(ctx, call context.Context, session string, owner bool, m message, p Prompt) (Reply, error) {
	if p.Approval && !owner {
		return Reply{}, errors.New("仅本人可以审批")
	}
	wait, stop := context.WithTimeout(ctx, askLimit)
	defer stop()
	defer context.AfterFunc(call, stop)()

	body := strings.TrimSpace(strings.TrimSpace(p.Title) + "\n\n" + strings.TrimSpace(p.Text))
	for i, o := range p.Options {
		body += "\n" + strings.TrimSpace(strconv.Itoa(i+1)+". "+o.Label+" "+o.Detail)
	}
	if text, blocked := l.guard(body); blocked {
		l.mu.Lock()
		l.send(m, "Bot 有一个请求含疑似敏感内容，没有发到这里，已按拒绝处理。")
		l.mu.Unlock()
		return Reply{}, errors.New(text)
	}
	entry := &pending{prompt: p, session: session, chat: m.Chat, owner: owner, answer: make(chan Reply, 1)}
	l.mu.Lock()
	code := ""
	for code == "" || l.waiting[code] != nil {
		b := make([]byte, 2)
		rand.Read(b)
		code = hex.EncodeToString(b)
	}
	l.waiting[code] = entry
	l.mu.Unlock()
	defer func() { l.mu.Lock(); delete(l.waiting, code); l.mu.Unlock() }()

	at := ""
	if !m.Direct {
		at = "@ 机器人并"
	}
	o := out{Key: digest("ask", code, session)}
	var hint string
	switch {
	case p.Approval:
		o.Buttons = []choice{{"允许", "a:" + code + ":0", "primary"}, {"拒绝", "a:" + code + ":1", "danger"}}
		if l.cfg.Platform != Webhook {
			at = "按钮没反应时，" + at
		}
		hint = "仅本次有效。" + at + "回复「允许 " + code + "」或「拒绝 " + code + "」。"
	case p.Multi:
		hint = "可多选，" + at + "回复序号，用逗号分隔。也可以直接写别的答案。"
	case len(p.Options) > 0:
		for i, x := range p.Options {
			if i == 20 {
				break
			}
			o.Buttons = append(o.Buttons, choice{x.Label, "a:" + code + ":" + strconv.Itoa(i), ""})
		}
		hint = "点按钮，或" + at + "回复序号。也可以直接写别的答案。"
		if l.cfg.Platform == Webhook {
			hint = "回复序号。也可以直接写别的答案。"
		}
	default:
		hint = "请" + at + "直接回复。"
	}
	// All but the last part of a long request go ahead of the buttons.
	parts := split(body, l.p.limit()-200)
	if len(parts) > 8 {
		return Reply{}, errors.New("内容太长，无法在聊天里确认")
	}
	for _, part := range parts[:len(parts)-1] {
		if _, err := l.post(wait, m, out{Text: part}); err != nil {
			return Reply{}, err
		}
	}
	last := parts[len(parts)-1]
	o.Text = last + "\n\n" + hint
	id, err := l.post(wait, m, o)
	if err != nil {
		return Reply{}, err
	}
	var r Reply
	result := "已失效。"
	select {
	case r = <-entry.answer:
		result = "✓ " + outcome(p, r)
	case <-wait.Done():
		err = wait.Err()
	}
	if l.ctx.Err() == nil && id != "" {
		edit, cancel := context.WithTimeout(l.ctx, 20*time.Second)
		defer cancel()
		_ = l.p.edit(edit, m, id, out{Text: last + "\n\n" + result})
	}
	return r, err
}

func outcome(p Prompt, r Reply) string {
	if p.Approval {
		if r.Allowed {
			return "已允许这一次"
		}
		return "已拒绝"
	}
	var picked []string
	for _, i := range r.Selected {
		picked = append(picked, p.Options[i].Label)
	}
	if len(picked) == 0 {
		return "已回答"
	}
	return "已选择：" + strings.Join(picked, "、")
}
