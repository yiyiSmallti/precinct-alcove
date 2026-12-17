package connectors

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Turn is the only capability granted to a bot. There is no "send to
// arbitrary channel" operation and no access to platform credentials.
type Turn struct {
	Bot, Session, MessageID, Text string
	Owner                         bool
	Ask                           func(ctx context.Context, prompt string, approval bool, valid func(string) bool) (string, error)
}
type message struct {
	ID             string `json:"id"`
	Sender         string `json:"sender"`
	Chat           string `json:"chat"`
	Thread         string `json:"thread"`
	Text           string `json:"text"`
	account, reply string
	topic          bool
}
type pending struct {
	session  string
	approval bool
	valid    func(string) bool
	answer   chan string
}
type link struct {
	ctx      context.Context
	stop     context.CancelFunc
	cfg      Config
	keys     Keys
	manager  *Manager
	state    atomic.Value
	base     string
	client   *http.Client
	mu       sync.Mutex
	seen     map[string]time.Time
	rates    map[string][]time.Time
	queues   map[string]chan message
	waiting  map[string]*pending
	aliases  map[string]string
	sendMu   sync.Mutex
	nextSend time.Time
	send     func(context.Context, message, string) error
}

func newLink(ctx context.Context, c Config, m *Manager) *link {
	l := &link{ctx: ctx, manager: m, cfg: c, seen: map[string]time.Time{}, rates: map[string][]time.Time{}, queues: map[string]chan message{}, waiting: map[string]*pending{}, aliases: map[string]string{},
		client: &http.Client{Timeout: 45 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
	l.status("正在连接")
	switch c.Platform {
	case Telegram:
		l.base = "https://api.telegram.org"
		l.send = l.sendTelegram
	case Slack:
		l.base = "https://slack.com/api"
		l.send = l.sendSlack
	case Discord:
		l.base = "https://discord.com/api/v10"
		l.send = l.sendDiscord
	case Feishu:
		l.base = "https://open.feishu.cn"
		l.send = l.sendFeishu
	case Webhook:
		l.send = l.sendHook
	}
	return l
}
func (l *link) status(s string) { l.state.Store(s) }
func digest(parts ...string) string {
	b, _ := json.Marshal(parts)
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:16])
}
func (l *link) session(m message) string {
	return "connector-" + digest(l.cfg.Platform, l.cfg.Bot, l.cfg.Owner, m.account, m.Chat, m.Thread, m.Sender)
}

