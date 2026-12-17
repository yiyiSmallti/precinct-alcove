package app

import (
	"encoding/json"
	"errors"
	"slices"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/sched"
)

// Mail is one message between agents of a run. From and To are addresses:
// dispatch:<id> (a worker), session:<id> (a conversation or terminal),
// run:<id> (whoever coordinates the run now), dir:<folder> (an agent Alcove
// did not start) or "user".
type Mail struct {
	ID       string    `json:"id"`
	Run      string    `json:"run,omitempty"`
	From     string    `json:"from"`
	To       string    `json:"to"`
	Type     string    `json:"type"`
	Priority string    `json:"priority,omitempty"`
	Subject  string    `json:"subject"`
	Body     string    `json:"body,omitempty"`
	Thread   string    `json:"thread,omitempty"`
	ReplyTo  string    `json:"replyTo,omitempty"`
	Task     string    `json:"task,omitempty"`
	Dispatch string    `json:"dispatch,omitempty"`
	Outcome  string    `json:"outcome,omitempty"`
	Options  []string  `json:"options,omitempty"`
	Files    []string  `json:"files,omitempty"`
	Report   string    `json:"report,omitempty"`
	At       time.Time `json:"at"`
	// ReadAt and Batch are the receipt: when it was taken, by which check.
	ReadAt time.Time `json:"readAt,omitzero"`
	Batch  string    `json:"batch,omitempty"`
}

// Mail types, as the CLI names them.
const (
	mailStatus     = "status"
	mailDone       = "worker_done"
	mailEscalation = "escalation"
	mailQuestion   = "decision_gate" // ask
	mailHandoff    = "handoff"
)

var mailTypes = []string{mailStatus, mailDone, mailEscalation, mailQuestion, mailHandoff}

// Mailbox is all orchestration needs of the mail between agents. Sending
// the same ID again is the same mail. schedMailbox is the local one; a
// mailbox that also reaches paired devices replaces it through SetMailbox.
type Mailbox interface {
	// Send stores m durably; m.ID is the caller's.
	Send(m Mail) (Mail, error)
	Get(id string) (Mail, bool)
	// List is the mail to any of the addresses (none: all), oldest first.
	List(to ...string) []Mail
	// Ack records that check batch took the mail; one already read stays
	// with the batch that read it.
	Ack(batch string, ids ...string) error
}

// SetMailbox replaces the mailbox; call it before Start.
func (a *App) SetMailbox(m Mailbox) { a.orch.box = m }

func (a *App) mailbox() Mailbox {
	if a.orch.box != nil {
		return a.orch.box
	}
	return schedMailbox{a}
}

const mailKind = "alcove.mail"

// schedMailbox keeps each mail as a Record of the scheduler: unread while
// queued, its receipt the settlement.
type schedMailbox struct{ a *App }

func mailOf(t sched.Task) Mail {
	var m Mail
	_ = json.Unmarshal([]byte(t.Payload), &m)
	m.At = t.Created
	if len(t.Runs) > 0 {
		m.ReadAt, m.Batch = t.Runs[0].Ended, t.Runs[0].Worker
	}
	return m
}

func (b schedMailbox) Send(m Mail) (Mail, error) {
	db, err := b.a.Scheduler()
	if err != nil {
		return m, err
	}
	m.At, m.ReadAt, m.Batch = time.Time{}, time.Time{}, ""
	payload, err := json.Marshal(m)
	if err != nil {
		return m, err
	}
	t, err := db.Submit("mail/"+m.ID, sched.Spec{ID: "mail/" + m.ID, Kind: mailKind, Session: m.To, Payload: string(payload), Record: true})
	if err != nil {
		return m, err
	}
	return mailOf(t), nil
}

func (b schedMailbox) Get(id string) (Mail, bool) {
	db, err := b.a.Scheduler()
	if err != nil {
		return Mail{}, false
	}
	t, ok := db.Get("mail/" + id)
	if !ok {
		return Mail{}, false
	}
	return mailOf(t), true
}

func (b schedMailbox) List(to ...string) []Mail {
	db, err := b.a.Scheduler()
	if err != nil {
		return nil
	}
	var out []Mail
	for _, t := range db.List(mailKind) {
		if len(to) == 0 || slices.Contains(to, t.Session) {
			out = append(out, mailOf(t))
		}
	}
	return out
}

func (b schedMailbox) Ack(batch string, ids ...string) error {
	db, err := b.a.Scheduler()
	if err != nil {
		return err
	}
	for _, id := range ids {
		_, err := db.Settle("read/"+id, "mail/"+id, batch, sched.Success, "")
		if err != nil && !errors.Is(err, sched.ErrState) && !errors.Is(err, sched.ErrConflict) {
			return err
		}
	}
	return nil
}
