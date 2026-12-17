package connectors

import (
	"context"
	"encoding/json"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/net/websocket"
)

// feishu holds the long connection of an app the user made on Feishu's (or
// Lark's) developer site. Everything it sends is a card: only cards can be
// changed later and carry buttons.
type feishu struct {
	*link
	mu      sync.Mutex
	bearer  string
	expires time.Time
	flat    map[string]bool // chats that take no reply in a thread
}

type openID struct {
	Open string `json:"open_id"`
}

// verdict is the code of every Feishu answer.
type verdict struct {
	Code int `json:"code"`
}

func (v verdict) expired() bool { return v.Code == 99991663 || v.Code == 99991668 }

func (v verdict) err() error {
	switch v.Code {
	case 10003, 10014, 1000040345, 99991543:
		return fail(unauthorized, "应用 ID 或密钥不正确")
	case 99991400, 1000040343, 1:
		return fail(temporary, "飞书暂时不可用")
	case 99991672, 99991679, 230027:
		return fail(refused, "应用缺少权限，请开通后发布新版本")
	}
	if v.expired() {
		return fail(temporary, "飞书凭据过期，正在重新获取")
	}
	return fail(refused, "飞书拒绝了请求（"+strconv.Itoa(v.Code)+"）")
}

// call is an API call as the bot. Feishu answers most refusals with a code,
// whatever the HTTP status says.
func (f *feishu) call(ctx context.Context, method, path string, in any, out any) error {
	for fresh := false; ; fresh = true {
		auth, err := f.token(ctx)
		if err != nil {
			return err
		}
		var raw json.RawMessage
		err = f.api(ctx, method, path, auth, in, &raw)
		var v verdict
		if raw != nil && json.Unmarshal(raw, &v) == nil && v.Code != 0 {
			err = v.err()
		}
		if v.expired() {
			f.mu.Lock()
			f.bearer = ""
			f.mu.Unlock()
			if !fresh {
				continue
			}
		}
		if err == nil && out != nil && json.Unmarshal(raw, out) != nil {
			err = malformed()
		}
		return err
	}
}

func (f *feishu) token(ctx context.Context) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.bearer != "" && time.Now().Before(f.expires) {
		return f.bearer, nil
	}
	var res struct {
		verdict
		Token  string `json:"tenant_access_token"`
		Expire int    `json:"expire"`
	}
	err := f.api(ctx, "POST", "/open-apis/auth/v3/tenant_access_token/internal", "", object{"app_id": f.cfg.AppID, "app_secret": f.keys.Token}, &res)
	if res.Code != 0 {
		err = res.err()
	}
	if err == nil && res.Token == "" {
		err = malformed()
	}
	if err != nil {
		return "", err
	}
	f.bearer = "Bearer " + res.Token
	f.expires = time.Now().Add(time.Duration(res.Expire)*time.Second - 5*time.Minute)
	return f.bearer, nil
}

// endpoint is where the long connection goes, and who the bot is.
func (f *feishu) endpoint() (self, name, address string, period int, err error) {
	var info struct {
		Bot struct {
			openID
			Name string `json:"app_name"`
		} `json:"bot"`
	}
	if err = f.call(f.ctx, "GET", "/open-apis/bot/v3/info", nil, &info); err != nil {
		if isKind(err, refused) {
			err = fail(refused, "读不到机器人信息，请在应用里开启机器人能力并发布")
		}
		return
	}
	var res struct {
		verdict
		Data struct {
			URL          string
			ClientConfig struct{ PingInterval int }
		} `json:"data"`
	}
	err = f.api(f.ctx, "POST", "/callback/ws/endpoint", "", object{"AppID": f.cfg.AppID, "AppSecret": f.keys.Token}, &res)
	if res.Code != 0 {
		if err = res.err(); isKind(err, refused) {
			err = fail(refused, "飞书没有给出长连接，请把事件订阅方式设为长连接")
		}
	}
	if err == nil && (info.Bot.Open == "" || res.Data.URL == "") {
		err = malformed()
	}
	return info.Bot.Open, info.Bot.Name, res.Data.URL, res.Data.ClientConfig.PingInterval, err
}

func (f *feishu) probe() (string, error) {
	_, name, _, _, err := f.endpoint()
	return name, err
}

