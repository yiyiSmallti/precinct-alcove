// Package connectors links external chat threads directly to local bot sessions.
//
// Every connection is one account the user made on a chat platform, with a
// token they typed in. Nothing goes through a service of ours: the device
// itself polls Telegram, holds the Slack, Discord and Feishu sockets, and
// serves the webhook on loopback.
package connectors

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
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

// DefaultPort is where a webhook connection listens unless told otherwise.
const DefaultPort = 18768

var Platforms = []string{Telegram, Slack, Discord, Feishu, Webhook}

// Config is one connection: an account on a platform, and the bot behind it.
type Config struct {
	ID       string `json:"id"`
	Platform string `json:"platform"`
	Bot      string `json:"bot"`
	// Owner is the platform user id of the person who runs this device.
	// Empty means nobody yet: the connection answers no one and only reads
	// its pairing code in a private chat.
	Owner          string   `json:"owner"`
	Allow          []string `json:"allow"`
	Enabled        bool     `json:"enabled"`
	AllowSensitive bool     `json:"allowSensitive"`
	AppID          string   `json:"appId,omitempty"`
	Lark           bool     `json:"lark,omitempty"` // Feishu's international edition
	Port           int      `json:"port,omitempty"`
	// ReadFiles hands the bot the pictures and files of a message; off, it
	// only hears that there were some.
	ReadFiles bool `json:"readFiles,omitempty"`
	// Context is how many lines said before it go along when someone calls
	// the bot in a group; 0 for none.
	Context int `json:"context,omitempty"`
}

// Keys never shares a serialization path with Config. Aux is the Slack
// app-level token or the complete outgoing webhook URL (often a secret).
type Keys struct{ Token, Aux string }

// Handler runs one turn of a bot and returns what it answered.
type Handler func(context.Context, Turn) (string, error)

// ProxyFunc picks the proxy of a request, as http.Transport.Proxy does.
type ProxyFunc func(*url.URL) (*url.URL, error)

type Manager struct {
	// Proxy resolves the user's network proxy, again for every connect; nil
	// uses the environment.
	Proxy func(context.Context) ProxyFunc

	dir       string
	secrets   credentials.SecretStore
	handle    Handler
	sensitive func(string) bool
	bases     map[string]string // platform API roots, replaced by tests
	gap       time.Duration     // between messages to one chat
	// writeState stores a link's state file; tests make it slow or fail.
	writeState func(path string, raw []byte) error
	onChange   atomic.Pointer[func()]
	tokens     sync.Map // every credential read, so no chat can repeat one

	// edit serializes changes to the saved connections. The credential store
	// may wait for the user, so nothing Status needs is held meanwhile.
	// Locks are taken in the order edit, mu, link.mu.
	edit   sync.Mutex
	ctx    context.Context
	cancel context.CancelFunc

	mu      sync.Mutex // guards what follows
	running map[string]*link
	codes   map[string]*pairing
}

func New(dir string, secrets credentials.SecretStore, handle Handler, sensitive func(string) bool) *Manager {
	return &Manager{dir: dir, secrets: secrets, handle: handle, sensitive: sensitive, gap: time.Second,
		writeState: func(path string, raw []byte) error { return fsutil.WriteFile(path, raw, 0o600) },
		running:    make(map[string]*link), codes: make(map[string]*pairing)}
}

func (m *Manager) Start(ctx context.Context) {
	m.edit.Lock()
	defer m.edit.Unlock()
	if m.ctx != nil {
		return
	}
	m.ctx, m.cancel = context.WithCancel(ctx)
	for _, c := range m.List() {
		m.start(c)
	}
}

func (m *Manager) Close() {
	m.edit.Lock()
	defer m.edit.Unlock()
	for _, c := range m.List() {
		m.halt(c.ID)
	}
	if m.cancel != nil {
		m.cancel()
	}
}

// halt ends the running connection id, if there is one. Stopping waits for
// the disk, so m.mu is not held for it.
func (m *Manager) halt(id string) {
	m.mu.Lock()
	l := m.running[id]
	delete(m.running, id)
	m.mu.Unlock()
	if l != nil {
		l.stop()
	}
}

