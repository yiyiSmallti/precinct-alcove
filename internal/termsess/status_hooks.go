package termsess

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/fsutil"
	"github.com/yiyiSmallti/precinct-alcove/internal/progstatus"
)

var statusDirs = map[string]string{"gemini": ".gemini", "openclaude": ".openclaude", "qwen": ".qwen", "codebuddy": ".codebuddy", "qoder": ".qoder", "qoder-cn": ".qoder-cn"}

func StatusPath(program string) string {
	dir := statusDirs[program]
	if dir == "" {
		return ""
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	dir = filepath.Join(home, dir)
	if program == "qwen" && filepath.IsAbs(os.Getenv("QWEN_HOME")) {
		dir = os.Getenv("QWEN_HOME")
	}
	return filepath.Join(dir, "settings.json")
}

func StatusReport(program, event string) (progstatus.Report, bool) {
	if statusDirs[program] == "" || !strings.HasPrefix(event, "status-") {
		return progstatus.Report{}, false
	}
	r := progstatus.Report{App: program}
	switch strings.TrimPrefix(event, "status-") {
	case "SessionStart":
		r.State = progstatus.Idle
	case "UserPromptSubmit", "BeforeAgent", "BeforeTool", "AfterTool", "PreToolUse", "PostToolUse", "PostToolUseFailure":
		r.State = progstatus.Working
	case "AfterAgent", "Stop", "SessionEnd":
		r.State = progstatus.Done
	case "StopFailure":
		r.State = progstatus.Error
	case "PermissionRequest":
		r.State, r.Kind, r.Message = progstatus.Blocked, "permission", "请在终端确认权限"
	case "Notification":
		r.State, r.Kind, r.Message = progstatus.Blocked, "question", "请查看终端提示"
	default:
		return r, false
	}
	return r, true
}

// ChangeStatusHooks is called only after a second click showing the target
// file. Keep third-party handlers, including those sharing a matcher.
func ChangeStatusHooks(program, node, script string, enable bool) error {
	path := StatusPath(program)
	if path == "" || node == "" || script == "" {
		return errors.New("此环境无法配置状态钩子")
	}
	if runtime.GOOS == "windows" && strings.ContainsAny(node+script, "%!\"\r\n") {
		return errors.New("钩子路径包含特殊字符")
	}
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		if !enable {
			return nil
		}
	} else if err != nil {
		return err
	}
	cfg := map[string]any{}
	if b != nil {
		dec := json.NewDecoder(bytes.NewReader(b))
		dec.UseNumber()
		if !json.Valid(b) || dec.Decode(&cfg) != nil || cfg == nil {
			return errors.New("配置不是有效的 JSON 对象，未修改")
		}
	}
	hooks, ok := cfg["hooks"].(map[string]any)
	if !ok {
		if _, found := cfg["hooks"]; found {
			return errors.New("已有钩子格式不兼容，未修改")
		}
		if !enable {
			return nil
		}
		hooks = map[string]any{}
		cfg["hooks"] = hooks
	}
	events := []string{"SessionStart", "UserPromptSubmit", "PreToolUse", "PostToolUse", "PermissionRequest", "Notification", "Stop", "SessionEnd"}
	timeout := 5
	if program == "gemini" {
		events = []string{"BeforeAgent", "AfterAgent", "BeforeTool", "AfterTool"}
		timeout = 5000
	}
	if program != "gemini" && program != "openclaude" {
		events = append(events, "StopFailure", "PostToolUseFailure")
	}
	launch := Launch{Node: node, HookFile: script}
	for _, ev := range events {
		command := launch.hookCommand("status-" + ev)
		raw, present := hooks[ev]
		if !present && !enable {
			continue
		}
		groups, valid := raw.([]any)
		if present && !valid {
			return fmt.Errorf("%s 钩子格式不兼容，未修改", ev)
		}
		var next []any
		for _, group := range groups {
			g, _ := group.(map[string]any)
			entries, _ := g["hooks"].([]any)
			var keep []any
			for _, entry := range entries {
				e, _ := entry.(map[string]any)
				if e["command"] != command {
					keep = append(keep, entry)
				}
			}
			if len(keep) != len(entries) {
				if len(keep) == 0 {
					continue
				}
				g["hooks"] = keep
			}
			next = append(next, group)
		}
		if enable {
			next = append(next, map[string]any{"hooks": []any{map[string]any{"type": "command", "command": command, "timeout": timeout}}})
		}
		if len(next) == 0 {
			delete(hooks, ev)
		} else {
			hooks[ev] = next
		}
	}
	if b != nil {
		current, err := os.ReadFile(path)
		if err != nil || !bytes.Equal(b, current) {
			return errors.New("配置已变更，请重试")
		}
		if err = fsutil.WriteFile(fmt.Sprintf("%s.alcove-%d.bak", path, time.Now().UnixNano()), b, 0600); err != nil {
			return err
		}
	}
	return fsutil.WriteJSON(path, cfg, 0600)
}
