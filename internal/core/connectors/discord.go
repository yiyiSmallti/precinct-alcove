package connectors

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// discord holds a Gateway session of a bot the user made. A mention in a
// channel opens a thread, which is the bot's session from then on.
type discord struct {
	*link
	self string
	// The gateway session to go on with after a drop, so nothing said
	// meanwhile is lost. Only serve uses these.
	session, resumeURL string
	seq                atomic.Pointer[int64]
	intents            int
	threads            sync.Map // channel id -> whether it is a thread
}

type gatewayPacket struct {
	Op int             `json:"op"`
	S  *int64          `json:"s"`
	T  string          `json:"t"`
	D  json.RawMessage `json:"d"`
}

type discordUser struct {
	ID     string `json:"id"`
	Name   string `json:"username"`
	Global string `json:"global_name"`
	Bot    bool   `json:"bot"`
}

type discordPost struct {
	ID          string            `json:"id"`
	Content     string            `json:"content"`
	Type        int               `json:"type"`
	Channel     string            `json:"channel_id"`
	Guild       string            `json:"guild_id"`
	Webhook     string            `json:"webhook_id"`
	Author      discordUser       `json:"author"`
	Attachments []discordFile     `json:"attachments"`
	Reference   struct {
		ID string `json:"message_id"`
	} `json:"message_reference"`
	Referenced *discordPost `json:"referenced_message"`
}

const (
	intentGuilds         = 1 << 0
	intentGuildMessages  = 1 << 9
	intentDirectMessages = 1 << 12
	intentContent        = 1 << 15
)

func (d *discord) auth() string { return "Bot " + d.keys.Token }

func (d *discord) who() (name string, err error) {
	var self discordUser
	if err = d.api(d.ctx, "GET", "/users/@me", d.auth(), nil, &self); err != nil {
		return "", err
	}
	if self.ID == "" {
		return "", malformed()
	}
	d.self = self.ID
	// Mentions and private messages carry their text without a privileged
	// intent. Asking for one the app does not have ends the connection, so
	// follow-ups without a mention work only where the owner turned it on.
	d.intents = intentGuilds | intentGuildMessages | intentDirectMessages
	var app struct {
		Flags int `json:"flags"`
	}
	if d.api(d.ctx, "GET", "/applications/@me", d.auth(), nil, &app) == nil && app.Flags&(1<<18|1<<19) != 0 {
		d.intents |= intentContent
	}
	return self.Name, nil
}

func (d *discord) gateway() (string, error) {
	var res struct {
		URL   string `json:"url"`
		Limit struct {
			Total     int `json:"total"`
			Remaining int `json:"remaining"`
		} `json:"session_start_limit"`
	}
	if err := d.api(d.ctx, "GET", "/gateway/bot", d.auth(), nil, &res); err != nil {
		return "", err
	}
	if res.Limit.Total > 0 && res.Limit.Remaining == 0 {
		return "", fail(temporary, "今天的连接次数已用完")
	}
	return res.URL, nil
}

func (d *discord) probe() (string, error) {
	name, err := d.who()
	if err == nil {
		_, err = d.gateway()
	}
	return name, err
}