// start replaces the running connection of c with one on c's settings.
func (m *Manager) start(c Config) {
	m.halt(c.ID)
	if !c.Enabled || m.ctx == nil || m.ctx.Err() != nil {
		return
	}
	ctx, stop := context.WithCancel(m.ctx)
	l := newLink(ctx, stop, c, m)
	l.load()
	m.mu.Lock()
	m.running[c.ID] = l
	m.mu.Unlock()
	go func() {
		for delay := time.Second; ctx.Err() == nil; delay = min(time.Minute, delay*2) {
			k, err := m.keys(c, Keys{})
			if err == nil {
				err = validate(c, k)
			}
			if err == nil {
				l.keys = k
				l.run()
				return
			}
			l.status(false, err.Error())
			pause(ctx, delay)
		}
	}()
}

func pause(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}

var connectionID = regexp.MustCompile(`^c-[0-9a-f]{12}$`)

func (m *Manager) path(id string) string      { return filepath.Join(m.dir, id+".json") }
func (m *Manager) statePath(id string) string { return filepath.Join(m.dir, id+".state") }
func secretKey(id string) string              { return "connectors/" + id }

func (m *Manager) read(id string) (Config, error) {
	var c Config
	if !connectionID.MatchString(id) {
		return c, errors.New("没有这个连接")
	}
	raw, err := os.ReadFile(m.path(id))
	if os.IsNotExist(err) {
		return c, errors.New("没有这个连接")
	}
	if err != nil || json.Unmarshal(raw, &c) != nil || c.ID != id || !slices.Contains(Platforms, c.Platform) {
		return Config{}, errors.New("无法读取连接设置")
	}
	return c, nil
}

// List is every saved connection, by platform.
func (m *Manager) List() []Config {
	var out []Config
	files, _ := filepath.Glob(filepath.Join(m.dir, "c-*.json"))
	for _, f := range files {
		if c, err := m.read(strings.TrimSuffix(filepath.Base(f), ".json")); err == nil {
			out = append(out, c)
		}
	}
	slices.SortStableFunc(out, func(a, b Config) int {
		return slices.Index(Platforms, a.Platform) - slices.Index(Platforms, b.Platform)
	})
	return out
}

func (m *Manager) Load(id string) (Config, error) { return m.read(id) }

// Status is how a connection is doing now.
type Status struct {
	Connected bool
	Text      string
	// Owner is who the connection belongs to now: it may have been claimed
	// in the chat since the settings were read.
	Owner string
	// PairCode is what the owner sends the bot to claim it; "" once claimed.
	PairCode string
	// People wrote to the bot and are not on its list.
	People []Person
}

// Person is someone seen on a platform.
type Person struct {
	ID   string `json:"id"`
	Name string `json:"name,omitempty"`
}

func (m *Manager) Status(id string) Status {
	m.mu.Lock()
	defer m.mu.Unlock()
	l := m.running[id]
	if l == nil {
		return Status{Text: "未启用"}
	}
	s := l.snapshot()
	if s.Owner == "" {
		s.PairCode = m.code(id).current(time.Now())
	}
	return s
}

// OnChange has fn told when what Status says may have changed. No lock of the
// manager is held then.
func (m *Manager) OnChange(fn func()) { m.onChange.Store(&fn) }

func (m *Manager) changed() {
	if fn := m.onChange.Load(); fn != nil {
		(*fn)()
	}
}

// keys fills what the user left blank from the credential store.
func (m *Manager) keys(c Config, k Keys) (Keys, error) {
	two := c.Platform == Webhook || c.Platform == Slack
	if !two {
		k.Aux = ""
	}
	if k.Token == "" || two && k.Aux == "" {
		var old Keys
		if c.ID != "" {
			raw, err := m.secrets.Get(secretKey(c.ID))
			if err != nil && !errors.Is(err, credentials.ErrNotFound) {
				return Keys{}, errors.New("无法读取凭据存储")
			}
			if err == nil && json.Unmarshal(raw, &old) != nil {
				return Keys{}, errors.New("保存的凭据已损坏，请重新填写")
			}
		}
		if k.Token == "" {
			k.Token = old.Token
		}
		if two && k.Aux == "" {
			k.Aux = old.Aux
		}
	}
	for _, v := range []string{k.Token, k.Aux} {
		if len(v) >= 8 {
			m.tokens.Store(v, true)
		}
	}
	return k, nil
}

var idPattern = regexp.MustCompile(`^[[:alnum:]_.:-]{1,128}$`)

