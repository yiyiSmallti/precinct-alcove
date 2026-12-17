package app

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/agents"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/credentials"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/tasks"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/workspace"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/worktree"
	"github.com/yiyiSmallti/precinct-alcove/internal/mesh"
	"github.com/yiyiSmallti/precinct-alcove/internal/runtime/events"
	"github.com/yiyiSmallti/precinct-alcove/internal/termsess"
)

type workspaceInfo struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Dir  string `json:"dir"`
}

func wsInfo(w *workspace.Workspace) workspaceInfo { return workspaceInfo{w.ID, w.Name, w.Dir} }

type sessionInfo struct {
	ID            string    `json:"id"`
	Title         string    `json:"title"`
	Agent         string    `json:"agent"`
	Program       string    `json:"program,omitempty"`
	State         string    `json:"state"`
	Why           string    `json:"why,omitempty"`
	Workspace     string    `json:"workspace"`
	WorkspaceName string    `json:"workspaceName"`
	Worktree      string    `json:"worktree,omitempty"`
	Branch        string    `json:"branch,omitempty"`
	UpdatedAt     time.Time `json:"updatedAt"`
}

func (a *App) sessionInfo(w *workspace.Workspace, t tasks.Task, infos map[string]mesh.TerminalSessionInfo) sessionInfo {
	live := a.sessionState(infos, w.ID, t.ID)
	out := sessionInfo{ID: t.ID, Title: t.Title, Agent: t.RuntimeKind(), State: live.State, Why: live.Why, Workspace: w.ID, WorkspaceName: w.Name, UpdatedAt: t.UpdatedAt}
	if t.IsTerminal() {
		out.Agent, out.Program = t.Terminal.Program, t.Terminal.Program
	}
	if t.Worktree != nil {
		out.Worktree, out.Branch = t.Worktree.Path, t.Worktree.Branch
	}
	return out
}

// sessionsIn lists conversations and terminals, newest first: all of them,
// or one workspace's.
func (a *App) sessionsIn(only *workspace.Workspace) ([]sessionInfo, error) {
	all, err := a.Workspaces.All()
	if err != nil {
		return nil, err
	}
	out, infos := []sessionInfo{}, a.terminalInfos()
	for i := range all {
		if only != nil && all[i].ID != only.ID {
			continue
		}
		list, err := a.Tasks.List(all[i].ID)
		if err != nil {
			return nil, err
		}
		for _, t := range list {
			out = append(out, a.sessionInfo(&all[i], t, infos))
		}
	}
	slices.SortStableFunc(out, func(a, b sessionInfo) int { return b.UpdatedAt.Compare(a.UpdatedAt) })
	return out, nil
}

type worktreeInfo struct {
	ID        string   `json:"id"`
	Branch    string   `json:"branch"`
	Path      string   `json:"path"`
	Workspace string   `json:"workspace"`
	State     string   `json:"state"`
	Sessions  []string `json:"sessions"`
	tree      *worktree.Info
}

func (a *App) worktrees(only *workspace.Workspace) ([]worktreeInfo, error) {
	list, err := a.sessionsIn(only)
	if err != nil {
		return nil, err
	}
	out := []worktreeInfo{}
	for _, s := range list {
		t, ok := a.Tasks.Get(s.Workspace, s.ID)
		if !ok || t.Worktree == nil {
			continue
		}
		i := slices.IndexFunc(out, func(w worktreeInfo) bool { return w.Path == t.Worktree.Path })
		if i < 0 {
			i = len(out)
			out = append(out, worktreeInfo{ID: t.Worktree.Name, Branch: t.Worktree.Branch, Path: t.Worktree.Path, Workspace: s.Workspace, State: "idle", tree: t.Worktree})
		}
		out[i].Sessions = append(out[i].Sessions, s.ID)
		if s.State == "running" || s.State == "waiting" {
			out[i].State = s.State
		}
	}
	return out, nil
}

// findWorktree is the one sel names by id, branch or path.
func (a *App) findWorktree(sel string) (string, *worktree.Info, error) {
	w, err := a.pickWorktree(sel)
	return w.Workspace, w.tree, err
}

