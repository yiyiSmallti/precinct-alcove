package connectors

import (
	"context"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

// Line is something said in a chat: material for a turn, never a request.
type Line struct {
	ID, Sender, Name, Text string
	At                     time.Time
	Self                   bool // the bot said it
	Owner                  bool
}

const (
	maxPast      = 50 // lines a turn may carry
	maxLineRunes = 1000
	pastBudget   = 24000 // runes of all of them
)

// historian is a platform that can tell what was said before m, oldest
// first. The error, or note, says what it may not see.
type historian interface {
	past(ctx context.Context, m message, n int) (lines []Line, note string, err error)
}

// Place is a chat the bot is in.
type Place struct{ ID, Name string }

// reader is a platform whose chats can be looked through without a message.
type reader interface {
	places(context.Context) ([]Place, error)
	recent(ctx context.Context, place string, n int) ([]Line, error)
}

// material is what goes with m into a turn: its files, and in a group what was
// said before someone called the bot, as many lines as the owner set. What
// cannot be had is told to the model, and in the chat.
func (l *link) material(ctx context.Context, session string, m message) (files []File, past []Line, note string) {
	files = l.files(ctx, m)
	var missed []string
	for _, f := range files {
		if f.Skipped != "" {
			missed = append(missed, "- "+f.Name+"："+f.Skipped)
		}
	}
	if n := l.cfg.Context; n > 0 && m.called && (!m.Direct || len(m.past) > 0) {
		past, note = l.said(ctx, session, m, n)
	}
	outside := !m.Direct && slices.ContainsFunc(files, func(f File) bool { return f.Data != nil })
	for _, v := range past {
		outside = outside || !v.Self && !v.Owner
	}
	l.mu.Lock()
	if outside {
		l.st.Mixed[session] = time.Now()
		l.persist()
	}
	if len(missed) > 0 && l.cfg.Platform != Webhook {
		l.send(m, "这些附件没有读到：\n"+strings.Join(missed, "\n"))
	}
	if note != "" {
		l.notice(m, "past", "没有带上前面的聊天："+note, noticeEvery, time.Now())
	}
	l.mu.Unlock()
	l.save()
	return files, past, note
}

// said is what was said in the chat before m and after the session's last turn.
func (l *link) said(ctx context.Context, session string, m message, n int) ([]Line, string) {
	var lines []Line
	var note string
	if h, ok := l.p.(historian); ok {
		ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
		var err error
		if lines, note, err = h.past(ctx, m, n); err != nil {
			lines, note = nil, reason(err)
		}
	} else {
		lines = m.past
	}
	if m.quote != nil && !slices.ContainsFunc(lines, func(v Line) bool { return v.ID != "" && v.ID == m.quote.ID }) {
		lines = append(slices.Clone(lines), *m.quote)
		slices.SortStableFunc(lines, func(a, b Line) int { return a.At.Compare(b.At) })
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	last := l.heard[session]
	if m.At.After(last) {
		l.heard[session] = m.At
		trim(l.heard, maxThreads, func(t time.Time) time.Time { return t })
	}
	var out []Line
	room := pastBudget
	for _, v := range slices.Backward(lines) {
		v.Text = strings.TrimSpace(v.Text)
		quoted := m.quote != nil && v.ID == m.quote.ID
		if v.Text == "" || v.ID == m.ID || len(out) >= n && !quoted ||
			!quoted && !v.At.IsZero() && (!v.At.After(last) || !m.At.IsZero() && v.At.After(m.At)) {
			continue
		}
		if r := []rune(v.Text); len(r) > maxLineRunes {
			v.Text = string(r[:maxLineRunes]) + "…"
		}
		if room -= utf8.RuneCountInString(v.Text); room < 0 {
			break
		}
		v.Owner = v.Sender != "" && v.Sender == l.owner
		out = append(out, v)
	}
	slices.Reverse(out)
	return out, note
}

// newest are the last n of lines, put in order.
func newest(lines []Line, n int) []Line {
	slices.SortStableFunc(lines, func(a, b Line) int { return a.At.Compare(b.At) })
	return lines[max(0, len(lines)-n):]
}

// visit runs fn on connection id without receiving anything.
func (m *Manager) visit(ctx context.Context, id string, fn func(context.Context, reader) error) error {
	c, err := m.read(id)
	if err != nil {
		return err
	}
	if !c.Enabled || c.Owner == "" {
		return fail(refused, "这个连接没有启用或还没绑定本人")
	}
	k, err := m.keys(c, Keys{})
	if err != nil {
		return err
	}
	if err = validate(c, k); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	l := newLink(ctx, cancel, c, m)
	l.keys = k
	l.refreshClient()
	defer l.http.Load().CloseIdleConnections()
	r, ok := l.p.(reader)
	if !ok {
		return fail(refused, "这个平台不能查看聊天记录")
	}
	return fn(ctx, r)
}

// CanLookThrough reports whether c's platform tells what was said before.
func CanLookThrough(c Config) bool {
	return c.Enabled && c.Owner != "" && (c.Platform == Slack || c.Platform == Discord || c.Platform == Feishu)
}

// Places are the chats the bot of connection id is in.
func (m *Manager) Places(ctx context.Context, id string) (out []Place, err error) {
	err = m.visit(ctx, id, func(ctx context.Context, r reader) (err error) {
		out, err = r.places(ctx)
		return err
	})
	return out, err
}

// Recent are the last n lines said in place since a time, oldest first.
func (m *Manager) Recent(ctx context.Context, id, place string, since time.Time, n int) (out []Line, err error) {
	if !idPattern.MatchString(place) {
		return nil, fail(refused, "频道 ID 不正确")
	}
	err = m.visit(ctx, id, func(ctx context.Context, r reader) (err error) {
		out, err = r.recent(ctx, place, min(n, maxPast))
		return err
	})
	return slices.DeleteFunc(out, func(v Line) bool { return v.At.Before(since) || strings.TrimSpace(v.Text) == "" }), err
}
