package connectors

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/net/websocket"
)

type apiCall struct{ Method, Path, Auth, Body, Query string }

// fakeServer is a chat platform on loopback: answer says what each API call
// returns, ws plays the long connection.
type fakeServer struct {
	*httptest.Server
	calls chan apiCall // messages sent, changed and deleted
}

func newFake(t *testing.T, answer func(*fakeServer, apiCall) string, ws func(*websocket.Conn)) *fakeServer {
	t.Helper()
	f := &fakeServer{calls: make(chan apiCall, 64)}
	mux := http.NewServeMux()
	if ws != nil {
		mux.Handle("/ws/", websocket.Server{Handler: func(c *websocket.Conn) { defer c.Close(); ws(c) }})
	}
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet && r.URL.Path == "/" {
			http.NotFound(w, r) // a program on this computer looking at new local ports
			return
		}
		body, _ := io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "application/json")
		out := answer(f, apiCall{r.Method, r.URL.Path, r.Header.Get("Authorization"), string(body), r.URL.RawQuery})
		if code, rest, ok := strings.Cut(out, "|"); ok && len(code) == 3 {
			n, _ := strconv.Atoi(code)
			w.WriteHeader(n)
			out = rest
		}
		_, _ = io.WriteString(w, out)
	})
	f.Server = httptest.NewServer(mux)
	t.Cleanup(func() { f.CloseClientConnections(); f.Close() })
	return f
}

func (f *fakeServer) wsURL() string { return "ws" + strings.TrimPrefix(f.URL, "http") + "/ws/" }

// connectTo saves and starts a connection to f through the public API.
func connectTo(t *testing.T, f *fakeServer, c Config, k Keys, h Handler) (*Manager, Config) {
	t.Helper()
	m := testManager(t, h)
	if f != nil {
		m.bases = map[string]string{c.Platform: f.URL}
	}
	c.Bot, c.Enabled = "index", true
	c, err := m.Save(c, k)
	if err != nil {
		t.Fatal(err)
	}
	return m, c
}

// asking answers "审批" with an approval, and the rest with markdown.
func asking(turns chan<- Turn) Handler {
	return func(ctx context.Context, turn Turn) (string, error) {
		turns <- turn
		if turn.Text != "审批" {
			return "**好**", nil
		}
		r, err := turn.Ask(ctx, Prompt{Title: "bash", Text: "ls", Approval: true})
		return fmt.Sprintf("allowed=%v", r.Allowed), err
	}
}

func field(t *testing.T, body string, path ...any) any {
	t.Helper()
	var v any
	if err := json.Unmarshal([]byte(body), &v); err != nil {
		t.Fatalf("%v in %q", err, body)
	}
	for _, p := range path {
		switch k := p.(type) {
		case string:
			m, _ := v.(map[string]any)
			v = m[k]
		case int:
			s, _ := v.([]any)
			if k >= len(s) {
				t.Fatalf("no %v in %s", path, body)
			}
			v = s[k]
		}
	}
	return v
}

