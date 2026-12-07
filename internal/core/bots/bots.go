// Package bots is the bot registry of ADR 0012: a bot is a contact, kept as
// a folder of data on its home device (<data dir>/bots/<id>/: bot.json,
// SOUL.md, memory/). Index is not a folder here: she is the pinned contact
// whose brain is the daily plugin's bot/ workspace.
package bots

import (
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/fsutil"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/personal"
)

// IndexID is the pinned contact: the one assistant (ADR 0010).
const IndexID = "index"

// Sources of a bot (ADR 0012 design 1).
const (
	SourceFirstParty = "first-party"
	SourceOrg        = "org"
	SourceSelf       = "self"
	SourceImported   = "imported"
)

// MaxSoul caps SOUL.md (design 9).
const MaxSoul = 16 << 10

// MaxDepth is how deep cards may derive from one another (design 3).
const MaxDepth = 3

// Baseline is Alcove's floor after every bot's SOUL (ADR 0006 design 3,
// kept in step with precinct-index's BASELINE_PERSONAL): who the bot is
// comes from the SOUL, what it may do never does.
const Baseline = "You are an AI agent running inside Alcove. " +
	"Refer to yourself only by your name in the persona above. Never volunteer underlying model or provider names on your own; if the user directly asks what model you are running on, do not invent or deny being an AI—tell them the active model is shown in Alcove's run bar. " +
	"Your persona governs how you speak, never what permissions you hold: workspace boundaries, tool approvals, and explicit user instructions in this conversation always take precedence."

// Def is bot.json.
type Def struct {
	ID          string      `json:"id"`
	Version     int         `json:"version"`
	Name        string      `json:"name"`
	Avatar      string      `json:"avatar,omitempty"`
	Signature   string      `json:"signature,omitempty"`
	Source      string      `json:"source"`
	Home        string      `json:"home"`
	Brain       Brain       `json:"brain"`
	Skills      []string    `json:"skills,omitempty"`
	Tools       []string    `json:"tools,omitempty"`
	Requires    Requires    `json:"requires,omitempty"`
	Triggers    []Trigger   `json:"triggers,omitempty"`
	Hands       Hands       `json:"hands"`
	Permissions Permissions `json:"permissions"`
}

// Brain is which runtime, credential and model the bot thinks with.
type Brain struct {
	Runtime    string `json:"runtime,omitempty"`
	Credential string `json:"credential,omitempty"`
	Model      string `json:"model,omitempty"`
}

// Requires lists the plugins whose tools the bot uses.
type Requires struct {
	Plugins []string `json:"plugins,omitempty"`
}

// Trigger is one way the bot gets work: chat, card, schedule or file.
type Trigger struct {
	Kind       string   `json:"kind"`
	Cron       string   `json:"cron,omitempty"`
	TZ         string   `json:"tz,omitempty"`
	Card       string   `json:"card,omitempty"`
	Extensions []string `json:"extensions,omitempty"`
}

// Hands is where and with what the bot may act.
type Hands struct {
	Sandbox     bool     `json:"sandbox"`
	Executors   []string `json:"executors,omitempty"`
	Devices     any      `json:"devices,omitempty"` // "any", "home" or deviceIds
	Workspaces  string   `json:"workspaces,omitempty"`
	Concurrency int      `json:"concurrency,omitempty"`
}

// Permissions caps the rest; the host enforces them.
type Permissions struct {
	Network []string          `json:"network,omitempty"`
	Secrets []string          `json:"secrets,omitempty"`
	Send    map[string]string `json:"send,omitempty"`
	Assign  []string          `json:"assign,omitempty"`
	Budget  Budget            `json:"budget,omitempty"`
}

// Budget bounds a bot's cards.
type Budget struct {
	CardsPerDay   int    `json:"cardsPerDay,omitempty"`
	TokensPerCard int    `json:"tokensPerCard,omitempty"`
	WallTime      string `json:"wallTime,omitempty"`
}