func (f *feishu) serve() error {
	self, _, address, period, err := f.endpoint()
	if err != nil {
		return err
	}
	var service uint64
	if u, err := url.Parse(address); err == nil {
		service, _ = strconv.ParseUint(u.Query().Get("service_id"), 10, 32)
	}
	s, err := f.dial(address)
	if err != nil {
		return err
	}
	defer s.close()
	if period <= 0 || period > 600 {
		period = 120
	}
	parts := fragments{}
	f.ready("已连接")
	ping := func() error { return websocket.Message.Send(s.ws, feishuPing(service)) }
	return f.listen(s, time.Duration(period)*time.Second, ping, func() error {
		var b []byte
		if websocket.Message.Receive(s.ws, &b) != nil {
			return fail(temporary, dropped)
		}
		payload, envelope, err := parts.decode(b)
		if err != nil || envelope == nil {
			return err
		}
		if websocket.Message.Send(s.ws, feishuAck(envelope, f.event(self, payload))) != nil {
			return fail(temporary, dropped)
		}
		return nil
	})
}

type feishuMention struct {
	Key  string `json:"key"`
	ID   openID `json:"id"`
	Name string `json:"name"`
}

type feishuMessage struct {
	ID       string          `json:"message_id"`
	Chat     string          `json:"chat_id"`
	Kind     string          `json:"chat_type"`
	Type     string          `json:"message_type"`
	Root     string          `json:"root_id"`
	Thread   string          `json:"thread_id"`
	Content  string          `json:"content"`
	Created  string          `json:"create_time"`
	Mentions []feishuMention `json:"mentions"`
}

// event handles one pushed event and returns what its ack carries.
func (f *feishu) event(self string, payload []byte) any {
	var env struct {
		Header struct {
			Type string `json:"event_type"`
			App  string `json:"app_id"`
		} `json:"header"`
		Event json.RawMessage `json:"event"`
	}
	if json.Unmarshal(payload, &env) != nil || env.Header.App != "" && env.Header.App != f.cfg.AppID {
		return nil
	}
	switch env.Header.Type {
	case "im.message.receive_v1":
		var e struct {
			Sender struct {
				ID   openID `json:"sender_id"`
				Type string `json:"sender_type"`
			} `json:"sender"`
			Message feishuMessage `json:"message"`
		}
		if json.Unmarshal(env.Event, &e) == nil && e.Sender.Type == "user" && e.Sender.ID.Open != self {
			f.route(self, e.Sender.ID.Open, e.Message)
		}
	case "card.action.trigger":
		var e struct {
			Operator openID `json:"operator"`
			Action   struct {
				Value struct {
					Data string `json:"alcove"`
				} `json:"value"`
			} `json:"action"`
			Context struct {
				Chat string `json:"open_chat_id"`
			} `json:"context"`
		}
		if json.Unmarshal(env.Event, &e) != nil || e.Action.Value.Data == "" {
			return nil
		}
		say, ok := f.press(e.Operator.Open, e.Context.Chat, e.Action.Value.Data)
		kind := "success"
		if !ok {
			kind = "warning"
		}
		return object{"toast": object{"type": kind, "content": say}}
	}
	return nil
}

func (f *feishu) route(self, sender string, e feishuMessage) {
	at := feishuTime(e.Created)
	if !at.IsZero() && time.Since(at) > 24*time.Hour {
		return
	}
	text, files := feishuText(e.Type, e.Content)
	mentioned, toOther := false, false
	for _, tag := range e.Mentions {
		if tag.Key == "" {
			continue
		}
		if tag.ID.Open == self {
			mentioned = true
			// @_user_1 must not eat the start of @_user_10.
			text = regexp.MustCompile(regexp.QuoteMeta(tag.Key)+`\b`).ReplaceAllString(text, "")
		} else if strings.HasPrefix(strings.TrimSpace(text), tag.Key) {
			toOther = true
		}
	}
	m := message{Account: f.cfg.AppID, ID: e.ID, Sender: sender, Chat: e.Chat, Text: text, Files: files, Direct: e.Kind == "p2p",
		At: at, attach: feishuFiles(e.ID, e.Type, e.Content), origin: e.Thread, called: mentioned}
	if m.Direct {
		f.receive(m)
		return
	}
	m.Topic = true
	for _, id := range []string{e.Root, e.Thread} {
		if m.Thread == "" {
			m.Thread = f.bound(m.Account, m.Chat, id)
		}
	}
	if !mentioned && (m.Thread == "" || toOther || !f.allowed(sender)) {
		return
	}
	for _, id := range []string{e.Root, e.Thread, e.ID} {
		if m.Thread == "" {
			m.Thread = id
		}
	}
	if f.receive(m) == 202 {
		f.bind(m, m.Thread, m.Thread)
		f.bind(m, e.Thread, m.Thread)
	}
}

