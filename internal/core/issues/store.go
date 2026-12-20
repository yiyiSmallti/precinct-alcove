package issues

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/credentials"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/fsutil"
)

// Store persists issue source configurations in Path and their secret tokens
// exclusively in Secrets (never written to Path).
type Store struct {
	Path    string
	Secrets credentials.SecretStore
	mu      sync.Mutex
}

type storeFile struct {
	Sources []SourceConfig `json:"sources"`
}

func sourceSecretKey(id string) string { return "issue-source/" + id }

// List returns all saved issue sources.
func (s *Store) List() ([]SourceConfig, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.loadLocked()
}

// Find returns the saved source with id.
func (s *Store) Find(id string) (SourceConfig, bool, error) {
	all, err := s.List()
	if err != nil {
		return SourceConfig{}, false, err
	}
	for _, src := range all {
		if src.ID == id {
			return src, true, nil
		}
	}
	return SourceConfig{}, false, nil
}

// HasToken reports whether a secret token is stored for source id.
func (s *Store) HasToken(id string) bool {
	if s.Secrets == nil || id == "" {
		return false
	}
	b, err := s.Secrets.Get(sourceSecretKey(id))
	return err == nil && len(strings.TrimSpace(string(b))) > 0
}

// Token reads the stored secret token for source id, returning "" if none exists.
func (s *Store) Token(id string) (string, error) {
	if s.Secrets == nil || id == "" {
		return "", nil
	}
	b, err := s.Secrets.Get(sourceSecretKey(id))
	if errors.Is(err, credentials.ErrNotFound) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(b)), nil
}

// Save adds a new source (when cfg.ID is "") or updates an existing one.
// A token given goes to the SecretStore alone. Without one an existing source
// keeps the token it has, but only for the service it was given for: pointing
// the source at another address asks for that service's own token, and signing
// in through the CLI forgets the stored one.
func (s *Store) Save(cfg SourceConfig, token string) (SourceConfig, error) {
	info, ok := ProviderMeta(cfg.Provider)
	if !ok {
		return SourceConfig{}, fmt.Errorf("未知的 Issue 平台：%q", cfg.Provider)
	}
	cfg.Label = strings.TrimSpace(cfg.Label)
	cfg.BaseURL = strings.TrimRight(strings.TrimSpace(cfg.BaseURL), "/")
	cfg.Email = strings.TrimSpace(cfg.Email)
	cfg.Target = strings.TrimSpace(cfg.Target)
	token = strings.TrimSpace(token)

	if cfg.AuthMode == "" {
		cfg.AuthMode = AuthToken
	}
	if cfg.AuthMode == AuthCLI && !info.SupportsCLI {
		return SourceConfig{}, fmt.Errorf("%s 不支持 CLI 登录，请使用令牌", info.Name)
	}
	if cfg.BaseURL != "" {
		u, err := url.Parse(cfg.BaseURL)
		if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
			return SourceConfig{}, fmt.Errorf("服务地址无效：%q", cfg.BaseURL)
		}
		if u.User != nil {
			return SourceConfig{}, errors.New("服务地址里不要带用户名或密码，请把令牌填在「访问令牌」里")
		}
		if u.RawQuery != "" || u.Fragment != "" {
			return SourceConfig{}, errors.New("服务地址里不要带 ? 或 # 之后的部分")
		}
	} else if cfg.Provider == ProviderJira {
		return SourceConfig{}, errors.New("请填写 Jira 站点地址（例如 https://your-site.atlassian.net）")
	}
	if cfg.AuthMode == AuthToken && cfg.Provider == ProviderJira && !cfg.JiraServer && cfg.Email == "" {
		return SourceConfig{}, errors.New("Jira Cloud 需要填写账号邮箱与 API 令牌")
	}
	if cfg.AuthMode == AuthCLI {
		token = ""
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	all, err := s.loadLocked()
	if err != nil {
		return SourceConfig{}, err
	}

	at := -1
	if cfg.ID == "" {
		raw := make([]byte, 8)
		if _, err := rand.Read(raw); err != nil {
			return SourceConfig{}, err
		}
		cfg.ID = "iss-" + hex.EncodeToString(raw)
		cfg.CreatedAt = time.Now().UTC()
	} else {
		for i := range all {
			if all[i].ID == cfg.ID {
				at = i
			}
		}
		if at < 0 {
			return SourceConfig{}, errors.New("这个来源已经被删除，请重新添加")
		}
		cfg.CreatedAt = all[at].CreatedAt
	}

	var old string
	if at >= 0 {
		if old, err = s.Token(cfg.ID); err != nil {
			return SourceConfig{}, fmt.Errorf("读取已保存的令牌失败：%w", err)
		}
	}
	moved := at >= 0 && tokenOrigin(all[at]) != tokenOrigin(cfg)
	if cfg.AuthMode == AuthToken && token == "" {
		switch {
		case old != "" && moved:
			return SourceConfig{}, errors.New("服务地址变了，原来的令牌不会发给新地址，请填写这个地址的令牌")
		case old == "" && cfg.Provider != ProviderGitea:
			return SourceConfig{}, fmt.Errorf("请填写 %s 访问令牌", info.Name)
		}
	}
	if token != "" && s.Secrets == nil {
		return SourceConfig{}, errors.New("系统凭据存储不可用")
	}

	next := append([]SourceConfig(nil), all...)
	if at >= 0 {
		next[at] = cfg
	} else {
		next = append(next, cfg)
	}

	// The token and the address it is for live in two places. The old token
	// goes before the address changes and the new one comes after, so that
	// stopping halfway leaves a source without a token, never one whose token
	// is sent to the wrong service.
	replaced := old != "" && (token != "" || cfg.AuthMode == AuthCLI)
	if replaced {
		if err := s.Secrets.Delete(sourceSecretKey(cfg.ID)); err != nil && !errors.Is(err, credentials.ErrNotFound) {
			return SourceConfig{}, fmt.Errorf("更新凭据存储失败：%w", err)
		}
	}
	if err := s.saveLocked(next); err != nil {
		if replaced {
			err = errors.Join(err, s.Secrets.Set(sourceSecretKey(cfg.ID), []byte(old)))
		}
		return SourceConfig{}, err
	}
	if token != "" {
		if err := s.Secrets.Set(sourceSecretKey(cfg.ID), []byte(token)); err != nil {
			err = fmt.Errorf("保存令牌到凭据存储失败：%w", err)
			if undo := s.saveLocked(all); undo != nil {
				return SourceConfig{}, errors.Join(err, undo)
			}
			if replaced {
				err = errors.Join(err, s.Secrets.Set(sourceSecretKey(cfg.ID), []byte(old)))
			}
			return SourceConfig{}, err
		}
	}
	return cfg, nil
}

