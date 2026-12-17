package connectors

import (
	"context"
	"net/url"
	"strconv"
	"strings"
	"time"
)

type discordFile struct {
	Name string `json:"filename"`
	MIME string `json:"content_type"`
	Size int64  `json:"size"`
	URL  string `json:"url"`
}

func (u discordUser) shown() string {
	if u.Global != "" {
		return u.Global
	}
	return u.Name
}

func (p discordPost) files() []attachment {
	var out []attachment
	for _, f := range p.Attachments {
		out = append(out, attachment{Key: f.URL, Name: f.Name, MIME: f.MIME, Size: f.Size, On: p.ID})
	}
	return out
}

// snowflakeTime is when the thing with a Discord id was made.
func snowflakeTime(id string) time.Time {
	n, err := strconv.ParseInt(id, 10, 64)
	if err != nil {
		return time.Time{}
	}
	return time.UnixMilli(n>>22 + 1420070400000)
}

func (d *discord) fetch(ctx context.Context, a attachment) ([]byte, error) {
	if !d.trusted(a.Key, "cdn.discordapp.com", "media.discordapp.net") {
		return nil, fail(refused, "文件不在 Discord 上")
	}
	data, _, err := d.download(ctx, a.Key, "") // the address is signed
	return data, err
}

func (d *discord) line(p discordPost) Line {
	v := Line{ID: p.ID, Sender: p.Author.ID, Name: p.Author.shown(), Text: p.Content, At: snowflakeTime(p.ID), Self: p.Author.ID == d.self}
	for _, f := range p.Attachments {
		v.Text += "［" + plainName(f.Name) + "］"
	}
	return v
}

func (d *discord) history(ctx context.Context, channel, before string, n int) (lines []Line, hidden bool, err error) {
	path := "/channels/" + url.PathEscape(channel) + "/messages?limit=" + strconv.Itoa(n)
	if before != "" {
		path += "&before=" + url.QueryEscape(before)
	}
	var posts []discordPost
	if err = d.api(ctx, "GET", path, d.auth(), nil, &posts); err != nil {
		if isKind(err, refused) {
			err = fail(refused, "机器人缺少「读取消息历史」权限")
		}
		return nil, false, err
	}
	for _, p := range posts {
		if p.Type != 0 && p.Type != 19 {
			continue
		}
		v := d.line(p)
		hidden = hidden || v.Text == "" && !v.Self
		lines = append(lines, v)
	}
	return newest(lines, n), hidden, nil
}

const discordBlind = "应用没有开启 Message Content Intent，看不到别人说的内容。"

func (d *discord) past(ctx context.Context, m message, n int) ([]Line, string, error) {
	lines, hidden, err := d.history(ctx, m.origin, m.ID, n)
	if hidden && d.intents&intentContent == 0 {
		return lines, discordBlind, err
	}
	return lines, "", err
}

func (d *discord) places(ctx context.Context) ([]Place, error) {
	var servers []Place
	if err := d.api(ctx, "GET", "/users/@me/guilds?limit=10", d.auth(), nil, &servers); err != nil {
		return nil, err
	}
	var out []Place
	for _, s := range servers {
		var channels []struct {
			Place
			Type int `json:"type"`
		}
		if err := d.api(ctx, "GET", "/guilds/"+url.PathEscape(s.ID)+"/channels", d.auth(), nil, &channels); err != nil {
			return nil, err
		}
		for _, c := range channels {
			if c.Type == 0 || c.Type == 5 { // where people write
				out = append(out, Place{c.ID, strings.TrimSpace(s.Name + " #" + c.Name)})
			}
		}
	}
	return out, nil
}

func (d *discord) recent(ctx context.Context, place string, n int) ([]Line, error) {
	if _, err := d.who(); err != nil {
		return nil, err
	}
	lines, hidden, err := d.history(ctx, place, "", n)
	if err == nil && hidden && d.intents&intentContent == 0 {
		err = fail(refused, strings.TrimSuffix(discordBlind, "。"))
	}
	return lines, err
}
