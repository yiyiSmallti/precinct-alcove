package mailbox

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

func (m *Message) check() error {
	if m.Type == "" {
		m.Type = Status
	}
	if !slices.Contains(Types, m.Type) {
		return fmt.Errorf("%w：没有「%s」这种类型", ErrInvalid, m.Type)
	}
	switch m.Priority {
	case "", Normal:
		m.Priority = ""
	case High, Urgent:
	default:
		return fmt.Errorf("%w：优先级只能是 normal、high 或 urgent", ErrInvalid)
	}
	if strings.TrimSpace(m.Body) == "" && strings.TrimSpace(m.Subject) == "" {
		return fmt.Errorf("%w：没有内容", ErrInvalid)
	}
	if len(m.Body) > MaxBody || utf8.RuneCountInString(m.Subject) > MaxSubject {
		return fmt.Errorf("%w：正文最多 %d KiB，标题最多 %d 字", ErrInvalid, MaxBody>>10, MaxSubject)
	}
	if !m.Asks() {
		m.Options, m.Task = nil, ""
	}
	if len(m.Options) > maxOptions {
		return fmt.Errorf("%w：选项最多 %d 个", ErrInvalid, maxOptions)
	}
	for _, o := range m.Options {
		if strings.TrimSpace(o) == "" || len(o) > MaxSubject {
			return fmt.Errorf("%w：选项是空的或太长", ErrInvalid)
		}
	}
	if len(m.ID) > 200 || strings.ContainsAny(m.ID, " \t\r\n") {
		return fmt.Errorf("%w：编号无效", ErrInvalid)
	}
	return nil
}

// Post stores a message from someone on this device, and queues it when it
// is for another one. The same ID with the same content again returns what
// was stored. With ReplyTo it goes to who sent that message, in its thread;
// the first reply to a question is its answer: the same answer again is
// fine, another one ErrAnswered.
func (s *Store) Post(m Message) (Message, error) {
	if err := m.check(); err != nil {
		return Message{}, err
	}
	if from, err := ParseAddr(m.From); err != nil || from.Device != "" {
		return Message{}, ErrAddr
	}
	if m.ID == "" {
		m.ID = newID("msg-")
	}
	var out Message
	err := s.update(func(t *tx) error {
		if old, ok := t.msg(m.ID); ok {
			if old.From != m.From || old.Body != m.Body || old.Type != m.Type || old.ReplyTo != m.ReplyTo || m.To != "" && old.To != m.To {
				return ErrConflict
			}
			out = old
			return nil
		}
		m.Created, m.Thread = t.now, m.ID
		if m.ReplyTo != "" {
			again, err := t.reply(&m)
			if err != nil {
				return err
			}
			if again.ID != "" {
				out = again
				return nil
			}
		}
		to, err := ParseAddr(m.To)
		if err != nil {
			return err
		}
		if m.To == m.From || to.Kind == Host {
			return fmt.Errorf("%w：不能发给自己或 Alcove", ErrInvalid)
		}
		if m.From != User && m.From != Host && t.threadLen(m.Thread) >= maxThread {
			return ErrThread
		}
		switch {
		case to.Device != "":
			if l := t.s.links[to.Device]; l != nil && len(l.queue) >= maxQueue {
				return ErrFull
			}
			if err := t.send(to.Device, itemMail, m.ID, m.wire(to)); err != nil {
				return err
			}
		case to.Kind == User:
			m.Delivered = t.now
		}
		t.putMsg(m)
		out, _ = t.msg(m.ID)
		return nil
	})
	return out, err
}

// wire is the message as the other device gets it.
func (m Message) wire(to Addr) Message {
	m.To = to.On("").String()
	return Message{ID: m.ID, From: m.From, To: m.To, FromName: m.FromName, Type: m.Type, Priority: m.Priority, Thread: m.Thread, ReplyTo: m.ReplyTo, Subject: m.Subject, Body: m.Body, Options: m.Options}
}

func (t *tx) threadLen(id string) int {
	n := 0
	for _, m := range t.s.msgs {
		if m.Thread == id {
			n++
		}
	}
	return n
}