func validate(c Config, k Keys) error {
	if !slices.Contains(Platforms, c.Platform) {
		return errors.New("未知平台")
	}
	if !idPattern.MatchString(c.Bot) {
		return errors.New("请选择本机 Bot")
	}
	if c.Owner != "" && !idPattern.MatchString(c.Owner) {
		return errors.New("请填写平台用户 ID，不是昵称")
	}
	if c.Owner == "" && len(c.Allow) > 0 {
		return errors.New("先绑定本人，再添加白名单")
	}
	for _, id := range c.Allow {
		if !idPattern.MatchString(id) {
			return errors.New("白名单应填写用户 ID，用逗号分隔")
		}
	}
	if c.Context < 0 || c.Context > maxPast {
		return errors.New("群聊上文最多带 50 条")
	}
	if k.Token == "" {
		return errors.New("请填写连接凭据")
	}
	if strings.ContainsAny(k.Token+k.Aux, " \r\n\t") {
		return errors.New("凭据不能包含空格")
	}
	switch c.Platform {
	case Slack:
		if !strings.HasPrefix(k.Aux, "xapp-") {
			return errors.New("应用令牌应以 xapp- 开头")
		}
	case Feishu:
		if !idPattern.MatchString(c.AppID) {
			return errors.New("请填写飞书应用 ID")
		}
	case Webhook:
		if c.Owner == "" {
			return errors.New("请填写自己的用户 ID")
		}
		u, err := url.Parse(k.Aux)
		if err != nil || u.Hostname() == "" || u.User != nil || !(u.Scheme == "https" || u.Scheme == "http" && loopback(u)) {
			return errors.New("请填写 HTTPS 回调地址，本机可用 HTTP")
		}
		if len(k.Token) < 16 || c.Port < 1024 || c.Port > 65535 {
			return errors.New("请使用至少 16 位的令牌和 1024 到 65535 的端口")
		}
	}
	return nil
}

func loopback(u *url.URL) bool {
	return u.Hostname() == "127.0.0.1" || u.Hostname() == "::1" || u.Hostname() == "localhost"
}

// clash refuses a second connection on one account: both would take turns
// receiving its messages.
func (m *Manager) clash(c Config, k Keys) error {
	for _, other := range m.List() {
		if other.ID == c.ID || other.Platform != c.Platform || !other.Enabled {
			continue
		}
		if c.Platform == Webhook {
			if other.Port == c.Port {
				return errors.New("这个端口已用于另一个连接")
			}
			continue
		}
		if ok, err := m.keys(other, Keys{}); err == nil && ok.Token == k.Token {
			return errors.New("这个账号已用于另一个连接")
		}
	}
	return nil
}

// Save writes a connection and applies it; one without an ID is new. Fields
// written by newer versions stay. An already configured connection can always
// be disabled, even with a locked credential store.
func (m *Manager) Save(c Config, k Keys) (Config, error) {
	m.edit.Lock()
	defer m.edit.Unlock()
	fresh := c.ID == ""
	if fresh {
		id := make([]byte, 6)
		rand.Read(id)
		c.ID = "c-" + hex.EncodeToString(id)
	} else {
		old, err := m.read(c.ID)
		if err != nil {
			return c, err
		}
		if old.Platform != c.Platform {
			return c, errors.New("不能更换连接的平台")
		}
		if !c.Enabled {
			c = old
			c.Enabled = false
			if err = m.write(c); err == nil {
				m.start(c)
			}
			return c, err
		}
	}
	if c.Platform != Webhook {
		c.Port = 0
	}
	lookup := c
	if fresh {
		lookup.ID = ""
	}
	k, err := m.keys(lookup, k)
	if err != nil {
		return c, err
	}
	if err = validate(c, k); err == nil {
		err = m.clash(c, k)
	}
	if err != nil {
		return c, err
	}
	before, had := m.secrets.Get(secretKey(c.ID))
	if had != nil && !errors.Is(had, credentials.ErrNotFound) {
		return c, errors.New("无法读取凭据存储")
	}
	bundle, _ := json.Marshal(k)
	if m.secrets.Set(secretKey(c.ID), bundle) != nil {
		return c, errors.New("无法保存连接凭据")
	}
	if err = m.write(c); err != nil {
		if had == nil {
			_ = m.secrets.Set(secretKey(c.ID), before)
		} else {
			_ = m.secrets.Delete(secretKey(c.ID))
		}
		return c, err
	}
	m.start(c)
	return c, nil
}

