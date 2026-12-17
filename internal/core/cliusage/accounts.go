// Package cliusage manages local CLI subscriptions and reads CLI accounting records.
package cliusage

import (
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"regexp"
	"slices"
	"strings"
	"sync"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/credentials"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/fsutil"
)

const (
	Claude = "Claude"
	Codex  = "Codex"
	// Keep each item below Windows Credential Manager's blob limit.
	chunk = 2000
)

func Provider(kind string) string {
	switch kind {
	case "claude-code-native":
		return Claude
	case "codex-native":
		return Codex
	}
	return ""
}

type Account struct {
	ID, Provider, Label, AccountID string
	Parts                          int
}

type Config struct {
	Accounts           []Account
	Active             map[string]string
	Hidden             map[string]bool
	AutoSwitch, Resume bool
	Awake              int
}

func (c Config) Find(provider, id string) (Account, bool) {
	for _, a := range c.Accounts {
		if a.ID == id && a.Provider == provider {
			return a, true
		}
	}
	return Account{}, false
}

type Store struct {
	Path    string
	Secrets credentials.SecretStore
	mu      sync.Mutex
}

func (s *Store) load() (Config, []byte, error) {
	c := Config{}
	b, err := os.ReadFile(s.Path)
	if err != nil && !os.IsNotExist(err) {
		return c, nil, err
	}
	if err == nil {
		if err = json.Unmarshal(b, &c); err != nil || string(b) == "null" {
			return Config{}, nil, errors.New("用量设置损坏，未覆盖原文件")
		}
	}
	if c.Active == nil {
		c.Active = map[string]string{}
	}
	if c.Hidden == nil {
		c.Hidden = map[string]bool{}
	}
	return c, b, nil
}

func (s *Store) Read() (Config, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	c, _, err := s.load()
	return c, err
}

// Only patch fields owned by the operation. Unknown metadata on existing
// accounts survives changes to preferences and selection.
func (s *Store) save(old []byte, patch map[string]any) error {
	raw := map[string]json.RawMessage{}
	if old != nil {
		if err := json.Unmarshal(old, &raw); err != nil || raw == nil {
			return errors.New("无法读取用量设置")
		}
		if err := fsutil.WriteFile(s.Path+".bak", old, 0600); err != nil {
			return err
		}
	}
	for key, val := range patch {
		b, err := json.Marshal(val)
		if err != nil {
			return err
		}
		raw[key] = b
	}
	return fsutil.WriteJSON(s.Path, raw, 0600)
}

func (s *Store) Preferences(p Config) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, old, err := s.load()
	if err != nil {
		return err
	}
	return s.save(old, map[string]any{"AutoSwitch": p.AutoSwitch, "Resume": p.Resume, "Awake": p.Awake, "Hidden": p.Hidden})
}

func (a Account) key(i int) string { return fmt.Sprintf("cli-account/%s/%d", a.ID, i) }

func (s *Store) token(a Account) (string, error) {
	if a.Parts < 1 || a.Parts > 16 {
		return "", errors.New("令牌长度无效")
	}
	var token strings.Builder
	for i := 0; i < a.Parts; i++ {
		b, err := s.Secrets.Get(a.key(i))
		if err != nil || len(b) == 0 {
			return "", errors.New("无法从系统凭据库读取令牌")
		}
		token.Write(b)
	}
	return token.String(), nil
}

// The account must still be registered when a background refresh starts.
func (s *Store) Token(a Account) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	c, _, err := s.load()
	if err != nil {
		return "", err
	}
	if current, ok := c.Find(a.Provider, a.ID); !ok || current != a {
		return "", errors.New("账号已更改")
	}
	return s.token(a)
}

var validAccountID = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,128}$`)

func (s *Store) Add(provider, label, accountID, token string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	c, old, err := s.load()
	if err != nil {
		return err
	}
	label, accountID, token = strings.TrimSpace(label), strings.TrimSpace(accountID), strings.TrimSpace(token)
	if label == "" || label == token || accountID == token || token == "" || len(token) > 16*chunk || strings.ContainsAny(token+accountID, " \r\n\t\x00") || endpoints[provider] == "" || ((provider == Codex || provider == "Gemini") && !validAccountID.MatchString(accountID)) {
		return errors.New("请填写账号名称、有效的访问令牌和所需的账号 ID")
	}
	for _, a := range c.Accounts {
		if a.Provider == provider && (a.Label == label || accountID != "" && a.AccountID == accountID) {
			return errors.New("账号已存在，请先移除原记录或使用其他名称")
		}
	}
	a := Account{ID: rand.Text(), Provider: provider, Label: label, AccountID: accountID}
	defer func() {
		if err != nil {
			for i := 0; i < a.Parts; i++ {
				_ = s.Secrets.Delete(a.key(i))
			}
		}
	}()
	for len(token) > 0 {
		n := min(len(token), chunk)
		if err = s.Secrets.Set(a.key(a.Parts), []byte(token[:n])); err != nil {
			return errors.New("无法保存到系统凭据库")
		}
		a.Parts++
		token = token[n:]
	}
	rows := rawAccounts(old)
	b, _ := json.Marshal(a)
	err = s.save(old, map[string]any{"Accounts": append(rows, json.RawMessage(b))})
	return err
}

func rawAccounts(old []byte) []json.RawMessage {
	var raw struct{ Accounts []json.RawMessage }
	if old != nil {
		_ = json.Unmarshal(old, &raw)
	}
	return raw.Accounts
}

// Switch compares against the launch identity, so a delayed quota reply
// cannot undo a manual switch. The previous token stays in the keychain.
func (s *Store) Switch(provider, from, to string, automatic bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	c, old, err := s.load()
	if err != nil {
		return err
	}
	if provider != Claude && provider != Codex || c.Active[provider] != from || automatic && (!c.AutoSwitch || from == "" || to == "") {
		return errors.New("账号或自动换号设置已更改")
	}
	if to != "" {
		a, ok := c.Find(provider, to)
		if !ok {
			return errors.New("找不到目标账号")
		}
		if _, err = s.token(a); err != nil {
			return err
		}
	}
	c.Active[provider] = to
	return s.save(old, map[string]any{"Active": c.Active})
}

func (s *Store) Remove(a Account) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	c, old, err := s.load()
	if err != nil {
		return err
	}
	i := slices.Index(c.Accounts, a)
	if i < 0 || c.Active[a.Provider] == a.ID {
		return errors.New("请先切换到其他账号或跟随本机")
	}
	rows := rawAccounts(old)
	if err = s.save(old, map[string]any{"Accounts": slices.Delete(rows, i, i+1)}); err != nil {
		return err
	}
	for j := 0; j < a.Parts; j++ {
		if e := s.Secrets.Delete(a.key(j)); e != nil && !errors.Is(e, credentials.ErrNotFound) {
			err = errors.New("已移除账号，但系统凭据库清理失败")
		}
	}
	return err
}