func TestTelegram(t *testing.T) {
	var step atomic.Int32
	press := make(chan string, 1)
	now := time.Now().Unix()
	updates := []string{
		// Another bot's name that starts like ours, an old message, and ours.
		fmt.Sprintf(`{"update_id":1,"message":{"message_id":1,"date":%[1]d,"from":{"id":42},"chat":{"id":-5,"type":"group"},"text":"@chat_bot_other 你好"}},
{"update_id":2,"message":{"message_id":2,"date":%[2]d,"from":{"id":42},"chat":{"id":-5,"type":"group"},"text":"@chat_bot 旧的"}},
{"update_id":3,"message":{"message_id":3,"date":%[1]d,"from":{"id":42,"first_name":"小林"},"chat":{"id":-5,"type":"group"},"text":"@Chat_bot 你好"}}`, now, now-7200),
		// A reply to the answer, without a mention, stays in the thread; a
		// forum topic is its own.
		fmt.Sprintf(`{"update_id":4,"message":{"message_id":4,"date":%[1]d,"from":{"id":42},"chat":{"id":-5,"type":"group"},"text":"接着说","reply_to_message":{"message_id":900,"from":{"id":7}}}},
{"update_id":5,"message":{"message_id":5,"date":%[1]d,"from":{"id":42},"chat":{"id":-6,"type":"supergroup","is_forum":true},"message_thread_id":70,"is_topic_message":true,"text":"@chat_bot 审批"}}`, now),
	}
	f := newFake(t, func(f *fakeServer, c apiCall) string {
		method, ok := strings.CutPrefix(c.Path, "/bot"+testToken+"/")
		if !ok {
			return `404|{"ok":false,"error_code":404}`
		}
		switch method {
		case "getMe":
			return `{"ok":true,"result":{"id":55,"username":"chat_bot"}}`
		case "getWebhookInfo":
			return `{"ok":true,"result":{"url":""}}`
		case "getUpdates":
			if n := int(step.Load()); n < len(updates) && step.CompareAndSwap(int32(n), int32(n+1)) {
				return `{"ok":true,"result":[` + updates[n] + `]}`
			}
			select {
			case data := <-press:
				return `{"ok":true,"result":[{"update_id":9,"callback_query":{"id":"cb","from":{"id":42},"data":"` + data + `","message":{"message_id":900,"chat":{"id":-6}}}}]}`
			case <-time.After(20 * time.Millisecond):
				return `{"ok":true,"result":[]}`
			}
		case "sendMessage":
			f.calls <- c
			if strings.Contains(c.Body, "parse_mode") && strings.Contains(c.Body, "allowed=") {
				return `400|{"ok":false,"error_code":400}` // falls back to plain text
			}
			return `{"ok":true,"result":{"message_id":900}}`
		}
		f.calls <- c
		return `{"ok":true,"result":true}`
	}, nil)
	turns := make(chan Turn, 8)
	m, c := connectTo(t, f, Config{Platform: Telegram, Owner: "42"}, Keys{Token: testToken}, asking(turns))
	if who, err := m.Test(t.Context(), c, Keys{}); err != nil || who != "@chat_bot" {
		t.Fatal(who, err)
	}
	if _, err := m.Test(t.Context(), c, Keys{Token: "wrong"}); err == nil || !strings.Contains(err.Error(), "令牌无效") {
		t.Fatal(err)
	}
	first := await(t, turns)
	if first.Text != "你好" || first.Name != "小林" || !first.Owner {
		t.Fatalf("%+v", first)
	}
	// The follow-up can be here before the answer it replies to was bound;
	// what it must not do is open a third session. The card does not go
	// through the outbox as answers do, so it can be ahead of them.
	var sent, card string
	for sent == "" || card == "" {
		c := await(t, f.calls)
		switch {
		case strings.Contains(c.Body, "reply_markup"):
			card = c.Body
		case sent == "":
			sent = c.Body
		}
	}
	if field(t, sent, "text") != "<b>好</b>" || field(t, sent, "reply_parameters", "message_id") != 3.0 {
		t.Fatal(sent)
	}
	if field(t, card, "message_thread_id") != 70.0 || field(t, card, "reply_markup", "inline_keyboard", 0, 1, "text") != "拒绝" {
		t.Fatal(card)
	}
	press <- field(t, card, "reply_markup", "inline_keyboard", 0, 0, "callback_data").(string)
	seen := map[string]bool{}
	for !(seen["answerCallbackQuery"] && seen["editMessageText"] && seen["plain"]) {
		c := await(t, f.calls)
		seen[c.Path[strings.LastIndex(c.Path, "/")+1:]] = true
		if strings.Contains(c.Body, "allowed=true") && !strings.Contains(c.Body, "parse_mode") {
			seen["plain"] = true
		}
	}
	m.mu.Lock()
	l := m.running[c.ID]
	m.mu.Unlock()
	eventually(t, "the cursor is kept", func() bool { l.mu.Lock(); defer l.mu.Unlock(); return l.st.Offset["55"] == 10 })
}

