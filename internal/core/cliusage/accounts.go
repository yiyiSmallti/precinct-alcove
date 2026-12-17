// Package cliusage manages local CLI subscriptions and reads CLI accounting records.
package cliusage

import (
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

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
	RefreshParts                   int   `json:",omitempty"`
	ExpiresAt                      int64 `json:",omitempty"` // unix milliseconds
}

// SystemAccount names the login the installed CLI already holds for provider,
// when the user follows the machine login instead of a saved account.
func SystemAccount(provider string) Account {
	return Account{ID: "system:" + provider, Provider: provider, Label: "跟随本机"}
}

func (a Account) IsSystem() bool { return strings.HasPrefix(a.ID, "system:") }

// IsActive reports whether a is the account the next launch uses.
func (c Config) IsActive(a Account) bool {
	if a.IsSystem() {
		return c.Active[a.Provider] == ""
	}
	return c.Active[a.Provider] == a.ID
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
	Path      string
	Secrets   credentials.SecretStore
	Transport http.RoundTripper
	mu        sync.Mutex
	refreshMu sync.Mutex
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
func (a Account) refreshKey(i int) string {
	return fmt.Sprintf("cli-account/%s/refresh/%d", a.ID, i)
}

func (s *Store) parts(get func(int) string, count int) (string, error) {
	if count < 1 || count > 16 {
		return "", errors.New("令牌长度无效")
	}
	var token strings.Builder
	for i := 0; i < count; i++ {
		b, err := s.Secrets.Get(get(i))
		if err != nil || len(b) == 0 {
			return "", errors.New("无法从系统凭据库读取令牌")
		}
		token.Write(b)
	}
	return token.String(), nil
}

func (s *Store) token(a Account) (string, error) { return s.parts(a.key, a.Parts) }
func (s *Store) refreshToken(a Account) (string, error) {
	return s.parts(a.refreshKey, a.RefreshParts)
}

// writeParts saves value in chunks under get, removing leftover chunks from
// an older, longer value. It returns the chunk count.
func (s *Store) writeParts(get func(int) string, oldParts int, value string) (int, error) {
	parts := 0
	for len(value) > 0 {
		n := min(len(value), chunk)
		if err := s.Secrets.Set(get(parts), []byte(value[:n])); err != nil {
			return 0, errors.New("无法保存到系统凭据库")
		}
		parts++
		value = value[n:]
	}
	if parts == 0 {
		return 0, errors.New("令牌不能为空")
	}
	for i := parts; i < oldParts; i++ {
		_ = s.Secrets.Delete(get(i))
	}
	return parts, nil
}

func (s *Store) deleteParts(a Account) error {
	var err error
	for i := 0; i < a.Parts; i++ {
		if e := s.Secrets.Delete(a.key(i)); e != nil && !errors.Is(e, credentials.ErrNotFound) {
			err = errors.New("系统凭据库清理失败")
		}
	}
	for i := 0; i < a.RefreshParts; i++ {
		if e := s.Secrets.Delete(a.refreshKey(i)); e != nil && !errors.Is(e, credentials.ErrNotFound) {
			err = errors.New("系统凭据库清理失败")
		}
	}
	return err
}

// patchAccount updates only cliusage-owned account fields, keeping any
// unknown metadata another version wrote beside them.
func (s *Store) patchAccount(old []byte, a Account, parts, refreshParts int, expiresAt int64) error {
	rows := rawAccounts(old)
	for i, raw := range rows {
		var ident struct{ ID, Provider string }
		if json.Unmarshal(raw, &ident) != nil || ident.ID != a.ID || ident.Provider != a.Provider {
			continue
		}
		var row map[string]json.RawMessage
		if err := json.Unmarshal(raw, &row); err != nil || row == nil {
			return errors.New("账号记录损坏，未覆盖原文件")
		}
		if a.AccountID != "" {
			row["AccountID"], _ = json.Marshal(a.AccountID)
		}
		row["Parts"], _ = json.Marshal(parts)
		if refreshParts > 0 {
			row["RefreshParts"], _ = json.Marshal(refreshParts)
		} else {
			delete(row, "RefreshParts")
		}
		if expiresAt > 0 {
			row["ExpiresAt"], _ = json.Marshal(expiresAt)
		} else {
			delete(row, "ExpiresAt")
		}
		b, _ := json.Marshal(row)
		rows[i] = b
		return s.save(old, map[string]any{"Accounts": rows})
	}
	return errors.New("账号已更改")
}

// The account must still be registered when a background refresh starts.
// An expired access token with a saved refresh token is renewed and rotated
// in the vault before use.
func (s *Store) Token(a Account) (string, error) {
	s.refreshMu.Lock()
	defer s.refreshMu.Unlock()
	s.mu.Lock()
	c, _, err := s.load()
	if err != nil {
		s.mu.Unlock()
		return "", err
	}
	current, ok := c.Find(a.Provider, a.ID)
	if !ok {
		s.mu.Unlock()
		return "", errors.New("账号已更改")
	}
	token, err := s.token(current)
	s.mu.Unlock()
	if err != nil {
		return "", err
	}
	if current.ExpiresAt == 0 || time.Now().UnixMilli() < current.ExpiresAt-refreshMargin.Milliseconds() {
		return token, nil
	}
	if current.RefreshParts == 0 {
		return "", errors.New("访问令牌已过期，请在账号页更新")
	}
	s.mu.Lock()
	refresh, err := s.refreshToken(current)
	s.mu.Unlock()
	if err != nil {
		return "", err
	}
	access, nextRefresh, expiresAt, err := s.exchangeRefresh(current.Provider, refresh)
	if err != nil {
		return "", err
	}
	if nextRefresh == "" {
		nextRefresh = refresh
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	c, old, err := s.load()
	if err != nil {
		return "", err
	}
	latest, ok := c.Find(a.Provider, a.ID)
	if !ok {
		// Only a removed account drops the rotated tokens. A rename during
		// the request must not: the old refresh token is already used up.
		return "", errors.New("账号已更改")
	}
	if latest.Parts != current.Parts || latest.ExpiresAt != current.ExpiresAt || latest.RefreshParts != current.RefreshParts {
		if latest.ExpiresAt > time.Now().UnixMilli()+refreshMargin.Milliseconds() {
			return s.token(latest)
		}
	}
	parts, err := s.writeParts(latest.key, latest.Parts, access)
	if err != nil {
		return "", err
	}
	refreshParts, err := s.writeParts(latest.refreshKey, latest.RefreshParts, nextRefresh)
	if err != nil {
		return "", err
	}
	if err := s.patchAccount(old, latest, parts, refreshParts, expiresAt); err != nil {
		return "", err
	}
	return access, nil
}

var validAccountID = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,128}$`)

func (s *Store) Add(provider, label, accountID, token string) error {
	return s.AddAuth(provider, label, accountID, token, "", 0)
}

// AddAuth stores an account with an optional refresh token and expiry. The
// access token and refresh token both live only in the system credential store.
// A Claude or Codex login that is already saved updates that account in place.
func (s *Store) AddAuth(provider, label, accountID, token, refresh string, expiresAt int64) error {
	return s.addAuth(provider, label, accountID, token, refresh, expiresAt, false)
}

// AddAuthUnique is AddAuth for logins and imports whose display name was not
// chosen by the user. A repeated name gets a numeric suffix instead of making
// the newly authorized account impossible to keep.
func (s *Store) AddAuthUnique(provider, label, accountID, token, refresh string, expiresAt int64) error {
	return s.addAuth(provider, label, accountID, token, refresh, expiresAt, true)
}

func (s *Store) addAuth(provider, label, accountID, token, refresh string, expiresAt int64, unique bool) error {
	s.refreshMu.Lock()
	defer s.refreshMu.Unlock()
	s.mu.Lock()
	defer s.mu.Unlock()
	c, old, err := s.load()
	if err != nil {
		return err
	}
	label, accountID, token, refresh = strings.TrimSpace(label), strings.TrimSpace(accountID), strings.TrimSpace(token), strings.TrimSpace(refresh)
	if provider == Codex && accountID == "" {
		accountID = CodexAccountID(token)
	}
	if expiresAt == 0 {
		expiresAt = TokenExpiry(token)
	}
	if label == "" || token == "" || label == token || (refresh != "" && (label == refresh || accountID == refresh)) ||
		(accountID != "" && accountID == token) ||
		len(token) > 16*chunk || len(refresh) > 16*chunk || expiresAt < 0 ||
		strings.ContainsAny(token+accountID+refresh, " \r\n\t\x00") ||
		endpoints[provider] == "" ||
		((provider == Codex || provider == "Gemini") && !validAccountID.MatchString(accountID)) {
		return errors.New("请填写账号名称、有效的访问令牌和所需的账号 ID")
	}
	if saved, ok := s.findLogin(c, provider, accountID, token); ok {
		return s.replaceAuth(old, saved, accountID, token, refresh, expiresAt)
	}
	if unique {
		label = uniqueAccountLabel(c, provider, label)
	}
	for _, a := range c.Accounts {
		if a.Provider == provider && (a.Label == label || accountID != "" && a.AccountID == accountID && provider != Claude && provider != Codex) {
			return errors.New("账号已存在，请先移除原记录或使用其他名称")
		}
	}
	a := Account{ID: rand.Text(), Provider: provider, Label: label, AccountID: accountID, ExpiresAt: expiresAt}
	defer func() {
		if err != nil {
			_ = s.deleteParts(a)
		}
	}()
	if a.Parts, err = s.writeParts(a.key, 0, token); err != nil {
		return err
	}
	if refresh != "" {
		if a.RefreshParts, err = s.writeParts(a.refreshKey, 0, refresh); err != nil {
			return err
		}
	}
	rows := rawAccounts(old)
	b, _ := json.Marshal(a)
	err = s.save(old, map[string]any{"Accounts": append(rows, json.RawMessage(b))})
	return err
}

// uniqueAccountLabel keeps the requested name when it is free, or appends a
// number so logins without an email (Claude's opaque tokens) can still add
// several accounts without asking the user to invent a name first.
func uniqueAccountLabel(c Config, provider, label string) string {
	used := map[string]bool{}
	for _, a := range c.Accounts {
		if a.Provider == provider {
			used[a.Label] = true
		}
	}
	if !used[label] {
		return label
	}
	for n := 2; ; n++ {
		candidate := fmt.Sprintf("%s %d", label, n)
		if !used[candidate] {
			return candidate
		}
	}
}

// Rename changes only the display name, keeping the account's tokens and any
// fields another version wrote beside them.
func (s *Store) Rename(a Account, label string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	c, old, err := s.load()
	if err != nil {
		return err
	}
	label = strings.TrimSpace(label)
	if label == "" || strings.ContainsAny(label, "\r\n\t\x00") {
		return errors.New("请填写账号名称")
	}
	current, ok := c.Find(a.Provider, a.ID)
	if !ok {
		return errors.New("账号已更改")
	}
	if current.Label == label {
		return nil
	}
	for _, other := range c.Accounts {
		if other.Provider == a.Provider && other.ID != a.ID && other.Label == label {
			return errors.New("已有同名账号，请使用其他名称")
		}
	}
	rows := rawAccounts(old)
	for i, raw := range rows {
		var ident struct{ ID, Provider string }
		if json.Unmarshal(raw, &ident) != nil || ident.ID != a.ID || ident.Provider != a.Provider {
			continue
		}
		var row map[string]json.RawMessage
		if err := json.Unmarshal(raw, &row); err != nil || row == nil {
			return errors.New("账号记录损坏，未覆盖原文件")
		}
		row["Label"], _ = json.Marshal(label)
		b, _ := json.Marshal(row)
		rows[i] = b
		return s.save(old, map[string]any{"Accounts": rows})
	}
	return errors.New("账号已更改")
}

// ImportLocal copies only the installed CLI's current access token. The CLI's
// refresh token is single-use: copying it would let Alcove and the CLI refresh
// the same grant and invalidate each other's login, so it stays with the CLI
// and imported accounts do not auto-renew. Importing a login that is already
// saved updates that account.
func (s *Store) ImportLocal(provider, label string) error {
	auth, err := ReadLocalAuth(provider)
	if err != nil {
		return err
	}
	if strings.TrimSpace(label) == "" {
		label = auth.Label
	}
	return s.AddAuthUnique(provider, label, auth.AccountID, auth.AccessToken, "", auth.ExpiresAt)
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
	if provider != Claude && provider != Codex || c.Active[provider] != from || automatic && (!c.AutoSwitch || to == "") {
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
	i := -1
	for j, current := range c.Accounts {
		if current.ID == a.ID && current.Provider == a.Provider {
			i = j
			a = current
			break
		}
	}
	if i < 0 || c.Active[a.Provider] == a.ID {
		return errors.New("请先切换到其他账号或跟随本机")
	}
	rows := rawAccounts(old)
	if err = s.save(old, map[string]any{"Accounts": slices.Delete(rows, i, i+1)}); err != nil {
		return err
	}
	if e := s.deleteParts(a); e != nil {
		err = errors.New("已移除账号，但系统凭据库清理失败")
	}
	return err
}