func (d *discord) serve() error {
	name, err := d.who()
	if err != nil {
		return err
	}
	address, resuming := d.resumeURL, d.session != ""
	if !resuming {
		if address, err = d.gateway(); err != nil {
			return err
		}
	}
	s, err := d.dial(strings.TrimSuffix(address, "/") + "/?v=10&encoding=json")
	if err != nil {
		d.session = ""
		return err
	}
	defer s.close()
	var hello gatewayPacket
	var info struct {
		Interval int `json:"heartbeat_interval"`
	}
	if err = s.receive(&hello); err != nil {
		return err
	}
	if hello.Op != 10 || json.Unmarshal(hello.D, &info) != nil || info.Interval < 100 || info.Interval > 300000 {
		return malformed()
	}
	if resuming {
		err = s.send(object{"op": 6, "d": object{"token": d.keys.Token, "session_id": d.session, "seq": d.seq.Load()}})
	} else {
		err = s.send(object{"op": 2, "d": object{"token": d.keys.Token, "intents": d.intents,
			"properties": object{"os": runtime.GOOS, "browser": "Alcove", "device": "Alcove"}}})
	}
	if err != nil {
		return err
	}

	// Opening a thread waits on the API, the heartbeat must not.
	posts := make(chan discordPost, 256)
	defer close(posts)
	go func() {
		for p := range posts {
			d.route(p)
		}
	}()
	var awaiting, up atomic.Bool
	beat := func() error {
		if awaiting.Swap(true) {
			return fail(temporary, dropped)
		}
		return s.send(object{"op": 1, "d": d.seq.Load()})
	}
	err = d.listen(s, time.Duration(info.Interval)*time.Millisecond, beat, func() error {
		var env gatewayPacket
		if err := s.receive(&env); err != nil {
			return err
		}
		if env.S != nil {
			d.seq.Store(env.S)
		}
		switch env.Op {
		case 11:
			awaiting.Store(false)
		case 1:
			return s.send(object{"op": 1, "d": d.seq.Load()})
		case 7:
			return fail(temporary, "Discord 正在更换连接")
		case 9:
			var resumable bool
			if json.Unmarshal(env.D, &resumable); !resumable {
				d.session = ""
			}
			return fail(temporary, "Discord 会话已失效")
		case 0:
			switch env.T {
			case "READY":
				var r struct {
					Session string `json:"session_id"`
					URL     string `json:"resume_gateway_url"`
				}
				if json.Unmarshal(env.D, &r) == nil && r.URL != "" {
					d.session, d.resumeURL = r.Session, r.URL
				}
				up.Store(true)
				d.ready("已连接 " + name)
			case "RESUMED":
				up.Store(true)
				d.ready("已连接 " + name)
			case "MESSAGE_CREATE":
				var p discordPost
				if json.Unmarshal(env.D, &p) == nil {
					select {
					case posts <- p:
					default: // a flood; nobody waits for the 256th answer
					}
				}
			case "INTERACTION_CREATE":
				d.pressed(env.D)
			}
		}
		return nil
	})
	if !up.Load() {
		d.session = "" // what could not be resumed is not tried again
	}
	return err
}

func (d *discord) pressed(raw json.RawMessage) {
	var e struct {
		ID      string `json:"id"`
		Token   string `json:"token"`
		Type    int    `json:"type"`
		Channel string `json:"channel_id"`
		Member  struct {
			User discordUser `json:"user"`
		} `json:"member"`
		User discordUser `json:"user"`
		Data struct {
			ID string `json:"custom_id"`
		} `json:"data"`
	}
	if json.Unmarshal(raw, &e) != nil || e.Type != 3 {
		return
	}
	who := e.Member.User.ID
	if who == "" {
		who = e.User.ID
	}
	say, ok := d.press(who, e.Channel, e.Data.ID)
	answer := object{"type": 6} // seen; the message itself changes
	if !ok {
		answer = object{"type": 4, "data": object{"content": say, "flags": 64}}
	}
	go func() {
		_ = d.api(d.ctx, "POST", "/interactions/"+url.PathEscape(e.ID)+"/"+url.PathEscape(e.Token)+"/callback", "", answer, nil)
	}()
}

