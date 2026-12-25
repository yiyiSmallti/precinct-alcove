// Package board keeps the cards of ADR 0012's board: each card is one
// thing given to one bot. Cards live on the home device of the bot they
// are given to (<data dir>/board/cards.json); other devices see them in
// snapshots and change them through remote.card.*.
package board

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"reflect"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/fsutil"
)

// States are the task panel's nine (ADR 0008).
const (
	Proposed      = "proposed"
	Planning      = "planning"
	AwaitingStart = "awaiting_start"
	Queued        = "queued"
	Running       = "running"
	Waiting       = "waiting"
	Done          = "done"
	Failed        = "failed"
	Cancelled     = "cancelled"
)

// Columns of the board (design 3).
const (
	ColTodo   = "todo"    // 待办
	ColDoing  = "doing"   // 进行中
	ColYours  = "waiting" // 等你
	ColFinish = "done"    // 完成
)

// Column is the board column of a state.
func Column(state string) string {
	switch state {
	case Proposed, Queued:
		return ColTodo
	case Planning, Running:
		return ColDoing
	case AwaitingStart, Waiting:
		return ColYours
	default:
		return ColFinish
	}
}

// Terminal reports whether a state ends the card.
func Terminal(state string) bool {
	return state == Done || state == Failed || state == Cancelled
}

// ValidState reports whether s is one of the nine.
func ValidState(s string) bool {
	switch s {
	case Proposed, Planning, AwaitingStart, Queued, Running, Waiting, Done, Failed, Cancelled:
		return true
	}
	return false
}

// Limits of a card (design 3).
const (
	MaxTitle     = 200
	MaxBody      = 16 << 10
	MaxDepth     = 3
	MaxUserWords = 4 << 10
	MaxNeeds     = 20
	MaxChecks    = 50
)

// Deliverable is the panel's deliverable (diff, files, pr, revision, text).
type Deliverable struct {
	Kind    string `json:"kind"`
	Summary string `json:"summary"`
	URL     string `json:"url,omitempty"`
	// Paths are the files the deliverable names, relative to the card's
	// project folder or one of its tasks' output folders.
	Paths []string `json:"paths,omitempty"`
}

// Run is one time the card ran.
type Run struct {
	Device  string    `json:"device"`
	Reason  string    `json:"reason,omitempty"`
	Started time.Time `json:"startedAt"`
	Ended   time.Time `json:"endedAt,omitzero"`
	Tokens  int       `json:"tokens,omitempty"`
	Result  string    `json:"result,omitempty"`
}

// Answer is the owner's answer to a card's question.
type Answer struct {
	ID        string    `json:"id"`
	Text      string    `json:"text"`
	At        time.Time `json:"at"`
	Delivered bool      `json:"delivered,omitempty"`
}

