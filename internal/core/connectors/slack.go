package connectors

import (
	"context"
	"strings"
	"time"

	"golang.org/x/net/websocket"
)

type slackEnvelope struct {
	ID      string `json:"envelope_id"`
	Type    string
	Payload struct {
		Team  string `json:"team_id"`
		Event struct {
			Type, Subtype, Channel, User, Text, TS string
			Kind                                   string `json:"channel_type"`
			Bot                                    string `json:"bot_id"`
			Root                                   string `json:"thread_ts"`
		}
	}
}

func (l *link) slack(test bool) error {
	var auth struct {
		OK   bool
		User string `json:"user_id"`
		Team string `json:"team_id"`
	}
	if l.api(l.ctx, "/auth.test", "Bearer "+l.keys.Token, object{}, &auth) != nil || !auth.OK || auth.User == "" || auth.Team == "" {
		return errProtocol
	}
	var endpoint struct {
		OK  bool
		URL string
	}
	if l.api(l.ctx, "/apps.connections.open", "Bearer "+l.keys.Aux, object{}, &endpoint) != nil || !endpoint.OK {
		return errProtocol
	}
	if test {
		return nil
	}
	ws, err := l.socket(endpoint.URL)
	if err != nil {
		return err
	}
	defer ws.Close()
	return l.listen(ws, 20*time.Minute, nil, func() error {
		var env slackEnvelope
		if err := websocket.JSON.Receive(ws, &env); err != nil {
			return err
		}
		if env.Type == "disconnect" {
			return errProtocol
		}
		if env.ID != "" {
			if err := sendFrame(ws, object{"envelope_id": env.ID}); err != nil {
				return err
			}
		}
		e := env.Payload.Event
		if env.Type != "events_api" || env.Payload.Team != auth.Team || e.User == auth.User || e.Bot != "" || e.Subtype != "" || e.Type != "message" && e.Type != "app_mention" {
			return nil
		}
		tag := "<@" + auth.User + ">"
		direct := e.Kind == "im" || strings.HasPrefix(e.Channel, "D")
		if !direct && !strings.Contains(e.Text, tag) && e.Type != "app_mention" && e.Root == "" {
			return nil
		}
		root := e.Root
		if !direct && root == "" {
			root = e.TS
		}
		m := message{ID: e.TS, Sender: e.User, Chat: e.Channel, Thread: root, Text: strings.ReplaceAll(e.Text, tag, ""), account: auth.Team + "/" + auth.User}
		if !direct && e.Type != "app_mention" && !strings.Contains(e.Text, tag) && l.resolve(m, root) == "" {
			return nil
		}
		if l.receive(m) == 202 {
			l.alias(m, root)
		}
		return nil
	})
}
func (l *link) sendSlack(ctx context.Context, m message, text string) error {
	data := object{"channel": m.Chat, "text": text, "mrkdwn": false, "unfurl_links": false, "unfurl_media": false}
	if m.Thread != "" {
		data["thread_ts"] = m.Thread
	}
	var res struct{ OK bool }
	if l.api(ctx, "/chat.postMessage", "Bearer "+l.keys.Token, data, &res) != nil || !res.OK {
		return errProtocol
	}
	return nil
}
