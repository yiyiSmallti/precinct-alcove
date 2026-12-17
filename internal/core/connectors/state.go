package connectors

import (
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/fsutil"
)

// message is one chat message on its way in, and where its answers go. It is
// kept on disk while it is being worked on, so a restart can say so.
type message struct {
	ID      string `json:"id"`
	Account string `json:"account,omitempty"`
	Sender  string `json:"sender"`
	Name    string `json:"name,omitempty"`
	Chat    string `json:"chat"`
	// Thread is the root of the thread, "" in a private chat's main line.
	Thread string `json:"thread,omitempty"`
	// Reply is the message the platform should show the answer under.
	Reply  string `json:"reply,omitempty"`
	Topic  bool   `json:"topic,omitempty"`
	Direct bool   `json:"direct,omitempty"`
	Text   string `json:"text"`
	// Files says the message carried something that is not text.
	Files bool `json:"files,omitempty"`
}

// delivery is an answer not yet (wholly) in the chat.
type delivery struct {
	ID    string    `json:"id"`
	To    message   `json:"to"`
	Text  string    `json:"text"`
	Next  int       `json:"next"` // parts already sent
	Tries int       `json:"tries"`
	due   time.Time // when to try again
}

type binding struct {
	Root string    `json:"root"`
	At   time.Time `json:"at"`
}

// state is what a connection remembers across restarts.
type state struct {
	Offset  map[string]int64     `json:"offset,omitempty"` // Telegram cursor by account
	Threads map[string]binding   `json:"threads"`
	Seen    map[string]time.Time `json:"seen"`
	Open    map[string]message   `json:"open"`
	Outbox  []*delivery          `json:"outbox"`
	People  []Person             `json:"people"`
}

const (
	maxThreads = 1000
	maxSeen    = 1000
	maxOutbox  = 200
	maxPeople  = 20
)

func (l *link) load() {
	var s state
	if l.cfg.ID != "" {
		// A damaged file only costs the memory of old threads.
		if fsutil.ReadJSON(l.manager.statePath(l.cfg.ID), &s) != nil {
			s = state{}
		}
	}
	s.init()
	s.Outbox = slices.DeleteFunc(s.Outbox, func(d *delivery) bool { return d == nil })
	l.mu.Lock()
	l.st = s
	l.mu.Unlock()
}

func (s *state) init() {
	if s.Offset == nil {
		s.Offset = map[string]int64{}
	}
	if s.Threads == nil {
		s.Threads = map[string]binding{}
	}
	if s.Seen == nil {
		s.Seen = map[string]time.Time{}
	}
	if s.Open == nil {
		s.Open = map[string]message{}
	}
}

// persist writes the state; l.mu is held. A stopped link writes nothing: its
// successor has read the file already.
func (l *link) persist() {
	if l.ctx.Err() != nil || l.cfg.ID == "" {
		return
	}
	trim(l.st.Threads, maxThreads, func(b binding) time.Time { return b.At })
	trim(l.st.Seen, maxSeen, func(t time.Time) time.Time { return t })
	if n := len(l.st.Outbox); n > maxOutbox {
		l.st.Outbox = slices.Clone(l.st.Outbox[n-maxOutbox:])
	}
	if err := fsutil.WriteJSON(l.manager.statePath(l.cfg.ID), l.st, 0o600); err != nil {
		l.trouble = "无法保存会话记录，重启后可能重复回答"
	}
}

// trim drops the oldest entries, a tenth of the limit at a time.
func trim[V any](m map[string]V, limit int, at func(V) time.Time) {
	if len(m) <= limit {
		return
	}
	keys := slices.SortedFunc(maps.Keys(m), func(a, b string) int { return at(m[a]).Compare(at(m[b])) })
	for _, k := range keys[:len(m)-limit+limit/10] {
		delete(m, k)
	}
}

// bind records that message id of m's chat belongs to the thread root, so a
// reply to it goes on in the same session.
func (l *link) bind(m message, id, root string) {
	if id == "" || root == "" {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	l.st.Threads[digest(m.Account, m.Chat, id)] = binding{root, time.Now()}
	l.persist()
}

// bound is the root of the thread that message id belongs to, or "".
func (l *link) bound(account, chat, id string) string {
	if id == "" {
		return ""
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.st.Threads[digest(account, chat, id)].Root
}

// met notes someone who wrote but may not use the bot; l.mu is held.
func (l *link) met(p Person) {
	p.Name = strings.Map(func(r rune) rune {
		if r < ' ' {
			return -1
		}
		return r
	}, p.Name)
	if r := []rune(p.Name); len(r) > 40 {
		p.Name = string(r[:40])
	}
	l.st.People = slices.DeleteFunc(l.st.People, func(q Person) bool { return q.ID == p.ID })
	l.st.People = append([]Person{p}, l.st.People...)
	if len(l.st.People) > maxPeople {
		l.st.People = l.st.People[:maxPeople]
	}
}