func (a *App) pickWorktree(sel string) (worktreeInfo, error) {
	list, err := a.worktrees(nil)
	if err != nil {
		return worktreeInfo{}, err
	}
	var found []worktreeInfo
	for _, w := range list {
		if w.ID == sel || w.Branch == sel || strings.TrimPrefix(w.Branch, "alcove/") == sel || filepath.IsAbs(sel) && resolvedPath(sel) == resolvedPath(w.Path) {
			found = append(found, w)
		}
	}
	switch len(found) {
	case 0:
		return worktreeInfo{}, refuse("worktree_not_found", "用 worktree list 查看", "没有工作树「%s」", sel)
	case 1:
		return found[0], nil
	}
	return worktreeInfo{}, refuse("worktree_ambiguous", "改用 ID 或完整路径", "有 %d 个工作树都叫「%s」", len(found), sel)
}

func (q *controlCall) worktreeHere() (worktreeInfo, error) {
	if _, t := q.a.place(q.Caller.Cwd); t != nil {
		return q.a.pickWorktree(t.Worktree.Path)
	}
	return worktreeInfo{}, refuse("worktree_not_found", "", "当前目录不在 Alcove 的工作树里")
}

func (q *controlCall) showWorktree(w worktreeInfo) (any, error) {
	out := map[string]any{"worktree": w}
	ws, err := q.a.Workspaces.Find(w.Workspace)
	if err != nil {
		return nil, err
	}
	if root, err := worktree.Available(ws.Dir); err == nil {
		if dirty, unmerged, err := worktree.Status(w.tree, root); err == nil {
			out["uncommitted"], out["unmergedCommits"] = dirty, unmerged
		}
	}
	return out, nil
}

// conversation is a session's latest entries as text and as data.
func (q *controlCall) conversation(ws, sid string) (any, error) {
	n, err := q.num("limit", 20)
	if err != nil {
		return nil, err
	}
	type line struct {
		Role string `json:"role"`
		Text string `json:"text"`
	}
	lines := []line{}
	for _, e := range q.a.sessionEntries(ws, sid).Entries {
		switch e.Kind {
		case events.User:
			lines = append(lines, line{"user", e.Text})
		case events.Assistant:
			lines = append(lines, line{"assistant", e.Text})
		case events.Notice:
			lines = append(lines, line{"notice", e.Text})
		case events.Tool:
			if q.on("tools") {
				lines = append(lines, line{"tool", strings.TrimSpace(e.ToolName + " " + clipText(e.Args, 2000) + "\n" + clipText(e.Result, 4000))})
			}
		}
	}
	lines = slices.DeleteFunc(lines, func(l line) bool { return strings.TrimSpace(l.Text) == "" })
	more := max(0, len(lines)-n)
	lines = lines[more:]
	names := map[string]string{"user": "用户", "assistant": "agent", "notice": "提示", "tool": "工具"}
	var b strings.Builder
	for _, l := range lines {
		b.WriteString("── " + names[l.Role] + "\n" + l.Text + "\n\n")
	}
	if len(lines) == 0 {
		b.WriteString("（还没有内容）")
	}
	return map[string]any{"session": sid, "entries": lines, "earlier": more, "text": b.String()}, nil
}

var ansi = regexp.MustCompile("\x1b(\\[[0-?]*[ -/]*[@-~]|\\][^\x07\x1b]*(\x07|\x1b\\\\)|[PX^_][^\x1b]*\x1b\\\\|[ -/]*[0-~])")

// screenText is a saved screen's text without its control sequences.
func screenText(b []byte) string {
	s := strings.ReplaceAll(ansi.ReplaceAllString(string(b), ""), "\r", "")
	return strings.Map(func(r rune) rune {
		if r < ' ' && r != '\n' && r != '\t' {
			return -1
		}
		return r
	}, s)
}

func lastLines(s string, n int) string {
	lines := strings.Split(strings.TrimRight(s, "\n \t"), "\n")
	return strings.Join(lines[max(0, len(lines)-n):], "\n")
}

// rest waits for a session to stop: idle for a moment, as a message may
// just be on its way.
func (q *controlCall) rest(ctx context.Context, ws, sid string, enough func(sessionLive) bool) (any, error) {
	var live sessionLive
	seen := 0
	ok, err := q.poll(ctx, func() (bool, error) {
		live = q.a.sessionState(q.a.terminalInfos(), ws, sid)
		if !enough(live) {
			seen = 0
			return false, nil
		}
		seen++
		return seen >= 5, nil
	})
	if err != nil {
		return nil, err
	}
	out := map[string]any{"id": sid, "state": live.State}
	if live.Why != "" {
		out["why"] = live.Why
	}
	if !ok {
		out["timedOut"] = true
	} else if text := q.a.lastWords(ws, sid); text != "" {
		out["last"] = clipText(text, 4000)
	}
	return out, nil
}