func TestTelegramRepliesStayInTheirThread(t *testing.T) {
	m := testManager(t, nil)
	l, _ := testLink(t, m, Config{Owner: "42"})
	turns := make(chan Turn, 8)
	m.handle = func(_ context.Context, turn Turn) (string, error) { turns <- turn; return "ok", nil }
	tg := &telegram{link: l, self: tgUser{ID: 7, Username: "chat_bot"}}
	tg.tag = telegramTag("chat_bot")
	say := func(id, reply int64, from int64, text string) {
		v := tgMessage{ID: id, Date: time.Now().Unix(), From: tgUser{ID: from}, Text: text}
		v.Chat.ID, v.Chat.Type = -5, "group"
		if reply != 0 {
			v.Reply = &tgMessage{ID: reply, From: tgUser{ID: 99}}
		}
		tg.route("7", v)
	}
	say(1, 0, 42, "没有叫你")
	say(2, 0, 42, "@chat_bot 一")
	a := await(t, turns)
	say(3, 2, 42, "二") // a reply inside the thread needs no mention
	b := await(t, turns)
	say(4, 3, 42, "@someone 给别人的")
	say(5, 3, 13, "外人插话")
	say(6, 0, 42, "@chat_bot 新话题")
	c := await(t, turns)
	if a.Text != "一" || b.Text != "二" || a.Session != b.Session || c.Text != "新话题" || c.Session == a.Session {
		t.Fatalf("%+v\n%+v\n%+v", a, b, c)
	}
}

func TestSlack(t *testing.T) {
	press := make(chan string, 1)
	acks := make(chan string, 8)
	var dials atomic.Int32
	f := newFake(t, func(f *fakeServer, c apiCall) string {
		switch c.Path {
		case "/auth.test":
			if c.Auth != "Bearer "+testToken {
				return `{"ok":false,"error":"invalid_auth"}`
			}
			return `{"ok":true,"team_id":"T","user_id":"U","user":"bot","team":"小队"}`
		case "/apps.connections.open":
			if c.Auth != "Bearer xapp-fake-token" {
				return `{"ok":false,"error":"invalid_auth"}`
			}
			return `{"ok":true,"url":"` + f.wsURL() + `"}`
		}
		f.calls <- c
		return `{"ok":true,"ts":"9.9"}`
	}, func(ws *websocket.Conn) {
		if dials.Add(1) == 1 {
			_ = websocket.Message.Send(ws, `{"type":"disconnect","reason":"refresh_requested"}`)
			return
		}
		send := func(id, event string) {
			_ = websocket.Message.Send(ws, `{"envelope_id":"`+id+`","type":"events_api","payload":{"team_id":"T","event":`+event+`}}`)
			var ack struct {
				ID string `json:"envelope_id"`
			}
			if websocket.JSON.Receive(ws, &ack) == nil {
				acks <- ack.ID
			}
		}
		send("e1", `{"type":"app_mention","user":"U42","channel":"C","text":"<@U> 1 &lt; 2","ts":"8.1"}`)
		send("e2", `{"type":"message","user":"U42","channel":"C","text":"<@U> 1 &lt; 2","ts":"8.1"}`) // the same one again
		send("e3", `{"type":"message","user":"U42","channel":"C","text":"审批","ts":"8.2","thread_ts":"8.1"}`)
		send("e4", `{"type":"message","user":"U42","channel":"C","text":"别的话","ts":"8.3"}`)
		data := <-press
		_ = websocket.Message.Send(ws, `{"envelope_id":"e5","type":"interactive","payload":{"type":"block_actions","team":{"id":"T"},"user":{"id":"U99"},"channel":{"id":"C"},"actions":[{"value":"`+data+`"}]}}`)
		_ = websocket.Message.Send(ws, `{"envelope_id":"e6","type":"interactive","payload":{"type":"block_actions","team":{"id":"T"},"user":{"id":"U42"},"channel":{"id":"C"},"actions":[{"value":"`+data+`"}]}}`)
		var rest string
		for websocket.Message.Receive(ws, &rest) == nil {
		}
	})
	turns := make(chan Turn, 8)
	_, _ = connectTo(t, f, Config{Platform: Slack, Owner: "U42"}, Keys{Token: testToken, Aux: "xapp-fake-token"}, asking(turns))
	a, b := await(t, turns), await(t, turns)
	if a.Text != "1 < 2" || b.Text != "审批" || a.Session != b.Session {
		t.Fatalf("%+v %+v", a, b)
	}
	if await(t, acks) != "e1" {
		t.Fatal("no ack")
	}
	// The answer goes through the outbox and the card does not: either can be
	// first.
	answer, asked := await(t, f.calls), await(t, f.calls)
	if strings.Contains(answer.Body, "action_id") {
		answer, asked = asked, answer
	}
	if answer.Path != "/chat.postMessage" || field(t, answer.Body, "thread_ts") != "8.1" || field(t, answer.Body, "blocks", 0, "type") != "markdown" {
		t.Fatalf("%+v", answer)
	}
	press <- field(t, asked.Body, "blocks", 1, "elements", 0, "value").(string)
	seen := map[string]bool{}
	for len(seen) < 3 {
		c := await(t, f.calls)
		switch {
		case c.Path == "/chat.postEphemeral" && field(t, c.Body, "user") == "U99":
			seen["refused"] = true
		case c.Path == "/chat.update" && strings.Contains(c.Body, "已允许") && !strings.Contains(c.Body, "actions"):
			seen["settled"] = true
		case c.Path == "/chat.postMessage" && strings.Contains(c.Body, "allowed=true"):
			seen["answer"] = true
		}
	}
	if len(turns) != 0 {
		t.Fatalf("answered what was not addressed to it: %+v", <-turns)
	}
}

