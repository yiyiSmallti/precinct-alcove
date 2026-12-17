// Package mailbox is the durable mail between agents, and the ordered link
// that carries mail and work to paired devices.
//
// A message is stored before anyone is told it was sent, and handed on at
// least once; its ID is what a receiver counts it by. Between devices every
// item has a number: the receiver takes them in order, says how far it got,
// and the sender keeps an item until then. Lost, repeated and reordered
// frames, and a restart of either side, change nothing but the time it
// takes. Work (Op) is journaled by the receiver before it runs, so the same
// request never runs twice; one cut short by a restart is up to the host,
// which knows whether it can be repeated.
//
// The package knows no network and no agents: the host moves the frames
// (Outgoing, Receive) and hands the messages over (Waiting, MarkDelivered).
package mailbox

import (
	"encoding/json"
	"errors"
	"time"
)

// Message types.
const (
	Status     = "status"        // news, no answer needed
	Question   = "question"      // wants an answer
	Gate       = "decision_gate" // a decision a task waits for
	Handoff    = "handoff"
	Done       = "worker_done"
	MergeReady = "merge_ready"
	Escalation = "escalation" // goes past a busy recipient's queue
)

// Types are the ones an agent may send.
var Types = []string{Status, Question, Gate, Handoff, Done, MergeReady, Escalation}

// Priorities.
const (
	Normal = "normal"
	High   = "high"
	Urgent = "urgent"
)

// Limits.
const (
	MaxBody    = 64 << 10
	MaxSubject = 400
	maxOptions = 12
	// maxThread stops two agents that answer each other without end.
	maxThread = 200
	// maxQueue is how much waits for one device at most.
	maxQueue = 2000
	// MaxParams bounds an Op's parameters.
	MaxParams = 1 << 20
)

// Message is one letter. Times are of this device: Sent is when the other
// device had it, Delivered when its recipient got it, Read when the
// recipient is known to have dealt with it.
type Message struct {
	ID       string   `json:"id"`
	Seq      uint64   `json:"seq,omitempty"` // order on this device
	From     string   `json:"from"`
	To       string   `json:"to"`
	FromName string   `json:"fromName,omitempty"` // as its device calls it
	ToName   string   `json:"toName,omitempty"`
	Type     string   `json:"type"`
	Priority string   `json:"priority,omitempty"` // "" is normal
	Thread   string   `json:"thread,omitempty"`
	ReplyTo  string   `json:"replyTo,omitempty"`
	Subject  string   `json:"subject,omitempty"`
	Body     string   `json:"body,omitempty"`
	Options  []string `json:"options,omitempty"`
	// Task is the scheduler task on the sender's device that waits for the
	// answer.
	Task      string    `json:"task,omitempty"`
	Created   time.Time `json:"created"`
	Sent      time.Time `json:"sent,omitzero"`
	Delivered time.Time `json:"delivered,omitzero"`
	Read      time.Time `json:"read,omitzero"`
	// Tried: handing it over began once; after a crash it may come twice.
	Tried bool `json:"tried,omitempty"`
	// Error is why it will never arrive.
	Error string `json:"error,omitempty"`
	// The first answer to a question stands.
	Answer   string    `json:"answer,omitempty"`
	AnswerID string    `json:"answerId,omitempty"`
	Answered time.Time `json:"answered,omitzero"`
	// Closed is a question its asker took back.
	Closed time.Time `json:"closed,omitzero"`
}

// Asks reports whether the message wants an answer at all.
func (m Message) Asks() bool { return m.Type == Question || m.Type == Gate }

// Open reports whether it still waits for one.
func (m Message) Open() bool {
	return m.Asks() && m.Answered.IsZero() && m.Closed.IsZero() && m.Error == ""
}

// Interrupts reports whether the message goes to a busy recipient at once.
func (m Message) Interrupts() bool { return m.Priority == Urgent || m.Type == Escalation }

