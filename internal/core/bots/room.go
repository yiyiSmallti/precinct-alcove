package bots

import (
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

type Member struct{ ID, Name string }
type Post struct {
	Sender, Text string
	At           time.Time
	Failed       bool
}
type Room struct {
	ID, Name string
	Members  []Member
	Posts    []Post
	All      bool
	// Goal turns a group chat into a project group: cards given to its
	// members belong to one project and share its budget.
	Goal string `json:"goal,omitempty"`
	// Rules is the team's working agreement, sent with every card and
	// versioned so running cards can be told what changed.
	Rules    string `json:"rules,omitempty"`
	RulesRev int    `json:"rulesRev,omitempty"`
	// WorkspaceID is the group's project. It is made from the group's name
	// on the first card unless the owner picks an existing project.
	WorkspaceID string `json:"workspaceId,omitempty"`
	// PendingProjectDir records a group folder whose workspace record was
	// not finished yet, so a crash resumes it instead of making another.
	PendingProjectDir string `json:"pendingProjectDir,omitempty"`
	// Paused and PauseReason are the view of the separate causes below:
	// owner pause, token cap and a milestone waiting for the owner. Any one
	// of them pauses the group and clearing one leaves the others intact.
	Paused           bool   `json:"paused,omitempty"`
	PauseReason      string `json:"pauseReason,omitempty"`
	PausedByOwner    bool   `json:"pausedByOwner,omitempty"`
	OwnerPauseReason string `json:"ownerPauseReason,omitempty"`
	PausedByTokens   bool   `json:"pausedByTokens,omitempty"`
	// TokenBaseline is the group spending already seen when the owner
	// resumed a token pause: another full token limit is spent before the
	// group pauses for tokens again.
	TokenBaseline int         `json:"tokenBaseline,omitempty"`
	Limits        RoomLimits  `json:"limits,omitempty"`
	Milestones    []Milestone `json:"milestones,omitempty"`
}

// RoomLimits are the group's own caps; zero picks the defaults.
type RoomLimits struct {
	ActiveCards int `json:"activeCards,omitempty"`
	Tokens      int `json:"tokens,omitempty"`
}

// Milestone states.
const (
	MilestoneOpen    = "open"
	MilestoneWaiting = "waiting"
	MilestoneDone    = "done"
)

// Milestone is a key point of a project group. Reaching one waits for the
// owner's confirmation, which pauses the group in between.
type Milestone struct {
	ID    string    `json:"id"`
	Title string    `json:"title"`
	State string    `json:"state"`
	At    time.Time `json:"at,omitzero"`
}

// DefaultRoomActiveCards is how many cards of one group may work at once:
// enough for a small team's parallel work without letting a group flood
// every bot and workspace.
const DefaultRoomActiveCards = 12

// DefaultRoomTokens is the reminder line used while a group names no token
// limit: unlimited by configuration, but a project group that spends this
// much in total pauses once for the owner to look before it spends more.
const DefaultRoomTokens = 2_000_000

// MaxRoomRules is the longest agreement a group keeps (16 KiB).
const MaxRoomRules = 16 << 10

// MaxRoomMilestones caps a group's key points, and MaxMilestoneTitle their
// titles (matching a card's title length).
const (
	MaxRoomMilestones = 50
	MaxMilestoneTitle = 200
)

// EffectiveLimits resolves zero fields to the defaults.
func (r Room) EffectiveLimits() (activeCards, tokens int) {
	activeCards, tokens = r.Limits.ActiveCards, r.Limits.Tokens
	if activeCards <= 0 {
		activeCards = DefaultRoomActiveCards
	}
	if tokens <= 0 {
		tokens = DefaultRoomTokens
	}
	return activeCards, tokens
}

// HasMember reports whether id is in the group (Index included when added).
func (r Room) HasMember(id string) bool {
	return slices.ContainsFunc(r.Members, func(m Member) bool { return m.ID == id })
}

// ValidMilestoneState reports whether s is one of open, waiting and done.
func ValidMilestoneState(s string) bool {
	return s == MilestoneOpen || s == MilestoneWaiting || s == MilestoneDone
}

// SyncPause derives Paused and PauseReason from the separate causes; it
// never infers a cause from the reason text.
func (r *Room) SyncPause() {
	var reasons []string
	if r.PausedByOwner {
		if r.OwnerPauseReason != "" {
			reasons = append(reasons, r.OwnerPauseReason)
		} else {
			reasons = append(reasons, "主人暂停了群")
		}
	}
	if r.PausedByTokens {
		reasons = append(reasons, "群花费已到 token 上限")
	}
	for _, m := range r.Milestones {
		if m.State == MilestoneWaiting {
			reasons = append(reasons, fmt.Sprintf("里程碑「%s」等待主人确认", m.Title))
		}
	}
	r.Paused = len(reasons) > 0
	r.PauseReason = strings.Join(reasons, "；")
}

// UnmarshalJSON reads old rooms.json (no new fields) and derives the pause
// view from the causes saved with it.
func (r *Room) UnmarshalJSON(b []byte) error {
	type room Room
	var v room
	if err := json.Unmarshal(b, &v); err != nil {
		return err
	}
	*r = Room(v)
	r.SyncPause()
	return nil
}

// MarshalJSON keeps an unset Limits out of rooms.json (a value struct is
// never omitted by encoding/json on its own), so old files stay unchanged
// until a group actually sets limits.
func (r Room) MarshalJSON() ([]byte, error) {
	r.SyncPause()
	type room Room
	var limits *RoomLimits
	if r.Limits != (RoomLimits{}) {
		l := r.Limits
		limits = &l
	}
	return json.Marshal(struct {
		room
		Limits *RoomLimits `json:"limits,omitempty"`
	}{room: room(r), Limits: limits})
}

var quoted = regexp.MustCompile("(?ms)\x60\x60\x60.*?(?:\x60\x60\x60|\\z)|~~~.*?(?:~~~|\\z)|\x60[^\x60\\n]*\x60|^[ \\t]*>[^\\n]*|^(?:    |\\t)[^\\n]*|“[^”]*”|\"[^\"\\n]*\"|<quoted_room_history>.*?</quoted_room_history>")

func word(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_' }

// Recipients are the members the owner's words name; none named, Index when
// she is in the room, else everyone in a room that says so, else the first.
// Members never bring in each other.
func (r Room) Recipients(text string) ([]Member, error) {
	text = quoted.ReplaceAllString(text, " ")
	members := append(slices.Clone(r.Members), Member{Name: "everyone"}, Member{Name: "所有人"})
	var out []Member
	for i, v := range text {
		if v != '@' {
			continue
		}
		before, _ := utf8.DecodeLastRuneInString(text[:i])
		if word(before) || before == '.' || before == '@' {
			continue
		}
		rest := text[i+1:]
		var best Member
		clash := false
		for _, m := range members {
			if m.Name == "" || len(rest) < len(m.Name) || !strings.EqualFold(rest[:len(m.Name)], m.Name) {
				continue
			}
			tail, _ := utf8.DecodeRuneInString(rest[len(m.Name):])
			// Chinese runs on without a space: "@编辑请看" names 编辑.
			last, _ := utf8.DecodeLastRuneInString(m.Name)
			if word(tail) && !(unicode.Is(unicode.Han, last) && unicode.Is(unicode.Han, tail)) || tail == '/' || tail == '\\' {
				continue
			}
			switch {
			case len(m.Name) > len(best.Name):
				best = m
				clash = false
			case len(m.Name) == len(best.Name):
				clash = true
			}
		}
		if clash {
			return nil, fmt.Errorf("@%s 对应多个成员，请改名后再试", best.Name)
		}
		if best.Name == "" {
			if strings.TrimSpace(text[:i]) == "" {
				return nil, fmt.Errorf("没有这个群成员，请检查 @ 后的名字")
			}
			continue
		}
		if best.ID == "" {
			return slices.Clone(r.Members), nil
		}
		if !slices.Contains(out, best) {
			out = append(out, best)
		}
	}
	if len(out) == 0 && len(r.Members) > 0 {
		if r.All {
			return slices.Clone(r.Members), nil
		}
		// Index answers when she is in the room and no one is named;
		// otherwise the first member is the one who answers.
		for _, m := range r.Members {
			if m.ID == IndexID {
				return []Member{m}, nil
			}
		}
		return r.Members[:1:1], nil
	}
	return out, nil
}