// Unbind takes connection id from its owner, with everyone they let in. It
// then answers nobody until its new pairing code is sent to it.
func (m *Manager) Unbind(id string) (Config, error) {
	m.edit.Lock()
	defer m.edit.Unlock()
	c, err := m.read(id)
	if err != nil {
		return c, err
	}
	if c.Platform == Webhook {
		return c, errors.New("Webhook 没有配对码，请直接改成新的用户 ID")
	}
	c.Owner, c.Allow = "", nil
	if err = m.write(c); err != nil {
		return c, err
	}
	m.start(c)
	return c, nil
}

// write merges c into its file, keeping a copy of what was there.
func (m *Manager) write(c Config) error {
	path := m.path(c.ID)
	fields := map[string]json.RawMessage{}
	data, err := os.ReadFile(path)
	if err == nil {
		if json.Unmarshal(data, &fields) != nil || fields == nil {
			return errors.New("连接配置已损坏")
		}
		if err = fsutil.WriteFile(path+".bak", data, 0o600); err != nil {
			return err
		}
	} else if !os.IsNotExist(err) {
		return err
	}
	// Omitted fields must not keep their old values.
	for _, k := range []string{"appId", "lark", "port", "readFiles", "context"} {
		delete(fields, k)
	}
	raw, _ := json.Marshal(c)
	if err = json.Unmarshal(raw, &fields); err != nil {
		return err
	}
	return fsutil.WriteJSON(path, fields, 0o600)
}

// Remove forgets a connection with its credentials and thread records.
func (m *Manager) Remove(id string) error {
	m.edit.Lock()
	defer m.edit.Unlock()
	if !connectionID.MatchString(id) {
		return errors.New("没有这个连接")
	}
	if err := m.secrets.Delete(secretKey(id)); err != nil && !errors.Is(err, credentials.ErrNotFound) {
		return errors.New("无法删除保存的凭据")
	}
	m.halt(id)
	m.mu.Lock()
	delete(m.codes, id)
	m.mu.Unlock()
	for _, p := range []string{m.path(id), m.path(id) + ".bak", m.statePath(id)} {
		if err := os.Remove(p); err != nil && !os.IsNotExist(err) {
			return err
		}
	}
	return nil
}

// Test checks c's credentials against the platform without receiving
// anything, and names the account they belong to.
func (m *Manager) Test(ctx context.Context, c Config, k Keys) (string, error) {
	k, err := m.keys(c, k)
	if err != nil {
		return "", err
	}
	if err = validate(c, k); err != nil {
		return "", err
	}
	m.mu.Lock()
	live := m.running[c.ID]
	m.mu.Unlock()
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	l := newLink(ctx, cancel, c, m)
	l.keys = k
	l.refreshClient()
	defer l.http.Load().CloseIdleConnections()
	if h, ok := l.p.(*webhook); ok && live != nil && live.cfg.Port == c.Port {
		h.held = true
	}
	return l.p.probe()
}

// claim gives a connection nobody owns to the person who sent its code.
func (m *Manager) claim(l *link, who Person) error {
	m.edit.Lock()
	defer m.edit.Unlock()
	m.mu.Lock()
	current := m.running[l.cfg.ID] == l
	m.mu.Unlock()
	if !current {
		return errors.New("连接已更换")
	}
	c, err := m.read(l.cfg.ID)
	if err != nil {
		return err
	}
	if c.Owner != "" {
		return errors.New("已经绑定")
	}
	c.Owner = who.ID
	if err = m.write(c); err != nil {
		return err
	}
	m.mu.Lock()
	delete(m.codes, c.ID)
	l.mu.Lock()
	l.owner = who.ID
	l.mu.Unlock()
	m.mu.Unlock()
	return nil
}

// pairs reports whether text is the code that claims connection id.
func (m *Manager) pairs(id, text string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.code(id).check(text, time.Now())
}

func (m *Manager) code(id string) *pairing {
	if m.codes[id] == nil {
		m.codes[id] = &pairing{}
	}
	return m.codes[id]
}

// leaks reports whether text repeats a credential of any connection.
func (m *Manager) leaks(text string) bool {
	found := false
	m.tokens.Range(func(k, _ any) bool {
		found = strings.Contains(text, k.(string))
		return !found
	})
	return found
}

func (m *Manager) proxy(ctx context.Context) ProxyFunc {
	if m.Proxy != nil {
		if f := m.Proxy(ctx); f != nil {
			return f
		}
	}
	return func(u *url.URL) (*url.URL, error) { return http.ProxyFromEnvironment(&http.Request{URL: u}) }
}