// Replies in a group may reference a bot post instead of the original root.
func (l *link) alias(m message, id string) {
	if id == "" || m.Thread == "" {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if len(l.aliases) >= 4096 {
		clear(l.aliases)
	}
	l.aliases[digest(m.account, m.Chat, id)] = m.Thread
}
func (l *link) resolve(m message, id string) string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.aliases[digest(m.account, m.Chat, id)]
}
func (l *link) receive(m message) int {
	m.Text = strings.TrimSpace(m.Text)
	if m.ID == "" || m.Chat == "" || m.Sender == "" || m.Text == "" || len(m.Text) > 32000 {
		return http.StatusBadRequest
	}
	if m.Sender != l.cfg.Owner && !slices.Contains(l.cfg.Allow, m.Sender) {
		return http.StatusForbidden
	}
	session := l.session(m)
	key := digest(m.account, m.Chat, m.ID)
	now := time.Now()
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.ctx.Err() != nil {
		return http.StatusServiceUnavailable
	}
	if _, ok := l.seen[key]; ok {
		return http.StatusOK
	}
	recent := l.rates[m.Sender]
	for len(recent) > 0 && now.Sub(recent[0]) >= time.Minute {
		recent = recent[1:]
	}
	if len(recent) >= 20 {
		return http.StatusTooManyRequests
	}
	l.rates[m.Sender] = append(recent, now)
	if len(l.seen) >= 4096 {
		for id, t := range l.seen {
			if now.Sub(t) > time.Hour {
				delete(l.seen, id)
			}
		}
		if len(l.seen) >= 4096 {
			return http.StatusTooManyRequests
		}
	}
	// Control replies bypass the per-thread queue while the model is waiting.
	fields := strings.Fields(m.Text)
	// Slack and Discord intercept slash commands. Accept the same
	// control syntax with a hash prefix in their message composers.
	cmd := fields[0]
	if strings.HasPrefix(cmd, "#") {
		cmd = "/" + cmd[1:]
	}
	if cmd == "/允许" || cmd == "/拒绝" || cmd == "/回答" {
		if len(fields) < 2 {
			return http.StatusBadRequest
		}
		p := l.waiting[fields[1]]
		if p == nil || p.session != session || p.approval != (cmd != "/回答") {
			return http.StatusConflict
		}
		v := strings.TrimPrefix(cmd, "/")
		if p.approval {
			if m.Sender != l.cfg.Owner || len(fields) != 2 {
				return http.StatusForbidden
			}
		} else {
			v = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(strings.TrimPrefix(m.Text, fields[0])), fields[1]))
		}
		if v == "" || !p.valid(v) {
			return http.StatusBadRequest
		}
		delete(l.waiting, fields[1])
		p.answer <- v
	} else {
		q := l.queues[session]
		if q == nil {
			if len(l.queues) >= 16 {
				return http.StatusTooManyRequests
			}
			q = make(chan message, 8)
			l.queues[session] = q
			go l.drain(session, q)
		}
		select {
		case q <- m:
		default:
			return http.StatusTooManyRequests
		}
	}
	l.seen[key] = now
	return http.StatusAccepted
}
func (l *link) drain(session string, q chan message) {
	for {
		m := <-q
		if l.ctx.Err() == nil {
			l.process(session, m)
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
func (l *link) process(session string, m message) {
	ctx, cancel := context.WithTimeout(l.ctx, 30*time.Minute)
	defer cancel()
	t := Turn{Bot: l.cfg.Bot, Session: session, MessageID: digest(session, m.ID), Text: m.Text, Owner: m.Sender == l.cfg.Owner}
	t.Ask = func(call context.Context, prompt string, approval bool, valid func(string) bool) (string, error) {
		if approval && !t.Owner {
			return "", errors.New("仅本人可以审批")
		}
		id := make([]byte, 6)
		rand.Read(id)
		code := "c" + hex.EncodeToString(id)
		p := &pending{session: session, approval: approval, valid: valid, answer: make(chan string, 1)}
		l.mu.Lock()
		l.waiting[code] = p
		l.mu.Unlock()
		defer func() { l.mu.Lock(); delete(l.waiting, code); l.mu.Unlock() }()
		prefix := "/"
		if l.cfg.Platform == Slack || l.cfg.Platform == Discord {
			prefix = "#"
		}
		if m.Thread != "" {
			prompt += "\n请在当前话题内引用本条消息或 @机器人。"
		}
		if approval {
			prompt += "\n仅本次有效，回复 " + prefix + "允许 " + code + " 或 " + prefix + "拒绝 " + code
		} else {
			prompt += "\n回复 " + prefix + "回答 " + code + " 答案"
		}
		wait, stop := context.WithTimeout(ctx, 10*time.Minute)
		defer stop()
		unregister := context.AfterFunc(call, stop)
		defer unregister()
		if err := l.reply(wait, m, prompt); err != nil {
			return "", err
		}
		select {
		case v := <-p.answer:
			return v, nil
		case <-wait.Done():
			return "", wait.Err()
		}
	}
	text, err := l.manager.handle(ctx, t)
	if err != nil || strings.TrimSpace(text) == "" {
		text = "本轮未能完成，请在 Alcove 检查 Bot 和模型设置。"
	}
	if l.reply(l.ctx, m, text) != nil && l.ctx.Err() == nil {
		l.status("回复未送达或已拦截")
	}
}

var secretPattern = regexp.MustCompile(`(?i)(?:bearer\s+\S+|(?:api[_-]?key|password|secret|token|密码|密钥|令牌)\s*["']?\s*[:=：]\s*\S+|-----BEGIN [A-Z ]*PRIVATE KEY|\b(?:sk-|gh[pousr]_|xox[baprs]-|xapp-)[\w-]{8,})`)

func (l *link) reply(ctx context.Context, m message, text string) error {
	blocked := strings.Contains(text, l.keys.Token) || l.keys.Aux != "" && strings.Contains(text, l.keys.Aux) ||
		!l.cfg.AllowSensitive && (secretPattern.MatchString(text) || l.manager.sensitive != nil && l.manager.sensitive(text))
	if blocked {
		text = "回复含敏感内容，已拦截。"
	}
	l.sendMu.Lock()
	defer l.sendMu.Unlock()
	// Stay under platform message limits, including UTF-16 surrogate pairs.
	limit := 1800
	if l.cfg.Platform == Discord {
		limit = 950
	}
	if l.cfg.Platform == Webhook {
		limit = 64000
	}
	for parts := 0; len(text) > 0; parts++ {
		if parts >= 24 {
			return errors.New("回复过长")
		}
		chunk := text
		if r := []rune(text); len(r) > limit {
			chunk = string(r[:limit])
		}
		if d := time.Until(l.nextSend); d > 0 && !pause(ctx, d) {
			return ctx.Err()
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		l.nextSend = time.Now().Add(time.Second)
		if err := l.send(ctx, m, chunk); err != nil {
			return err
		}
		text = text[len(chunk):]
	}
	if blocked {
		return fmt.Errorf("敏感内容已拦截")
	}
	return nil
}
