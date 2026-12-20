package shell

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"runtime"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/webnative"
)

// The 网络 panel: the page's requests with their headers and bodies, kept
// while the panel is open and dropped as it closes. Nothing of them is
// written anywhere, nor shown to the Agent.

type networkPanel struct {
	on    bool // requests are being recorded
	plain bool // they cannot be: the page's own list is all there is
	fresh bool // the page was loaded with the panel open: nothing came before
	early bool // what came before was read
	list  []webnative.Request
	open  string          // the id of the request shown
	shown map[string]bool // by name: the values covered that the user asked to see
	body  *webnative.Body
	// bodyNote is why there is none, or that it is on its way.
	bodyNote string
}

// followNetwork records the requests of t's page while its panel is open. It
// is told of every change of the panel and of every new document.
func (s *Shell) followNetwork(t *browserTab) {
	t.netMu.Lock()
	defer t.netMu.Unlock()
	s.mu.Lock()
	want, was, view := t.panel == "network", t.recorded, t.view
	s.mu.Unlock()
	if view == nil || !want && !was {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if !want {
		webnative.StopNetwork(view)
		_ = webnative.KeepBodies(ctx, view, false)
		s.post(func() { t.recorded = false })
		return
	}
	err := webnative.RecordNetwork(view)
	if err == nil {
		_ = webnative.KeepBodies(ctx, view, true)
	}
	s.now(func() {
		t.recorded = err == nil
		if t.panel == "network" {
			t.net.on, t.net.plain = err == nil, err != nil
		}
	})
}

func (s *Shell) clearNetwork(t *browserTab) {
	t.net = networkPanel{on: t.net.on, plain: t.net.plain, early: true}
	if t.view != nil {
		go webnative.ClearRequests(t.view)
	}
}

// secretHeaders are the headers whose values sign someone in.
var secretHeaders = []string{"authorization", "cookie", "token", "secret", "key", "auth", "session", "csrf", "xsrf", "password", "credential", "signature", "location"}

func secretHeader(name string) bool {
	name = strings.ToLower(name)
	if name == "sec-websocket-key" || name == "allocation" {
		return false
	}
	for _, part := range secretHeaders {
		if strings.Contains(name, part) {
			return part != "location" || name == "location"
		}
	}
	return false
}

// coverURL is an address without what may be secret in it.
func coverURL(raw string) (covered string, secret bool) {
	u, err := url.Parse(raw)
	if err != nil {
		return "", true
	}
	if u.Scheme == "data" || u.Scheme == "blob" {
		return u.Scheme + ":…", true
	}
	secret = u.RawQuery != "" || u.Fragment != "" || u.User != nil
	u.RawQuery, u.Fragment, u.User = "", "", nil
	return u.String(), secret
}

func requestLine(r webnative.Request) string {
	parts := []string{r.Method}
	if r.Status > 0 {
		parts = append(parts, fmt.Sprint(r.Status))
	}
	if r.Failed != "" {
		parts = append(parts, tx("失败"))
	} else if r.Took == 0 {
		parts = append(parts, tx("进行中"))
	}
	if kind := r.Kind(); kind != "" {
		parts = append(parts, kind)
	}
	if r.Took > 0 {
		parts = append(parts, fmt.Sprintf("%d ms", r.Took.Milliseconds()))
	}
	if r.Size > 0 {
		parts = append(parts, sizeText(r.Size))
	}
	addr, _ := coverURL(r.URL)
	return strings.Join(append(parts, clip(addr, 300)), " · ")
}

func (s *Shell) networkRows(c *ui.Context, pal *palette, t *browserTab) {
	n := &t.net
	if n.on && t.view != nil && time.Now().After(t.refresh) {
		t.refresh = time.Now().Add(500 * time.Millisecond)
		n.list = webnative.Requests(t.view)
	}
	if (n.plain || n.on && !n.fresh && !n.early) && !t.reading && (n.on || time.Now().After(t.refresh)) {
		n.early = true
		s.readRecords(t, false)
	}
	c.After(500 * time.Millisecond)
	if n.open != "" {
		for _, r := range n.list {
			if r.ID == n.open {
				s.requestDetail(c, pal, t, r)
				return
			}
		}
		n.open = ""
	}
	if len(n.list) == 0 && len(t.entries) == 0 {
		ui.Text(c, tx("暂无记录")).FontSize(12).TextColor(pal.subtle)
	}
	for _, r := range n.list {
		line := requestLine(r)
		row := ui.Row(c).Key("request:"+r.ID).MinHeight(hitMin).Padding(0, 4).Radius(radS).AlignItems(ui.Center).Cursor(ui.CursorPointer).Focusable().Label(line)
		if row.Hovered() {
			row.Background(pal.hover)
		}
		row.Children(func() {
			text := ui.Text(c, line).FontSize(12).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
			if r.Failed != "" || r.Status >= 400 {
				text.TextColor(c.Theme().Danger)
			}
		})
		if row.Clicked() {
			n.open, n.shown, n.body, n.bodyNote = r.ID, nil, nil, ""
		}
	}
	if n.on && len(t.entries) > 0 {
		ui.Text(c, tx("更早的请求没有详情，重新加载网页就能看到。")).FontSize(12).TextColor(pal.subtle).Padding(4, 4)
	}
	for _, line := range t.entries {
		ui.Text(c, line).FontSize(12).Selectable().Padding(4, 4)
	}
}

// requestValue is a named value of a request, covered until asked for when
// it may be secret.
func (n *networkPanel) requestValue(c *ui.Context, pal *palette, key, name, value, covered string, secret bool) {
	ui.Row(c).Key("value:"+key).Padding(2, 0).Gap(8).AlignItems(ui.Start).Children(func() {
		ui.Text(c, name).FontSize(12).TextColor(c.Theme().TextMuted).Width(132).Shrink(0).Selectable()
		hidden := secret && !n.shown[key]
		if hidden {
			value = covered
		}
		ui.Text(c, value).FontSize(12).Selectable().Grow(1).MinWidth(0)
		if hidden && smallButton(c, btnGhost, tx("显示")).Label(tx("显示")+" "+name).Clicked() {
			if n.shown == nil {
				n.shown = map[string]bool{}
			}
			n.shown[key] = true
		}
	})
}

func (s *Shell) requestDetail(c *ui.Context, pal *palette, t *browserTab, r webnative.Request) {
	n := &t.net
	ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
		if smallButton(c, btnSecondary, tx("返回列表")).Clicked() {
			n.open = ""
		}
		state := r.Method
		if r.Status > 0 {
			state += fmt.Sprintf(" · %d", r.Status)
		}
		ui.Text(c, state).FontSize(12).FontWeight(600)
		if r.Failed != "" {
			ui.Text(c, r.Failed).FontSize(12).TextColor(c.Theme().Danger).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
		}
	})
	addr, secret := coverURL(r.URL)
	if secret {
		addr += " …"
	}
	n.requestValue(c, pal, "url", tx("网址"), r.URL, addr, secret)
	headers := func(title, kind string, list []webnative.Header) {
		ui.Text(c, title).FontSize(12).FontWeight(600).Padding(8, 0, 2)
		if len(list) == 0 {
			ui.Text(c, tx("没有")).FontSize(12).TextColor(pal.subtle)
		}
		for i, h := range list {
			n.requestValue(c, pal, fmt.Sprintf("%s:%d:%s", kind, i, h.Name), h.Name, h.Value, "••••••", secretHeader(h.Name))
		}
	}
	headers(tx("请求头"), "sent", r.Sent)
	headers(tx("响应头"), "received", r.Received)
	if runtime.GOOS == "darwin" {
		ui.Text(c, tx("这里不显示 Cookie。")).FontSize(12).TextColor(pal.subtle).Padding(4, 0)
	}
	ui.Text(c, tx("响应正文")).FontSize(12).FontWeight(600).Padding(8, 0, 2)
	switch {
	case n.body != nil && n.body.Binary:
		ui.Text(c, tx("不是文字内容")).FontSize(12).TextColor(pal.subtle)
	case n.body != nil:
		if n.body.Truncated {
			ui.Text(c, tx("内容太长，只显示开头 256 KB。")).FontSize(12).TextColor(pal.subtle)
		}
		if n.body.Text == "" {
			ui.Text(c, tx("没有内容")).FontSize(12).TextColor(pal.subtle)
		}
		for i, part := range chunks(n.body.Text, 8<<10) {
			ui.Text(c, part).Key(fmt.Sprintf("body:%d", i)).FontSize(12).Selectable()
		}
	case n.bodyNote != "":
		ui.Text(c, n.bodyNote).FontSize(12).TextColor(pal.subtle)
	case r.Took == 0 && r.Failed == "":
		ui.Text(c, tx("进行中")).FontSize(12).TextColor(pal.subtle)
	default:
		ui.Row(c).Children(func() {
			if smallButton(c, btnSecondary, tx("显示正文")).Clicked() {
				s.readBody(t, r)
			}
		})
	}
}

// chunks cuts a long text at its lines, so that it is laid out in pieces.
func chunks(text string, size int) []string {
	var out []string
	for len(text) > size {
		at := strings.LastIndexByte(text[:size], '\n')
		next := at + 1
		if at <= 0 {
			for at = size; at > 0 && text[at]&0xC0 == 0x80; at-- {
			}
			next = at
		}
		out = append(out, text[:at])
		text = text[next:]
	}
	if text != "" {
		out = append(out, text)
	}
	return out
}

func (s *Shell) readBody(t *browserTab, r webnative.Request) {
	t.net.bodyNote = tx("正在读取")
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		body, err := webnative.ResponseBody(ctx, t.view, r)
		s.post(func() {
			if t.net.open != r.ID {
				return
			}
			t.net.bodyNote = ""
			switch {
			case errors.Is(err, webnative.ErrNoBody):
				t.net.bodyNote = tx("这个请求的正文没有留下，重新加载网页再试。")
			case err != nil:
				t.net.bodyNote = tx("读不到正文：") + describe(err)
			default:
				t.net.body = &body
			}
		})
	}()
}
