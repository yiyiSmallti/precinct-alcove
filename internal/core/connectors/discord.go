package connectors

import (
	"context"
	"encoding/json"
	"net/url"
	"runtime"
	"strings"
	"sync/atomic"
	"time"

	"golang.org/x/net/websocket"
)

type gatewayPacket struct {
	Op int
	S  *int64
	T  string
	D  json.RawMessage
}
type discordPost struct {
	ID, Content string
	Channel     string `json:"channel_id"`
	Guild       string `json:"guild_id"`
	Webhook     string `json:"webhook_id"`
	Author      struct {
		ID  string
		Bot bool
	}
	Reference struct {
		ID string `json:"message_id"`
	} `json:"message_reference"`
}

func (l *link) discord(test bool) error {
	auth := "Bot " + l.keys.Token
	var self struct{ ID string }
	if l.api(l.ctx, "/users/@me", auth, nil, &self) != nil || self.ID == "" {
		return errProtocol
	}
	var endpoint struct{ URL string }
	if l.api(l.ctx, "/gateway/bot", auth, nil, &endpoint) != nil || endpoint.URL == "" {
		return errProtocol
	}
	if test {
		return nil
	}
	ws, err := l.socket(endpoint.URL + "?v=10&encoding=json")
	if err != nil {
		return err
	}
	defer ws.Close()
	ws.SetReadDeadline(time.Now().Add(10 * time.Second))
	var hello gatewayPacket
	var info struct {
		Interval int `json:"heartbeat_interval"`
	}
	if websocket.JSON.Receive(ws, &hello) != nil || hello.Op != 10 || json.Unmarshal(hello.D, &info) != nil || info.Interval < 100 || info.Interval > 300000 {
		return errProtocol
	}
	// Mentioned messages, replies, and DMs do not require a privileged intent.
	identify := object{"token": l.keys.Token, "intents": 1 | 1<<9 | 1<<12, "properties": object{"os": runtime.GOOS, "browser": "Alcove", "device": "Alcove"}}
	if err = sendFrame(ws, object{"op": 2, "d": identify}); err != nil {
		return err
	}
	var seq atomic.Pointer[int64]
	var awaiting atomic.Bool
	heartbeat := func() error {
		awaiting.Store(true)
		return sendFrame(ws, object{"op": 1, "d": seq.Load()})
	}
	return l.listen(ws, time.Duration(info.Interval)*time.Millisecond, func() error {
		if awaiting.Load() {
			return errProtocol
		}
		return heartbeat()
	}, func() error {
		var env gatewayPacket
		if err := websocket.JSON.Receive(ws, &env); err != nil {
			return err
		}
		if env.S != nil {
			seq.Store(env.S)
		}
		switch env.Op {
		case 11:
			awaiting.Store(false)
		case 1:
			return heartbeat()
		case 7, 9:
			return errProtocol
		case 0:
			if env.T == "MESSAGE_CREATE" {
				var e discordPost
				if json.Unmarshal(env.D, &e) == nil {
					l.routeDiscord(self.ID, e)
				}
			}
		}
		return nil
	})
}
func (l *link) routeDiscord(self string, e discordPost) {
	if e.Author.Bot || e.Author.ID == self || e.Webhook != "" {
		return
	}
	text := strings.ReplaceAll(e.Content, "<@"+self+">", "")
	text = strings.ReplaceAll(text, "<@!"+self+">", "")
	m := message{account: self, ID: e.ID, Chat: e.Channel, Sender: e.Author.ID, Text: text}
	// Discord gives every native thread its own channel ID.
	if e.Guild != "" {
		if text == e.Content && l.resolve(m, e.Reference.ID) == "" {
			return
		}
		m.Thread = e.Channel
		m.reply = e.ID
	}
	l.receive(m)
}
func (l *link) sendDiscord(ctx context.Context, m message, text string) error {
	data := object{"content": text, "allowed_mentions": object{"parse": []string{}, "replied_user": false}, "flags": 4}
	if m.reply != "" {
		data["message_reference"] = object{"message_id": m.reply}
	}
	var sent struct{ ID string }
	if err := l.api(ctx, "/channels/"+url.PathEscape(m.Chat)+"/messages", "Bot "+l.keys.Token, data, &sent); err != nil {
		return err
	}
	l.alias(m, sent.ID)
	return nil
}
