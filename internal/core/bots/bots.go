// Package bots is the bot registry of ADR 0012: a bot is a contact, kept as
// a folder of data on its home device (<data dir>/bots/<id>/: bot.json,
// SOUL.md, memory/). Index is not a folder here: she is the pinned contact
// whose brain is the daily plugin's bot/ workspace.
package bots

import (
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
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
	SourceLocalAgent = "local-agent"
)

// MaxSoul caps SOUL.md (design 9).
const MaxSoul = 16 << 10

// MaxDepth is how deep cards may derive from one another (design 3).
const MaxDepth = 3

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
	MCPOff      []string    `json:"mcpOff,omitempty"`
	Tools       []string    `json:"tools,omitempty"`
	Requires    Requires    `json:"requires,omitempty"`
	Triggers    []Trigger   `json:"triggers,omitempty"`
	Hands       Hands       `json:"hands"`
	Permissions Permissions `json:"permissions"`
	// OrgIssues are the organisation's code Issues the member's own bot asks
	// to take on its home device; it gets them only while the organisation's
	// policy says alcove_bots.member_bots_take_code_issues.
	OrgIssues *OrgIssues `json:"orgIssues,omitempty"`
}

// OrgIssues names, by repository, the organisation's code Issues a bot
// takes: each pattern is matched with path.Match, against the repository's
// name when it has no "/", else against owner/name.
type OrgIssues struct {
	Repos []string `json:"repos"`
}

// MaxOrgIssueRepos caps orgIssues.repos.
const MaxOrgIssueRepos = 16

var orgRepoRe = regexp.MustCompile(`^[A-Za-z0-9._*?/-]{1,64}$`)

// MatchRepo reports whether one of patterns names repo (owner/name), as
// path.Match: a pattern without "/" against the name, one with "/" against
// owner/name; a pattern out of shape matches nothing. The daily plugin and
// its engine match the same way (Dovetail's conformance/repo-patterns.json).
func MatchRepo(patterns []string, repo string) bool {
	_, name, ok := strings.Cut(repo, "/")
	if !ok {
		name = repo
	}
	for _, p := range patterns {
		if !orgRepoRe.MatchString(p) {
			continue
		}
		subject := name
		if strings.Contains(p, "/") {
			subject = repo
		}
		if ok, err := path.Match(p, subject); err == nil && ok {
			return true
		}
	}
	return false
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
	// ID is the trigger's own name, so that the cards one schedule trigger
	// makes can be told from another's after its name or time changes; a
	// trigger without one (made before the 自动化 page) is matched by its
	// card title instead.
	ID string `json:"id,omitempty"`
	// Prompt is what the bot is asked to do each time (the card's body).
	Prompt string `json:"prompt,omitempty"`
	// Workspace is the workspace the run works in ("" lets the bot pick).
	Workspace string `json:"workspace,omitempty"`
	// Paused keeps the schedule from firing until the owner turns it on.
	Paused    bool   `json:"paused,omitempty"`
	LocalRule string `json:"localRule,omitempty"` // device-local automation revision, never a command or secret
}

const WorkspaceIsolated = "isolated"

// Hands is where and with what the bot may act.
type Hands struct {
	Sandbox     bool     `json:"sandbox"`
	Executors   []string `json:"executors,omitempty"`
	Devices     any      `json:"devices,omitempty"` // "any", "home" or deviceIds
	Workspaces  string   `json:"workspaces,omitempty"`
	Concurrency int      `json:"concurrency,omitempty"`
}

// ActiveExecutors reflects the host restriction without losing the
// user's other executor choices when isolation is turned off.
func (h Hands) ActiveExecutors() []string {
	if h.Workspaces == WorkspaceIsolated {
		return []string{"index"}
	}
	return append([]string{}, h.Executors...)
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
		return personal.Baseline(false)
	}
	return soul + "\n\n" + personal.Baseline(false)
}

// CanAssign reports whether the bot may propose cards for to. Bots do not
// hand work to each other: a grant kept from before counts for nothing. The
// one left is Loom's, whose scripts past its own limit Mason writes, each
// card waiting on the owner.
func (b Bot) CanAssign(to string) bool { return slices.Contains(b.Assignees(), to) }