func TestDiscord(t *testing.T) {
	press := make(chan string, 1)
	resumed := make(chan string, 1)
	var dials atomic.Int32
	var threads atomic.Int32
	f := newFake(t, func(f *fakeServer, c apiCall) string {
		switch c.Path {
		case "/users/@me":
			if c.Auth != "Bot "+testToken {
				return `401|{}`
			}
			return `{"id":"U","username":"bot"}`
		case "/applications/@me":
			return `{"flags":524288}`
		case "/gateway/bot":
			return `{"url":"` + f.wsURL() + `"}`
		case "/channels/C":
			return `{"type":0}`
		case "/channels/C/messages/8/threads":
			threads.Add(1)
			return `{"id":"8"}`
		case "/interactions/i1/tok/callback", "/interactions/i2/tok/callback":
			f.calls <- c
			return `204|`
		}
		f.calls <- c
		return `{"id":"9"}`
	}, func(ws *websocket.Conn) {
		_ = websocket.Message.Send(ws, `{"op":10,"d":{"heartbeat_interval":200}}`)
		var first gatewayPacket
		if websocket.JSON.Receive(ws, &first) != nil {
			return
		}
		if dials.Add(1) == 1 {
			if !strings.Contains(string(first.D), fmt.Sprint(intentGuilds|intentGuildMessages|intentDirectMessages|intentContent)) {
				t.Errorf("identify: %s", first.D)
			}
			_ = websocket.Message.Send(ws, `{"op":0,"s":1,"t":"READY","d":{"session_id":"sess","resume_gateway_url":`+strconv.Quote("ws://"+ws.Request().Host+"/ws/")+`}}`)
			_ = websocket.Message.Send(ws, `{"op":0,"s":5,"t":"MESSAGE_CREATE","d":{"author":{"id":"42","username":"lin"},"channel_id":"C","guild_id":"G","id":"8","content":"<@U> 你好"}}`)
			var beat gatewayPacket
			_ = websocket.JSON.Receive(ws, &beat)
			_ = websocket.Message.Send(ws, `{"op":7}`)
			return
		}
		resumed <- fmt.Sprint(first.Op, string(first.D))
		go func() {
			var beat gatewayPacket
			for websocket.JSON.Receive(ws, &beat) == nil {
				_ = websocket.Message.Send(ws, `{"op":11}`)
			}
		}()
		_ = websocket.Message.Send(ws, `{"op":0,"s":6,"t":"RESUMED","d":{}}`)
		_ = websocket.Message.Send(ws, `{"op":0,"s":7,"t":"MESSAGE_CREATE","d":{"author":{"id":"42"},"channel_id":"8","guild_id":"G","id":"20","content":"审批"}}`)
		data := <-press
		_ = websocket.Message.Send(ws, `{"op":0,"s":8,"t":"INTERACTION_CREATE","d":{"id":"i1","token":"tok","type":3,"channel_id":"8","member":{"user":{"id":"13"}},"data":{"custom_id":"`+data+`"}}}`)
		_ = websocket.Message.Send(ws, `{"op":0,"s":9,"t":"INTERACTION_CREATE","d":{"id":"i2","token":"tok","type":3,"channel_id":"8","member":{"user":{"id":"42"}},"data":{"custom_id":"`+data+`"}}}`)
		time.Sleep(20 * time.Second)
	})
	turns := make(chan Turn, 8)
	m, c := connectTo(t, f, Config{Platform: Discord, Owner: "42"}, Keys{Token: testToken}, asking(turns))
	a := await(t, turns)
	answer := await(t, f.calls)
	if a.Text != "你好" || a.Name != "lin" || answer.Path != "/channels/8/messages" || field(t, answer.Body, "content") != "**好**" {
		t.Fatalf("%+v %+v", a, answer)
	}
	if got := await(t, resumed); !strings.HasPrefix(got, "6") || !strings.Contains(got, `"seq":5`) || !strings.Contains(got, `"sess"`) {
		t.Fatal("did not resume:", got)
	}
	// Inside its thread it is talked to without a mention.
	if b := await(t, turns); b.Session != a.Session || threads.Load() != 1 {
		t.Fatalf("%+v %+v, %d threads", a, b, threads.Load())
	}
	card := await(t, f.calls).Body
	press <- field(t, card, "components", 0, "components", 0, "custom_id").(string)
	seen := map[string]bool{}
	for len(seen) < 4 {
		c := await(t, f.calls)
		switch {
		case strings.Contains(c.Path, "i1") && field(t, c.Body, "type") == 4.0:
			seen["refused"] = true
		case strings.Contains(c.Path, "i2") && field(t, c.Body, "type") == 6.0:
			seen["taken"] = true
		case c.Method == "PATCH" && strings.Contains(c.Body, "已允许"):
			seen["settled"] = true
		case strings.Contains(c.Body, "allowed=true"):
			seen["answer"] = true
		}
	}
	if s := m.Status(c.ID); !s.Connected {
		t.Fatalf("%+v", s)
	}
	if _, err := m.Test(t.Context(), c, Keys{Token: "wrong-token"}); !isKind(err, unauthorized) {
		t.Fatal(err)
	}
}

