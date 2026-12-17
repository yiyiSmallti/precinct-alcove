package connectors

import (
	"context"
	"encoding/json"
	"net/url"
	"strconv"
	"strings"
	"time"

	"golang.org/x/net/websocket"
)

func (l *link) tenant(ctx context.Context) (string, error) {
	var res struct {
		Code  int
		Token string `json:"tenant_access_token"`
	}
	data := object{"app_id": l.cfg.AppID, "app_secret": l.keys.Token}
	if l.api(ctx, "/open-apis/auth/v3/tenant_access_token/internal", "", data, &res) != nil || res.Code != 0 || res.Token == "" {
		return "", errProtocol
	}
	return "Bearer " + res.Token, nil
}

type openID struct {
	Open string `json:"open_id"`
}

func (l *link) feishu(test bool) error {
	auth, err := l.tenant(l.ctx)
	if err != nil {
		return err
	}
	var info struct {
		Code int
		Bot  openID
		Data struct{ Bot openID }
	}
	if l.api(l.ctx, "/open-apis/bot/v3/info", auth, nil, &info) != nil || info.Code != 0 {
		return errProtocol
	}
	self := info.Bot.Open
	if self == "" {
		self = info.Data.Bot.Open
	}
	var res struct {
		Code int
		Data struct {
			URL          string
			ClientConfig struct{ PingInterval int }
		}
	}
	data := object{"AppID": l.cfg.AppID, "AppSecret": l.keys.Token}
	if self == "" || l.api(l.ctx, "/callback/ws/endpoint", "", data, &res) != nil || res.Code != 0 {
		return errProtocol
	}
	u, err := url.Parse(res.Data.URL)
	if err != nil {
		return errProtocol
	}
	service, err := strconv.ParseUint(u.Query().Get("service_id"), 10, 32)
	if err != nil {
		return errProtocol
	}
	if test {
		return nil
	}
	ws, err := l.socket(res.Data.URL)
	if err != nil {
		return err
	}
	defer ws.Close()
	period := res.Data.ClientConfig.PingInterval
	if period <= 0 || period > 600 {
		period = 120
	}
	parts := fragments{}
	ping := func() error { return websocket.Message.Send(ws, feishuPing(service)) }
	return l.listen(ws, time.Duration(period)*time.Second, ping, func() error {
		var b []byte
		if err := websocket.Message.Receive(ws, &b); err != nil {
			return err
		}
		payload, ack, err := parts.decode(b)
		if err != nil || ack == nil {
			return err
		}
		l.routeFeishu(self, payload)
		ws.SetWriteDeadline(time.Now().Add(10 * time.Second))
		return websocket.Message.Send(ws, ack)
	})
}
func (l *link) routeFeishu(self string, payload []byte) {
	var env struct {
		Header struct {
			Type string `json:"event_type"`
			App  string `json:"app_id"`
		}
		Event struct {
			Sender struct {
				ID   openID `json:"sender_id"`
				Type string `json:"sender_type"`
			}
			Message struct {
				ID       string `json:"message_id"`
				Chat     string `json:"chat_id"`
				Kind     string `json:"chat_type"`
				Type     string `json:"message_type"`
				Root     string `json:"root_id"`
				Thread   string `json:"thread_id"`
				Content  string
				Mentions []struct {
					Key string
					ID  openID
				}
			}
		}
	}
	if json.Unmarshal(payload, &env) != nil || env.Header.Type != "im.message.receive_v1" || env.Header.App != "" && env.Header.App != l.cfg.AppID {
		return
	}
	s, e := env.Event.Sender, env.Event.Message
	if s.Type != "user" || s.ID.Open == self || e.Type != "text" {
		return
	}
	var body struct{ Text string }
	if json.Unmarshal([]byte(e.Content), &body) != nil {
		return
	}
	mentioned := false
	for _, tag := range e.Mentions {
		if tag.ID.Open == self && tag.Key != "" {
			mentioned = true
			body.Text = strings.ReplaceAll(body.Text, tag.Key, "")
		}
	}
	m := message{ID: e.ID, Sender: s.ID.Open, Chat: e.Chat, Text: body.Text, account: l.cfg.AppID}
	if e.Kind != "p2p" {
		m.Thread = e.Root
		if m.Thread == "" {
			m.Thread = e.Thread
		}
		if root := l.resolve(m, m.Thread); root != "" {
			m.Thread = root
		} else if !mentioned {
			return
		}
		if m.Thread == "" {
			m.Thread = e.ID
		}
		m.topic = true
	}
	if l.receive(m) == 202 {
		l.alias(m, m.Thread)
	}
}
func (l *link) sendFeishu(ctx context.Context, m message, text string) error {
	auth, err := l.tenant(ctx)
	if err != nil {
		return err
	}
	content, _ := json.Marshal(object{"text": text})
	body := object{"msg_type": "text", "content": string(content), "reply_in_thread": m.topic}
	var res struct {
		Code int
		Data struct {
			Thread string `json:"thread_id"`
		}
	}
	if l.api(ctx, "/open-apis/im/v1/messages/"+url.PathEscape(m.ID)+"/reply", auth, body, &res) != nil || res.Code != 0 {
		return errProtocol
	}
	l.alias(m, res.Data.Thread)
	return nil
}
