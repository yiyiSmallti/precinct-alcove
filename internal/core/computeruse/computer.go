// Package computeruse mediates access to a local desktop. Only the settings
// UI holds a Session. The MCP endpoint can call tools but cannot grant access.
package computeruse

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os/exec"
	"runtime"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

const Supported = runtime.GOOS == "darwin" || runtime.GOOS == "windows"

// Application identifies one launch, not just an executable or reusable PID.
type Application struct {
	Name   string `json:"name"`
	Bundle string `json:"bundleId,omitempty"`
	PID    int    `json:"pid"`
	Path   string `json:"path"`
	Start  string `json:"start"`
}

func (a Application) Blocked() bool {
	if a.PID <= 0 || a.Path == "" || a.Start == "" || a.Name == "" {
		return true
	}
	id := strings.ToLower(strings.Join([]string{a.Name, a.Bundle, a.Path}, " "))
	id = strings.NewReplacer(" ", "", "-", "", "_", "", ".", "").Replace(id)
	for _, s := range []string{
		"applicationframehost", "1password", "agilebits", "bitwarden", "dashlane", "lastpass", "nordpass", "protonpass", "keepass", "keepersecurity", "enpass", "roboform", "strongbox",
		"passwords", "passwordmanager", "keychainaccess", "credentialmanager", "systempreferences", "systemsettings", "controlpanel",
		"controlexe", "securityagent", "credentialsui", "credentialuibroker", "windowssecurity", "sechealthui", "winlogon", "logonui", "consentexe",
		"系统设置", "系统偏好设置", "钥匙串", "密码", "控制面板", "alcove",
	} {
		if strings.Contains(id, s) {
			return true
		}
	}
	return strings.EqualFold(a.Name, "control") || strings.EqualFold(a.Name, "Keeper")
}

type Request struct {
	Tool   string         `json:"tool"`
	Target Application    `json:"target"`
	Args   map[string]any `json:"args"`
}

type Result struct {
	Apps          []Application   `json:"apps,omitempty"`
	Accessibility bool            `json:"accessibility"`
	Screenshots   bool            `json:"screenshots"`
	Data          json.RawMessage `json:"data,omitempty"`
	Image         string          `json:"image,omitempty"`
	Error         string          `json:"error,omitempty"`
}

// Driver implementations must revalidate the entire target before use.
type Driver interface {
	Run(context.Context, Request) (Result, error)
}

type Native struct{}

func (Native) Run(ctx context.Context, q Request) (Result, error) {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	raw, err := json.Marshal(q)
	if err != nil {
		return Result{}, err
	}
	return runNative(ctx, q, raw)
}

func readResult(ctx context.Context, cmd *exec.Cmd) (Result, error) {
	var r Result
	out, err := cmd.Output()
	if ctx.Err() != nil {
		return r, ctx.Err()
	}
	if err != nil || len(out) > 16<<20 || json.Unmarshal(bytes.TrimSpace(out), &r) != nil {
		return Result{}, errors.New("电脑操作助手未响应，请检查安装、系统权限及目标应用状态")
	}
	if r.Error != "" {
		return Result{}, errors.New(r.Error)
	}
	return r, nil
}

// A session belongs to one workspace. Nothing on disk can opt the user in.
// Closing it or revoking an app also cancels work waiting for the desktop.
type Session struct {
	driver Driver
	mu     sync.Mutex
	grants map[Application]grant
	closed bool
}

type grant struct {
	context.Context
	cancel context.CancelFunc
}

func New(d Driver) *Session {
	return &Session{driver: d, grants: make(map[Application]grant)}
}

func (s *Session) Allowed(a Application) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.grants[a].Context != nil
}

func (s *Session) Allow(a Application, on bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || a.Blocked() {
		return errors.New("不能授权该应用")
	}
	if stop := s.grants[a].cancel; stop != nil {
		stop()
		delete(s.grants, a)
	}
	if on {
		ctx, cancel := context.WithCancel(context.Background())
		s.grants[a] = grant{ctx, cancel}
	}
	return nil
}

func (s *Session) Close() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.closed = true
	for _, g := range s.grants {
		g.cancel()
	}
	clear(s.grants)
}