func feishuFrame(id string, sum, seq int, payload []byte) []byte {
	frame := []byte{8, 1, 16, 2, 24, 3, 32, 1}
	for k, v := range map[string]string{"type": "event", "message_id": id, "sum": fmt.Sprint(sum), "seq": fmt.Sprint(seq)} {
		frame = pbHeader(frame, k, v)
	}
	return pbBytes(frame, 8, payload)
}

func TestFeishu(t *testing.T) {
	press := make(chan string, 1)
	acks := make(chan []byte, 8)
	var tokens atomic.Int32
	f := newFake(t, func(f *fakeServer, c apiCall) string {
		switch c.Path {
		case "/open-apis/auth/v3/tenant_access_token/internal":
			if !strings.Contains(c.Body, testToken) {
				return `{"code":10014}`
			}
			return fmt.Sprintf(`{"code":0,"tenant_access_token":"t%d","expire":7200}`, tokens.Add(1))
		case "/open-apis/bot/v3/info":
			if c.Auth == "Bearer t1" {
				return `400|{"code":99991663}` // expired early: fetched again
			}
			return `{"code":0,"bot":{"open_id":"ou_bot","app_name":"小助手"}}`
		case "/callback/ws/endpoint":
			return `{"code":0,"data":{"URL":"` + f.wsURL() + `?service_id=3"}}`
		}
		f.calls <- c
		if strings.Contains(c.Body, "reply_in_thread") {
			return `400|{"code":230071}` // this group takes no topics
		}
		return `{"code":0,"data":{"message_id":"om_out"}}`
	}, func(ws *websocket.Conn) {
		send := func(id, event string) {
			b := []byte(event)
			_ = websocket.Message.Send(ws, feishuFrame(id, 2, 0, b[:20]))
			_ = websocket.Message.Send(ws, feishuFrame(id, 2, 1, b[20:]))
			var ack []byte
			if websocket.Message.Receive(ws, &ack) == nil {
				acks <- ack
			}
		}
		send("ev1", `{"header":{"event_type":"im.message.receive_v1"},"event":{"sender":{"sender_id":{"open_id":"ou_42"},"sender_type":"user"},"message":{"message_id":"om_8","chat_id":"oc","chat_type":"group","message_type":"post","content":"{\"title\":\"\",\"content\":[[{\"tag\":\"at\",\"user_id\":\"@_user_1\"},{\"tag\":\"text\",\"text\":\"你好\"}]]}","mentions":[{"id":{"open_id":"ou_bot"},"key":"@_user_1"}]}}}`)
		send("ev2", `{"header":{"event_type":"im.message.receive_v1"},"event":{"sender":{"sender_id":{"open_id":"ou_42"},"sender_type":"user"},"message":{"message_id":"om_9","root_id":"om_8","chat_id":"oc","chat_type":"group","message_type":"text","content":"{\"text\":\"审批\"}"}}}`)
		data := <-press
		for _, who := range []string{"ou_13", "ou_42"} {
			send("ev-"+who, `{"header":{"event_type":"card.action.trigger"},"event":{"operator":{"open_id":"`+who+`"},"action":{"value":{"alcove":"`+data+`"}},"context":{"open_chat_id":"oc"}}}`)
		}
		var rest []byte
		for websocket.Message.Receive(ws, &rest) == nil {
		}
	})
	turns := make(chan Turn, 8)
	m, c := connectTo(t, f, Config{Platform: Feishu, Owner: "ou_42", AppID: "cli_abc"}, Keys{Token: testToken}, asking(turns))
	a, b := await(t, turns), await(t, turns)
	if a.Text != "你好" || b.Text != "审批" || a.Session != b.Session {
		t.Fatalf("%+v %+v", a, b)
	}
	var card, data string
	for data == "" {
		c := await(t, f.calls)
		if !strings.HasPrefix(c.Path, "/open-apis/im/v1/messages/om_") || !strings.HasSuffix(c.Path, "/reply") {
			t.Fatalf("%+v", c)
		}
		card = field(t, c.Body, "content").(string)
		if strings.Contains(card, "callback") && !strings.Contains(c.Body, "reply_in_thread") {
			data = field(t, card, "body", "elements", 1, "behaviors", 0, "value", "alcove").(string)
		}
	}
	press <- data
	toast := func() string {
		_, raw, _ := bytes.Cut(await(t, acks), []byte(`"data":"`))
		raw, _, _ = bytes.Cut(raw, []byte(`"`))
		out, _ := base64.StdEncoding.DecodeString(string(raw))
		return string(out)
	}
	await(t, acks)
	await(t, acks)
	if got := toast(); !strings.Contains(got, "只有本人") {
		t.Fatal(got)
	}
	if got := toast(); !strings.Contains(got, "success") {
		t.Fatal(got)
	}
	seen := map[string]bool{}
	for len(seen) < 2 {
		c := await(t, f.calls)
		if c.Method == "PATCH" && strings.Contains(c.Body, "已允许") {
			seen["settled"] = true
		}
		if strings.Contains(c.Body, "allowed=true") && strings.Contains(c.Body, "uuid") {
			seen["answer"] = true
		}
	}
	if _, err := m.Test(t.Context(), c, Keys{Token: "wrong-secret"}); !isKind(err, unauthorized) {
		t.Fatal(err)
	}
}

