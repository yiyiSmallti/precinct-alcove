package connectors

import (
	"context"
	"encoding/json"
	"errors"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// telegram long-polls the Bot API with a BotFather token.
type telegram struct {
	*link
	self tgUser
	tag  *regexp.Regexp
	said tgPast
}

type tgUser struct {
	ID       int64  `json:"id"`
	First    string `json:"first_name"`
	Last     string `json:"last_name"`
	Username string `json:"username"`
	Bot      bool   `json:"is_bot"`
	// All says the bot gets every message of its groups, not just those to it.
	All bool `json:"can_read_all_group_messages"`
}

func (u tgUser) name() string {
	if n := strings.TrimSpace(u.First + " " + u.Last); n != "" {
		return n
	}
	return u.Username
}

type tgMessage struct {
	ID   int64  `json:"message_id"`
	Date int64  `json:"date"`
	From tgUser `json:"from"`
	Chat struct {
		ID    int64  `json:"id"`
		Type  string `json:"type"`
		Forum bool   `json:"is_forum"`
	} `json:"chat"`
	Text     string          `json:"text"`
	Caption  string          `json:"caption"`
	Topic    bool            `json:"is_topic_message"`
	Thread   int64           `json:"message_thread_id"`
	Reply    *tgMessage      `json:"reply_to_message"`
	Album    string          `json:"media_group_id"`
	Photo    []tgFile        `json:"photo"` // one picture in several sizes
	Document *tgFile         `json:"document"`
	Voice    json.RawMessage `json:"voice"`
	Audio    json.RawMessage `json:"audio"`
	Video    json.RawMessage `json:"video"`
	Sticker  json.RawMessage `json:"sticker"`
	more     []attachment    // of the rest of its album
}

type tgPress struct {
	ID      string     `json:"id"`
	From    tgUser     `json:"from"`
	Data    string     `json:"data"`
	Message *tgMessage `json:"message"`
}

// moved is a refusal that names the chat's new id: a group became a
// supergroup.
type moved struct {
	error
	chat int64
}

func (m *moved) Unwrap() error { return m.error }

func (t *telegram) call(ctx context.Context, limit time.Duration, method string, in, out any) error {
	var res struct {
		OK         bool            `json:"ok"`
		Code       int             `json:"error_code"`
		Result     json.RawMessage `json:"result"`
		Parameters struct {
			Chat int64 `json:"migrate_to_chat_id"`
		} `json:"parameters"`
	}
	err := t.apiFor(ctx, limit, "POST", "/bot"+t.keys.Token+"/"+method, "", in, &res)
	switch {
	case res.Code == 404 && method == "getMe":
		return fail(unauthorized, badToken)
	case res.Code == 409:
		return fail(temporary, "这个 Bot 正被另一个程序接收消息，或设置了 Webhook，请先停掉")
	case err != nil && res.Parameters.Chat != 0:
		return &moved{err, res.Parameters.Chat}
	case err != nil:
		return err
	case !res.OK || out != nil && json.Unmarshal(res.Result, out) != nil:
		return malformed()
	}
	return nil
}

func (t *telegram) who() error {
	if err := t.call(t.ctx, 20*time.Second, "getMe", object{}, &t.self); err != nil {
		return err
	}
	if t.self.ID == 0 || t.self.Username == "" {
		return malformed()
	}
	t.tag = telegramTag(t.self.Username)
	return nil
}

// telegramTag finds a mention of the bot, not of one whose name starts alike.
func telegramTag(name string) *regexp.Regexp {
	return regexp.MustCompile(`(?i)(^|[^a-z0-9_])@` + regexp.QuoteMeta(name) + `\b`)
}

func (t *telegram) probe() (string, error) {
	if err := t.who(); err != nil {
		return "", err
	}
	// A webhook left on the bot keeps getUpdates from working.
	var hook struct {
		URL string `json:"url"`
	}
	if err := t.call(t.ctx, 20*time.Second, "getWebhookInfo", object{}, &hook); err != nil {
		return "", err
	}
	if hook.URL != "" {
		return "", fail(refused, "这个 Bot 设置了 Webhook，请先删除，否则收不到消息")
	}
	return "@" + t.self.Username, nil
}

func (t *telegram) serve() error {
	if err := t.who(); err != nil {
		return err
	}
	account := strconv.FormatInt(t.self.ID, 10)
	t.mu.Lock()
	offset := t.st.Offset[account]
	t.mu.Unlock()
	// The first answer comes at once, so a bad connection shows soon.
	for hold := 0; ; hold = 30 {
		var batch []struct {
			ID      int64      `json:"update_id"`
			Message *tgMessage `json:"message"`
			Press   *tgPress   `json:"callback_query"`
		}
		err := t.call(t.ctx, time.Duration(hold+20)*time.Second, "getUpdates",
			object{"offset": offset, "timeout": hold, "allowed_updates": []string{"message", "callback_query"}}, &batch)
		if err != nil {
			return err
		}
		if hold == 0 {
			t.ready("已连接 @" + t.self.Username)
		}
		var list []*tgMessage
		for _, u := range batch {
			list = append(list, u.Message)
		}
		tgAlbums(list)
		for i, u := range batch {
			u.Message = list[i]
			if u.ID < offset {
				continue
			}
			if u.Message != nil {
				t.route(account, *u.Message)
			}
			if u.Press != nil {
				t.pressed(*u.Press)
			}
			offset = u.ID + 1
		}
		if len(batch) > 0 {
			t.mu.Lock()
			t.st.Offset[account] = offset
			t.persist()
			t.mu.Unlock()
			t.save()
		}
	}
}

func (t *telegram) pressed(p tgPress) {
	if p.Message == nil || p.From.Bot {
		return
	}
	say, ok := t.press(strconv.FormatInt(p.From.ID, 10), strconv.FormatInt(p.Message.Chat.ID, 10), p.Data)
	go func() {
		_ = t.call(t.ctx, 20*time.Second, "answerCallbackQuery", object{"callback_query_id": p.ID, "text": say, "show_alert": !ok}, nil)
	}()
}

var tgCommand = regexp.MustCompile(`(?i)^/([a-z0-9_]+)@([a-z0-9_]+)`)
var tgOther = regexp.MustCompile(`^\s*@([A-Za-z0-9_]+)`)

func (t *telegram) route(account string, v tgMessage) {
	id := func(n int64) string { return strconv.FormatInt(n, 10) }
	if v.From.Bot || v.From.ID == 0 || v.From.ID == t.self.ID {
		return
	}
	age := time.Since(time.Unix(v.Date, 0))
	text := v.Text + v.Caption
	command := false
	if c := tgCommand.FindStringSubmatch(text); c != nil && strings.EqualFold(c[2], t.self.Username) {
		text, command = "/"+c[1]+text[len(c[0]):], true
	}
	m := message{Account: account, ID: id(v.ID), Chat: id(v.Chat.ID), Sender: id(v.From.ID), Name: v.From.name(), At: time.Unix(v.Date, 0), attach: v.files()}
	m.Files = len(m.attach) > 0
	if v.Chat.Type == "private" {
		if age > 24*time.Hour {
			return
		}
		m.Direct, m.Text = true, strings.TrimSpace(t.tag.ReplaceAllString(text, "$1"))
		if v.Topic && v.Thread != 0 {
			m.Topic, m.Thread = true, id(v.Thread)
		}
		// t.me/<bot>?start=123456 sends the pairing code in one tap.
		if arg, ok := strings.CutPrefix(m.Text, "/start"); ok {
			if arg = strings.TrimSpace(arg); arg != "" {
				m.Text = "配对 " + arg
			}
			if t.allowed(m.Sender) {
				t.send(m, "你好，直接发消息给我就行。要停下正在做的事，发「停止」。")
				return
			}
		}
		t.receive(m)
		return
	}
	if v.Chat.Type != "group" && v.Chat.Type != "supergroup" || age > 30*time.Minute {
		return
	}
	m.Topic = v.Chat.Forum && v.Thread > 1 || v.Topic
	reply := v.Reply
	if m.Topic && reply != nil && reply.ID == v.Thread {
		reply = nil // the topic's first message, not a reply
	}
	key := ""
	if m.Topic {
		key = "topic:" + id(v.Thread)
	} else if reply != nil {
		key = id(reply.ID)
	}
	m.origin = m.Chat + "/"
	if m.Topic {
		m.origin += id(v.Thread)
	}
	root := t.bound(account, m.Chat, key)
	addressed := command || reply != nil && reply.From.ID == t.self.ID || t.tag.MatchString(text)
	if t.cfg.Context > 0 {
		t.said.add(m.origin, v.line(), !addressed)
	}
	if !addressed {
		other := tgOther.MatchString(text) || m.Topic && reply != nil
		if root == "" || other || !t.allowed(m.Sender) {
			return
		}
	}
	m.Text, m.called = strings.TrimSpace(t.tag.ReplaceAllString(text, "$1")), addressed
	if addressed && reply != nil && reply.From.ID != t.self.ID {
		// "@bot what is this", below someone's picture.
		m.attach = append(m.attach, reply.files()...)
		m.Files = len(m.attach) > 0
		q := reply.line()
		m.quote = &q
	}
	switch {
	case m.Topic:
		m.Thread = id(v.Thread)
	case root != "":
		m.Thread = root
	default:
		m.Thread = m.ID
	}
	m.Reply = m.ID
	if t.receive(m) == 202 {
		if m.Topic {
			t.bind(m, key, m.Thread)
		} else {
			t.bind(m, m.ID, m.Thread)
		}
	}
}

func (t *telegram) limit() int { return 3500 }

func tgKeyboard(buttons []choice) object {
	rows := [][]object{}
	wide := false
	for _, b := range buttons {
		wide = wide || len([]rune(b.Label)) > 12
	}
	for i, b := range buttons {
		if i%2 == 0 || wide {
			rows = append(rows, nil)
		}
		last := len(rows) - 1
		rows[last] = append(rows[last], object{"text": clip(b.Label, 60), "callback_data": b.Data})
	}
	return object{"inline_keyboard": rows}
}

func (t *telegram) post(ctx context.Context, m message, o out) (string, error) {
	data := object{"chat_id": json.Number(m.Chat), "text": o.Text, "link_preview_options": object{"is_disabled": true}}
	if m.Topic {
		data["message_thread_id"] = json.Number(m.Thread)
	}
	if m.Reply != "" {
		data["reply_parameters"] = object{"message_id": json.Number(m.Reply), "allow_sending_without_reply": true}
	}
	if len(o.Buttons) > 0 {
		data["reply_markup"] = tgKeyboard(o.Buttons)
	}
	if o.Markdown {
		data["text"], data["parse_mode"] = telegramHTML(o.Text), "HTML"
	}
	var sent tgMessage
	err := t.call(ctx, 20*time.Second, "sendMessage", data, &sent)
	var gone *moved
	if errors.As(err, &gone) {
		// Message ids of the old group mean nothing in the new one.
		data["chat_id"] = gone.chat
		delete(data, "reply_parameters")
		err = t.call(ctx, 20*time.Second, "sendMessage", data, &sent)
	}
	if o.Markdown && isKind(err, refused) {
		// Markup Telegram does not take: the words matter more.
		data["text"] = o.Text
		delete(data, "parse_mode")
		err = t.call(ctx, 20*time.Second, "sendMessage", data, &sent)
	}
	if err != nil {
		return "", err
	}
	return strconv.FormatInt(sent.ID, 10), nil
}

func (t *telegram) edit(ctx context.Context, m message, id string, o out) error {
	data := object{"chat_id": json.Number(m.Chat), "message_id": json.Number(id), "text": o.Text}
	if len(o.Buttons) > 0 {
		data["reply_markup"] = tgKeyboard(o.Buttons)
	}
	return t.call(ctx, 20*time.Second, "editMessageText", data, nil)
}

func (t *telegram) remove(ctx context.Context, m message, id string) error {
	return t.call(ctx, 20*time.Second, "deleteMessage", object{"chat_id": json.Number(m.Chat), "message_id": json.Number(id)}, nil)
}
