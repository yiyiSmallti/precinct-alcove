package personal

import (
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/fsutil"
)

// defaultSoulRaw is Index's default SOUL.md (Charter ADR 0006): the Poke
// personality prompt the author chose, adapted to Alcove, with the name as
// {{name}}. Users see and edit this text in settings, so it carries no notes.
// How a SOUL.md is read (ParseSoul): the frontmatter name is the displayed
// name and replaces {{name}} in the body; HTML comments are dropped; the body
// goes first in the system prompt, at most MaxProfile bytes; Alcove's own
// rules always follow it and win. Habits learned in the daily assistant are
// appended one per line under habitsHeading, the only part the program edits.
//
//go:embed SOUL.md
var defaultSoulRaw string

// DefaultName is the agent's name when SOUL.md specifies none.
const DefaultName = "Index"

const habitsHeading = "## 学到的说话习惯"

var htmlCommentRe = regexp.MustCompile(`(?s)<!--.*?-->`)

// Soul is the resolved persona of Alcove's agent (Charter ADR 0006).
type Soul struct {
	Name   string `json:"name"`
	Text   string `json:"text"`
	Raw    string `json:"raw,omitempty"`
	Custom bool   `json:"custom"`
	Hash   string `json:"-"`
}

func (s *Store) soulPath() string { return filepath.Join(s.Dir, "SOUL.md") }

// The baseline (ADR 0006 design 3, alcove:baseline) follows the SOUL in
// every runtime's system prompt; the runtimes keep the same words
// (precinct-runtimes bridge, precinct-index lib/context.js). Plugins that
// build a prompt of their own, the daily assistant's main session, get it
// with personal.get (ADR 0010 decision 3).
const (
	baselinePersonal = "You are an AI agent running inside Alcove. Refer to yourself only by your name in the persona above. Never volunteer underlying model or provider names on your own; if the user directly asks what model you are running on, do not invent or deny being an AI\u2014tell them the active model is shown in Alcove's run bar. Your persona governs how you speak, never what permissions you hold: workspace boundaries, tool approvals, and explicit user instructions in this conversation always take precedence."
	baselineOrgExtra = " This is an organization workspace: stay focused on the work itself and skip idle banter."
)

// Baseline is the text that follows the SOUL; org adds the organisation's
// line (no banter).
func Baseline(org bool) string {
	if org {
		return baselinePersonal + baselineOrgExtra
	}
	return baselinePersonal
}

// DefaultSoul returns the built-in SOUL.md raw template.
func DefaultSoul() string { return defaultSoulRaw }

// Soul reads the active SOUL.md (custom when present, else built-in default).
func (s *Store) Soul() (Soul, error) {
	raw, err := os.ReadFile(s.soulPath())
	custom := true
	if errors.Is(err, os.ErrNotExist) {
		raw = []byte(defaultSoulRaw)
		custom = false
	} else if err != nil {
		return Soul{}, err
	}
	trimmed := string(raw)
	if len(trimmed) > MaxProfile {
		trimmed = trimmed[:MaxProfile]
	}
	name, text := parseSoul(trimmed)
	sum := sha256.Sum256([]byte(name + "\x00" + text))
	return Soul{
		Name:   name,
		Text:   text,
		Raw:    string(raw),
		Custom: custom,
		Hash:   hex.EncodeToString(sum[:8]),
	}, nil
}

// OrgSoul returns the default SOUL rendered with the user's chosen agent name
// (ADR 0006 decision 5: custom body never leaves through an org gateway).
func (s *Store) OrgSoul() (Soul, error) {
	cur, err := s.Soul()
	if err != nil {
		return Soul{}, err
	}
	_, body := parseSoulWithName(defaultSoulRaw, cur.Name)
	sum := sha256.Sum256([]byte("org\x00" + cur.Name + "\x00" + body))
	return Soul{
		Name: cur.Name,
		Text: body,
		Hash: hex.EncodeToString(sum[:8]),
	}, nil
}