func TestFeishuRejectsMalformedFrames(t *testing.T) {
	for _, b := range [][]byte{{42, 5, 1}, {66, 255}, {8}, {0}, {42, 1, 0}} {
		if _, _, err := (fragments{}).decode(b); err == nil {
			t.Fatalf("accepted %x", b)
		}
	}
}

func TestWebhook(t *testing.T) {
	got := make(chan apiCall, 16)
	var sign atomic.Value
	hook := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/moved" {
			http.Redirect(w, r, "/elsewhere", http.StatusTemporaryRedirect)
			return
		}
		body, _ := io.ReadAll(r.Body)
		sign.Store(r.Header.Get("X-Alcove-Signature"))
		got <- apiCall{Path: r.URL.Path, Auth: r.Header.Get("Authorization"), Body: string(body)}
	}))
	defer hook.Close()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	ln.Close()
	m, c := connectTo(t, nil, Config{Platform: Webhook, Owner: "me", Port: port}, Keys{Token: testToken, Aux: hook.URL + "/in"}, asking(make(chan Turn, 8)))
	eventually(t, "it listens", func() bool { return m.Status(c.ID).Connected })
	if _, err := m.Test(t.Context(), c, Keys{}); err != nil { // while it holds the port itself
		t.Fatal(err)
	}
	if v := await(t, got); v.Path != "/in" || field(t, v.Body, "type") != "test" {
		t.Fatalf("%+v", v)
	}
	if _, err := m.Test(t.Context(), c, Keys{Aux: hook.URL + "/moved"}); err == nil {
		t.Fatal("followed a redirect")
	}
	post := func(auth, body string) int {
		req, _ := http.NewRequest("POST", fmt.Sprintf("http://127.0.0.1:%d/chat", port), strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+auth)
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		return res.StatusCode
	}
	msg := func(id, sender, text string) string {
		return fmt.Sprintf(`{"id":%q,"sender":%q,"chat":"dm","thread":"a","text":%q,"account":"x","topic":true}`, id, sender, text)
	}
	if a, b, c := post("nope", msg("1", "me", "hi")), post(testToken, msg("2", "you", "hi")), post(testToken, `{"id":"3"}`); a != 401 || b != 403 || c != 400 {
		t.Fatal(a, b, c)
	}
	if code := post(testToken, msg("4", "me", "审批")); code != 202 {
		t.Fatal(code)
	}
	prompt := await(t, got)
	if field(t, prompt.Body, "type") != "prompt" || field(t, prompt.Body, "options", 0) != "允许" || prompt.Auth != "" || !strings.HasPrefix(sign.Load().(string), "sha256=") {
		t.Fatalf("%+v", prompt)
	}
	if code := post(testToken, msg("5", "me", "允许 "+verdictCode(t, field(t, prompt.Body, "text").(string)))); code != 202 {
		t.Fatal(code)
	}
	if v := await(t, got); field(t, v.Body, "text") != "allowed=true" || field(t, v.Body, "thread") != "a" {
		t.Fatalf("%+v", v)
	}
}

