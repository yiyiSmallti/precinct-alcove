package app

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/fsutil"
)

// Values of BrowserOptions' choices. "" is always the default.
const (
	BrowserLinksInApp   = "app"
	BrowserLinksSystem  = "system"
	BrowserTabsIsolated = "workspace" // each workspace's own profile
	BrowserTabsNamed    = "named:"    // and the profile's name
	BrowserAsSafari     = "safari"
	BrowserAsCustom     = "custom"
)

// BrowserOptions are the user's choices for the built-in browser. Zero values
// are the defaults. The search engines, favorites, history and what sites may
// use are kept with each profile (core/browser).
type BrowserOptions struct {
	// Home is what a new tab opens; "" is the favorites.
	Home string `json:"home,omitempty"`
	// Zoom is a new tab's, in percent; 0 is 100.
	Zoom int `json:"zoom,omitempty"`
	// NewTabs is the profile of new tabs: "" the shared one.
	NewTabs string `json:"newTabs,omitempty"`
	// Identity is what pages take the browser for: "" the web view's own
	// words, BrowserAsSafari, or UserAgent with BrowserAsCustom.
	Identity  string `json:"identity,omitempty"`
	UserAgent string `json:"userAgent,omitempty"`
	// SleepHours is how long a tab out of sight keeps its page; 0 forever.
	SleepHours int `json:"sleepHours,omitempty"`
	// Downloads is the folder files go to; "" is the system's.
	Downloads string `json:"downloads,omitempty"`
	// OpenLinks is where links open: "" in the system's browser. Localhost
	// is the same for pages of this computer, "" as OpenLinks.
	OpenLinks string `json:"openLinks,omitempty"`
	Localhost string `json:"localhost,omitempty"`
	// ShiftFlips has Shift and a click open a link in the other browser.
	ShiftFlips bool `json:"shiftFlips,omitempty"`
	// AgentOff keeps agents out of the browser.
	AgentOff bool `json:"agentOff,omitempty"`
}

// PageZoom is a new tab's zoom in percent.
func (o BrowserOptions) PageZoom() int {
	if o.Zoom < 25 || o.Zoom > 500 {
		return 100
	}
	return o.Zoom
}

// SaveBrowserOptions writes only this device's browser options, also while
// the window shows another device and its settings.
func (a *App) SaveBrowserOptions(o BrowserOptions) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	path := a.Layout.Settings()
	doc := map[string]json.RawMessage{}
	old, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	if err == nil {
		if err := json.Unmarshal(old, &doc); err != nil {
			return err
		}
		if doc == nil {
			return errors.New("设置文件不是有效的配置对象")
		}
		if err := fsutil.WriteFile(path+".browser.bak", old, 0o600); err != nil {
			return fmt.Errorf("备份设置失败：%w", err)
		}
	}
	if doc["browserOptions"], err = json.Marshal(o); err != nil {
		return err
	}
	return fsutil.WriteJSON(path, doc, 0o600)
}