// Wait is a task waiting for others it handed out: any of them, or all.
// Tasks are scheduler task IDs, or card:<id>.
type Wait struct {
	ID      string    `json:"id"`
	Owner   string    `json:"owner"` // who is told once it is over
	Card    string    `json:"card,omitempty"`
	Tasks   []string  `json:"tasks"`
	Any     bool      `json:"any,omitempty"`
	Created time.Time `json:"created"`
	Ended   time.Time `json:"ended,omitzero"`
}

// Op states.
const (
	OpQueued  = "queued"
	OpRunning = "running" // only where it runs, or on its way to a device without a mailbox
	OpDone    = "done"
)

// Codes of an Op's Error besides the ones the method itself gives.
const (
	CodeWithdrawn   = -32060 // taken back before it ran
	CodeInterrupted = -32061 // restarted under it, or lost its record: unknown how far it got
	CodeUnpaired    = -32062
)

// Op is work one device asks another to do, once. On the asking device In
// is false and State goes from queued to done; on the other it also says
// that it runs.
type Op struct {
	ID     string          `json:"id"`
	Peer   string          `json:"peer"`
	In     bool            `json:"in,omitempty"`
	Method string          `json:"method"`
	Lane   string          `json:"lane,omitempty"` // ops of one lane run one after another
	Params json.RawMessage `json:"params,omitempty"`
	// Note is the asker's own, never sent.
	Note    json.RawMessage `json:"note,omitempty"`
	State   string          `json:"state"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   string          `json:"error,omitempty"`
	Code    int             `json:"code,omitempty"`
	Seq     uint64          `json:"seq,omitempty"` // order on this device
	Created time.Time       `json:"created"`
	Ended   time.Time       `json:"ended,omitzero"`
	// Settled: the asker has acted on the outcome.
	Settled bool `json:"settled,omitempty"`
}

// Failed reports whether the op ended with an error.
func (o Op) Failed() bool { return o.State == OpDone && (o.Error != "" || o.Code != 0) }

// Item is one thing on the link.
type Item struct {
	Seq  uint64          `json:"seq"`
	Kind string          `json:"kind"`
	ID   string          `json:"id"`
	Body json.RawMessage `json:"body,omitempty"`
}

const (
	itemMail    = "mail"
	itemReceipt = "receipt"
	itemOp      = "op"
	itemCancel  = "cancel"
	itemResult  = "result"
	itemQuery   = "query" // asks for the outcome of an op the peer took
	itemVoid    = "void"  // withdrawn: keeps its number
)

// Frame is what crosses: the next items after Base, and how far the items
// of the other side were taken. A new Epoch starts the numbers over, after
// a device lost its journal.
type Frame struct {
	Epoch    int64  `json:"epoch"`
	Base     uint64 `json:"base,omitempty"`
	Items    []Item `json:"items,omitempty"`
	AckEpoch int64  `json:"ackEpoch,omitempty"`
	Ack      uint64 `json:"ack,omitempty"`
}

// receipt is what one side tells of a message. The recipient's device says
// Delivered, Read and Error; the sender's says Answer and Closed.
type receipt struct {
	Delivered time.Time `json:"delivered,omitzero"`
	Read      time.Time `json:"read,omitzero"`
	Error     string    `json:"error,omitempty"`
	Answer    string    `json:"answer,omitempty"`
	Answered  time.Time `json:"answered,omitzero"`
	Closed    time.Time `json:"closed,omitzero"`
}

// result is an op's outcome on the link.
type result struct {
	Result json.RawMessage `json:"result,omitempty"`
	Error  string          `json:"error,omitempty"`
	Code   int             `json:"code,omitempty"`
}

var (
	ErrInvalid  = errors.New("消息无效")
	ErrNotFound = errors.New("没有这条消息")
	ErrConflict = errors.New("这个编号已经用在另一条消息上")
	ErrAnswered = errors.New("这个问题已经有了另一个回答")
	ErrClosed   = errors.New("这个问题已经撤回")
	ErrNotYours = errors.New("这条消息不是发给你的")
	ErrFull     = errors.New("等着送的消息太多了，先处理积压")
	ErrThread   = errors.New("这个话题来回太多次了，先停下来问问用户")
	ErrStorage  = errors.New("消息写不进磁盘")
)