// Card is one card.
type Card struct {
	DoneMeans string    `json:"doneMeans,omitempty"`
	Comments  []Comment `json:"comments,omitempty"`
	// UserWords is the owner's own words for the card, kept after the
	// completion criteria when the card is handed to its bot.
	UserWords string `json:"userWords,omitempty"`
	// Needs are cards that must finish first; they live on this device.
	Needs []string `json:"needs,omitempty"`
	// Checker is who accepts the card before it is done ("" for none):
	// "index" or "bot:<id>", the party that handed the card out.
	Checker string `json:"checker,omitempty"`
	// Checks are the acceptance results, oldest first, up to MaxChecks.
	Checks []Check `json:"checks,omitempty"`
	// CheckAt is when the card entered waiting for its checker, so comments
	// during the wait do not restart the timeout.
	CheckAt *time.Time `json:"checkAt,omitempty"`
	// CheckRound is which time the card entered waiting for its checker,
	// starting at 1; CheckDelivered says that round's notice was accepted
	// by the checker's brain.
	CheckRound     int  `json:"checkRound,omitempty"`
	CheckDelivered bool `json:"checkDelivered,omitempty"`
	// CheckAsked marks a card waiting on its owner because the checker
	// asked, timed out or returned a third time; only then answering
	// returns it to rework and 算完成 is allowed.
	CheckAsked bool `json:"checkAsked,omitempty"`
	// For is the card this one was handed on for (bots handing work to
	// each other in one group): the card's bot asked a group member for
	// it while doing For, and For waits for this card when Blocks is set.
	// The two are level (no ParentID, no depth); the group is read from
	// For, never trusted from the plugin.
	For string `json:"for,omitempty"`
	// Blocks says the card For waits for this one before it goes on.
	Blocks bool `json:"blocks,omitempty"`
	// WaitHand marks a card that waits for the cards it handed on
	// (For = its id, Blocks): it is waiting, so it gives up its place, but
	// not on its owner, so it tells no one and nobody's answer is a rework.
	// It keeps Delivered: the brain resumes it when they are all done.
	WaitHand bool `json:"waitHand,omitempty"`
	// Held are the ids of the handed-on cards it still waits for, so a
	// restart knows when the last one ended; empty once all did.
	Held []string `json:"held,omitempty"`

	ID       string `json:"id"`
	Title    string `json:"title"`
	Body     string `json:"body,omitempty"`
	Assignee string `json:"assignee"`
	Home     string `json:"home"` // the assignee's home device
	Origin   string `json:"origin"`
	// Room is the project group the card was given in; its goal, rules and
	// project belong to the group, and RulesRev is the rules version the
	// card's bot was last sent.
	Room     string `json:"room,omitempty"`
	RulesRev int    `json:"rulesRev,omitempty"`
	// Executor is the runtime the card's work runs in, when its brain
	// keeps it out of the scheduler (cards.adopt).
	Executor string `json:"executor,omitempty"`
	// AdoptKey is the brain's stable key for a card it adopted, so a
	// repeated call returns the same card after a restart.
	AdoptKey    string `json:"adoptKey,omitempty"`
	WorkspaceID string `json:"workspaceId,omitempty"`
	// PendingProjectDir is the folder of an auto-created project whose
	// binding did not finish yet (a restart resumes it rather than making
	// another folder). Cleared once WorkspaceID is set.
	PendingProjectDir string `json:"pendingProjectDir,omitempty"`
	Worktree          string `json:"worktree,omitempty"`
	// Automation is the schedule trigger the card came from (its trigger
	// id), so the 自动化 page can show the runs of each one.
	Automation  string       `json:"automation,omitempty"`
	Device      string       `json:"device,omitempty"` // "auto" or a deviceId
	State       string       `json:"state"`
	Question    string       `json:"question,omitempty"`
	ParentID    string       `json:"parentId,omitempty"`
	Depth       int          `json:"depth"`
	Order       int          `json:"order,omitempty"`
	Due         *time.Time   `json:"due,omitempty"`
	Deliverable *Deliverable `json:"deliverable,omitempty"`
	Runs        []Run        `json:"runs,omitempty"`
	// Pending is set on a card made on this device for a bot whose home is
	// offline: it waits here and goes there when the home comes back (待送达).
	Pending bool `json:"pending,omitempty"`
	// ReviewedChild marks only a handoff approved by the original dispatcher.
	ReviewedChild bool `json:"reviewedChild,omitempty"`
	// FromPeer prevents a remote origin id from selecting a local reviewer.
	FromPeer bool `json:"fromPeer,omitempty"`
	// Incremented on reassignment, including when sent back to an earlier Bot.
	ScheduleGeneration uint64 `json:"scheduleGeneration,omitempty"`
	// Delivered is set once the bot's brain has the card (onCardAssigned);
	// Answers are the owner's answers to its questions, each delivered
	// once the brain has it.
	Delivered bool     `json:"delivered,omitempty"`
	Answers   []Answer `json:"answers,omitempty"`
	Note      string   `json:"note,omitempty"`
	// Hand is where the card's work is running now (ADR 0012 design 4):
	// the device the bot chose, why, and what it started there. nil while
	// nothing runs on any device.
	Hand *Hand `json:"hand,omitempty"`
	// Project is the organisation's Issue a code card works on (ADR 0011
	// C5): its delivery goes through the workspace owner's generation
	// branch, and its sessions are filed under the Issue (ADR 0013 S5).
	Project *Project `json:"project,omitempty"`
	// Review is set while an organisation's Issue card waits on the
	// organisation's review of what it delivered (its pull request, 评审中
	// on 连廊): it waits, so it gives up its place, but not on its owner, so
	// it stays out of 等你 and tells no one. The brain sets it with the
	// waiting state; any other state clears it.
	Review    bool      `json:"review,omitempty"`
	CreatedAt time.Time `json:"createdAt"`
	UpdatedAt time.Time `json:"updatedAt"`
}