// SetSoul writes a custom SOUL.md; empty text removes the custom file and
// restores the built-in default.
func (s *Store) SetSoul(text string) error {
	text = strings.TrimSpace(text)
	if len(text) > MaxProfile {
		return fmt.Errorf("SOUL.md is %d bytes, more than %d", len(text), MaxProfile)
	}
	if !utf8.ValidString(text) {
		return errors.New("SOUL.md is not UTF-8")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if text == "" {
		if err := os.Remove(s.soulPath()); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		return nil
	}
	if err := os.MkdirAll(s.Dir, 0o700); err != nil {
		return err
	}
	return fsutil.WriteFile(s.soulPath(), []byte(text+"\n"), 0o600)
}

// AppendSoulHabit appends one learned speaking habit line to "## 学到的说话习惯"
// at the end of SOUL.md (creating the custom copy from default on first write).
func (s *Store) AppendSoulHabit(line string) error {
	line = strings.Join(strings.Fields(strings.TrimSpace(line)), " ")
	if line == "" {
		return errors.New("habit line is empty")
	}
	if !utf8.ValidString(line) {
		return errors.New("habit line is not UTF-8")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	raw, err := os.ReadFile(s.soulPath())
	if errors.Is(err, os.ErrNotExist) {
		raw = []byte(defaultSoulRaw)
	} else if err != nil {
		return err
	}
	entry := fmt.Sprintf("- %s（%s）", line, time.Now().Format("2006-01-02"))
	base := strings.TrimRight(string(raw), "\n")
	var next string
	// Match the heading as a line: the default SOUL names it inside its HTML comment.
	if strings.Contains("\n"+strings.ReplaceAll(base, "\r\n", "\n")+"\n", "\n"+habitsHeading+"\n") {
		next = base + "\n" + entry + "\n"
	} else {
		next = base + "\n\n" + habitsHeading + "\n\n" + entry + "\n"
	}
	if len(next) > MaxProfile {
		return fmt.Errorf("SOUL.md would exceed %d bytes", MaxProfile)
	}
	if err := os.MkdirAll(s.Dir, 0o700); err != nil {
		return err
	}
	return fsutil.WriteFile(s.soulPath(), []byte(next), 0o600)
}

func parseSoul(raw string) (string, string) {
	return parseSoulWithName(raw, "")
}

// ParseSoul resolves a SOUL.md in the ADR 0006 format (frontmatter name,
// {{name}} placeholders, HTML comments dropped); fallback names it when the
// frontmatter does not. Bots' SOULs (ADR 0012) use the same format.
func ParseSoul(raw, fallback string) (name, text string) {
	if len(raw) > MaxProfile {
		raw = raw[:MaxProfile]
	}
	name, text = parseSoulWithName(raw, "")
	if name == DefaultName && fallback != "" && !strings.Contains(raw, "name:") {
		name, text = parseSoulWithName(raw, fallback)
	}
	return name, text
}

func parseSoulWithName(raw, overrideName string) (string, string) {
	name := DefaultName
	body := raw
	if strings.HasPrefix(raw, "---\n") || strings.HasPrefix(raw, "---\r\n") {
		rest := strings.TrimPrefix(strings.TrimPrefix(raw, "---\r\n"), "---\n")
		if end := strings.Index(rest, "\n---"); end >= 0 {
			fm := rest[:end]
			after := rest[end+4:]
			after = strings.TrimPrefix(strings.TrimPrefix(after, "\r\n"), "\n")
			body = after
			for _, l := range strings.Split(fm, "\n") {
				k, v, ok := strings.Cut(strings.TrimSpace(l), ":")
				if ok && strings.TrimSpace(k) == "name" {
					v = unquote(strings.TrimSpace(v))
					if v != "" {
						name = v
					}
				}
			}
		}
	}
	if overrideName != "" {
		name = overrideName
	}
	body = htmlCommentRe.ReplaceAllString(body, "")
	body = strings.ReplaceAll(body, "{{name}}", name)
	return name, strings.TrimSpace(body)
}
