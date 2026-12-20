package connectors

import (
	"maps"
	"slices"
	"time"
)

// task is work a session handed on that outlives its turn. How it goes is
// told in the thread it came from, also after a restart.
type task struct {
	Session string  `json:"session"`
	Owner   string  `json:"owner"`
	To      message `json:"to"`
	// Told names the last thing said about it, so nothing is said twice.
	Told string    `json:"told,omitempty"`
	Done bool      `json:"done,omitempty"`
	At   time.Time `json:"at"`
}

func (l *link) follow(id, session string, m message) {
	m = m.address()
	l.mu.Lock()
	l.st.Tasks[id] = &task{Session: session, Owner: l.owner, To: m, At: time.Now()}
	l.persist()
	l.mu.Unlock()
	l.save()
}

func (l *link) following(session string) []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	var ids []string
	for id, t := range l.st.Tasks {
		if t.Session == session {
			ids = append(ids, id)
		}
	}
	slices.SortFunc(ids, func(a, b string) int { return l.st.Tasks[a].At.Compare(l.st.Tasks[b].At) })
	return ids
}

func (m *Manager) links() []*link {
	m.mu.Lock()
	defer m.mu.Unlock()
	return slices.Collect(maps.Values(m.running))
}

// Waiting are the tasks whose end the running connections have not told yet.
func (m *Manager) Waiting() []string {
	var ids []string
	for _, l := range m.links() {
		l.mu.Lock()
		for id, t := range l.st.Tasks {
			if !t.Done {
				ids = append(ids, id)
			}
		}
		l.mu.Unlock()
	}
	return ids
}

// Report says text in the thread that follows task id, unless what was the
// last thing it said. done ends the task. The text goes the way of an answer:
// past the guard, and again after a failure or a restart.
func (m *Manager) Report(id, what, text string, done bool) {
	for _, l := range m.links() {
		l.report(id, what, text, done)
	}
}

func (l *link) report(id, what, text string, done bool) {
	text, _ = l.guard(text)
	l.mu.Lock()
	t := l.st.Tasks[id]
	if t == nil || t.Done || l.ctx.Err() != nil {
		l.mu.Unlock()
		return
	}
	// An empty what with nothing to say forgets what was last told, so a
	// question answered and asked again in the same words is news again.
	if what == "" && text == "" && !done {
		if t.Told == "" {
			l.mu.Unlock()
			return
		}
	} else if t.Told == what && !done {
		l.mu.Unlock()
		return
	}
	t.Told, t.Done = what, done
	if text != "" {
		l.st.Outbox = append(l.st.Outbox, &delivery{ID: digest("task", id, what), To: t.To, Text: text})
	}
	l.persist()
	l.mu.Unlock()
	l.save()
	l.wake()
}
