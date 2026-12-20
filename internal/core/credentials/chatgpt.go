package credentials

import (
	"errors"
	"time"
)

// ChatGPT is pi-ai's subscription route. It has no API key environment variable.
const ChatGPT = "openai-codex"

type ChatGPTAuth struct {
	Access  string `json:"access"`
	Refresh string `json:"refresh"`
	Expires int64  `json:"expires"`
}

func (a ChatGPTAuth) valid() bool {
	return a.Access != "" && a.Refresh != "" && a.Expires > time.Now().UnixMilli()
}

// Keep only the rotating refresh token in the OS vault. Access JWTs can
// exceed the Windows credential size limit and need not survive a restart.
func (s *Store) AddChatGPT(label string, auth ChatGPTAuth) (*Credential, error) {
	if !auth.valid() {
		return nil, errors.New("ChatGPT 登录已失效，请重新登录")
	}
	s.refreshMu.Lock()
	defer s.refreshMu.Unlock()
	c, err := s.add(Credential{Provider: ChatGPT, Label: label}, auth.Refresh)
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	s.cacheAccess(c.ID, auth)
	s.mu.Unlock()
	return c, nil
}

type accessToken struct {
	value   string
	expires int64
}

func (s *Store) cacheAccess(id string, auth ChatGPTAuth) {
	if s.access == nil {
		s.access = make(map[string]accessToken)
	}
	s.access[id] = accessToken{auth.Access, auth.Expires}
}

// ChatGPTAccess serializes refreshes across Index processes. Don't hold
// the metadata lock during network I/O, or resurrect a removed account.
func (s *Store) ChatGPTAccess(id string, refresh func(string) (ChatGPTAuth, error)) (string, error) {
	s.refreshMu.Lock()
	defer s.refreshMu.Unlock()
	c, err := s.Get(id)
	if err != nil || c.Provider != ChatGPT {
		return "", errors.New("请先在模型服务中登录 ChatGPT")
	}
	s.mu.Lock()
	cached := s.access[id]
	s.mu.Unlock()
	if cached.expires > time.Now().Add(5*time.Minute).UnixMilli() {
		return cached.value, nil
	}
	token, err := s.keyOf(c)
	if err != nil {
		return "", err
	}
	auth, err := refresh(token)
	if err != nil {
		return "", err
	}
	if !auth.valid() {
		return "", errors.New("ChatGPT 登录已失效，请重新登录")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	current, err := s.keyOf(c)
	if err != nil || current != token {
		return "", errors.New("ChatGPT 连接已更改，请重试")
	}
	if err := s.Secrets.Set(secretKey(id), []byte(auth.Refresh)); err != nil {
		return "", errors.New("无法保存 ChatGPT 登录，请检查系统凭据库后重新登录")
	}
	s.cacheAccess(id, auth)
	return auth.Access, nil
}