// CLIModel is a model a command-line agent offers.
type CLIModel struct {
	ID      string   `json:"id"`
	Label   string   `json:"label,omitempty"`
	Efforts []string `json:"efforts,omitempty"`
}

func (a *App) findBot(name string) (Contact, error) {
	var found []Contact
	for _, c := range a.Contacts() {
		if c.ID == name {
			return c, nil
		}
		if strings.EqualFold(c.Name, name) {
			found = append(found, c)
		}
	}
	switch len(found) {
	case 0:
		return Contact{}, refuse("bot_not_found", "用 bot list 查看", "没有 Bot「%s」", name)
	case 1:
		return found[0], nil
	}
	return Contact{}, refuse("bot_ambiguous", "改用 ID", "有 %d 个 Bot 都叫「%s」", len(found), name)
}

func (q *controlCall) automation() (Automation, error) {
	for _, it := range q.a.Automations() {
		if it.ID == q.str("id") {
			return it, nil
		}
	}
	return Automation{}, refuse("automation_not_found", "用 automations list 查看", "没有自动化 %s", q.str("id"))
}

// local runs one of the commands a paired device has, as this user.
func (a *App) local(ctx context.Context, method string, params, out any) error {
	raw, err := json.Marshal(params)
	if err != nil {
		return err
	}
	got, err := a.HandleRemoteRequest(ctx, mesh.TrustedPeer{DeviceID: "cli", DeviceName: "命令行", Role: mesh.RoleFull, ControllerOnly: true}, method, raw)
	if err != nil || out == nil {
		return err
	}
	if raw, err = json.Marshal(got); err != nil {
		return err
	}
	return json.Unmarshal(raw, out)
}

// begin starts a session for task create, terminal open and worktree
// create.
func (q *controlCall) begin(ctx context.Context, w *workspace.Workspace, start TerminalStart, fresh bool, perm, first string) (any, error) {
	start.Workspace = w.ID
	if t, ok := q.a.Tasks.Get(w.ID, start.Session); ok {
		// The same request again.
		return map[string]any{"task": q.a.sessionInfo(w, t, q.a.terminalInfos())}, nil
	}
	if fresh {
		tree, err := q.a.newWorktree(w, start.Session, q.str("name"), q.str("base-branch"))
		if err != nil {
			return nil, refuse("worktree_failed", "", "建独立工作树失败：%v", err)
		}
		start.Worktree = tree
	}
	if err := q.a.startSession(ctx, w, start, perm, first); err != nil {
		if fresh {
			err = q.a.unstarted(ctx, w, start.Session, start.Worktree, err)
		}
		if t, ok := q.a.Tasks.Get(w.ID, start.Session); ok {
			return nil, refuse("start_failed", "会话 "+t.ID+" 已建好，可以在 Alcove 里打开它处理", "会话开了，但没能开始：%v", err)
		}
		return nil, err
	}
	t, ok := q.a.Tasks.Get(w.ID, start.Session)
	if !ok {
		return nil, errors.New("会话没有保存下来")
	}
	return map[string]any{"task": q.a.sessionInfo(w, t, q.a.terminalInfos())}, nil
}

func sessionPrefix(agent string) string {
	if agent == indexAgent {
		return "chat-"
	}
	return "term-"
}