// feishuText reads a text or rich-text message; files is whether it carries
// something else.
func feishuText(kind, content string) (text string, files bool) {
	switch kind {
	case "text":
		var body struct {
			Text string `json:"text"`
		}
		_ = json.Unmarshal([]byte(content), &body)
		return body.Text, false
	case "post":
		var body struct {
			Title   string `json:"title"`
			Content [][]struct {
				Tag  string `json:"tag"`
				Text string `json:"text"`
				Href string `json:"href"`
				User string `json:"user_id"`
			} `json:"content"`
		}
		_ = json.Unmarshal([]byte(content), &body)
		lines := []string{body.Title}
		for _, row := range body.Content {
			line := ""
			for _, n := range row {
				switch n.Tag {
				case "img", "media":
					files = true
				case "at":
					line += n.User + " "
				case "a":
					line += n.Text + " (" + n.Href + ")"
				default:
					line += n.Text
				}
			}
			lines = append(lines, line)
		}
		return strings.TrimSpace(strings.Join(lines, "\n")), files
	}
	return "", true
}

func (f *feishu) limit() int { return 6000 }

func feishuCard(o out) string {
	var elements []object
	if o.Markdown {
		elements = append(elements, object{"tag": "markdown", "content": feishuMarkdown(o.Text)})
	} else {
		elements = append(elements, object{"tag": "div", "text": object{"tag": "plain_text", "content": o.Text}})
	}
	for _, b := range o.Buttons {
		look := b.Look
		if look == "" {
			look = "default"
		}
		elements = append(elements, object{"tag": "button", "type": look, "text": object{"tag": "plain_text", "content": clip(b.Label, 100)},
			"behaviors": []object{{"type": "callback", "value": object{"alcove": b.Data}}}})
	}
	card, _ := json.Marshal(object{"schema": "2.0", "config": object{"update_multi": true, "summary": object{"content": clip(o.Text, 60)}},
		"body": object{"elements": elements}})
	return string(card)
}

func (f *feishu) post(ctx context.Context, m message, o out) (string, error) {
	f.mu.Lock()
	thread := m.Topic && !f.flat[m.Chat]
	f.mu.Unlock()
	body := object{"msg_type": "interactive", "content": feishuCard(o)}
	if o.Key != "" {
		body["uuid"] = o.Key
	}
	path := "/open-apis/im/v1/messages/" + url.PathEscape(m.ID) + "/reply"
	var res struct {
		Data struct {
			ID     string `json:"message_id"`
			Thread string `json:"thread_id"`
		} `json:"data"`
	}
	if thread {
		body["reply_in_thread"] = true
	}
	err := f.call(ctx, "POST", path, body, &res)
	if thread && isKind(err, refused) {
		// Some groups take no topics. A plain reply still belongs to the root.
		delete(body, "reply_in_thread")
		if err = f.call(ctx, "POST", path, body, &res); err == nil {
			f.mu.Lock()
			if f.flat == nil {
				f.flat = map[string]bool{}
			}
			f.flat[m.Chat] = true
			f.mu.Unlock()
		}
	}
	if err != nil {
		return "", err
	}
	f.bind(m, res.Data.Thread, m.Thread)
	return res.Data.ID, nil
}

func (f *feishu) edit(ctx context.Context, _ message, id string, o out) error {
	return f.call(ctx, "PATCH", "/open-apis/im/v1/messages/"+url.PathEscape(id), object{"content": feishuCard(o)}, nil)
}

func (f *feishu) remove(ctx context.Context, _ message, id string) error {
	return f.call(ctx, "DELETE", "/open-apis/im/v1/messages/"+url.PathEscape(id), nil, nil)
}