func (s *Session) Inventory(ctx context.Context) (Result, error) {
	// A refresh can overlap granting or re-granting an app. Only prune
	// grants that existed before this particular successful inventory.
	s.mu.Lock()
	before := maps.Clone(s.grants)
	s.mu.Unlock()
	r, err := s.driver.Run(ctx, Request{Tool: "list_apps"})
	if err != nil {
		return Result{}, err
	}
	live := make(map[Application]bool)
	for _, app := range r.Apps {
		live[app] = true
	}
	s.mu.Lock()
	for app, old := range before {
		// An app that merely has no visible window right now keeps its grant.
		// A newer launch of it, or a reused PID, replaces the old identity.
		replaced := !live[app] && slices.ContainsFunc(r.Apps, func(b Application) bool {
			return b.PID == app.PID || b.Path == app.Path
		})
		if replaced && s.grants[app].Context == old.Context {
			old.cancel()
			delete(s.grants, app)
		}
	}
	s.mu.Unlock()
	sort.SliceStable(r.Apps, func(i, j int) bool { return r.Apps[i].Name < r.Apps[j].Name })
	return r, nil
}

func (s *Session) resolve(name string) (Application, context.Context, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var target Application
	for a := range s.grants {
		match := strings.EqualFold(name, a.Name) || strings.EqualFold(name, a.Bundle)
		if strings.HasPrefix(name, "pid:") {
			match = name == "pid:"+strconv.Itoa(a.PID)
		}
		if match {
			if target.PID != 0 {
				return Application{}, nil, errors.New("同名应用，请用 pid:数字 指定")
			}
			target = a
		}
	}
	if target.PID == 0 {
		return Application{}, nil, errors.New("应用未获授权，请在 MCP → 电脑操作中授权正在运行的应用")
	}
	return target, s.grants[target].Context, nil
}

// Synthetic events from different workspaces must not interleave.
var desktop = make(chan struct{}, 1)

func (s *Session) Call(ctx context.Context, tool string, args map[string]any) (Result, error) {
	s.mu.Lock()
	closed := s.closed
	s.mu.Unlock()
	if closed {
		return Result{}, errors.New("电脑操作已关闭")
	}
	if err := validate(tool, args); err != nil {
		return Result{}, err
	}
	if tool == "list_apps" {
		r, err := s.Inventory(ctx)
		if err != nil {
			return Result{}, err
		}
		apps := []map[string]any{}
		for _, a := range r.Apps {
			if s.Allowed(a) {
				apps = append(apps, map[string]any{"app": fmt.Sprintf("pid:%d", a.PID), "name": a.Name, "bundleId": a.Bundle})
			}
		}
		data, _ := json.Marshal(map[string]any{"apps": apps, "accessibility": r.Accessibility, "screenshots": r.Screenshots})
		return Result{Data: data}, nil
	}
	target, grant, err := s.resolve(args["app"].(string))
	if err != nil {
		return Result{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	stop := context.AfterFunc(grant, cancel)
	defer stop()
	select {
	case desktop <- struct{}{}:
		defer func() { <-desktop }()
	case <-ctx.Done():
		return Result{}, ctx.Err()
	}
	if grant.Err() != nil {
		return Result{}, errors.New("授权已撤回")
	}
	r, err := s.driver.Run(ctx, Request{Tool: tool, Target: target, Args: args})
	if err == nil && grant.Err() == nil && isAction(tool) {
		r = s.observeAction(ctx, target, args, r)
	}
	if grant.Err() != nil {
		return Result{}, errors.New("授权已撤回")
	}
	return r, err
}

// Follow the exact window, even if another one has moved to the front.
// Failure to observe after delivery must not prompt a second click or insert.
func (s *Session) observeAction(ctx context.Context, target Application, args map[string]any, r Result) Result {
	var action struct {
		WindowID int64 `json:"windowId"`
		Sent     bool  `json:"sent"`
	}
	if json.Unmarshal(r.Data, &action) != nil || !action.Sent || action.WindowID <= 0 {
		return r
	}
	select {
	case <-ctx.Done():
		return r
	case <-time.After(100 * time.Millisecond):
	}
	query := map[string]any{"windowId": action.WindowID}
	if args["noScreenshot"] == true {
		query["noScreenshot"] = true
	}
	snapshot, err := s.driver.Run(ctx, Request{Tool: "get_app_state", Target: target, Args: query})
	result := map[string]any{"sent": true, "windowId": action.WindowID}
	if err != nil {
		result["observationError"] = err.Error()
	} else {
		result["snapshot"] = snapshot.Data
		r.Image = snapshot.Image
	}
	r.Data, _ = json.Marshal(result)
	return r
}
