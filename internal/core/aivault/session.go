// Package aivault reads conversations created by local coding agents. Only
// opaque removal keys are persisted. Text and incremental cursors live in RAM.
package aivault

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/fsutil"
)

type Message struct {
	User bool
	Text string
}

type Session struct {
	Agent, ID, Dir, Title, Path string
	Updated                     time.Time
	Messages                    []Message
	Reference                   bool // the original host is not a resumable CLI
}

// Key names the conversation. OpenCode 2 imports version 1's sessions under
// their old ids, so both versions' copies are one conversation.
func (s Session) Key() string {
	agent := s.Agent
	if agent == "opencode2" {
		agent = "opencode"
	}
	h := sha256.Sum256([]byte(agent + "\x00" + s.ID))
	return hex.EncodeToString(h[:])
}

var identifier = regexp.MustCompile(`^[a-zA-Z0-9_][a-zA-Z0-9_.-]{0,255}$`)

// ResumeArgs returns words for the terminal launcher, never a shell fragment.
// The rich agents keep their existing hook and transcript setup in termsess.
func ResumeArgs(agent, id string) []string {
	if !identifier.MatchString(id) {
		return nil
	}
	switch agent {
	case "codex":
		return []string{agent, "resume", id}
	case "opencode2":
		return []string{agent, "--standalone", "--session", id}
	case "opencode", "kimi":
		return []string{agent, "--session", id}
	case "copilot":
		return []string{agent, "--resume=" + id}
	case "amp":
		return []string{agent, "threads", "continue", id}
	case "goose":
		return []string{agent, "session", "--resume", "--session-id", id}
	case "agy":
		return []string{agent, "--conversation", id}
	case "claude", "gemini", "qwen", "droid", "cursor-agent":
		return []string{agent, "--resume", id}
	}
	return nil
}

func (s Session) CanResume() bool {
	return !s.Reference && ResumeArgs(s.Agent, s.ID) != nil
}

// Remove hides a session across rescans, even if the CLI later moves the log.
// Never rewrite files or databases owned by an agent.
func Remove(dataDir string, s Session) error {
	if dataDir == "" || s.ID == "" {
		return errors.New("无法确定会话记录")
	}
	path := removedPath(dataDir)
	var keys map[string]bool
	if err := fsutil.ReadJSON(path, &keys); err != nil {
		return err
	}
	if keys == nil {
		keys = make(map[string]bool)
	}
	keys[s.Key()] = true
	return fsutil.WriteJSON(path, keys, 0600)
}
func removedPath(dir string) string { return filepath.Join(dir, "ai-history", "removed.json") }

type Filter struct {
	Project, Agent, Query string
	Since                 time.Time
}
type Hit struct {
	Session Session
	Message int // -1 for metadata matches
	Snippet string
}

func Search(ctx context.Context, sessions []Session, f Filter) []Hit {
	var out []Hit
	query := strings.TrimSpace(f.Query)
	re, err := regexp.Compile("(?i)" + regexp.QuoteMeta(query))
	if err != nil {
		return nil
	}
	for _, s := range sessions {
		if ctx.Err() != nil {
			return nil
		}
		if f.Agent != "" && f.Agent != s.Agent || f.Project != "" && f.Project != s.Dir || s.Updated.Before(f.Since) {
			continue
		}
		hit := Hit{Session: s, Message: -1}
		if query != "" {
			for i, m := range s.Messages {
				if ctx.Err() != nil {
					return nil
				}
				if match := re.FindStringIndex(m.Text); match != nil {
					start := max(0, match[0]-24)
					end := min(len(m.Text), match[1]+128)
					hit.Snippet = strings.ToValidUTF8(m.Text[start:end], "")
					if start != 0 {
						hit.Snippet = "…" + hit.Snippet
					}
					hit.Message = i
					break
				}
			}
			if hit.Message < 0 && !re.MatchString(strings.Join([]string{s.Title, s.Agent, s.Dir, s.ID}, " ")) {
				continue
			}
		}
		out = append(out, hit)
	}
	return out
}
