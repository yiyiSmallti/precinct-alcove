// Package browser holds the native browser's per-profile library and address rules.
package browser

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/fsutil"
)

var Engines = []string{"Google", "DuckDuckGo", "Bing", "Kagi"}

// Address is the address text stands for, a search of engine's when it is
// not one itself.
func Address(text, engine string) string {
	text = strings.TrimSpace(text)
	if addr := Site(text); addr != "" {
		return addr
	}
	// What is left goes to a search provider, unless it may hold a password.
	if mayHoldLogin(text) {
		return ""
	}
	base := "https://www.google.com/search?q="
	switch engine {
	case "DuckDuckGo":
		base = "https://duckduckgo.com/?q="
	case "Bing":
		base = "https://www.bing.com/search?q="
	case "Kagi":
		base = "https://kagi.com/search?q="
	}
	return base + url.QueryEscape(text)
}

// Site is the page text names, "" when it names none.
func Site(text string) string {
	text = strings.TrimSpace(text)
	if text == "about:blank" {
		return text
	}
	u, err := url.Parse(text)
	if err == nil && (u.Scheme == "https" || u.Scheme == "http") && u.Hostname() != "" {
		return text
	}
	if addr := loginAddress(text); addr != "" {
		return addr
	}
	if !strings.ContainsAny(text, " \t\n") && !strings.Contains(text, "://") {
		if u, err := url.Parse("https://" + text); err == nil && u.Hostname() != "" && u.User == nil {
			h := strings.ToLower(u.Hostname())
			ip := net.ParseIP(h)
			local := h == "localhost" || strings.HasSuffix(h, ".localhost") || strings.HasSuffix(h, ".local") || ip.IsLoopback() || ip.IsPrivate() || ip.IsUnspecified()
			if local && u.Port() != "443" {
				u.Scheme = "http"
			}
			if local || ip != nil || u.Port() != "" || strings.Contains(h, ".") || u.Path != "" || u.RawQuery != "" || u.Fragment != "" {
				return u.String()
			}
		}
	}
	return ""
}

var sensitive = regexp.MustCompile("(?i)(token|session[_-]?id|password|passwd|authorization|bearer |api[_-]?key|secret|private[_-]?key|sk-[a-z0-9_-]{12,})")

func Public(text string, limit int) string {
	if sensitive.MatchString(text) || signedText.MatchString(text) {
		return "[已隐藏]"
	}
	runes := []rune(text)
	return string(runes[:min(len(runes), limit)])
}

type Entry struct {
	URL   string
	Title string
	At    time.Time
}

type Library struct {
	Engine    string
	Profiles  []string
	Favorites []Entry
	History   []Entry
	// Grants are what sites may use without asking again.
	Grants []Grant
	// Keep future settings when this client saves.
	extra map[string]json.RawMessage
}

func (l *Library) Visit(raw, title string, at time.Time) {
	addr := SafeURL(raw, true)
	if addr == "" {
		return
	}
	l.History = slices.DeleteFunc(l.History, func(e Entry) bool { return e.URL == addr })
	l.History = append([]Entry{{addr, savedTitle(title), at}}, l.History[:min(499, len(l.History))]...)
}

func (l *Library) Favorite(raw string) int {
	addr := SafeURL(raw, true)
	return slices.IndexFunc(l.Favorites, func(e Entry) bool { return e.URL == addr })
}

func (l *Library) Toggle(raw, title string) {
	if i := l.Favorite(raw); i >= 0 {
		l.Favorites = slices.Delete(l.Favorites, i, i+1)
	} else if addr := SafeURL(raw, true); addr != "" {
		l.Favorites = append([]Entry{{addr, savedTitle(title), time.Now()}}, l.Favorites...)
	}
}

// Profiles share the same identifier for their WebView session and library.
// Never use a workspace name or an arbitrary label as a filesystem path.
func ProfileID(scope string) string {
	if scope == "" {
		return "browser"
	}
	return fmt.Sprintf("browser-%x", sha256.Sum256([]byte(scope)))
}

type Store struct {
	path     string
	mu       sync.Mutex
	revision uint64
	removed  bool
}

func Open(root, scope string) (*Store, *Library, error) {
	s := &Store{}
	l := &Library{Engine: Engines[0]}
	if root == "" {
		return s, l, nil
	}
	s.path = filepath.Join(root, "browser", ProfileID(scope)+".json")
	data, err := os.ReadFile(s.path)
	if errors.Is(err, os.ErrNotExist) {
		return s, l, nil
	}
	if err == nil {
		err = json.Unmarshal(data, l)
	}
	if err == nil {
		err = json.Unmarshal(data, &l.extra)
	}
	if err != nil || l.extra == nil {
		if err == nil {
			err = errors.New("浏览器数据格式错误")
		}
		return nil, &Library{Engine: Engines[0]}, err
	}
	l.History, l.Favorites = cleanEntries(l.History), cleanEntries(l.Favorites)
	for key := range l.extra {
		switch strings.ToLower(key) {
		case "engine", "profiles", "favorites", "history", "grants":
			delete(l.extra, key)
		}
	}
	if !slices.Contains(Engines, l.Engine) {
		l.Engine = Engines[0]
	}
	return s, l, nil
}

// Snapshot before leaving the UI thread. A delayed older write cannot
// overwrite a newer state. A malformed existing file is never replaced.
func (l *Library) Snapshot() Library {
	return Library{Engine: l.Engine, Profiles: slices.Clone(l.Profiles), Favorites: slices.Clone(l.Favorites), History: slices.Clone(l.History), Grants: slices.Clone(l.Grants), extra: l.extra}
}
func (s *Store) Save(l Library, revision uint64) error {
	if s == nil || s.path == "" {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.removed || revision <= s.revision {
		return nil
	}
	fields := map[string]any{"Engine": l.Engine, "Profiles": l.Profiles, "Favorites": cleanEntries(l.Favorites), "History": cleanEntries(l.History)}
	if len(l.Grants) > 0 {
		fields["Grants"] = l.Grants
	}
	for k, v := range l.extra {
		fields[k] = v
	}
	if old, err := os.ReadFile(s.path); err == nil {
		if old, err = cleanLibrary(old); err != nil {
			return errors.New("浏览器数据已损坏")
		}
		if err := fsutil.WriteFile(s.path+".bak", old, 0600); err != nil {
			return err
		}
	} else if !os.IsNotExist(err) {
		return err
	}
	if err := fsutil.WriteJSON(s.path, fields, 0600); err != nil {
		return err
	}
	s.revision = revision
	return nil
}

// AddProfile registers a label in the shared profile. The label identifies
// the same named session across workspaces; the data lives in its own file.
func (l *Library) AddProfile(label string) error {
	if label == "" || len([]rune(label)) > 32 || strings.ContainsAny(label, "|\r\n\x00") {
		return errors.New("请输入 1 至 32 个字符的配置档名称，不能包含竖线或换行")
	}
	if label == "共享" || label == "工作区独立" || slices.Contains(l.Profiles, label) {
		return errors.New("该配置档名称已存在")
	}
	l.Profiles = append(l.Profiles, label)
	return nil
}

// RemoveProfile takes label off the shared profile's list.
func (l *Library) RemoveProfile(label string) {
	l.Profiles = slices.DeleteFunc(slices.Clone(l.Profiles), func(p string) bool { return p == label })
}
