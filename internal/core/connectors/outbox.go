package connectors

import (
	"context"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf16"
)

const (
	maxParts = 24
	maxTries = 12
)

// What reads as a credential: a bearer header, a private key, a token of a
// well-known shape, or a telling name with a value next to it.
var (
	secretShape = regexp.MustCompile(`(?i)bearer\s+[\w.~+/=-]{8,}|-----BEGIN [A-Z ]*PRIVATE KEY|\b(?:sk-|gh[pousr]_|xox[baprs]-|xapp-)[\w-]{8,}`)
	secretNamed = regexp.MustCompile(`(?i)(?:api[_-]?key|password|passwd|secret|token|密码|密钥|令牌)["'\x60]?\s*[:=：]\s*["'\x60]?([\x21\x23-\x26\x28-\x5f\x61-\x7e]{6,})`)
	// Code that only says what type the value has gives nothing away.
	secretType = regexp.MustCompile(`(?i)^(?:string|boolean|number|undefined|optional|required)\b`)
)

func looksSecret(text string) bool {
	if secretShape.MatchString(text) {
		return true
	}
	for _, v := range secretNamed.FindAllStringSubmatch(text, -1) {
		if !secretType.MatchString(v[1]) {
			return true
		}
	}
	return false
}

const blockedText = "回复里有疑似密钥或密码的内容，已拦截，没有发到这里。"

// guard keeps secrets out of the chat. The connections' own credentials
// never leave, whatever the user chose.
func (l *link) guard(text string) (string, bool) {
	if l.manager.leaks(text) ||
		!l.cfg.AllowSensitive && (looksSecret(text) || l.manager.sensitive != nil && l.manager.sensitive(text)) {
		return blockedText, true
	}
	return text, false
}

// post sends one message at the platform's pace and records it as part of
// the thread.
func (l *link) post(ctx context.Context, m message, o out) (string, error) {
	var blocked bool
	if o.Text, blocked = l.guard(o.Text); blocked {
		o.Buttons = nil
	}
	if !l.pacing.wait(ctx, m.Chat) {
		return "", ctx.Err()
	}
	id, err := l.p.post(ctx, m, o)
	if err == nil {
		l.bind(m, id, m.Thread)
	}
	return id, err
}

// deliver queues the answer to m. From here on it survives a lost network and
// a restart.
func (l *link) deliver(session string, m message, text string) {
	text, _ = l.guard(text)
	l.mu.Lock()
	delete(l.st.Open, digest(session, m.ID))
	m.Text = "" // only where the answer goes matters now
	l.st.Outbox = append(l.st.Outbox, &delivery{ID: digest("reply", session, m.ID), To: m, Text: text})
	l.persist()
	l.mu.Unlock()
	l.save()
	l.wake()
}

func (l *link) wake() {
	select {
	case l.kick <- struct{}{}:
	default:
	}
}

// resume answers the messages that a stop of Alcove, or a change of the
// settings, left half done. Running them again could repeat what they did.
func (l *link) resume() {
	defer l.save()
	l.mu.Lock()
	defer l.mu.Unlock()
	if len(l.st.Open) == 0 {
		return
	}
	for key, m := range l.st.Open {
		l.st.Outbox = append(l.st.Outbox, &delivery{ID: digest("cut", key), To: m,
			Text: "Alcove 重启或更改了连接设置，这条消息没有处理完，请重新发送：\n" + clip(m.Text, 80)})
	}
	l.st.Open = map[string]message{}
	l.persist()
}

// outgoing sends what waits in the outbox until the link stops.
func (l *link) outgoing() {
	for l.ctx.Err() == nil {
		t := time.NewTimer(l.flush())
		select {
		case <-l.ctx.Done():
		case <-l.kick:
		case <-t.C:
		}
		t.Stop()
	}
}

// flush tries every due delivery once and returns when to look again. Answers
// to one chat keep their order: one that fails holds back the rest there.
func (l *link) flush() time.Duration {
	l.mu.Lock()
	todo := slices.Clone(l.st.Outbox)
	l.mu.Unlock()
	held := map[string]bool{}
	next := time.Hour
	for _, d := range todo {
		if l.ctx.Err() != nil {
			return 0
		}
		if held[d.To.Chat] {
			continue
		}
		wait := time.Until(d.due)
		if wait <= 0 {
			if wait = l.try(d); wait <= 0 {
				continue
			}
		}
		held[d.To.Chat] = true
		next = min(next, wait)
	}
	return next
}

