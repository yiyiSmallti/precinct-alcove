package agents

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"sync"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/credentials"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/fsutil"
	"github.com/yiyiSmallti/precinct-alcove/internal/termsess"
)

// Only launch metadata is public. Both flags and environment values can
// contain credentials. Saves alternate between two slots, so that the one
// in force stays whole until its replacement is recorded.
type Preferences struct {
	Path       string `json:"path"`
	Disabled   bool   `json:"disabled"`
	Surface    string `json:"surface"`
	AutoUpdate bool   `json:"autoUpdate"`
	Slot       int    `json:"slot"`
}

type LaunchOptions struct {
	Preferences
	Args []string
	Env  []string
}

type Settings struct {
	Root    string
	Secrets credentials.SecretStore
}

var settingsMu sync.Mutex
var envName = regexp.MustCompile("^[a-zA-Z_][a-zA-Z_0-9]*$")

func (s Settings) file(id string) string { return filepath.Join(s.Root, "agents", id+".json") }
func (s Settings) Read(id string) (p Preferences, err error) {
	if _, ok := Get(id); !ok || canonicalID(id) != id {
		return p, errors.New("未知 Agent")
	}
	b, err := os.ReadFile(s.file(id))
	if errors.Is(err, os.ErrNotExist) {
		return p, nil
	}
	if err != nil {
		return p, err
	}
	err = json.Unmarshal(b, &p)
	return p, err
}

func key(id string, slot int) string { return fmt.Sprintf("agent-launch-%s-%d", id, slot) }

func (s Settings) Load(id string) (o LaunchOptions, err error) {
	settingsMu.Lock()
	defer settingsMu.Unlock()
	o.Preferences, err = s.Read(id)
	if err != nil || o.Slot == 0 {
		return o, err
	}
	if s.Secrets == nil {
		return o, errors.New("无法访问凭据存储")
	}
	b, err := s.Secrets.Get(key(id, o.Slot))
	if errors.Is(err, credentials.ErrNotFound) {
		return o, errors.New("附加参数和环境变量已不在凭据存储里，请在启动设置里重新填写并保存")
	}
	if err != nil {
		return o, err
	}
	var args struct{ Args, Env []string }
	if err = json.Unmarshal(b, &args); err != nil {
		return o, err
	}
	o.Args, o.Env = args.Args, args.Env
	return o, validate(o)
}

func validate(o LaunchOptions) error {
	if o.Surface != "" && o.Surface != "chat" && o.Surface != "terminal" {
		return errors.New("未知启动方式")
	}
	if strings.ContainsAny(o.Path, "\r\n\x00") || o.Path != "" && !filepath.IsAbs(o.Path) && (filepath.Base(o.Path) != o.Path || strings.HasPrefix(o.Path, "-")) {
		return errors.New("请输入命令名或绝对路径")
	}
	for _, arg := range o.Args {
		if strings.ContainsRune(arg, 0) {
			return errors.New("参数含无效字符")
		}
	}
	for _, pair := range o.Env {
		k, _, ok := strings.Cut(pair, "=")
		if !ok || !envName.MatchString(k) || strings.HasPrefix(strings.ToUpper(k), "ALCOVE_") || strings.ContainsRune(pair, 0) {
			return errors.New("每行填写一个环境变量，格式为 NAME=value，不能使用 ALCOVE_ 前缀")
		}
	}
	return nil
}