// tokenOrigin is the service a source's token is sent to: its platform and the
// scheme and host requests go to.
func tokenOrigin(cfg SourceConfig) string {
	base := cfg.EffectiveBaseURL()
	if cfg.Provider == ProviderGitHub {
		base = githubAPIBase(base)
	}
	u, err := url.Parse(base)
	if err != nil {
		return string(cfg.Provider) + " " + base
	}
	return string(cfg.Provider) + " " + strings.ToLower(u.Scheme+"://"+u.Host)
}

// Delete removes source id's token and then the source itself, so that a
// failure leaves the source in sight to delete again rather than a token
// nothing points at.
func (s *Store) Delete(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	all, err := s.loadLocked()
	if err != nil {
		return err
	}
	out := make([]SourceConfig, 0, len(all))
	for _, src := range all {
		if src.ID != id {
			out = append(out, src)
		}
	}
	if len(out) == len(all) {
		return nil
	}
	if s.Secrets != nil {
		if err := s.Secrets.Delete(sourceSecretKey(id)); err != nil && !errors.Is(err, credentials.ErrNotFound) {
			return fmt.Errorf("删除令牌失败：%w", err)
		}
	}
	return s.saveLocked(out)
}

func (s *Store) loadLocked() ([]SourceConfig, error) {
	if s.Path == "" {
		return nil, nil
	}
	b, err := os.ReadFile(s.Path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var f storeFile
	if err := json.Unmarshal(b, &f); err != nil {
		return nil, err
	}
	return f.Sources, nil
}

func (s *Store) saveLocked(sources []SourceConfig) error {
	if s.Path == "" {
		return nil
	}
	return fsutil.WriteJSON(s.Path, storeFile{Sources: sources}, 0o600)
}
