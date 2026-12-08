package app

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/fsutil"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/workspace"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/sidecar"
	"github.com/yiyiSmallti/precinct-alcove/internal/termsess"
)

// TerminalDir is a terminal session's directory (termsess.Records).
func (a *App) TerminalDir(id string) string {
	return filepath.Join(a.Layout.Root, "terminals", id)
}

// TerminalHook writes the hook script terminal sessions run and returns
// the Node that runs it and its path. Every session runs the same file,
// so that the agent sees the same hook command each time (codex asks the
// user to trust a hook once, by its command). "" when Alcove has no Node:
// the session then runs without hooks.
func (a *App) TerminalHook() (node, file string, err error) {
	node = a.cfg.Node
	if node == "" {
		return "", "", nil
	}
	if _, err := os.Stat(node); err != nil {
		return "", "", nil
	}
	file = filepath.Join(a.Layout.Root, "terminal", "hook.cjs")
	if b, err := os.ReadFile(file); err == nil && bytes.Equal(b, []byte(termsess.HookScript)) {
		return node, file, nil
	}
	if err := fsutil.WriteFile(file, []byte(termsess.HookScript), 0o600); err != nil {
		return "", "", err
	}
	return node, file, nil
}

// TerminalCheck applies the organization's rules to opening a terminal
// session running program in workspace wsID (ADR 0014 决定 7): "" when it
// may open, else why not. A personal workspace may always. The rules and
// their words are orgStartCheck's, with executors.local.enabled ahead of
// them as Manager.Ensure has it.
//
// The session layer of ADR 0015 is not there yet, so while an
// organization's file workspace is read-only no terminal session opens,
// as ADR 0014 first had it; ADR 0015 lifts this for claude and codex once
// sessions get their layer.
func (a *App) TerminalCheck(ctx context.Context, wsID, program string) string {
	w, err := a.Workspaces.Find(wsID)
	if err != nil {
		return err.Error()
	}
	if w.OwnerName() == workspace.Personal {
		return ""
	}
	if !a.localEnabled() {
		return "组织策略关闭了本机执行（executors.local.enabled=false），组织工作区里不能开终端会话"
	}
	owner := w.OwnerName()
	hooks := a.Sidecars.LaunchHooks(ctx, sidecar.LaunchContext{WorkspaceID: w.ID, Profile: w.Profile, Cwd: w.Dir})
	if err := hooks.Failed[owner]; err != nil {
		return fmt.Sprintf("启动钩子失败：%v", err)
	}
	if !hooks.Answered[owner] {
		return "组织插件的启动钩子未应答"
	}
	env := hooks.EnvBy[owner]
	if why := envValue(env, "PRECINCT_ORG_BLOCKED"); why != "" {
		return why
	}
	if envValue(env, "PRECINCT_READ_ONLY") == "1" {
		if program == termsess.Shell {
			return "执行者 终端 做不到只读，工作区只读期间不在组织工作区里拉起"
		}
		return "工作区只读期间暂时不能开终端会话（会话层上线后可以）"
	}
	return ""
}

// TerminalWorkspace is the workspace record of id, for the window's
// terminal sessions.
func (a *App) TerminalWorkspace(id string) (*workspace.Workspace, error) {
	return a.Workspaces.Find(id)
}