func init() {
	h := controlHandlers
	h["workspace list"] = func(_ context.Context, q *controlCall) (any, error) {
		all, err := q.a.Workspaces.All()
		out := []workspaceInfo{}
		for i := range all {
			out = append(out, wsInfo(&all[i]))
		}
		return map[string]any{"workspaces": out}, err
	}
	h["workspace current"] = func(_ context.Context, q *controlCall) (any, error) {
		w, err := q.workspace()
		if err != nil {
			return nil, err
		}
		return map[string]any{"workspace": wsInfo(w)}, nil
	}
	h["workspace create"] = func(ctx context.Context, q *controlCall) (any, error) {
		dir := cmp.Or(q.str("dir"), q.Caller.Cwd)
		if !filepath.IsAbs(dir) {
			dir = filepath.Join(q.Caller.Cwd, dir)
		}
		dir = filepath.Clean(dir)
		if w, err := q.namedWorkspace(dir); err == nil {
			return map[string]any{"workspace": wsInfo(w), "already": true}, nil
		}
		w, err := q.a.CreateWorkspace(ctx, cmp.Or(q.str("name"), filepath.Base(dir)), dir)
		if err != nil {
			return nil, err
		}
		q.a.tasksListed(w.ID)
		return map[string]any{"workspace": wsInfo(w)}, nil
	}
	h["workspace rename"] = func(ctx context.Context, q *controlCall) (any, error) {
		w, err := q.workspace()
		if err != nil {
			return nil, err
		}
		if err := q.a.local(ctx, mesh.MethodWorkspaceRename, mesh.WorkspaceRenameRequest{ID: w.ID, Name: q.str("name")}, nil); err != nil {
			return nil, err
		}
		q.a.tasksListed(w.ID)
		if w, err = q.a.Workspaces.Find(w.ID); err != nil {
			return nil, err
		}
		return map[string]any{"workspace": wsInfo(w)}, nil
	}
	h["workspace remove"] = func(ctx context.Context, q *controlCall) (any, error) {
		if q.str("workspace") == "" {
			return nil, refuse("invalid_argument", "", "用 --workspace 写明移除哪个")
		}
		w, err := q.workspace()
		if err != nil {
			return nil, err
		}
		if w.Dir == q.a.Layout.Root {
			return nil, refuse("invalid_argument", "", "这个工作区不能移除")
		}
		if d, err := q.a.terminalDriver(); err == nil {
			for sid, info := range q.a.terminalInfos() {
				if info.WorkspaceID == w.ID && info.Alive {
					if err := d.CloseTerminal(ctx, w.ID, sid); err != nil {
						return nil, err
					}
				}
			}
		}
		if err := q.a.RemoveWorkspace(ctx, w.ID); err != nil {
			return nil, err
		}
		q.a.tasksListed(w.ID)
		return map[string]any{"removed": wsInfo(w)}, nil
	}

	h["worktree list"] = func(_ context.Context, q *controlCall) (any, error) {
		var only *workspace.Workspace
		if q.str("workspace") != "" {
			w, err := q.workspace()
			if err != nil {
				return nil, err
			}
			only = w
		}
		list, err := q.a.worktrees(only)
		return map[string]any{"worktrees": list}, err
	}
	h["worktree current"] = func(_ context.Context, q *controlCall) (any, error) {
		w, err := q.worktreeHere()
		if err != nil {
			return nil, err
		}
		return q.showWorktree(w)
	}
	h["worktree show"] = func(_ context.Context, q *controlCall) (any, error) {
		var w worktreeInfo
		var err error
		if sel := cmp.Or(q.str("worktree"), "current"); sel == "current" {
			w, err = q.worktreeHere()
		} else {
			w, err = q.a.pickWorktree(sel)
		}
		if err != nil {
			return nil, err
		}
		return q.showWorktree(w)
	}
	h["worktree create"] = func(ctx context.Context, q *controlCall) (any, error) {
		w, err := q.workspace()
		if err != nil {
			return nil, err
		}
		prompt := q.str("prompt")
		if q.str("agent") == "" && prompt == "" {
			// The folder alone, with an empty conversation in it.
			sid := requestID("chat-", q.Request)
			t, ok := q.a.Tasks.Get(w.ID, sid)
			if !ok {
				tree, err := q.a.newWorktree(w, sid, q.str("name"), q.str("base-branch"))
				if err != nil {
					return nil, refuse("worktree_failed", "", "建独立工作树失败：%v", err)
				}
				now := time.Now().UTC()
				t = tasks.Task{ID: sid, Title: q.str("name"), Runtime: indexAgent, Worktree: tree, Permission: q.a.projectTier(w.ID, q.a.DefaultPermission()), CreatedAt: now, UpdatedAt: now}
				if err := q.a.Tasks.Put(w.ID, t); err != nil {
					return nil, err
				}
				q.a.tasksListed(w.ID)
			}
			return map[string]any{"task": q.a.sessionInfo(w, t, nil)}, nil
		}
		agent, model, effort, err := q.launchChoice(ctx)
		if err != nil {
			return nil, err
		}
		if agent == indexAgent && prompt == "" {
			return nil, refuse("invalid_argument", "", "Index 要有第一句话，加上 --prompt")
		}
		return q.begin(ctx, w, TerminalStart{Session: requestID(sessionPrefix(agent), q.Request), Program: agent, Title: q.str("name"),
			Options: termsess.Options{Model: model, Effort: effort}}, true, "", prompt)
	}
	h["worktree remove"] = func(ctx context.Context, q *controlCall) (any, error) {
		sel := q.str("worktree")
		if sel == "" || sel == "current" {
			return nil, refuse("invalid_argument", "用 worktree current 看它的 ID", "要写明删除哪个工作树")
		}
		t, err := q.a.pickWorktree(sel)
		if err != nil {
			return nil, err
		}
		w, err := q.a.Workspaces.Find(t.Workspace)
		if err != nil {
			return nil, err
		}
		force := q.on("force")
		if t.State != "idle" && !force {
			return nil, refuse("worktree_busy", "等它停下来，或先 task stop", "工作树里还有会话在跑")
		}
		var gone []tasks.Task
		for _, sid := range t.Sessions {
			if s, ok := q.a.Tasks.Get(w.ID, sid); ok {
				gone = append(gone, s)
			}
		}
		// Refused before anything is stopped.
		if err := q.a.checkTaskWorktree(w, &tasks.Task{Worktree: t.tree}, force); err != nil {
			return nil, refuse("worktree_not_merged", "先合并或提交。用户同意丢掉这些改动时才加 --force", "工作树里有没提交或没合并的改动")
		}
		d, driverErr := q.a.terminalDriver()
		for i := range gone {
			if gone[i].IsTerminal() && driverErr == nil {
				if err := d.CloseTerminal(ctx, w.ID, gone[i].ID); err != nil {
					return nil, err
				}
			}
		}
		for i := range gone {
			if err := q.a.DeleteTask(w, &gone[i], force); err != nil {
				return nil, err
			}
		}
		q.a.tasksListed(w.ID, t.Sessions...)
		return map[string]any{"removed": t}, nil
	}

	h["task list"] = func(_ context.Context, q *controlCall) (any, error) {
		n, err := q.num("limit", 50)
		if err != nil {
			return nil, err
		}
		var only *workspace.Workspace
		if !q.on("all") {
			if only, err = q.workspace(); err != nil {
				return nil, err
			}
		}
		list, err := q.a.sessionsIn(only)
		if err != nil {
			return nil, err
		}
		return map[string]any{"tasks": list[:min(n, len(list))], "total": len(list)}, nil
	}
	h["task create"] = func(ctx context.Context, q *controlCall) (any, error) {
		w, err := q.workspace()
		if err != nil {
			return nil, err
		}
		if err := checkText("第一句话", q.str("prompt")); err != nil {
			return nil, err
		}
		agent, model, effort, err := q.launchChoice(ctx)
		if err != nil {
			return nil, err
		}
		if _, why := q.a.taskPermission(q.str("permission")); why != "" {
			return nil, refuse("invalid_argument", "", "%s", why)
		}
		if q.str("permission") != "" && agent != indexAgent {
			return nil, refuse("invalid_argument", "", "--permission 只用于 Index")
		}
		fresh, tree, err := q.tree(w.ID)
		if err != nil {
			return nil, err
		}
		title := q.str("title")
		if title == "" {
			title = truncateTitle(q.str("prompt"))
		}
		return q.begin(ctx, w, TerminalStart{Session: requestID(sessionPrefix(agent), q.Request), Program: agent, Title: title, Worktree: tree,
			Options: termsess.Options{Model: model, Effort: effort}}, fresh, q.str("permission"), q.str("prompt"))
	}
	h["task read"] = func(_ context.Context, q *controlCall) (any, error) {
		ws, t, err := q.sessionFlag("task")
		if err != nil {
			return nil, err
		}
		return q.conversation(ws, t.ID)
	}
	h["task send"] = func(ctx context.Context, q *controlCall) (any, error) {
		ws, t, err := q.sessionFlag("task")
		if err != nil {
			return nil, err
		}
		if t.IsTerminal() && t.Terminal.Program == termsess.Shell {
			return nil, refuse("invalid_argument", "用 terminal send", "普通终端不是 agent")
		}
		if q.on("steer") {
			if t.IsTerminal() {
				return nil, refuse("invalid_argument", "去掉 --steer，消息会在它停下后处理", "终端里的 agent 不支持插话")
			}
			err = q.a.local(ctx, mesh.MethodTaskSend, mesh.TaskSendRequest{WorkspaceID: ws, SessionID: t.ID, Text: q.str("text"), Mode: "steer"}, nil)
		} else {
			err = q.a.tellSession(ctx, ws, t.ID, q.str("text"))
		}
		return map[string]any{"id": t.ID, "sent": err == nil}, err
	}
	h["task wait"] = func(ctx context.Context, q *controlCall) (any, error) {
		ws, t, err := q.sessionFlag("task")
		if err != nil {
			return nil, err
		}
		return q.rest(ctx, ws, t.ID, func(l sessionLive) bool { return l.State != "running" && l.State != "launching" })
	}
	h["task stop"] = func(ctx context.Context, q *controlCall) (any, error) {
		ws, t, err := q.sessionFlag("task")
		if err != nil {
			return nil, err
		}
		var out struct {
			Cancelled bool `json:"cancelled"`
		}
		err = q.a.local(ctx, mesh.MethodTaskCancel, mesh.TaskCancelRequest{WorkspaceID: ws, SessionID: t.ID}, &out)
		return map[string]any{"id": t.ID, "stopped": out.Cancelled}, err
	}

	h["terminal list"] = func(_ context.Context, q *controlCall) (any, error) {
		var only *workspace.Workspace
		if q.str("workspace") != "" {
			w, err := q.workspace()
			if err != nil {
				return nil, err
			}
			only = w
		}
		list, err := q.a.sessionsIn(only)
		if err != nil {
			return nil, err
		}
		return map[string]any{"terminals": slices.DeleteFunc(list, func(s sessionInfo) bool { return s.Program == "" || s.State == "exited" && !q.on("all") })}, nil
	}
	h["terminal open"] = func(ctx context.Context, q *controlCall) (any, error) {
		w, err := q.workspace()
		if err != nil {
			return nil, err
		}
		program := cmp.Or(q.str("program"), termsess.Shell)
		if program != termsess.Shell {
			q.Flags["agent"] = program
			if program, _, _, err = q.launchChoice(ctx); err != nil {
				return nil, err
			}
			if program == indexAgent {
				return nil, refuse("invalid_argument", "用 task create --agent index", "Index 不在终端里运行")
			}
		}
		_, tree, err := q.tree(w.ID)
		if err != nil {
			return nil, err
		}
		return q.begin(ctx, w, TerminalStart{Session: requestID("term-", q.Request), Program: program, Title: q.str("title"), Worktree: tree}, false, "", q.str("text"))
	}
	h["terminal read"] = func(_ context.Context, q *controlCall) (any, error) {
		ws, t, err := q.sessionFlag("terminal")
		if err != nil {
			return nil, err
		}
		n, err := q.num("lines", 200)
		if err != nil {
			return nil, err
		}
		text, running := "", false
		if d, err := q.a.terminalDriver(); err == nil {
			text, running = d.TerminalText(ws, t.ID)
		}
		if !running {
			saved, ok := q.a.LoadTerminalHistory(t.ID)
			if !ok {
				return nil, refuse("terminal_gone", "agent 的对话用 task read 读", "终端已经退出，没有保存下画面")
			}
			text = screenText(saved)
		}
		return map[string]any{"id": t.ID, "running": running, "text": lastLines(text, n)}, nil
	}
	h["terminal send"] = func(ctx context.Context, q *controlCall) (any, error) {
		ws, t, err := q.sessionFlag("terminal")
		if err != nil {
			return nil, err
		}
		text := q.Flags["text"]
		if text == "" && !q.on("enter") && !q.on("interrupt") {
			return nil, refuse("invalid_argument", "", "写 --text、--enter 或 --interrupt")
		}
		c, ok := q.a.Terminals.(TerminalController)
		if !ok {
			return nil, refuse("terminal_unavailable", "", "这里不能往终端里输入")
		}
		if q.on("interrupt") {
			if err := c.RemoteTerminalInput(ws, t.ID, []byte{3}); err != nil {
				return nil, err
			}
		}
		// A message to an agent goes as a paste, so its lines stay one
		// message; anything else as typed.
		if text != "" && q.on("enter") && !q.on("interrupt") && t.Terminal.Program != termsess.Shell {
			err = q.a.tellSession(ctx, ws, t.ID, text)
		} else {
			if q.on("enter") {
				text += "\r"
			}
			if text != "" {
				err = c.RemoteTerminalInput(ws, t.ID, []byte(text))
			}
		}
		return map[string]any{"id": t.ID, "sent": err == nil}, err
	}
	h["terminal wait"] = func(ctx context.Context, q *controlCall) (any, error) {
		ws, t, err := q.sessionFlag("terminal")
		if err != nil {
			return nil, err
		}
		switch q.str("for") {
		case "", "idle":
			return q.rest(ctx, ws, t.ID, func(l sessionLive) bool { return l.State != "running" && l.State != "launching" })
		case "exit":
			return q.rest(ctx, ws, t.ID, func(l sessionLive) bool { return l.State == "exited" })
		}
		return nil, refuse("invalid_argument", "", "--for 只能是 idle 或 exit")
	}
	h["terminal close"] = func(ctx context.Context, q *controlCall) (any, error) {
		ws, t, err := q.sessionFlag("terminal")
		if err != nil {
			return nil, err
		}
		d, err := q.a.terminalDriver()
		if err != nil {
			return nil, err
		}
		return map[string]any{"id": t.ID, "closed": true}, d.CloseTerminal(ctx, ws, t.ID)
	}

	h["agent list"] = func(ctx context.Context, q *controlCall) (any, error) {
		type agent struct {
			ID      string `json:"id"`
			Title   string `json:"title"`
			Kind    string `json:"kind"`
			Default bool   `json:"default,omitempty"`
		}
		def := q.a.defaultAgent(q.Caller.Session, q.workspaceID())
		out := []agent{{indexAgent, "Index", "conversation", def == indexAgent}}
		for _, g := range agents.DetectInstalled(ctx) {
			out = append(out, agent{g.ID, g.Title, "terminal", def == g.ID})
		}
		return map[string]any{"agents": out}, nil
	}
	h["agent models"] = func(ctx context.Context, q *controlCall) (any, error) {
		id := q.str("agent")
		if id == indexAgent {
			list, err := q.a.Creds.List()
			if err != nil {
				return nil, err
			}
			type model struct {
				ID      string `json:"id"`
				Account string `json:"account"`
				Default bool   `json:"default,omitempty"`
				// Efforts are the reasoning efforts --effort takes with it.
				Efforts []string `json:"efforts,omitempty"`
			}
			st, _ := q.a.Settings()
			out := []model{}
			for _, cr := range list {
				for _, m := range credentials.EnabledModels(cr) {
					out = append(out, model{m, cr.Label, cr.ID == st.DefaultCredential && m == credentials.ModelOf(cr), q.a.ModelInfo(cr, m).Efforts})
				}
			}
			return map[string]any{"agent": id, "models": out, "selectable": true, "next": "不写 --model 就用设置里选的模型。几个账户有同名模型时写「账户/模型」。"}, nil
		}
		if _, ok := agents.Get(id); !ok {
			return nil, refuse("agent_not_found", "用 agent list 查看", "没有执行者「%s」", id)
		}
		controls := termsess.StartupControls(id)
		out := map[string]any{"agent": id, "selectable": controls.Model, "efforts": controls.Efforts}
		if m, ok := q.a.Terminals.(interface {
			CLIModels(context.Context, string) []CLIModel
		}); ok && controls.Model {
			if models := m.CLIModels(ctx, id); len(models) > 0 {
				out["models"] = models
			}
		}
		if out["models"] == nil && controls.Model {
			out["next"] = "这个 agent 没有给出模型列表，--model 写它自己认得的名字。"
		}
		return out, nil
	}

	h["automations list"] = func(_ context.Context, q *controlCall) (any, error) {
		return map[string]any{"automations": append([]Automation{}, q.a.Automations()...)}, nil
	}
	h["automations create"] = func(_ context.Context, q *controlCall) (any, error) {
		in := AutomationInput{Bot: "index", Name: q.str("name"), Prompt: q.str("prompt"), Cron: q.str("cron"), TZ: q.str("tz"), Paused: q.on("paused")}
		if q.str("bot") != "" {
			b, err := q.a.findBot(q.str("bot"))
			if err != nil {
				return nil, err
			}
			in.Bot = b.ID
		}
		if q.str("workspace") != "" {
			w, err := q.workspace()
			if err != nil {
				return nil, err
			}
			in.Workspace = w.ID
		}
		it, err := q.a.SaveAutomation(in)
		return map[string]any{"automation": it}, err
	}
	pause := func(paused bool) controlHandler {
		return func(_ context.Context, q *controlCall) (any, error) {
			it, err := q.automation()
			if err != nil {
				return nil, err
			}
			return map[string]any{"id": it.ID, "name": it.Name, "paused": paused}, q.a.SetAutomationPaused(it.Bot, it.ID, paused)
		}
	}
	h["automations pause"], h["automations resume"] = pause(true), pause(false)
	h["automations run"] = func(ctx context.Context, q *controlCall) (any, error) {
		it, err := q.automation()
		if err != nil {
			return nil, err
		}
		c, err := q.a.TryAutomation(ctx, AutomationInput{ID: it.ID, Bot: it.Bot, Name: it.Name, Prompt: it.Prompt, Workspace: it.Workspace, Cron: it.Cron, TZ: it.TZ})
		return map[string]any{"card": c.ID, "state": c.State}, err
	}
	h["automations remove"] = func(_ context.Context, q *controlCall) (any, error) {
		it, err := q.automation()
		if err != nil {
			return nil, err
		}
		return map[string]any{"removed": it.ID, "name": it.Name}, q.a.RemoveAutomation(it.Bot, it.ID)
	}

	h["bot list"] = func(_ context.Context, q *controlCall) (any, error) {
		type bot struct {
			ID        string `json:"id"`
			Name      string `json:"name"`
			Status    string `json:"status"`
			HomeName  string `json:"homeName"`
			Signature string `json:"signature,omitempty"`
			Unread    int    `json:"unread,omitempty"`
		}
		out := []bot{}
		for _, c := range q.a.Contacts() {
			out = append(out, bot{c.ID, c.Name, c.Status, c.HomeName, c.Signature, c.Unread})
		}
		return map[string]any{"bots": out}, nil
	}
	h["bot send"] = func(ctx context.Context, q *controlCall) (any, error) {
		b, err := q.a.findBot(q.str("bot"))
		if err != nil {
			return nil, err
		}
		id, err := q.a.SendToBot(ctx, b.Home, b.ID, q.str("text"))
		return map[string]any{"bot": b.ID, "message": id}, err
	}
	h["bot read"] = func(_ context.Context, q *controlCall) (any, error) {
		b, err := q.a.findBot(q.str("bot"))
		if err != nil {
			return nil, err
		}
		n, err := q.num("limit", 20)
		if err != nil {
			return nil, err
		}
		conv, err := q.a.BotConversation(b.Home, b.ID)
		if err != nil {
			return nil, err
		}
		list := conv.Messages[max(0, len(conv.Messages)-n):]
		var text strings.Builder
		for _, m := range list {
			who := b.Name
			if m.From == "me" {
				who = "用户"
			}
			fmt.Fprintf(&text, "── %s  %s\n%s\n\n", who, m.TS.Local().Format("01-02 15:04"), cmp.Or(m.Text, "（卡片）"))
		}
		return map[string]any{"bot": b.ID, "messages": append(list[:0:0], list...), "text": cmp.Or(text.String(), "（还没有对话）")}, nil
	}
	h["bot assign"] = func(ctx context.Context, q *controlCall) (any, error) {
		b, err := q.a.findBot(q.str("bot"))
		if err != nil {
			return nil, err
		}
		in := CardInput{Title: q.str("title"), Body: q.str("body"), Assignee: b.ID, Home: b.Home}
		if q.str("workspace") != "" {
			w, err := q.workspace()
			if err != nil {
				return nil, err
			}
			in.WorkspaceID = w.ID
		}
		c, err := q.a.CreateCard(ctx, in)
		return map[string]any{"card": c.ID, "state": c.State, "title": c.Title}, err
	}
}