// Project names an organisation's Issue: the project, the Issue, its
// dispatch generation and repository, and the Ticket and task of the
// organisation's Index that handed it on.
type Project struct {
	ProjectID  string `json:"projectId"`
	IssueID    string `json:"issueId"`
	Generation int    `json:"generation,omitempty"`
	Repo       string `json:"repo,omitempty"`
	TicketID   string `json:"ticketId,omitempty"`
	TaskID     string `json:"taskId,omitempty"`
}

// Hand states.
const (
	HandOpen     = "open"     // the sandbox or executors are running there
	HandStopping = "stopping" // stop asked, not yet confirmed by the device (停止中)
	HandOffline  = "offline"  // the device went away while it worked
)

// Hand is a card's hands on one device: the sandbox the bot opened there
// and the executors it started, kept on the card's home.
type Hand struct {
	Device     string `json:"device"`
	DeviceName string `json:"deviceName"`
	Reason     string `json:"reason"`
	// Candidates are the devices the bot chose from, and the ones left out
	// with why (the card's device label opens them).
	Candidates []Candidate `json:"candidates,omitempty"`
	SandboxID  string      `json:"sandboxId,omitempty"`
	Executors  []HandExec  `json:"executors,omitempty"`
	State      string      `json:"state"`
	Since      time.Time   `json:"since"`
	// Switch is set while a "换一台" waits for the stop it needs.
	Switch bool `json:"switch,omitempty"`
	// SwitchTo is the device the owner named for it ("" lets the bot pick).
	SwitchTo string `json:"switchTo,omitempty"`
}

// HandExec is one executor started for the card.
type HandExec struct {
	WorkspaceID string `json:"workspaceId"`
	SessionID   string `json:"sessionId"`
	Executor    string `json:"executor"`
	// Tokens is what the card's budget was charged for this session so
	// far, when it runs on another device.
	Tokens int `json:"tokens,omitempty"`
}

// Candidate is one device as the placement saw it: OK ones could take the
// card; the rest say which hard condition they failed.
type Candidate struct {
	Device     string   `json:"device"`
	DeviceName string   `json:"deviceName"`
	OK         bool     `json:"ok"`
	Why        []string `json:"why,omitempty"`
}

// Label is the card's device label: the device and, while a stop waits,
// 停止中.
func (c Card) Label() string {
	if c.Hand == nil {
		return ""
	}
	switch c.Hand.State {
	case HandStopping:
		return "停止中 · " + c.Hand.DeviceName
	case HandOffline:
		return c.Hand.DeviceName + "（离线）"
	}
	return c.Hand.DeviceName
}

// Column is the card's column.
func (c Card) Column() string {
	if c.State == Waiting && c.Review {
		return ColDoing
	}
	return Column(c.State)
}

// ErrNotFound is a card not on this board.
var ErrNotFound = errors.New("no such card")

// Store is the cards on this device.
type Store struct {
	Path string

	mu    sync.Mutex
	cards map[string]*Card
}

