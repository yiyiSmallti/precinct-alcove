package connectors

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/net/websocket"
)

func TestConnectorPlatformRoundTrips(t *testing.T) {
	for _, p := range []string{Telegram, Slack, Discord, Feishu} {
		t.Run(p, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
			defer cancel()
			incoming := make(chan Turn, 4)
			l := testLink(t, p, func(ctx context.Context, turn Turn) (string, error) { incoming <- turn; return "测试回复", nil })
			l.ctx = ctx
			l.cfg.AppID = "cli_abc"
			l.keys.Aux = "xapp-fake"
			mux := http.NewServeMux()
			server := httptest.NewServer(mux)
			defer server.Close()
			l.base = server.URL
			wsURL := "ws" + strings.TrimPrefix(server.URL, "http") + "/ws"
			result := make(chan string, 2)
			confirmed := make(chan bool, 2)
			mux.Handle("/ws", websocket.Handler(func(ws *websocket.Conn) {
				defer ws.Close()
				ws.SetDeadline(time.Now().Add(5 * time.Second))
				switch p {
				case Slack:
					websocket.Message.Send(ws, `{"envelope_id":"env","type":"events_api","payload":{"team_id":"T","event":{"type":"app_mention","user":"42","channel":"C","text":"<@U> 你好","ts":"8","thread_ts":"7"}}}`)
					var ack struct {
						ID string `json:"envelope_id"`
					}
					confirmed <- websocket.JSON.Receive(ws, &ack) == nil && ack.ID == "env"
				case Discord:
					websocket.Message.Send(ws, `{"op":10,"d":{"heartbeat_interval":150}}`)
					var identify gatewayPacket
					if websocket.JSON.Receive(ws, &identify) != nil || identify.Op != 2 {
						confirmed <- false
						return
					}
					websocket.Message.Send(ws, `{"op":0,"s":9,"t":"MESSAGE_CREATE","d":{"author":{"id":"42"},"channel_id":"C","guild_id":"G","id":"8","content":"<@U> 你好"}}`)
					var heartbeat gatewayPacket
					confirmed <- websocket.JSON.Receive(ws, &heartbeat) == nil && heartbeat.Op == 1 && string(heartbeat.D) == "9"
					websocket.Message.Send(ws, `{"op":11}`)
				case Feishu:
					payload := []byte(`{"header":{"event_type":"im.message.receive_v1"},"event":{"sender":{"sender_id":{"open_id":"42"},"sender_type":"user"},"message":{"message_id":"8","root_id":"7","chat_id":"C","chat_type":"group","message_type":"text","content":"{\"text\":\"@_bot 你好\"}","mentions":[{"id":{"open_id":"U"},"key":"@_bot"}]}}}`)
					for i, b := range [][]byte{payload[:20], payload[20:]} {
						frame := []byte{8, 1, 16, 2, 24, 3, 32, 1}
						for k, v := range map[string]string{"type": "event", "message_id": "ev1", "sum": "2", "seq": fmt.Sprint(i)} {
							frame = pbHeader(frame, k, v)
						}
						websocket.Message.Send(ws, pbBytes(frame, 8, b))
					}
					var ack []byte
					confirmed <- websocket.Message.Receive(ws, &ack) == nil && bytes.Contains(ack, []byte(`"code":200`))
				}
				<-ctx.Done()
			}))
			mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
				raw, _ := io.ReadAll(r.Body)
				write := func(s string) { io.WriteString(w, s) }
				switch r.URL.Path {
				case "/bot" + l.keys.Token + "/getMe":
					write(`{"ok":true,"result":{"id":55,"username":"chat_bot"}}`)
				case "/bot" + l.keys.Token + "/getUpdates":
					if strings.Contains(string(raw), `"offset":3`) {
						confirmed <- true
						<-ctx.Done()
						return
					}
					write(`{"ok":true,"result":[{"update_id":1,"message":{"message_id":1,"from":{"id":42},"chat":{"id":-5,"type":"group"},"text":"@chat_bot_other 你好"}},{"update_id":2,"message":{"message_id":8,"from":{"id":42},"chat":{"id":-5,"type":"group"},"message_thread_id":7,"is_topic_message":true,"text":"@Chat_bot 你好"}}]}`)
				case "/bot" + l.keys.Token + "/sendMessage":
					result <- string(raw)
					write(`{"ok":true,"result":{"message_id":9}}`)
				case "/auth.test":
					write(`{"ok":true,"team_id":"T","user_id":"U"}`)
				case "/apps.connections.open":
					if r.Header.Get("Authorization") != "Bearer "+l.keys.Aux {
						t.Error("app token")
					}
					fmt.Fprintf(w, `{"ok":true,"url":%q}`, wsURL)
				case "/chat.postMessage":
					result <- string(raw)
					write(`{"ok":true}`)
				case "/users/@me":
					write(`{"id":"U"}`)
				case "/gateway/bot":
					fmt.Fprintf(w, `{"url":%q}`, wsURL)
				case "/channels/C/messages":
					result <- string(raw)
					write(`{"id":"9"}`)
				case "/open-apis/auth/v3/tenant_access_token/internal":
					write(`{"code":0,"tenant_access_token":"tenant"}`)
				case "/open-apis/bot/v3/info":
					write(`{"code":0,"bot":{"open_id":"U"}}`)
				case "/callback/ws/endpoint":
					fmt.Fprintf(w, `{"code":0,"data":{"URL":%q}}`, wsURL+"?service_id=3")
				case "/open-apis/im/v1/messages/8/reply":
					result <- string(raw)
					write(`{"code":0}`)
				default:
					t.Errorf("unexpected path in %s", p)
					w.WriteHeader(404)
				}
			})
			done := make(chan error, 1)
			go func() { done <- l.connect(false) }()
			defer cancel()
			turn := await(t, incoming)
			if !turn.Owner || turn.Text != "你好" || turn.Session == "" {
				t.Errorf("%+v", turn)
			}
			body := await(t, result)
			want := map[string]string{Telegram: `"message_thread_id":7`, Slack: `"thread_ts":"7"`, Discord: `"message_id":"8"`, Feishu: `"reply_in_thread":true`}[p]
			if !json.Valid([]byte(body)) || !strings.Contains(body, "测试回复") || !strings.Contains(body, want) {
				t.Fatal(body)
			}
			if !await(t, confirmed) {
				t.Fatal("missing platform ACK")
			}
			cancel()
			await(t, done)
		})
	}
}

func TestConnectorFeishuRejectsMalformedFrames(t *testing.T) {
	for _, b := range [][]byte{{42, 5, 1}, {66, 255}, {8}, {0}, {42, 1, 0}} {
		if _, _, err := (fragments{}).decode(b); err == nil {
			t.Fatalf("accepted %x", b)
		}
	}
}

func TestConnectorReconnectAndCancel(t *testing.T) {
	l := testLink(t, Telegram, nil)
	ctx, cancel := context.WithCancel(t.Context())
	l.ctx = ctx
	retry := make(chan struct{}, 1)
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "getMe") {
			if calls.Add(1) == 1 {
				w.WriteHeader(503)
				return
			}
			io.WriteString(w, `{"ok":true,"result":{"id":12,"username":"chat_bot"}}`)
			return
		}
		io.Copy(io.Discard, r.Body)
		retry <- struct{}{}
		<-r.Context().Done()
	}))
	defer server.Close()
	defer cancel()
	l.base = server.URL
	stopped := make(chan struct{})
	go func() { l.run(); close(stopped) }()
	await(t, retry)
	cancel()
	await(t, stopped)
}