// reply fills in a reply's thread and recipient, and settles the question
// it answers. It returns the reply already stored when this repeats it.
func (t *tx) reply(m *Message) (again Message, err error) {
	orig, ok := t.msg(m.ReplyTo)
	if !ok {
		return again, ErrNotFound
	}
	// The owner may answer anything; agents only what was sent to them, or
	// go on in a thread they began.
	if m.From != orig.To && m.From != orig.From && m.From != User {
		return again, ErrNotYours
	}
	m.Thread = orig.Thread
	if m.To == "" {
		if m.To = orig.From; m.From == orig.From {
			m.To = orig.To
		}
	}
	if m.Subject == "" && orig.Subject != "" {
		m.Subject = "回复：" + strings.TrimPrefix(orig.Subject, "回复：")
		if utf8.RuneCountInString(m.Subject) > MaxSubject {
			m.Subject = string([]rune(m.Subject)[:MaxSubject])
		}
	}
	if m.From == orig.From {
		return again, nil
	}
	if orig.Asks() {
		switch {
		case !orig.Closed.IsZero():
			return again, ErrClosed
		case !orig.Answered.IsZero():
			if orig.Answer != m.Body {
				return again, ErrAnswered
			}
			if again, ok = t.msg(orig.AnswerID); !ok {
				return again, ErrAnswered
			}
			return again, nil
		}
		orig.Answer, orig.AnswerID, orig.Answered = m.Body, m.ID, t.now
		if to, _ := ParseAddr(orig.To); to.Device != "" && m.From == User {
			// Answered by the owner here: nobody there needs to any more.
			if err = t.send(to.Device, itemReceipt, orig.ID, receipt{Answer: orig.Answer, Answered: t.now}); err != nil {
				return again, err
			}
		}
	}
	t.putMsg(orig)
	if m.From == orig.To {
		err = t.mark(orig.ID, true)
	}
	return again, err
}

// mark sets Delivered, and Read too, and tells the sender's device.
func (t *tx) mark(id string, read bool) error {
	m, ok := t.msg(id)
	if !ok || m.Error != "" || !local(m.To) || !m.Read.IsZero() || !read && !m.Delivered.IsZero() {
		return nil
	}
	if m.Delivered.IsZero() {
		m.Delivered = t.now
	}
	if read {
		m.Read = t.now
	}
	t.putMsg(m)
	if from, _ := ParseAddr(m.From); from.Device != "" {
		return t.send(from.Device, itemReceipt, id, receipt{Delivered: m.Delivered, Read: m.Read})
	}
	return nil
}

// MarkTried notes, before the fact, that messages are being handed over:
// after a crash they are handed over again and may come twice.
func (s *Store) MarkTried(ids ...string) error {
	return s.update(func(t *tx) error {
		for _, id := range ids {
			if m, ok := t.msg(id); ok && !m.Tried {
				m.Tried = true
				t.putMsg(m)
			}
		}
		return nil
	})
}

// MarkDelivered notes that the recipient has the messages.
func (s *Store) MarkDelivered(ids ...string) error { return s.mark(false, ids) }

// MarkRead notes that the recipient dealt with the messages.
func (s *Store) MarkRead(ids ...string) error { return s.mark(true, ids) }

func (s *Store) mark(read bool, ids []string) error {
	if len(ids) == 0 {
		return nil
	}
	return s.update(func(t *tx) error {
		for _, id := range ids {
			if err := t.mark(id, read); err != nil {
				return err
			}
		}
		return nil
	})
}

// Check is a recipient asking for its mail: ack are messages it has dealt
// with, and it gets every one it has not, oldest first. They count as
// delivered; until acknowledged they come again.
func (s *Store) Check(me string, ack []string) ([]Message, error) {
	var out []Message
	err := s.update(func(t *tx) error {
		for _, id := range ack {
			m, ok := t.msg(id)
			if !ok {
				return fmt.Errorf("%w：%s", ErrNotFound, id)
			}
			if m.To != me {
				return ErrNotYours
			}
			if err := t.mark(id, true); err != nil {
				return err
			}
		}
		for _, m := range t.s.Messages(func(m Message) bool { return m.To == me && m.Error == "" && m.Closed.IsZero() }) {
			if m, _ = t.msg(m.ID); !m.Read.IsZero() {
				continue
			}
			out = append(out, m)
			if err := t.mark(m.ID, false); err != nil {
				return err
			}
		}
		return nil
	})
	return out, err
}

// Fail notes that a message for this device will never be delivered. A
// question that nobody will answer no longer holds anyone.
func (s *Store) Fail(id, why string) error {
	return s.update(func(t *tx) error {
		m, ok := t.msg(id)
		if !ok {
			return ErrNotFound
		}
		return t.fail(m, why)
	})
}

func (t *tx) fail(m Message, why string) error {
	if m.Error != "" || !m.Delivered.IsZero() {
		return nil
	}
	m.Error = why
	t.putMsg(m)
	if from, _ := ParseAddr(m.From); from.Device != "" {
		return t.send(from.Device, itemReceipt, m.ID, receipt{Error: why})
	}
	return nil
}

// WithdrawQuestion takes a question back; by is its asker, or the owner.
func (s *Store) WithdrawQuestion(id, by string) error {
	return s.update(func(t *tx) error {
		m, ok := t.msg(id)
		switch {
		case !ok || !m.Asks():
			return ErrNotFound
		case by != m.From && by != User || !local(m.From):
			return ErrNotYours
		case !m.Answered.IsZero():
			return ErrAnswered
		case !m.Closed.IsZero():
			return nil
		}
		m.Closed = t.now
		t.putMsg(m)
		if to, _ := ParseAddr(m.To); to.Device != "" {
			return t.send(to.Device, itemReceipt, id, receipt{Closed: t.now})
		}
		return nil
	})
}