func (s *Store) loadLocked() error {
	if s.cards != nil {
		return nil
	}
	var list []Card
	if err := fsutil.ReadJSON(s.Path, &list); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	s.cards = map[string]*Card{}
	for i := range list {
		c := list[i]
		s.cards[c.ID] = &c
	}
	return nil
}

func (s *Store) saveLocked() error {
	list := make([]Card, 0, len(s.cards))
	for _, c := range s.cards {
		list = append(list, *c)
	}
	sort.Slice(list, func(i, j int) bool { return list[i].CreatedAt.Before(list[j].CreatedAt) })
	return fsutil.WriteJSON(s.Path, list, 0o600)
}

// List returns the cards, oldest first.
func (s *Store) List() ([]Card, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.loadLocked(); err != nil {
		return nil, err
	}
	out := make([]Card, 0, len(s.cards))
	for _, c := range s.cards {
		out = append(out, c.clone())
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Order != out[j].Order {
			return out[i].Order < out[j].Order
		}
		return out[i].CreatedAt.Before(out[j].CreatedAt)
	})
	return out, nil
}

// Get returns one card.
func (s *Store) Get(id string) (Card, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.loadLocked(); err != nil {
		return Card{}, err
	}
	c, ok := s.cards[id]
	if !ok {
		return Card{}, ErrNotFound
	}
	return c.clone(), nil
}

// NewID makes a card id.
func NewID() string {
	b := make([]byte, 6)
	_, _ = rand.Read(b)
	return "card-" + hex.EncodeToString(b)
}

// CheckText checks a card's title and body.
func CheckText(title, body string) error {
	title = strings.TrimSpace(title)
	if title == "" || utf8.RuneCountInString(title) > MaxTitle {
		return fmt.Errorf("卡片标题 1 到 %d 字", MaxTitle)
	}
	if len(body) > MaxBody {
		return fmt.Errorf("卡片说明最多 %d KiB", MaxBody>>10)
	}
	return nil
}

// Put stores c (new or replaced).
func (s *Store) Put(c Card) (Card, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.loadLocked(); err != nil {
		return Card{}, err
	}
	if !ValidState(c.State) {
		return Card{}, fmt.Errorf("unknown state %q", c.State)
	}
	if c.ID == "" {
		c.ID = NewID()
	}
	now := time.Now().UTC()
	if c.CreatedAt.IsZero() {
		c.CreatedAt = now
	}
	c.UpdatedAt = now
	prev, had := s.cards[c.ID]
	cp := c.clone()
	s.cards[c.ID] = &cp
	if err := s.saveLocked(); err != nil {
		if had {
			s.cards[c.ID] = prev
		} else {
			delete(s.cards, c.ID)
		}
		return Card{}, err
	}
	return c, nil
}

// Update changes one card under the store's lock.
func (s *Store) Update(id string, fn func(*Card) error) (Card, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.loadLocked(); err != nil {
		return Card{}, err
	}
	c, ok := s.cards[id]
	if !ok {
		return Card{}, ErrNotFound
	}
	next := c.clone()
	if err := fn(&next); err != nil {
		return Card{}, err
	}
	if !ValidState(next.State) {
		return Card{}, fmt.Errorf("unknown state %q", next.State)
	}
	if reflect.DeepEqual(next, *c) {
		// Nothing changed (the pump checks every hand each round): the card
		// keeps when it last changed, as the board shows it.
		return next, nil
	}
	next.UpdatedAt = time.Now().UTC()
	s.cards[id] = &next
	if err := s.saveLocked(); err != nil {
		s.cards[id] = c
		return Card{}, err
	}
	return next.clone(), nil
}

// Delete removes a card.
func (s *Store) Delete(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.loadLocked(); err != nil {
		return err
	}
	c, ok := s.cards[id]
	if !ok {
		return ErrNotFound
	}
	delete(s.cards, id)
	if err := s.saveLocked(); err != nil {
		s.cards[id] = c
		return err
	}
	return nil
}