func (s Settings) Save(id string, o LaunchOptions) error {
	settingsMu.Lock()
	defer settingsMu.Unlock()
	if err := validate(o); err != nil {
		return err
	}
	prev, err := s.Read(id)
	if err != nil {
		return err
	}
	path := s.file(id)
	fields := map[string]json.RawMessage{}
	if b, err := os.ReadFile(path); err == nil {
		if json.Unmarshal(b, &fields) != nil || fields == nil {
			return errors.New("Agent 设置格式错误")
		}
		if err = fsutil.WriteFile(path+".bak", b, 0600); err != nil {
			return err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	o.Slot = 0
	if len(o.Args)+len(o.Env) > 0 {
		if s.Secrets == nil {
			return errors.New("无法访问凭据存储")
		}
		o.Slot = prev.Slot%2 + 1
		b, err := json.Marshal(struct{ Args, Env []string }{o.Args, o.Env})
		if err != nil {
			return err
		}
		if err = s.Secrets.Set(key(id, o.Slot), b); err != nil {
			return err
		}
	}
	b, err := json.Marshal(o.Preferences)
	if err != nil {
		return err
	}
	if err = json.Unmarshal(b, &fields); err != nil {
		return err
	}
	if err = fsutil.WriteJSON(path, fields, 0600); err != nil {
		return err
	}
	return s.dropSecrets(id, o.Slot)
}

// dropSecrets removes the values of earlier saves once keep (0 for none) is
// the one in force: what the user took out of the form is gone.
func (s Settings) dropSecrets(id string, keep int) error {
	if s.Secrets == nil {
		return nil
	}
	for slot := 1; slot <= 2; slot++ {
		if slot == keep {
			continue
		}
		if _, err := s.Secrets.Get(key(id, slot)); err != nil {
			continue // none there
		}
		if err := s.Secrets.Delete(key(id, slot)); err != nil && !errors.Is(err, credentials.ErrNotFound) {
			return fmt.Errorf("设置已保存，但之前的参数和环境变量没能从凭据存储里删除，请再保存一次：%w", err)
		}
	}
	return nil
}

func (s Settings) List() map[string]Preferences {
	out := map[string]Preferences{}
	for _, a := range Catalog {
		p, err := s.Read(a.ID)
		if err != nil {
			p.Disabled = true
		}
		out[a.ID] = p
	}
	return out
}

type Invocation struct {
	Command     string
	Args, Env   []string
	AuthMethods []string
	// AskMode and AskConfig are an ACP launch's (ACPLaunch).
	AskMode, AskConfig string
}

// TooOld runs the command of inv, agent id's ACP launch, for its version:
// when its ACP needs a newer one, the version it has and the one it needs.
// A command that does not say its version is taken as new enough.
func (inv Invocation) TooOld(ctx context.Context, id string) (has, need string) {
	a, ok := Get(id)
	if !ok {
		return "", ""
	}
	spec, _ := a.ACP()
	if len(spec.MinVersions) == 0 {
		return "", ""
	}
	has = version(ctx, inv.Command, inv.Env, spec.VersionArgs...)
	return has, spec.Needs(has)
}

func (s Settings) Resolve(ctx context.Context, id string, chat bool) (Invocation, error) {
	if id == termsess.Shell {
		return Invocation{}, nil
	}
	a, ok := Get(id)
	if !ok {
		return Invocation{}, fmt.Errorf("未知 Agent %q", id)
	}
	o, err := s.Load(a.ID)
	if err != nil {
		return Invocation{}, err
	}
	if o.Disabled {
		return Invocation{}, fmt.Errorf("%s 已停用", a.Title)
	}
	path := LoginPATH(ctx)
	inv := Invocation{Command: a.Resolve(path, o.Path), Args: o.Args, Env: o.Env}
	if chat {
		spec, ok := a.ACP()
		if !ok {
			return Invocation{}, errors.New("此 Agent 不支持 ACP")
		}
		if spec.Command != a.Executable() && o.Path == "" {
			inv.Command = LookPath(spec.Command, path)
		}
		inv.Args = append(append([]string{}, spec.Args...), o.Args...)
		inv.AskMode, inv.AskConfig = spec.AskMode, spec.AskConfig
		env := commandEnv(path)
		if a.ID == "copilot" {
			// Inherited assisted approval can abort ACP at startup. Do not let
			// a parent process silently bypass per-request authorization.
			env = slices.DeleteFunc(env, func(pair string) bool {
				k, _, _ := strings.Cut(pair, "=")
				return strings.EqualFold(k, "COPILOT_ALLOW_ALL") || strings.EqualFold(k, "COPILOT_ASSISTED_APPROVAL")
			})
		}
		inv.Env = append(append(env, spec.Env...), o.Env...)
		if a.ID == "grok" {
			// Only negotiate non-interactive methods. The key stays in the child environment.
			for _, pair := range o.Env {
				if v, ok := strings.CutPrefix(pair, "XAI_API_KEY="); ok && strings.TrimSpace(v) != "" {
					inv.AuthMethods = append(inv.AuthMethods, "xai.api_key")
					break
				}
			}
			inv.AuthMethods = append(inv.AuthMethods, "cached_token")
		}
	} else if id == "pi" || id == "kimi" {
		inv.Env = append([]string{"PI_PROGRAM_STATUS=1"}, inv.Env...)
	}
	if inv.Command == "" {
		return Invocation{}, os.ErrNotExist
	}
	if runtime.GOOS == "windows" && (strings.EqualFold(filepath.Ext(inv.Command), ".cmd") || strings.EqualFold(filepath.Ext(inv.Command), ".bat")) {
		for _, word := range append([]string{inv.Command}, inv.Args...) {
			if strings.ContainsAny(word, "&|<>()^%!\r\n\"") {
				return Invocation{}, errors.New("批处理命令含特殊字符，请改用可执行文件")
			}
		}
	}
	return inv, nil
}