// Assignees are the bots b may give cards to, see CanAssign.
func (b Bot) Assignees() []string {
	if b.ID == "maker" && b.Source == SourceFirstParty && slices.Contains(b.Permissions.Assign, "code") {
		return []string{"code"}
	}
	return nil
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
	if d.Hands.Workspaces == WorkspaceIsolated && !slices.Contains(d.Hands.Executors, "index") {
		return errors.New("每个任务自动隔离需要勾选内置 Index")
	}
	switch d.Source {
	case SourceFirstParty, SourceOrg, SourceSelf, SourceImported, SourceLocalAgent:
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
			if _, err := ParseCron(tr.Cron, tr.TZ); err != nil && (tr.LocalRule == "" || tr.Cron != "") {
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
	if d.OrgIssues != nil {
		if len(d.OrgIssues.Repos) > MaxOrgIssueRepos {
			return fmt.Errorf("bot %s: orgIssues.repos has at most %d patterns", d.ID, MaxOrgIssueRepos)
		}
		for _, p := range d.OrgIssues.Repos {
			if _, err := path.Match(p, ""); err != nil || !orgRepoRe.MatchString(p) {
				return fmt.Errorf("bot %s: orgIssues.repos %q: 1 to 64 of letters, digits and . _ - / * ?", d.ID, p)
			}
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
	return s.putLocked(d, soul)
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

// FirstParty is a first-party bot as Alcove ships it: its bot.json and
// default SOUL, without the owner's changes.
func FirstParty(id string) (Def, string, error) {
	raw, err := firstParty.ReadFile("firstparty/" + id + "/bot.json")
	if err != nil {
		return Def{}, "", ErrNotFound
	}
	var d Def
	if err := json.Unmarshal(raw, &d); err != nil {
		return Def{}, "", err
	}
	soul, _ := firstParty.ReadFile("firstparty/" + id + "/SOUL.md")
	return d, string(soul), nil
}

// Resolve is a bot as a folder dir would hold it, from a definition and a
// SOUL text (the organisation instance of a first-party bot).
func Resolve(d Def, soul, dir string) Bot {
	name, text := personal.ParseSoul(soul, d.Name)
	return Bot{Def: d, Dir: dir, SoulName: name, Soul: text}
}

// oldNames are the names the first-party bots went by before they had
// names of their own.
var oldNames = map[string]string{"code": "编码", "maker": "造 bot"}

// oldSouls are sha256 of the bodies (after the frontmatter, trimmed) of
// the SOULs a first-party bot shipped with before. A bot whose SOUL is
// still one of them was never changed by its owner and takes the new one.
var oldSouls = map[string][]string{
	"maker": {
		"fe4bfba22c2221b7f25c03a9dde9e1e9a8c4cb0e288964c5c054903617380838", // 造 bot（1d1638b1）
		"1a4eb1f6743f48f587cf9ac8b2ff9e159c48595dedf83a6e0fc7166c7971018e", // Loom（afbede35）
		"c99497fa2197000edfff0da4b931f0310de5c0fa3650da013c03779f313cb7e4", // 石头头像（5f2e92f9）
	},
	"code": {
		"7865fa084729e6a6ad48b37adddebd0a6a545b9c9b6027c37626f5ff4bb505e3", // 编码（a7f6974a）
		"f34881b3d8426e21e2727e8547e14bb1b076a6bea2c78c1f1f8be698db954704", // Mason（afbede35）
		"01159dbb8bacdd73a82b59e5fab4fb03998776ff044698e60f5280342f482e6b", // poteto-mode（cea383e3）
	},
}

// splitSoul is a SOUL's frontmatter (with its --- lines) and its body.
func splitSoul(text string) (front, body string) {
	if !strings.HasPrefix(text, "---\n") && !strings.HasPrefix(text, "---\r\n") {
		return "", text
	}
	end := strings.Index(text[3:], "\n---")
	if end < 0 {
		return "", text
	}
	end += 3 + len("\n---")
	if nl := strings.IndexByte(text[end:], '\n'); nl >= 0 {
		end += nl + 1
	} else {
		end = len(text)
	}
	return text[:end], text[end:]
}

func soulHash(body string) string {
	sum := sha256.Sum256([]byte(strings.TrimSpace(strings.ReplaceAll(body, "\r\n", "\n"))))
	return hex.EncodeToString(sum[:])
}

// upgradeSoul gives a first-party bot the SOUL Alcove ships now when the
// one it has is an older default; its frontmatter (the name) stays.
func (s *Store) upgradeSoul(id string) error {
	if len(oldSouls[id]) == 0 {
		return nil
	}
	p := filepath.Join(s.dir(id), "SOUL.md")
	raw, err := os.ReadFile(p)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	front, body := splitSoul(string(raw))
	if !slices.Contains(oldSouls[id], soulHash(body)) {
		return nil
	}
	shipped, err := firstParty.ReadFile("firstparty/" + id + "/SOUL.md")
	if err != nil {
		return err
	}
	shippedFront, newBody := splitSoul(string(shipped))
	if front == "" {
		front = shippedFront
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return fsutil.WriteFile(p, []byte(front+newBody), 0o600)
}

// renameSoul changes the name line of a bot's SOUL.md frontmatter from old
// to name, the rest as the owner left it. It reads the line as
// personal.ParseSoul does: CRLF or LF, the value bare or quoted.
func (s *Store) renameSoul(id, old, name string) error {
	p := filepath.Join(s.dir(id), "SOUL.md")
	raw, err := os.ReadFile(p)
	if errors.Is(err, fs.ErrNotExist) {
		return nil // no SOUL: the name is bot.json's
	}
	if err != nil {
		return err
	}
	text := string(raw)
	if !strings.HasPrefix(text, "---\n") && !strings.HasPrefix(text, "---\r\n") {
		return nil
	}
	end := strings.Index(text[3:], "\n---")
	if end < 0 {
		return nil
	}
	end += 3
	lines := strings.SplitAfter(text[:end], "\n")
	changed := false
	for i, l := range lines[1:] {
		k, v, ok := strings.Cut(strings.TrimSpace(l), ":")
		if !ok || strings.TrimSpace(k) != "name" {
			continue
		}
		if v = strings.TrimSpace(v); len(v) >= 2 && (v[0] == '"' || v[0] == '\'') && v[len(v)-1] == v[0] {
			v = v[1 : len(v)-1]
		}
		if v != old {
			return nil
		}
		eol := l[len(strings.TrimRight(l, "\r\n")):]
		lines[i+1] = "name: " + name + eol
		changed = true
		break
	}
	if !changed {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return fsutil.WriteFile(p, []byte(strings.Join(lines, "")+text[end:]), 0o600)
}

// Seed adds the first-party bots (Mason, Loom) that are not here yet;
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
	// A first-party bot seeded by an older Alcove takes the newer bot.json
	// (造 bot's bot_make came in B5); its SOUL, which the owner may have
	// changed, stays.
	for _, e := range entries {
		id := e.Name()
		raw, err := firstParty.ReadFile("firstparty/" + id + "/bot.json")
		if err != nil {
			continue
		}
		var d Def
		if json.Unmarshal(raw, &d) != nil {
			continue
		}
		cur, err := s.Get(id)
		if err != nil || cur.Source != SourceFirstParty || cur.Version >= d.Version {
			continue
		}
		d.Home, d.Avatar = cur.Home, cur.Avatar // the picture the owner chose stays
		if cur.Brain != (Brain{}) {
			d.Brain = cur.Brain
		}
		for _, tr := range cur.Triggers {
			if tr.Kind != "chat" && tr.Kind != "card" {
				d.Triggers = append(d.Triggers, tr)
			}
		}
		if _, err := s.Put(d, ""); err != nil {
			return err
		}
		if err := s.upgradeSoul(id); err != nil {
			return err
		}
		// The first-party bots took names of their own (编码 → Mason,
		// 造 bot → Loom); one the owner never renamed takes its new one.
		if old := oldNames[id]; old != "" && cur.SoulName == old {
			if err := s.renameSoul(id, old, d.Name); err != nil {
				return err
			}
		}
	}
	if changed {
		return fsutil.WriteJSON(seeded, done, 0o600)
	}
	return nil
}
