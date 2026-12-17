package connectors

import (
	"context"
	"encoding/json"
	"net/url"
	"strconv"
	"strings"
	"time"
)

type slackFile struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	MIME   string `json:"mimetype"`
	Size   int64  `json:"size"`
	Mode   string `json:"mode"`
	Access string `json:"file_access"`
}

func slackAttachments(on string, files []slackFile) []attachment {
	var out []attachment
	for _, f := range files {
		a := attachment{Key: f.ID, Name: f.Name, MIME: f.MIME, Size: f.Size, On: on}
		if f.Mode == "tombstone" || f.Mode == "external" || f.Mode == "hidden_by_limit" {
			a.Key = ""
		}
		out = append(out, a)
	}
	return out
}

// slackTime reads a message id, which is also its time.
func slackTime(ts string) time.Time {
	secs, frac, _ := strings.Cut(ts, ".")
	n, err := strconv.ParseInt(secs, 10, 64)
	if err != nil {
		return time.Time{}
	}
	micro, _ := strconv.ParseInt((frac + "000000")[:6], 10, 64)
	return time.Unix(n, micro*1000)
}

// get is a Web API call that only reads. Several of those take no JSON.
func (s *slack) get(ctx context.Context, method string, q url.Values, out any) error {
	var raw json.RawMessage
	if err := s.api(ctx, "GET", "/"+method+"?"+q.Encode(), "Bearer "+s.keys.Token, nil, &raw); err != nil {
		return err
	}
	return slackAnswer(raw, out)
}

func (s *slack) fetch(ctx context.Context, a attachment) ([]byte, error) {
	// Asked again here: what the event says of a file can be a stub.
	var res struct {
		File struct {
			MIME     string `json:"mimetype"`
			Size     int64  `json:"size"`
			Download string `json:"url_private_download"`
			View     string `json:"url_private"`
		} `json:"file"`
	}
	if err := s.get(ctx, "files.info", url.Values{"file": {a.Key}}, &res); err != nil {
		return nil, err
	}
	address := res.File.Download
	if address == "" {
		address = res.File.View
	}
	if res.File.Size > maxFileBytes {
		return nil, errTooBig
	}
	if !s.trusted(address, "slack.com") {
		return nil, fail(refused, "文件不在 Slack 上")
	}
	data, head, err := s.download(ctx, address, "Bearer "+s.keys.Token)
	if err == nil && strings.HasPrefix(head.Get("Content-Type"), "text/html") && res.File.MIME != "text/html" {
		err = fail(refused, "应用缺少权限 files:read，请添加后重新安装") // a sign-in page
	}
	return data, err
}

type slackPost struct {
	User  string      `json:"user"`
	Bot   string      `json:"bot_id"`
	Name  string      `json:"username"`
	Kind  string      `json:"subtype"`
	Text  string      `json:"text"`
	TS    string      `json:"ts"`
	Files []slackFile `json:"files"`
}

func (s *slack) lines(posts []slackPost) []Line {
	var out []Line
	for _, p := range posts {
		if p.Kind != "" && p.Kind != "file_share" && p.Kind != "thread_broadcast" && p.Kind != "bot_message" {
			continue // who joined, what was pinned
		}
		v := Line{ID: p.TS, Sender: p.User, Name: p.Name, At: slackTime(p.TS), Self: p.User == s.self,
			Text: strings.NewReplacer("&lt;", "<", "&gt;", ">", "&amp;", "&").Replace(p.Text)}
		if v.Sender == "" {
			v.Sender = p.Bot
		}
		for _, f := range p.Files {
			v.Text += "［" + plainName(f.Name) + "］"
		}
		out = append(out, v)
	}
	return out
}

func (s *slack) past(ctx context.Context, m message, n int) ([]Line, string, error) {
	q := url.Values{"channel": {m.Chat}, "latest": {m.ID}, "inclusive": {"false"}}
	var res struct {
		Messages []slackPost `json:"messages"`
		More     bool        `json:"has_more"`
		Meta     struct {
			Next string `json:"next_cursor"`
		} `json:"response_metadata"`
	}
	if m.Thread == m.ID {
		q.Set("limit", strconv.Itoa(n))
		err := s.get(ctx, "conversations.history", q, &res)
		return newest(s.lines(res.Messages), n), "", err
	}
	// A thread is told from its start.
	q.Set("ts", m.Thread)
	q.Set("limit", "200")
	var all []slackPost
	for range 5 {
		res.Messages, res.More, res.Meta.Next = nil, false, ""
		if err := s.get(ctx, "conversations.replies", q, &res); err != nil {
			return nil, "", err
		}
		all = append(all, res.Messages...)
		if !res.More || res.Meta.Next == "" {
			return newest(s.lines(all), n), "", nil
		}
		q.Set("cursor", res.Meta.Next)
	}
	return nil, "这个线程太长了。", nil
}

func (s *slack) places(ctx context.Context) ([]Place, error) {
	q := url.Values{"types": {"public_channel,private_channel"}, "exclude_archived": {"true"}, "limit": {"200"}}
	var out []Place
	for range 5 {
		var res struct {
			Channels []Place `json:"channels"`
			Meta     struct {
				Next string `json:"next_cursor"`
			} `json:"response_metadata"`
		}
		if err := s.get(ctx, "users.conversations", q, &res); err != nil {
			return nil, err
		}
		for _, c := range res.Channels {
			out = append(out, Place{c.ID, "#" + c.Name})
		}
		if res.Meta.Next == "" {
			break
		}
		q.Set("cursor", res.Meta.Next)
	}
	return out, nil
}

func (s *slack) recent(ctx context.Context, place string, n int) ([]Line, error) {
	if _, err := s.who(); err != nil {
		return nil, err
	}
	var res struct {
		Messages []slackPost `json:"messages"`
	}
	err := s.get(ctx, "conversations.history", url.Values{"channel": {place}, "limit": {strconv.Itoa(n)}}, &res)
	return newest(s.lines(res.Messages), n), err
}
