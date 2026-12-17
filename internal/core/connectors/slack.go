package connectors

import (
	"context"
	"encoding/json"
	"strconv"
	"strings"
	"time"
)

// slack receives over Socket Mode with the app-level token and answers with
// the bot token of an app the user made.
type slack struct {
	*link
	self, team string
}

type slackEnvelope struct {
	ID      string          `json:"envelope_id"`
	Type    string          `json:"type"`
	Payload json.RawMessage `json:"payload"`
}

type slackEvent struct {
	Type    string            `json:"type"`
	Subtype string            `json:"subtype"`
	Channel string            `json:"channel"`
	Kind    string            `json:"channel_type"`
	User    string            `json:"user"`
	Bot     string            `json:"bot_id"`
	Text    string            `json:"text"`
	TS      string            `json:"ts"`
	Root    string            `json:"thread_ts"`
	Files   []slackFile       `json:"files"`
}

// call is a Web API call. Slack answers 200 and says no in the body.
func (s *slack) call(ctx context.Context, method, token string, in, out any) error {
	var raw json.RawMessage
	if err := s.api(ctx, "POST", "/"+method, "Bearer "+token, in, &raw); err != nil {
		return err
	}
	return slackAnswer(raw, out)
}

func slackAnswer(raw json.RawMessage, out any) error {
	var res struct {
		OK     bool   `json:"ok"`
		Error  string `json:"error"`
		Needed string `json:"needed"`
	}
	if json.Unmarshal(raw, &res) != nil {
		return malformed()
	}
	if res.OK {
		if out != nil && json.Unmarshal(raw, out) != nil {
			return malformed()
		}
		return nil
	}
	switch res.Error {
	case "invalid_auth", "not_authed", "account_inactive", "token_revoked", "token_expired", "not_allowed_token_type":
		return fail(unauthorized, badToken)
	case "missing_scope":
		if idPattern.MatchString(res.Needed) {
			return fail(refused, "应用缺少权限 "+res.Needed+"，请添加后重新安装")
		}
		return fail(refused, "应用缺少权限，请添加后重新安装")
	case "not_in_channel", "channel_not_found":
		return fail(refused, "机器人不在这个频道里")
	case "ratelimited", "internal_error", "service_unavailable", "request_timeout", "fatal_error":
		return fail(temporary, "Slack 暂时不可用")
	}
	return fail(refused, "Slack 拒绝了请求")
}

func (s *slack) who() (name string, err error) {
	var auth struct {
		User string `json:"user_id"`
		Team string `json:"team_id"`
		Name string `json:"user"`
		Site string `json:"team"`
	}
	if err = s.call(s.ctx, "auth.test", s.keys.Token, object{}, &auth); err != nil {
		return "", err
	}
	if auth.User == "" || auth.Team == "" {
		return "", malformed()
	}
	s.self, s.team = auth.User, auth.Team
	return auth.Name + "（" + auth.Site + "）", nil
}

func (s *slack) open() (string, error) {
	var res struct {
		URL string `json:"url"`
	}
	err := s.call(s.ctx, "apps.connections.open", s.keys.Aux, object{}, &res)
	if isKind(err, unauthorized) {
		err = fail(unauthorized, "应用令牌无效，请重新填写 xapp- 开头的令牌")
	} else if isKind(err, refused) {
		err = fail(refused, "打不开 Socket Mode，请开启它，并给应用令牌 connections:write 权限")
	}
	return res.URL, err
}

func (s *slack) probe() (string, error) {
	name, err := s.who()
	if err == nil {
		_, err = s.open()
	}
	return name, err
}

func (s *slack) serve() error {
	name, err := s.who()
	if err != nil {
		return err
	}
	address, err := s.open()
	if err != nil {
		return err
	}
	c, err := s.dial(address)
	if err != nil {
		return err
	}
	defer c.close()
	s.ready("已连接 " + name)
	return s.listen(c, 30*time.Second, c.ping, func() error {
		var env slackEnvelope
		if err := c.receive(&env); err != nil {
			return err
		}
		if env.Type == "disconnect" {
			return fail(temporary, "Slack 正在更换连接")
		}
		if env.ID != "" {
			if err := c.send(object{"envelope_id": env.ID}); err != nil {
				return err
			}
		}
		switch env.Type {
		case "events_api":
			var p struct {
				Team  string     `json:"team_id"`
				Event slackEvent `json:"event"`
			}
			if json.Unmarshal(env.Payload, &p) == nil && p.Team == s.team {
				s.route(p.Event)
			}
		case "interactive":
			s.pressed(env.Payload)
		}
		return nil
	})
}

