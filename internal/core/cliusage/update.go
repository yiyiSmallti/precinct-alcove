package cliusage

import (
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/credentials"
)

var errOtherLogin = errors.New("该登录属于其他账号，未更新")

// sameUser reports whether token can belong to a's user. Members of one
// ChatGPT workspace share its account ID but not their quota. Opaque or
// unreadable tokens cannot contradict the account ID.
func (s *Store) sameUser(a Account, token string) bool {
	saved, err := s.token(a)
	if err != nil {
		return true
	}
	userID := func(token string) string {
		return claimString(jwtClaims(token), "https://api.openai.com/auth", "chatgpt_user_id")
	}
	if x, y := userID(saved), userID(token); x != "" && y != "" {
		return x == y
	}
	x, y := JWTEmail(saved), JWTEmail(token)
	return x == "" || y == "" || strings.EqualFold(x, y)
}

// Verifiable reports whether a login says enough of whose it is to be told
// from another account's. Claude's browser login returns opaque tokens only.
func (s *Store) Verifiable(a Account, accountID, token string) bool {
	if a.Provider == Codex && accountID == "" {
		accountID = CodexAccountID(token)
	}
	if accountID != "" && a.AccountID != "" {
		return true
	}
	saved, err := s.token(a)
	return err == nil && JWTEmail(saved) != "" && JWTEmail(token) != ""
}

// findLogin finds the saved account that already holds this executor login.
func (s *Store) findLogin(c Config, provider, accountID, token string) (Account, bool) {
	if provider != Claude && provider != Codex {
		return Account{}, false
	}
	for _, a := range c.Accounts {
		if a.Provider != provider {
			continue
		}
		if accountID != "" && a.AccountID == accountID && s.sameUser(a, token) {
			return a, true
		}
		// One token can serve several workspaces, each with its own ID.
		if accountID != "" && a.AccountID != "" && accountID != a.AccountID {
			continue
		}
		if saved, err := s.token(a); err == nil && saved == token {
			return a, true
		}
	}
	return Account{}, false
}

// UpdateAuth replaces the tokens of a saved account in place, so an expired
// account keeps its name and stays the current one. An update without a
// refresh token keeps the one already saved.
func (s *Store) UpdateAuth(a Account, accountID, token, refresh string, expiresAt int64) error {
	// A refresh in flight finishes first; the tokens given here win.
	s.refreshMu.Lock()
	defer s.refreshMu.Unlock()
	s.mu.Lock()
	defer s.mu.Unlock()
	c, old, err := s.load()
	if err != nil {
		return err
	}
	current, ok := c.Find(a.Provider, a.ID)
	if !ok {
		return errors.New("账号已更改")
	}
	accountID, token, refresh = strings.TrimSpace(accountID), strings.TrimSpace(token), strings.TrimSpace(refresh)
	if current.Provider == Codex && accountID == "" {
		accountID = CodexAccountID(token)
	}
	if token == "" || len(token) > 16*chunk || len(refresh) > 16*chunk || strings.ContainsAny(token+accountID+refresh, " \r\n\t\x00") {
		return errors.New("请填写有效的访问令牌")
	}
	if accountID != "" && current.AccountID != "" && accountID != current.AccountID || !s.sameUser(current, token) {
		return errOtherLogin
	}
	if other, found := s.findLogin(c, current.Provider, accountID, token); found && other.ID != current.ID {
		return errors.New("该登录已保存为「" + other.Label + "」，未更新")
	}
	return s.replaceAuth(old, current, accountID, token, refresh, expiresAt)
}

// replaceAuth runs with both locks held. The previous tokens are written back
// when the new ones cannot be saved completely.
func (s *Store) replaceAuth(old []byte, a Account, accountID, token, refresh string, expiresAt int64) (err error) {
	if expiresAt <= 0 {
		expiresAt = TokenExpiry(token)
	}
	if expiresAt > 0 && time.Now().UnixMilli() >= expiresAt && refresh == "" {
		return errors.New("这个访问令牌也已过期，请先在 CLI 中运行一次或重新登录，再导入")
	}
	before, beforeErr := s.token(a)
	parts, refreshParts := a.Parts, a.RefreshParts
	beforeRefresh, beforeRefreshErr := "", error(nil)
	if refreshParts > 0 {
		beforeRefresh, beforeRefreshErr = s.refreshToken(a)
	}
	defer func() {
		if err == nil {
			return
		}
		if beforeErr == nil {
			_, _ = s.writeParts(a.key, parts, before)
		}
		if a.RefreshParts > 0 && beforeRefreshErr == nil {
			_, _ = s.writeParts(a.refreshKey, refreshParts, beforeRefresh)
		}
	}()
	n, err := s.writeParts(a.key, a.Parts, token)
	if err != nil {
		return err
	}
	parts = n
	if refresh != "" {
		if n, err = s.writeParts(a.refreshKey, a.RefreshParts, refresh); err != nil {
			return err
		}
		refreshParts = n
	}
	if accountID != "" {
		a.AccountID = accountID
	}
	return s.patchAccount(old, a, parts, refreshParts, expiresAt)
}

// UpdateLocal replaces a's tokens with the installed CLI's current access
// token. It is the user's explicit choice for logins that carry no identity.
func (s *Store) UpdateLocal(a Account) error {
	auth, err := ReadLocalAuth(a.Provider)
	if err != nil {
		return err
	}
	return s.UpdateAuth(a, auth.AccountID, auth.AccessToken, "", auth.ExpiresAt)
}

// StoredSecrets returns every saved access and refresh token as it is, for
// redaction. It neither checks expiry nor contacts a service.
func (s *Store) StoredSecrets() ([][]byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	c, _, err := s.load()
	if err != nil {
		return nil, err
	}
	var out [][]byte
	read := func(get func(int) string, count int) error {
		var whole []byte
		for i := range count {
			b, err := s.Secrets.Get(get(i))
			if errors.Is(err, credentials.ErrNotFound) {
				// Nothing left to redact for this part; keep the others.
				if len(whole) > 0 {
					out = append(out, whole)
				}
				whole = nil
				continue
			}
			if err != nil {
				return errors.New("无法从系统凭据库读取令牌")
			}
			whole = slices.Concat(whole, b)
		}
		if len(whole) > 0 {
			out = append(out, whole)
		}
		return nil
	}
	for _, a := range c.Accounts {
		if err := read(a.key, a.Parts); err != nil {
			return nil, err
		}
		if err := read(a.refreshKey, a.RefreshParts); err != nil {
			return nil, err
		}
	}
	return out, nil
}