// PutWait stores a wait; the same ID again returns the stored one.
func (s *Store) PutWait(w Wait) (Wait, error) {
	if len(w.Tasks) == 0 || len(w.Tasks) > 100 {
		return w, fmt.Errorf("%w：要等的任务 1 到 100 个", ErrInvalid)
	}
	if w.ID == "" {
		w.ID = newID("wait-")
	}
	err := s.update(func(t *tx) error {
		if old, ok := t.s.waits[w.ID]; ok {
			w = old
			return nil
		}
		w.Created, w.Ended = t.now, time.Time{}
		t.r.Wait = append(t.r.Wait, w)
		return nil
	})
	return w, err
}

// EndWait ends a wait and tells its owner with m, in one step: told once,
// whatever happens in between.
func (s *Store) EndWait(id string, m *Message) error {
	return s.update(func(t *tx) error {
		w, ok := t.s.waits[id]
		if !ok || !w.Ended.IsZero() {
			return nil
		}
		w.Ended = t.now
		t.r.Wait = append(t.r.Wait, w)
		if m == nil {
			return nil
		}
		n := *m
		if err := n.check(); err != nil {
			return err
		}
		n.ID, n.From, n.To, n.Created = "end-"+id, Host, w.Owner, t.now
		n.Thread = n.ID
		if n.To == User {
			n.Delivered = t.now
		}
		t.putMsg(n)
		return nil
	})
}

// receiveMail stores mail from peer once. What is wrong with it is told to
// the sender: an item is never stuck at the head of the link.
func (t *tx) receiveMail(peer string, it Item) error {
	var m Message
	refuse := func(why string) error { return t.send(peer, itemReceipt, it.ID, receipt{Error: why}) }
	if json.Unmarshal(it.Body, &m) != nil || m.ID != it.ID || m.ID == "" {
		return refuse(ErrInvalid.Error())
	}
	from, err := ParseAddr(m.From)
	if err != nil {
		return refuse(err.Error())
	}
	// A device speaks only for itself.
	m.From = from.On(peer).String()
	to, err := ParseAddr(m.To)
	if err != nil || to.Device != "" || to.Kind == Host {
		return refuse(ErrAddr.Error())
	}
	if err := m.check(); err != nil {
		return refuse(err.Error())
	}
	if old, ok := t.msg(m.ID); ok {
		if old.From != m.From || old.Body != m.Body {
			return refuse(ErrConflict.Error())
		}
		// Sent again after its sender lost track: say where it stands, and
		// what was answered.
		if answer, ok := t.msg(old.AnswerID); ok && local(answer.From) {
			if by, _ := ParseAddr(answer.To); by.Device == peer {
				if err := t.send(peer, itemMail, answer.ID, answer.wire(by)); err != nil {
					return err
				}
			}
		}
		if !old.Delivered.IsZero() || old.Error != "" {
			return t.send(peer, itemReceipt, m.ID, receipt{Delivered: old.Delivered, Read: old.Read, Error: old.Error})
		}
		return nil
	}
	if utf8.RuneCountInString(m.FromName) > 200 {
		m.FromName = ""
	}
	m = Message{ID: m.ID, From: m.From, To: m.To, FromName: m.FromName, Type: m.Type, Priority: m.Priority, Thread: m.Thread, ReplyTo: m.ReplyTo, Subject: m.Subject, Body: m.Body, Options: m.Options, Created: t.now, Sent: t.now}
	if m.Thread == "" {
		m.Thread = m.ID
	}
	if m.ReplyTo != "" {
		if orig, ok := t.msg(m.ReplyTo); ok && orig.Open() {
			if asked, _ := ParseAddr(orig.To); asked.Device == peer {
				orig.Answer, orig.AnswerID, orig.Answered = m.Body, m.ID, t.now
				t.putMsg(orig)
			}
		}
	}
	t.putMsg(m)
	if to.Kind == User {
		return t.mark(m.ID, false)
	}
	return nil
}

func (t *tx) receiveReceipt(peer string, it Item) {
	var r receipt
	m, ok := t.msg(it.ID)
	if !ok || json.Unmarshal(it.Body, &r) != nil {
		return
	}
	to, _ := ParseAddr(m.To)
	from, _ := ParseAddr(m.From)
	set := func(at *time.Time, theirs time.Time) {
		if at.IsZero() && !theirs.IsZero() {
			*at = t.now // clocks differ
		}
	}
	switch {
	case to.Device == peer:
		set(&m.Delivered, r.Delivered)
		set(&m.Read, r.Read)
		if m.Error == "" && m.Delivered.IsZero() {
			m.Error = r.Error
		}
	case from.Device == peer:
		set(&m.Closed, r.Closed)
		if !r.Answered.IsZero() && m.Answered.IsZero() {
			m.Answer, m.Answered = r.Answer, t.now
		}
	default:
		return // not this device's to tell
	}
	t.putMsg(m)
}
