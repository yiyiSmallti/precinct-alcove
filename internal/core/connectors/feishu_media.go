package connectors

import (
	"context"
	"encoding/json"
	"net/url"
	"regexp"
	"strconv"
	"time"
)

func feishuTime(ms string) time.Time {
	n, err := strconv.ParseInt(ms, 10, 64)
	if err != nil || n <= 0 {
		return time.Time{}
	}
	return time.UnixMilli(n)
}

// feishuFiles are the files of a message of one kind.
func feishuFiles(on, kind, content string) []attachment {
	type node struct {
		Tag   string `json:"tag"`
		Image string `json:"image_key"`
		File  string `json:"file_key"`
		Name  string `json:"file_name"`
	}
	one := func(kind string, n node) []attachment {
		switch kind {
		case "image", "img":
			return []attachment{{Key: n.Image, Name: "图片", Kind: "image", On: on}}
		case "file":
			return []attachment{{Key: n.File, Name: n.Name, Kind: "file", On: on}}
		case "audio":
			return []attachment{{Name: "语音", On: on}}
		case "media":
			return []attachment{{Name: "视频", On: on}}
		case "sticker":
			return []attachment{{Name: "表情", On: on}}
		}
		return nil
	}
	if kind != "post" {
		var n node
		_ = json.Unmarshal([]byte(content), &n)
		return one(kind, n)
	}
	var body struct {
		Content [][]node `json:"content"`
	}
	_ = json.Unmarshal([]byte(content), &body)
	var out []attachment
	for _, row := range body.Content {
		for _, n := range row {
			out = append(out, one(n.Tag, n)...)
		}
	}
	return out
}

func (f *feishu) fetch(ctx context.Context, a attachment) ([]byte, error) {
	address := f.base + "/open-apis/im/v1/messages/" + url.PathEscape(a.On) + "/resources/" + url.PathEscape(a.Key) + "?type=" + a.Kind
	for fresh := false; ; fresh = true {
		auth, err := f.token(ctx)
		if err != nil {
			return nil, err
		}
		data, _, err := f.download(ctx, address, auth)
		if err == nil {
			return data, nil
		}
		var v verdict
		if json.Unmarshal(data, &v) != nil || v.Code == 0 {
			return nil, err
		}
		if v.expired() && !fresh {
			f.mu.Lock()
			f.bearer = ""
			f.mu.Unlock()
			continue
		}
		if v.Code == 234037 {
			return nil, errTooBig
		}
		return nil, v.err()
	}
}

func (f *feishu) history(ctx context.Context, kind, id string, n int) ([]Line, error) {
	q := url.Values{"container_id_type": {kind}, "container_id": {id}, "sort_type": {"ByCreateTimeDesc"}, "page_size": {strconv.Itoa(n)}}
	var res struct {
		Data struct {
			Items []struct {
				ID      string `json:"message_id"`
				Type    string `json:"msg_type"`
				Created string `json:"create_time"`
				Deleted bool   `json:"deleted"`
				Sender  struct {
					ID   string `json:"id"`
					Type string `json:"sender_type"`
				} `json:"sender"`
				Body struct {
					Content string `json:"content"`
				} `json:"body"`
				Mentions []struct {
					Key  string `json:"key"`
					Name string `json:"name"`
				} `json:"mentions"`
			} `json:"items"`
		} `json:"data"`
	}
	if err := f.call(ctx, "GET", "/open-apis/im/v1/messages?"+q.Encode(), nil, &res); err != nil {
		return nil, err
	}
	var out []Line
	for _, v := range res.Data.Items {
		if v.Deleted {
			continue
		}
		text, _ := feishuText(v.Type, v.Body.Content)
		for _, tag := range v.Mentions {
			if tag.Key != "" {
				text = regexp.MustCompile(regexp.QuoteMeta(tag.Key)+`\b`).ReplaceAllLiteralString(text, "@"+tag.Name)
			}
		}
		for _, a := range feishuFiles(v.ID, v.Type, v.Body.Content) {
			text += "［" + plainName(a.Name) + "］"
		}
		out = append(out, Line{ID: v.ID, Sender: v.Sender.ID, Text: text, At: feishuTime(v.Created), Self: v.Sender.ID == f.cfg.AppID})
	}
	return newest(out, n), nil
}

// past asks for one more than it needs: the message itself comes first.
func (f *feishu) past(ctx context.Context, m message, n int) ([]Line, string, error) {
	kind, id := "chat", m.Chat
	if m.origin != "" {
		kind, id = "thread", m.origin
	}
	lines, err := f.history(ctx, kind, id, min(n+1, maxPast))
	if isKind(err, refused) {
		err = fail(refused, "应用没有开通「获取群组中所有消息」权限（im:message.group_msg）")
	}
	return lines, "", err
}

func (f *feishu) places(ctx context.Context) ([]Place, error) {
	var out []Place
	page := ""
	for range 5 {
		var res struct {
			Data struct {
				Items []struct {
					ID   string `json:"chat_id"`
					Name string `json:"name"`
				} `json:"items"`
				More bool   `json:"has_more"`
				Next string `json:"page_token"`
			} `json:"data"`
		}
		if err := f.call(ctx, "GET", "/open-apis/im/v1/chats?page_size=100&page_token="+url.QueryEscape(page), nil, &res); err != nil {
			return nil, err
		}
		for _, c := range res.Data.Items {
			out = append(out, Place{c.ID, c.Name})
		}
		if page = res.Data.Next; !res.Data.More || page == "" {
			break
		}
	}
	return out, nil
}

func (f *feishu) recent(ctx context.Context, place string, n int) ([]Line, error) {
	return f.history(ctx, "chat", place, n)
}
