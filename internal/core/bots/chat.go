package bots

import (
	"encoding/json"
	"errors"
	"io/fs"
	"path/filepath"
	"regexp"
	"sync"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/fsutil"
)

// Message is one line of a conversation between the owner and a bot, as
// this device shows it.
type Message struct {
	ID string `json:"id"`
	// From is "me" (the owner) or "bot".
	From string          `json:"from"`
	Kind string          `json:"kind,omitempty"` // message | card (inbox item kinds)
	Text string          `json:"text,omitempty"`
	Card json.RawMessage `json:"card,omitempty"`
	TS   time.Time       `json:"ts"`
	// Status of the owner's messages: "queued" while the bot's home is
	// offline (排队), "sent" once its home has it.
	Status string `json:"status,omitempty"`
	// Files are the names of the files attached to one of the owner's
	// messages, for a device that cannot open them (the phone); empty for
	// a message without attachments.
	Files []string `json:"files,omitempty"`
}

// Conversation is what this device keeps of one bot's conversation.
type Conversation struct {
	Home     string    `json:"home"`
	Bot      string    `json:"bot"`
	Messages []Message `json:"messages"`
	ReadAt   time.Time `json:"readAt,omitzero"`
}

// Unread counts the bot's messages after ReadAt.
func (c Conversation) Unread() int {
	n := 0
	for _, m := range c.Messages {
		if m.From == "bot" && m.TS.After(c.ReadAt) {
			n++
		}
	}
	return n
}

// Last is the last message, if any.
func (c Conversation) Last() *Message {
	if len(c.Messages) == 0 {
		return nil
	}
	m := c.Messages[len(c.Messages)-1]
	return &m
}

// MaxMessages bounds group posts and the legacy phone history response.
const MaxMessages = 500

// DirectHistory is the number of recent entries retained per Bot, including
// Index. Undelivered inputs older than this window stay in the outbox.
const DirectHistory = 5000

// Chats are the conversations this device keeps: <data dir>/contacts/
// <home>/<bot>.json, for local bots and for bots whose home is another
// device alike.
type Chats struct {
	Dir string
	mu  sync.Mutex
}

var safeRe = regexp.MustCompile(`^[A-Za-z0-9._-]{1,128}$`)

func (c *Chats) path(home, bot string) (string, error) {
	if !safeRe.MatchString(home) || !safeRe.MatchString(bot) || home == "." || home == ".." || bot == "." || bot == ".." {
		return "", errors.New("bad conversation key")
	}
	return filepath.Join(c.Dir, home, bot+".json"), nil
}

// Get returns one conversation (empty when there is none).
func (c *Chats) Get(home, bot string) (Conversation, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.getLocked(home, bot)
}

func (c *Chats) getLocked(home, bot string) (Conversation, error) {
	p, err := c.path(home, bot)
	if err != nil {
		return Conversation{}, err
	}
	conv := Conversation{Home: home, Bot: bot}
	if err := fsutil.ReadJSON(p, &conv); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return Conversation{}, err
	}
	conv.Home, conv.Bot = home, bot
	return conv, nil
}

// Upsert adds a message, or replaces the one with its id (the same id
// posted again updates it, as in inbox.post). It reports whether the
// message was new.
func (c *Chats) Upsert(home, bot string, m Message) (bool, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	conv, err := c.getLocked(home, bot)
	if err != nil {
		return false, err
	}
	if m.TS.IsZero() {
		m.TS = time.Now().UTC()
	}
	for i := range conv.Messages {
		if conv.Messages[i].ID == m.ID {
			if m.Status == "" {
				m.Status = conv.Messages[i].Status
			}
			conv.Messages[i] = m
			return false, c.saveLocked(conv)
		}
	}
	conv.Messages = append(conv.Messages, m)
	if len(conv.Messages) > DirectHistory {
		conv.Messages = KeepHistory(conv.Messages, DirectHistory)
	}
	return true, c.saveLocked(conv)
}

// SetStatus marks one of the owner's messages.
func (c *Chats) SetStatus(home, bot, id, status string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	conv, err := c.getLocked(home, bot)
	if err != nil {
		return err
	}
	for i := range conv.Messages {
		if conv.Messages[i].ID == id {
			conv.Messages[i].Status = status
			return c.saveLocked(conv)
		}
	}
	return nil
}

// MarkRead marks the conversation read up to now.
func (c *Chats) MarkRead(home, bot string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	conv, err := c.getLocked(home, bot)
	if err != nil {
		return err
	}
	conv.ReadAt = time.Now().UTC()
	return c.saveLocked(conv)
}

func (c *Chats) saveLocked(conv Conversation) error {
	p, err := c.path(conv.Home, conv.Bot)
	if err != nil {
		return err
	}
	return fsutil.WriteJSON(p, conv, 0o600)
}

// KeepHistory keeps the entire recent window, even with a large backlog.
func KeepHistory(msgs []Message, limit int) []Message {
	if len(msgs) <= limit {
		return msgs
	}
	older := msgs[:len(msgs)-limit]
	out := make([]Message, 0, limit)
	for _, m := range older {
		if m.From == "me" && m.Status == "queued" {
			out = append(out, m)
		}
	}
	return append(out, msgs[len(older):]...)
}