func (d *discord) route(e discordPost) {
	// 0 is a message and 19 a reply; the others say who joined or pinned.
	if e.Author.Bot || e.Author.ID == d.self || e.Webhook != "" || e.Type != 0 && e.Type != 19 {
		return
	}
	text := strings.NewReplacer("<@"+d.self+">", "", "<@!"+d.self+">", "").Replace(e.Content)
	m := message{Account: d.self, ID: e.ID, Chat: e.Channel, Sender: e.Author.ID, Name: e.Author.shown(), Text: strings.TrimSpace(text),
		Files: len(e.Attachments) > 0, Direct: e.Guild == "", At: snowflakeTime(e.ID), attach: e.files(), origin: e.Channel}
	if m.Direct {
		d.receive(m)
		return
	}
	mentioned := text != e.Content || e.Referenced != nil && e.Referenced.Author.ID == d.self
	m.called = mentioned
	if mentioned && e.Referenced != nil && e.Referenced.Author.ID != d.self {
		m.attach = append(m.attach, e.Referenced.files()...)
		m.Files = len(m.attach) > 0
		q := d.line(*e.Referenced)
		m.quote = &q
	}
	// The thread is a channel of its own; outside one, a chain of replies.
	m.Thread = d.bound(m.Account, m.Chat, m.Chat)
	inThread := m.Thread != ""
	if !inThread {
		m.Thread = d.bound(m.Account, m.Chat, e.Reference.ID)
	}
	if !mentioned && (m.Thread == "" || strings.HasPrefix(strings.TrimSpace(text), "<@") || m.Text == "" && !m.Files || !d.allowed(m.Sender)) {
		return
	}
	if m.Thread == "" {
		switch {
		case !d.allowed(m.Sender):
			m.Thread, m.Reply = m.ID, m.ID
		case d.isThread(m.Chat):
			m.Thread = m.Chat
		default:
			if id := d.openThread(m); id != "" {
				m.Chat, m.Thread = id, id
			} else {
				m.Thread = m.ID
			}
		}
		inThread = m.Thread == m.Chat
	}
	if !inThread {
		m.Reply = m.ID
	}
	if d.receive(m) == 202 {
		if inThread {
			d.bind(m, m.Chat, m.Thread)
		} else {
			d.bind(m, m.ID, m.Thread)
		}
	}
}

// isThread asks what channel is, once.
func (d *discord) isThread(channel string) bool {
	if is, ok := d.threads.Load(channel); ok {
		return is.(bool)
	}
	var c struct {
		Type int `json:"type"`
	}
	if d.api(d.ctx, "GET", "/channels/"+url.PathEscape(channel), d.auth(), nil, &c) != nil {
		return false
	}
	is := c.Type >= 10 && c.Type <= 12
	d.threads.Store(channel, is)
	return is
}

// openThread starts a thread under m; "" when the bot may not, and the
// answer then goes below the message.
func (d *discord) openThread(m message) string {
	title := clip(strings.Join(strings.Fields(m.Text), " "), 80)
	if title == "" {
		title = "对话"
	}
	if title, _ = d.guard(title); title == blockedText {
		title = "对话"
	}
	var c struct {
		ID string `json:"id"`
	}
	if d.apiFor(d.ctx, 10*time.Second, "POST", "/channels/"+url.PathEscape(m.Chat)+"/messages/"+url.PathEscape(m.ID)+"/threads", d.auth(),
		object{"name": title, "auto_archive_duration": 1440}, &c) != nil {
		return ""
	}
	return c.ID
}

func (d *discord) limit() int { return 1900 }

func discordBody(o out) object {
	rows := []object{}
	for i, b := range o.Buttons {
		if i%5 == 0 {
			rows = append(rows, object{"type": 1, "components": []object{}})
		}
		row := rows[len(rows)-1]
		style := map[string]int{"": 2, "primary": 3, "danger": 4}[b.Look]
		row["components"] = append(row["components"].([]object), object{"type": 2, "style": style, "label": clip(b.Label, 75), "custom_id": b.Data})
	}
	return object{"content": o.Text, "components": rows, "flags": 4, "allowed_mentions": object{"parse": []string{}, "replied_user": false}}
}

func (d *discord) post(ctx context.Context, m message, o out) (string, error) {
	data := discordBody(o)
	if m.Reply != "" {
		data["message_reference"] = object{"message_id": m.Reply, "fail_if_not_exists": false}
	}
	if o.Key != "" {
		data["nonce"], data["enforce_nonce"] = o.Key[:24], true
	}
	var sent struct {
		ID string `json:"id"`
	}
	err := d.api(ctx, "POST", "/channels/"+url.PathEscape(m.Chat)+"/messages", d.auth(), data, &sent)
	return sent.ID, err
}

func (d *discord) edit(ctx context.Context, m message, id string, o out) error {
	return d.api(ctx, http.MethodPatch, "/channels/"+url.PathEscape(m.Chat)+"/messages/"+url.PathEscape(id), d.auth(), discordBody(o), nil)
}

func (d *discord) remove(ctx context.Context, m message, id string) error {
	return d.api(ctx, http.MethodDelete, "/channels/"+url.PathEscape(m.Chat)+"/messages/"+url.PathEscape(id), d.auth(), nil, nil)
}
