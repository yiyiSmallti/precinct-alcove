// Package connectors links external chat threads directly to local bot sessions.
package connectors

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/credentials"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/fsutil"
)

const (
	Telegram = "telegram"
	Slack    = "slack"
	Discord  = "discord"
	Feishu   = "feishu"
	Webhook  = "webhook"
)

var Platforms = []string{Telegram, Slack, Discord, Feishu, Webhook}

// Each platform has one independent, explicitly enabled account on this device.
type Config struct {
	Platform       string   `json:"platform"`
	Bot            string   `json:"bot"`
	Owner          string   `json:"owner"`
	Allow          []string `json:"allow"`
	Enabled        bool     `json:"enabled"`
	AllowSensitive bool     `json:"allowSensitive"`
	AppID          string   `json:"appId"`
	Port           int      `json:"port"`
}

// Keys never shares a serialization path with Config. Aux is the Slack
// app-level token or the complete outgoing webhook URL (often a secret).
type Keys struct{ Token, Aux string }
type Handler func(context.Context, Turn) (string, error)

type Manager struct {
	dir       string
	secrets   credentials.SecretStore
	handle    Handler
	sensitive func(string) bool
	mu        sync.Mutex
	ctx       context.Context
	cancel    context.CancelFunc
	running   map[string]*link
}

func New(dir string, secrets credentials.SecretStore, handle Handler, sensitive func(string) bool) *Manager {
	return &Manager{dir: dir, secrets: secrets, handle: handle, sensitive: sensitive, running: make(map[string]*link)}
}
func (m *Manager) Start(ctx context.Context) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.ctx != nil {
		return
	}
	m.ctx, m.cancel = context.WithCancel(ctx)
	for _, p := range Platforms {
		c, err := m.read(p)
		if err == nil && c.Enabled {
			m.start(c)
		}
	}
}
func (m *Manager) Close() {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.cancel != nil {
		m.cancel()
	}
}
func (m *Manager) start(c Config) {
	if old := m.running[c.Platform]; old != nil {
		old.stop()
		delete(m.running, c.Platform)
	}
	if !c.Enabled || m.ctx == nil {
		return
	}
	ctx, stop := context.WithCancel(m.ctx)
	l := newLink(ctx, c, m)
	l.stop = stop
	m.running[c.Platform] = l
	go func() {
		for delay := time.Second; ctx.Err() == nil; delay = min(time.Minute, delay*2) {
			k, err := m.keys(c.Platform, Keys{})
			if err != nil || validate(c, k) != nil {
				l.status("请检查设置和凭据")
			} else {
				l.keys = k
				l.run()
				return
			}
			pause(ctx, delay)
		}
	}()
}
func pause(ctx context.Context, d time.Duration) bool {
	select {
	case <-ctx.Done():
		return false
	case <-time.After(d):
		return true
	}
}
func (m *Manager) path(p string) string { return filepath.Join(m.dir, p+".json") }
func (m *Manager) read(p string) (Config, error) {
	c := Config{Platform: p, Port: 18768}
	if !slices.Contains(Platforms, p) {
		return c, errors.New("未知平台")
	}
	if err := fsutil.ReadJSON(m.path(p), &c); err != nil || c.Platform != p {
		return Config{}, errors.New("无法读取连接设置")
	}
	return c, nil
}
func (m *Manager) Load(p string) (Config, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.read(p)
}
func (m *Manager) Status(p string) string {
	m.mu.Lock()
	defer m.mu.Unlock()
	if l := m.running[p]; l != nil {
		return l.state.Load().(string)
	}
	return "未启用"
}
func secretKey(p string) string { return "connectors/" + p }
func (m *Manager) keys(p string, k Keys) (Keys, error) {
	if !slices.Contains(Platforms, p) {
		return Keys{}, errors.New("未知平台")
	}
	if k.Token == "" || ((p == Webhook || p == Slack) && k.Aux == "") {
		raw, err := m.secrets.Get(secretKey(p))
		var old Keys
		if err != nil || json.Unmarshal(raw, &old) != nil {
			return Keys{}, errors.New("请填写连接凭据")
		}
		if k.Token == "" {
			k.Token = old.Token
		}
		if k.Aux == "" {
			k.Aux = old.Aux
		}
	}
	if p != Slack && p != Webhook {
		k.Aux = ""
	}
	return k, nil
}

