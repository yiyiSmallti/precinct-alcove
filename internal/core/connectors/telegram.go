package connectors

import (
	"context"
	"encoding/json"
	"path/filepath"
	"regexp"
	"strconv"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/fsutil"
)

type tgUser struct {
	ID       json.Number
	Username string
	Bot      bool `json:"is_bot"`
}
type tgMessage struct {
	ID   json.Number `json:"message_id"`
	From tgUser
	Chat struct {
		ID   json.Number
		Type string
	}
	Text, Caption string
	Topic         bool        `json:"is_topic_message"`
	Thread        json.Number `json:"message_thread_id"`
	Reply         *tgMessage  `json:"reply_to_message"`
}

func (l *link) tg(ctx context.Context, method string, in, out any) error {
	var response struct {
		OK     bool
		Result json.RawMessage
	}
	if l.api(ctx, "/bot"+l.keys.Token+"/"+method, "", in, &response) != nil || !response.OK {
		return errProtocol
	}
	return json.Unmarshal(response.Result, out)
}
func (l *link) telegram(test bool) error {
	var self tgUser
	if l.tg(l.ctx, "getMe", object{}, &self) != nil || self.ID == "" || self.Username == "" {
		return errProtocol
	}
	if test {
		return nil
	}
	cursor := filepath.Join(l.manager.dir, "offset-"+digest(self.ID.String())+".json")
	var offset int64
	if err := fsutil.ReadJSON(cursor, &offset); err != nil {
		return err
	}
	l.status("已连接")
	for l.ctx.Err() == nil {
		var batch []struct {
			Update  int64 `json:"update_id"`
			Message tgMessage
		}
		if l.tg(l.ctx, "getUpdates", object{"offset": offset, "timeout": 30, "allowed_updates": []string{"message"}}, &batch) != nil {
			return errProtocol
		}
		for _, u := range batch {
			if u.Update < offset {
				continue
			}
			l.routeTelegram(self, u.Message)
			offset = u.Update + 1
		}
		if len(batch) > 0 {
			if err := fsutil.WriteJSON(cursor, offset, 0600); err != nil {
				return err
			}
		}
	}
	return l.ctx.Err()
}
func (l *link) routeTelegram(self tgUser, v tgMessage) {
	if v.From.Bot || v.From.ID == "" || v.From.ID == self.ID {
		return
	}
	text := v.Text
	if text == "" {
		text = v.Caption
	}
	tag := regexp.MustCompile(`(?i)(^|[^a-z0-9_])@` + regexp.QuoteMeta(self.Username) + `\b`)
	direct := v.Chat.Type == "private"
	response := v.Reply != nil && v.Reply.From.ID == self.ID
	if !direct && !response && !tag.MatchString(text) {
		return
	}
	m := message{account: self.ID.String(), ID: v.ID.String(), Chat: v.Chat.ID.String(), Sender: v.From.ID.String(), Text: tag.ReplaceAllString(text, "$1")}
	if v.Topic && v.Thread != "" {
		m.Thread = v.Thread.String()
		m.topic = true
	} else if !direct {
		m.Thread = m.ID
		if v.Reply != nil {
			id := v.Reply.ID.String()
			if root := l.resolve(m, id); root != "" {
				m.Thread = root
			} else if v.Thread != "" {
				m.Thread = v.Thread.String()
			} else {
				m.Thread = id
			}
		}
		m.reply = m.Thread
	}
	l.receive(m)
}
func (l *link) sendTelegram(ctx context.Context, m message, text string) error {
	data := object{"chat_id": m.Chat, "text": text, "link_preview_options": object{"is_disabled": true}}
	if m.topic {
		n, _ := strconv.ParseInt(m.Thread, 10, 64)
		data["message_thread_id"] = n
	}
	if m.reply != "" {
		data["reply_parameters"] = object{"message_id": json.Number(m.reply)}
	}
	var sent tgMessage
	if err := l.tg(ctx, "sendMessage", data, &sent); err != nil {
		return err
	}
	l.alias(m, sent.ID.String())
	return nil
}