func (s *slack) pressed(raw json.RawMessage) {
	type ref struct {
		ID string `json:"id"`
	}
	var p struct {
		Type      string `json:"type"`
		Team      ref    `json:"team"`
		User      ref    `json:"user"`
		Channel   ref    `json:"channel"`
		Container struct {
			Thread string `json:"thread_ts"`
		} `json:"container"`
		Actions []struct {
			Value string `json:"value"`
		} `json:"actions"`
	}
	if json.Unmarshal(raw, &p) != nil || p.Type != "block_actions" || p.Team.ID != s.team || len(p.Actions) == 0 {
		return
	}
	say, ok := s.press(p.User.ID, p.Channel.ID, p.Actions[0].Value)
	if ok {
		return // the message itself changes
	}
	data := object{"channel": p.Channel.ID, "user": p.User.ID, "text": say}
	if p.Container.Thread != "" {
		data["thread_ts"] = p.Container.Thread
	}
	go func() { _ = s.call(s.ctx, "chat.postEphemeral", s.keys.Token, data, nil) }()
}

func (s *slack) route(e slackEvent) {
	if e.User == "" || e.User == s.self || e.Bot != "" || e.Type != "message" && e.Type != "app_mention" ||
		e.Subtype != "" && e.Subtype != "file_share" && e.Subtype != "thread_broadcast" {
		return
	}
	tag := "<@" + s.self + ">"
	m := message{Account: s.team + "/" + s.self, ID: e.TS, Sender: e.User, Chat: e.Channel, Thread: e.Root, Files: len(e.Files) > 0, At: slackTime(e.TS), attach: slackAttachments(e.TS, e.Files),
		Direct: e.Kind == "im" || strings.HasPrefix(e.Channel, "D")}
	text := strings.ReplaceAll(e.Text, tag, "")
	m.Text = strings.TrimSpace(strings.NewReplacer("&lt;", "<", "&gt;", ">", "&amp;", "&").Replace(text))
	if m.Direct {
		s.receive(m)
		return
	}
	m.called = e.Type == "app_mention" || text != e.Text
	if !m.called {
		toOther := strings.HasPrefix(strings.TrimSpace(text), "<@")
		if s.bound(m.Account, m.Chat, e.Root) == "" || toOther || !s.allowed(m.Sender) {
			return
		}
	}
	if m.Thread == "" {
		m.Thread = e.TS
	}
	if s.receive(m) == 202 {
		s.bind(m, m.Thread, m.Thread)
	}
}

func (s *slack) limit() int { return 2900 }

func slackBlocks(o out) []object {
	text := object{"type": "section", "text": object{"type": "plain_text", "text": o.Text}}
	if o.Markdown {
		text = object{"type": "markdown", "text": slackMarkdown(o.Text)}
	}
	blocks := []object{text}
	var row []object
	for i, b := range o.Buttons {
		e := object{"type": "button", "action_id": "alcove-" + strconv.Itoa(i), "value": b.Data, "text": object{"type": "plain_text", "text": clip(b.Label, 70)}}
		if b.Look != "" {
			e["style"] = b.Look
		}
		row = append(row, e)
	}
	if row != nil {
		blocks = append(blocks, object{"type": "actions", "elements": row})
	}
	return blocks
}

func (s *slack) post(ctx context.Context, m message, o out) (string, error) {
	data := object{"channel": m.Chat, "text": htmlText.Replace(o.Text), "mrkdwn": false, "unfurl_links": false, "unfurl_media": false, "blocks": slackBlocks(o)}
	if m.Thread != "" {
		data["thread_ts"] = m.Thread
	}
	var res struct {
		TS string `json:"ts"`
	}
	err := s.call(ctx, "chat.postMessage", s.keys.Token, data, &res)
	if o.Markdown && isKind(err, refused) {
		delete(data, "blocks")
		err = s.call(ctx, "chat.postMessage", s.keys.Token, data, &res)
	}
	return res.TS, err
}

func (s *slack) edit(ctx context.Context, m message, id string, o out) error {
	return s.call(ctx, "chat.update", s.keys.Token, object{"channel": m.Chat, "ts": id, "text": htmlText.Replace(o.Text), "blocks": slackBlocks(o)}, nil)
}

func (s *slack) remove(ctx context.Context, m message, id string) error {
	return s.call(ctx, "chat.delete", s.keys.Token, object{"channel": m.Chat, "ts": id}, nil)
}