var idPattern = regexp.MustCompile(`^[[:alnum:]_.:-]{1,128}$`)

func validate(c Config, k Keys) error {
	if !idPattern.MatchString(c.Owner) || !idPattern.MatchString(c.Bot) {
		return errors.New("请选择本机 Bot 并填写自己的平台用户 ID")
	}
	for _, id := range c.Allow {
		if !idPattern.MatchString(id) {
			return errors.New("白名单应填写用户 ID，用逗号分隔")
		}
	}
	if k.Token == "" || strings.ContainsAny(k.Token, " \r\n\t") {
		return errors.New("令牌不能为空或包含空格")
	}
	switch c.Platform {
	case Slack:
		if k.Aux == "" {
			return errors.New("请填写应用令牌")
		}
	case Feishu:
		if !idPattern.MatchString(c.AppID) {
			return errors.New("请填写飞书应用 ID")
		}
	case Webhook:
		u, err := url.Parse(k.Aux)
		if err != nil || u.Hostname() == "" || u.User != nil || !(u.Scheme == "https" || u.Scheme == "http" && loopback(u)) {
			return errors.New("请填写 HTTPS 回调地址，本机可用 HTTP")
		}
		if len(k.Token) < 16 || c.Port < 1024 || c.Port > 65535 {
			return errors.New("请使用至少 16 位的令牌和 1024 到 65535 的端口")
		}
	case Telegram, Discord:
	default:
		return errors.New("未知平台")
	}
	return nil
}
func loopback(u *url.URL) bool {
	return u.Hostname() == "127.0.0.1" || u.Hostname() == "::1" || u.Hostname() == "localhost"
}

// Save preserves fields owned by newer clients. An already configured
// connection can always be disabled, even with a locked credential store.
func (m *Manager) Save(c Config, k Keys) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	old, err := m.read(c.Platform)
	if err != nil {
		return err
	}
	if !c.Enabled {
		c = old
		c.Enabled = false
	} else {
		k, err = m.keys(c.Platform, k)
		if err != nil {
			return err
		}
		if err = validate(c, k); err != nil {
			return err
		}
	}
	path := m.path(c.Platform)
	data, err := os.ReadFile(path)
	fields := map[string]json.RawMessage{}
	if err == nil {
		if json.Unmarshal(data, &fields) != nil || fields == nil {
			return errors.New("连接配置已损坏")
		}
		if err = fsutil.WriteFile(path+".bak", data, 0600); err != nil {
			return err
		}
	} else if !os.IsNotExist(err) {
		return err
	}
	raw, _ := json.Marshal(c)
	if err = json.Unmarshal(raw, &fields); err != nil {
		return err
	}
	if c.Enabled {
		key := secretKey(c.Platform)
		before, e := m.secrets.Get(key)
		if e != nil && !errors.Is(e, credentials.ErrNotFound) {
			return errors.New("无法读取凭据存储")
		}
		bundle, _ := json.Marshal(k)
		if err = m.secrets.Set(key, bundle); err != nil {
			return errors.New("无法保存连接凭据")
		}
		defer func() {
			if err != nil {
				if e == nil {
					_ = m.secrets.Set(key, before)
				} else {
					_ = m.secrets.Delete(key)
				}
			}
		}()
	}
	if err = fsutil.WriteJSON(path, fields, 0600); err != nil {
		return err
	}
	m.start(c)
	return nil
}
func (m *Manager) Test(ctx context.Context, c Config, k Keys) error {
	m.mu.Lock()
	k, err := m.keys(c.Platform, k)
	live := m.running[c.Platform]
	m.mu.Unlock()
	if err != nil {
		return err
	}
	if err = validate(c, k); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	l := newLink(ctx, c, m)
	l.keys = k
	if c.Platform == Webhook {
		return l.testHook(live)
	}
	if err = l.connect(true); err != nil {
		return errors.New("连接失败，请检查网络、凭据和应用权限")
	}
	return nil
}