// try sends the rest of d. It returns 0 once d is done with, or how long to
// wait before the next try.
func (l *link) try(d *delivery) time.Duration {
	parts := split(d.Text, l.p.limit())
	if len(parts) > maxParts {
		parts = append(parts[:maxParts], "（回答太长，后面的内容没有发出。）")
	}
	var err error
	for d.Next < len(parts) {
		if _, err = l.post(l.ctx, d.To, out{Text: parts[d.Next], Markdown: true, Key: digest(d.ID, strconv.Itoa(d.Next))}); err != nil {
			break
		}
		l.mu.Lock()
		d.Next++
		l.persist()
		l.mu.Unlock()
		l.save()
	}
	if l.ctx.Err() != nil {
		return time.Hour
	}
	l.mu.Lock()
	before := l.trouble
	var wait time.Duration
	switch {
	case err == nil:
		l.trouble = ""
	case isKind(err, refused) || d.Tries+1 >= maxTries:
		l.trouble = "有一条回复没有送达：" + err.Error()
	default:
		d.Tries++
		wait = min(10*time.Minute, time.Second<<d.Tries)
		d.due = time.Now().Add(wait)
		l.trouble = "有回复还没送达：" + err.Error()
	}
	if wait == 0 {
		l.st.Outbox = slices.DeleteFunc(l.st.Outbox, func(x *delivery) bool { return x == d })
	}
	l.persist()
	same := before == l.trouble
	l.mu.Unlock()
	l.save()
	if !same {
		l.manager.changed()
	}
	return wait
}

// pacer spaces messages: one a second in a chat, which every platform
// allows, and a little between chats.
type pacer struct {
	gap  time.Duration
	mu   sync.Mutex
	next map[string]time.Time
	all  time.Time
}

func (p *pacer) wait(ctx context.Context, chat string) bool {
	p.mu.Lock()
	now := time.Now()
	if p.next == nil {
		p.next = map[string]time.Time{}
	}
	for k, t := range p.next {
		if t.Before(now) {
			delete(p.next, k)
		}
	}
	at := now
	if t := p.next[chat]; t.After(at) {
		at = t
	}
	if p.all.After(at) {
		at = p.all
	}
	p.next[chat], p.all = at.Add(p.gap), at.Add(p.gap/20)
	p.mu.Unlock()
	if d := at.Sub(now); d > 0 {
		return pause(ctx, d)
	}
	return ctx.Err() == nil
}

// width is the length of r as the platforms count it, in UTF-16 units.
func width(r rune) int { return max(1, utf16.RuneLen(r)) }

func clip(text string, limit int) string {
	n := 0
	for i, r := range text {
		if n += width(r); n > limit {
			return strings.TrimSpace(text[:i]) + "…"
		}
	}
	return text
}

// split cuts text into messages of at most limit UTF-16 units, at a line
// break where there is one. A code block that is cut is closed and opened
// again, so each part stands alone.
func split(text string, limit int) []string {
	const fence = "```"
	limit -= 40 // room for the fences
	var parts []string
	for {
		n, end, line := 0, len(text), 0
		for i, r := range text {
			if n += width(r); n > limit {
				end = i
				break
			}
			if r == '\n' {
				line = i + 1
			}
		}
		if end == len(text) {
			return append(parts, text)
		}
		if line > end/2 {
			end = line
		}
		part := text[:end]
		text = text[end:]
		open := ""
		for _, ln := range strings.Split(part, "\n") {
			if t := strings.TrimSpace(ln); strings.HasPrefix(t, fence) {
				if open == "" {
					open = clip(t, 20)
				} else {
					open = ""
				}
			}
		}
		if open != "" {
			part = strings.TrimSuffix(part, "\n") + "\n" + fence
			text = open + "\n" + text
		}
		parts = append(parts, strings.TrimRight(part, "\n"))
	}
}