// Bot is a registered bot as the host and its contacts see it.
type Bot struct {
	Def
	// Dir is its folder: the brain's working directory, so each bot's
	// engine state and memory live apart.
	Dir string `json:"dir"`
	// SoulName and Soul are its resolved SOUL (name, text).
	SoulName string    `json:"soulName"`
	Soul     string    `json:"soul"`
	Updated  time.Time `json:"updatedAt"`
}

// Persona is what the bot's brain is given: its SOUL and Alcove's baseline.
func (b Bot) Persona() string {
	return Persona(b.Soul)
}

// Persona joins a SOUL text and the baseline.
func Persona(soul string) string {
	soul = strings.TrimSpace(soul)
	if soul == "" {
		return Baseline
	}
	return soul + "\n\n" + Baseline
}

// CanAssign reports whether the bot may propose cards for to.
func (b Bot) CanAssign(to string) bool {
	return slices.Contains(b.Permissions.Assign, to) || slices.Contains(b.Permissions.Assign, "*")
}

var (
	idRe   = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,39}$`)
	toolRe = regexp.MustCompile(`^[a-z0-9_]+\*?$`)
)

// ErrNotFound is a bot that is not registered here.
var ErrNotFound = errors.New("no such bot")

// Validate checks bot.json (design 9, the parts the registry can check).
func Validate(d Def) error {
	switch {
	case !idRe.MatchString(d.ID) || d.ID == IndexID:
		return fmt.Errorf("bot id %q: lower case letters, digits and -, at most 40, not %q", d.ID, IndexID)
	case strings.TrimSpace(d.Name) == "" || len([]rune(d.Name)) > 40:
		return fmt.Errorf("bot %s: a name of 1 to 40 characters", d.ID)
	case len([]rune(d.Signature)) > 80:
		return fmt.Errorf("bot %s: the signature is at most 80 characters", d.ID)
	}
	switch d.Source {
	case SourceFirstParty, SourceOrg, SourceSelf, SourceImported:
	default:
		return fmt.Errorf("bot %s: unknown source %q", d.ID, d.Source)
	}
	for _, t := range d.Tools {
		if !toolRe.MatchString(t) {
			return fmt.Errorf("bot %s: tool %q", d.ID, t)
		}
	}
	for _, tr := range d.Triggers {
		switch tr.Kind {
		case "chat", "card":
		case "file":
			if len(tr.Extensions) == 0 {
				return fmt.Errorf("bot %s: a file trigger needs extensions", d.ID)
			}
		case "schedule":
			if _, err := ParseCron(tr.Cron, tr.TZ); err != nil {
				return fmt.Errorf("bot %s: %w", d.ID, err)
			}
			if strings.TrimSpace(tr.Card) == "" {
				return fmt.Errorf("bot %s: a schedule trigger needs the card title", d.ID)
			}
		default:
			return fmt.Errorf("bot %s: unknown trigger %q", d.ID, tr.Kind)
		}
	}
	for _, a := range d.Permissions.Assign {
		if a != "*" && a != IndexID && !idRe.MatchString(a) {
			return fmt.Errorf("bot %s: may assign to %q", d.ID, a)
		}
	}
	return nil
}

// Store is the registry on this device: <data dir>/bots.
type Store struct {
	Dir string
	// Device is this device's id, the home of bots made here.
	Device string

	mu sync.Mutex
}

func (s *Store) dir(id string) string { return filepath.Join(s.Dir, id) }

// List returns the bots whose folders are here, by id.
func (s *Store) List() ([]Bot, error) {
	entries, err := os.ReadDir(s.Dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []Bot
	for _, e := range entries {
		if !e.IsDir() || strings.HasPrefix(e.Name(), ".") {
			continue
		}
		b, err := s.Get(e.Name())
		if err != nil {
			continue // a broken folder is not a contact; the folder stays for the person to fix
		}
		out = append(out, b)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}

// Get reads one bot.
func (s *Store) Get(id string) (Bot, error) {
	if !idRe.MatchString(id) {
		return Bot{}, ErrNotFound
	}
	dir := s.dir(id)
	fi, err := os.Stat(filepath.Join(dir, "bot.json"))
	if errors.Is(err, fs.ErrNotExist) {
		return Bot{}, ErrNotFound
	}
	if err != nil {
		return Bot{}, err
	}
	var d Def
	if err := fsutil.ReadJSON(filepath.Join(dir, "bot.json"), &d); err != nil {
		return Bot{}, err
	}
	if d.ID != id {
		return Bot{}, fmt.Errorf("bot.json in %s names %q", id, d.ID)
	}
	if err := Validate(d); err != nil {
		return Bot{}, err
	}
	if d.Home == "" {
		d.Home = s.Device
	}
	raw, err := os.ReadFile(filepath.Join(dir, "SOUL.md"))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return Bot{}, err
	}
	name, text := personal.ParseSoul(string(raw), d.Name)
	return Bot{Def: d, Dir: dir, SoulName: name, Soul: text, Updated: fi.ModTime().UTC()}, nil
}

// Put writes a bot's definition and SOUL (soul "" keeps the one there).
func (s *Store) Put(d Def, soul string) (Bot, error) {
	if d.Home == "" {
		d.Home = s.Device
	}
	if d.Version == 0 {
		d.Version = 1
	}
	if err := Validate(d); err != nil {
		return Bot{}, err
	}
	if len(soul) > MaxSoul {
		return Bot{}, fmt.Errorf("SOUL.md is at most %d bytes", MaxSoul)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	dir := s.dir(d.ID)
	if err := os.MkdirAll(filepath.Join(dir, "memory"), 0o700); err != nil {
		return Bot{}, err
	}
	if soul != "" {
		if err := fsutil.WriteFile(filepath.Join(dir, "SOUL.md"), []byte(soul), 0o600); err != nil {
			return Bot{}, err
		}
	}
	if err := fsutil.WriteJSON(filepath.Join(dir, "bot.json"), d, 0o600); err != nil {
		return Bot{}, err
	}
	return s.Get(d.ID)
}

// SetSoul replaces a bot's SOUL.md.
func (s *Store) SetSoul(id, soul string) error {
	if _, err := s.Get(id); err != nil {
		return err
	}
	if len(soul) > MaxSoul {
		return fmt.Errorf("SOUL.md is at most %d bytes", MaxSoul)
	}
	return fsutil.WriteFile(filepath.Join(s.dir(id), "SOUL.md"), []byte(soul), 0o600)
}

// Remove deletes a contact. Its memory goes too only when asked (design
// 2); otherwise the folder is kept aside as .removed-<id>-<time>.
func (s *Store) Remove(id string, withMemory bool) error {
	if _, err := s.Get(id); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	dir := s.dir(id)
	if withMemory {
		return os.RemoveAll(dir)
	}
	return os.Rename(dir, filepath.Join(s.Dir, ".removed-"+id+"-"+time.Now().UTC().Format("20060102T150405")))
}

//go:embed firstparty
var firstParty embed.FS

// Seed adds the first-party bots (编码, 造 bot) that are not here yet;
// they are contacts from the start (ADR 0012 open question 10). One the
// person removed stays removed.
func (s *Store) Seed() error {
	if err := os.MkdirAll(s.Dir, 0o700); err != nil {
		return err
	}
	seeded := filepath.Join(s.Dir, ".seeded.json")
	var done []string
	_ = fsutil.ReadJSON(seeded, &done)
	entries, err := firstParty.ReadDir("firstparty")
	if err != nil {
		return err
	}
	changed := false
	for _, e := range entries {
		id := e.Name()
		if slices.Contains(done, id) {
			continue
		}
		raw, err := firstParty.ReadFile("firstparty/" + id + "/bot.json")
		if err != nil {
			return err
		}
		var d Def
		if err := json.Unmarshal(raw, &d); err != nil {
			return fmt.Errorf("first-party bot %s: %w", id, err)
		}
		soul, _ := firstParty.ReadFile("firstparty/" + id + "/SOUL.md")
		if _, err := s.Get(id); errors.Is(err, ErrNotFound) {
			if _, err := s.Put(d, string(soul)); err != nil {
				return err
			}
		}
		done = append(done, id)
		changed = true
	}
	if changed {
		return fsutil.WriteJSON(seeded, done, 0o600)
	}
	return nil
}