// A CONNECT proxy in front of the platform carries both the API calls' host
// and the long connection.
func TestLongConnectionGoesThroughTheProxy(t *testing.T) {
	target := httptest.NewServer(websocket.Server{Handler: func(ws *websocket.Conn) { _ = websocket.JSON.Send(ws, "hello") }})
	defer target.Close()
	asked := make(chan string, 1)
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked <- r.Method + " " + r.Host + " " + r.Header.Get("Proxy-Authorization")
		up, err := net.Dial("tcp", target.Listener.Addr().String())
		if err != nil {
			t.Error(err)
			return
		}
		w.WriteHeader(200)
		down, sent, err := w.(http.Hijacker).Hijack()
		if err != nil {
			t.Error(err)
			return
		}
		// What the client sent before the hijack is in sent, not in down.
		go func() { _, _ = io.Copy(up, sent); up.Close() }()
		_, _ = io.Copy(down, up)
		down.Close()
	}))
	defer proxy.Close()
	m := testManager(t, nil)
	via, _ := url.Parse("http://user:pass@" + proxy.Listener.Addr().String())
	m.Proxy = func(context.Context) ProxyFunc { return func(*url.URL) (*url.URL, error) { return via, nil } }
	l, _ := testLink(t, m, Config{Owner: "42"})
	l.refreshClient()
	s, err := l.dial("ws://127.0.0.1:9/x")
	if err != nil {
		t.Fatal(err)
	}
	defer s.close()
	var hi string
	if err = s.receive(&hi); err != nil || hi != "hello" {
		t.Fatal(hi, err)
	}
	if got := await(t, asked); got != "CONNECT 127.0.0.1:9 Basic "+base64.StdEncoding.EncodeToString([]byte("user:pass")) {
		t.Fatal(got)
	}
}

func TestReconnectsAndNoticesADeadConnection(t *testing.T) {
	var dials atomic.Int32
	f := newFake(t, func(f *fakeServer, c apiCall) string {
		if c.Path == "/auth.test" {
			if dials.Add(1) == 1 {
				return `503|`
			}
			return `{"ok":true,"team_id":"T","user_id":"U"}`
		}
		return `{"ok":true,"url":"` + f.wsURL() + `"}`
	}, func(ws *websocket.Conn) { time.Sleep(20 * time.Second) })
	m, c := connectTo(t, f, Config{Platform: Slack, Owner: "U42"}, Keys{Token: testToken, Aux: "xapp-fake-token"}, nil)
	eventually(t, "it says why it waits", func() bool { return strings.Contains(m.Status(c.ID).Text, "秒后重连") })
	eventually(t, "it is back", func() bool { return m.Status(c.ID).Connected })
	m.mu.Lock()
	l := m.running[c.ID]
	m.mu.Unlock()
	// The server above answers no pings: reading must not wait forever.
	s, err := l.dial(f.wsURL())
	if err != nil {
		t.Fatal(err)
	}
	defer s.close()
	s.raw.idle.Store(int64(50 * time.Millisecond))
	var v any
	if err = s.receive(&v); err == nil {
		t.Fatal("a silent connection passed for a live one")
	}
	if _, err = m.Save(Config{ID: c.ID, Platform: Slack}, Keys{}); err != nil || l.ctx.Err() == nil {
		t.Fatal("switching it off left it running", err)
	}
}
