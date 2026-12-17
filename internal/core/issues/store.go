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

// Save adds a new source (when cfg.ID == "") or updates an existing one.
// If token is non-empty, it is stored in SecretStore; when editing an existing
// source with empty token, any previously stored token is preserved.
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
	} else if cfg.Provider == ProviderJira {
		return SourceConfig{}, errors.New("请填写 Jira 站点地址（例如 https://your-site.atlassian.net）")
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	all, err := s.loadLocked()
	if err != nil {
		return SourceConfig{}, err
	}

	isNew := cfg.ID == ""
	if isNew {
		raw := make([]byte, 8)
		_, _ = rand.Read(raw)
		cfg.ID = "iss-" + hex.EncodeToString(raw)
		cfg.CreatedAt = time.Now().UTC()
	}

	if cfg.AuthMode == AuthToken {
		hasExisting := false
		if !isNew && s.Secrets != nil {
			if b, err := s.Secrets.Get(sourceSecretKey(cfg.ID)); err == nil && strings.TrimSpace(string(b)) != "" {
				hasExisting = true
			}
		}
		if token == "" && !hasExisting && cfg.Provider != ProviderGitea {
			return SourceConfig{}, fmt.Errorf("请填写 %s 访问令牌", info.Name)
		}
		if cfg.Provider == ProviderJira && !cfg.JiraServer && cfg.Email == "" {
			return SourceConfig{}, errors.New("Jira Cloud 需要填写账号邮箱与 API 令牌")
		}
	}

	if token != "" {
		if s.Secrets == nil {
			return SourceConfig{}, errors.New("系统凭据存储不可用")
		}
		if err := s.Secrets.Set(sourceSecretKey(cfg.ID), []byte(token)); err != nil {
			return SourceConfig{}, fmt.Errorf("保存令牌到凭据存储失败：%w", err)
		}
	}

	if isNew {
		all = append(all, cfg)
	} else {
		updated := false
		for i := range all {
			if all[i].ID == cfg.ID {
				if cfg.CreatedAt.IsZero() {
					cfg.CreatedAt = all[i].CreatedAt
				}
				all[i] = cfg
				updated = true
				break
			}
		}
		if !updated {
			if cfg.CreatedAt.IsZero() {
				cfg.CreatedAt = time.Now().UTC()
			}
			all = append(all, cfg)
		}
	}
	if err := s.saveLocked(all); err != nil {
		return SourceConfig{}, err
	}
	return cfg, nil
}

// Delete removes source id from disk and deletes its secret token if present.
func (s *Store) Delete(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	all, err := s.loadLocked()
	if err != nil {
		return err
	}
	out := make([]SourceConfig, 0, len(all))
	found := false
	for _, src := range all {
		if src.ID == id {
			found = true
			continue
		}
		out = append(out, src)
	}
	if !found {
		return nil
	}
	if err := s.saveLocked(out); err != nil {
		return err
	}
	if s.Secrets != nil {
		if err := s.Secrets.Delete(sourceSecretKey(id)); err != nil && !errors.Is(err, credentials.ErrNotFound) {
			return err
		}
	}
	return nil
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
