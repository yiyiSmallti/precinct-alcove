package app

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/workspace"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/sidecar"
	alrt "github.com/yiyiSmallti/precinct-alcove/internal/runtime"
	"github.com/yiyiSmallti/precinct-alcove/internal/runtime/events"
)

// Plugin sessions (session.prompt / session.cancel, workspace_session
// capability): a plugin runs its own sessions in a workspace it owns
// (workspace.attach), e.g. the cloister plugin's local tasks from the org
// bot. The workspace's runtime starts the normal way (launch hooks, the
// owner's model route), so approvals and questions reach the user on that
// workspace like any other. Once a session is idle Alcove tells the plugin
// (onSessionIdle) with the last assistant text.

// pluginSessionID is what a plugin may name its sessions: never a
// workspace's own conversation ("main-…").
var pluginSessionID = regexp.MustCompile(`^task-[A-Za-z0-9._:-]{1,120}$`)

type pluginSession struct {
	plugin, ws, id string
	runtime        string
	view           *events.Session
	starting       int // prompt in flight before acknowledgement
	waiting        bool
	gen            int // prompts sent; a watcher waits again when it moved
	queueSlots     []*queueSlot
}

type runtimeGrant struct{ plugin, id string }

type pluginSessions struct {
	parents map[reviewKey]string // child -> parent, only while the child is live
	handles map[runtimeGrant]*alrt.Process
	mu      sync.Mutex
	byID    map[string]*pluginSession // ws + "\x00" + session id
}

func (ps *pluginSessions) get(ws, id string) *pluginSession {
	if ps.byID == nil {
		ps.byID = map[string]*pluginSession{}
	}
	return ps.byID[ws+"\x00"+id]
}

// mayRun checks that plugin may run session in the workspace: one it owns,
// or one of the user's own where the user agreed to that task (task.start).
// granted reports the latter.
func (a *App) mayRun(plugin, wsID, session string) (granted bool, rtKind string, err error) {
	w, err := a.Workspaces.Find(wsID)
	if err != nil {
		return false, "", err
	}
	if w.OwnerName() == plugin {
		// The owner's own sessions run on the executor their task
		// record names (dsh when unset), not on a fixed one.
		kind := alrt.KindIndex
		if meta, ok := a.Tasks.Get(wsID, session); ok {
			kind = meta.RuntimeKind()
		}
		return false, kind, nil
	}
	if g, ok := a.grantFor(plugin, session); ok && g.Workspace == wsID && (w.OwnerName() == workspace.Personal || a.orgIssueHand(plugin, wsID)) {
		if meta, ok := a.Tasks.Get(wsID, session); ok {
			return true, meta.RuntimeKind(), nil
		}
		return true, alrt.NormalizeKind(g.Runtime), nil
	}
	return false, "", fmt.Errorf("%w: workspace %s does not belong to %s", sidecar.ErrNotPermitted, wsID, plugin)
}

// grantedOwner is the route a granted task of plugin runs on in wsID: none
// (the person's) in their own workspaces; the owning organisation plugin's
// for a hand working an organisation code Issue there (orgIssueHand: the
// coding bot's organisation instance, or a member's own bot holding the
// Issue's card), so its executors reach the model only through the
// organisation's gateway.
func (a *App) grantedOwner(plugin, wsID string) string {
	if !a.orgIssueHand(plugin, wsID) {
		return ""
	}
	if w, err := a.Workspaces.Find(wsID); err == nil && w.OwnerName() != workspace.Personal {
		return w.OwnerName()
	}
	return ""
}

// promptForPlugin queues text on the plugin's session in its workspace,
// starting the workspace's runtime if needed, and returns the message id.
func (a *App) promptForPlugin(ctx context.Context, plugin, wsID, sessionID, text string) (string, error) {
	entry := queueEntry{queueSession: queueSession{plugin: plugin, ws: wsID, session: sessionID}, prompt: text}
	return a.promptPluginSession(ctx, entry, nil)
}

func (a *App) promptPluginSession(ctx context.Context, entry queueEntry, slot *queueSlot) (message string, startErr error) {
	defer func() { a.queueRelease(slot, startErr, "") }()
	plugin, wsID, sessionID := entry.plugin, entry.ws, entry.session
	// A task another device runs takes its follow-ups there (ADR 0019).
	if msg, ok, err := a.dispatchedPrompt(ctx, plugin, wsID, sessionID, entry.prompt); ok {
		return msg, err
	}
	if !pluginSessionID.MatchString(sessionID) {
		return "", fmt.Errorf("%w: plugin session ids look like task-<id>", sidecar.ErrNotPermitted)
	}
	granted, rtKind, err := a.mayRun(plugin, wsID, sessionID)
	if err != nil {
		return "", err
	}
	if err := a.heldError(wsID, sessionID); err != nil {
		// In the user's hands in a terminal: nothing goes in, not even
		// queued (ADR 0011「在终端里接手」).
		return "", err
	}
	key, layered := a.queueKey(plugin, wsID, sessionID)
	if slot == nil {
		slot, err = a.queueAcquire(key, entry, rtKind)
		if err != nil {
			return "", err
		}
		if slot == nil {
			return queuedMsgID(), nil
		}
	}
	var p *alrt.Process
	task, recorded := a.Tasks.Get(wsID, sessionID)
	if g, ok := a.grantFor(plugin, sessionID); granted && ok && g.WorktreeInfo != nil && (!recorded || task.Worktree == nil) {
		// The task was deleted: never fall back to the main checkout.
		return "", fmt.Errorf("task %s has no worktree record any more", sessionID)
	}
	if recorded && task.Worktree != nil {
		p, err = a.OpenTaskRuntime(ctx, wsID, &task)
	} else {
		p, err = a.OpenSessionRuntime(ctx, wsID, sessionID, rtKind)
	}
	if err != nil {
		a.runtimeFailed(slot)
		return "", err
	}
	if layered && a.LayerStatus(wsID, sessionID).Fallback != "" {
		// The layer did not open: the session shares the folder, so it
		// waits its turn there as before layers.
		slot, err = a.queueFallback(slot)
		if err != nil {
			return "", err
		}
		if slot == nil {
			return queuedMsgID(), nil
		}
	}
	// A detach between the check above and the open gives a runtime on
	// another route: never send the plugin's task there.
	if granted && p.Spec.Owner != a.grantedOwner(plugin, wsID) || !granted && p.Spec.Owner != plugin {
		return "", fmt.Errorf("%w: workspace %s no longer belongs to %s", sidecar.ErrNotPermitted, wsID, plugin)
	}
	a.sessions.mu.Lock()
	s := a.sessions.get(wsID, sessionID)
	fresh := s == nil || s.runtime != p.ID || s.plugin != plugin
	if fresh {
		// A new owner's session of the same id is a different session.
		s = &pluginSession{plugin: plugin, ws: wsID, id: sessionID, runtime: p.ID, view: events.NewSession(sessionID)}
		a.sessions.byID[wsID+"\x00"+sessionID] = s
	}
	a.sessions.mu.Unlock()
	a.hostedStarted(wsID, sessionID, p)
	if fresh {
		// A session persisted by an earlier runtime continues; a new one is
		// created by the prompt.
		p.Resume(ctx, sessionID)
	}
	// Repeat the current resource paths on a resumed assignment, too: a
	// previous turn may still refer to Daily's non-isolated mirror.
	if plugin == dailyBrain && p.Spec.BotMemory.TaskHome != "" {
		entry.prompt = a.isolatedWorkerPrompt(entry.prompt, p.Spec.BotMemory)
	}
	// Asked as it goes out, so that a queued prompt is asked about once.
	prompt, err := a.hookPrompt(ctx, wsID, sessionID, alrt.NormalizeKind(p.Spec.Kind), "orchestration", entry.prompt)
	if err != nil {
		return "", err
	}
	// Only the acceptance is waited for, and not forever: callers may
	// hold a card's or a task's lock meanwhile.
	pctx, cancel := context.WithTimeout(ctx, a.promptAckWait())
	a.sessions.mu.Lock()
	s.starting++
	a.sessions.mu.Unlock()
	defer func() { a.sessions.mu.Lock(); s.starting--; a.sessions.mu.Unlock() }()
	if err := a.queueSend(slot); err != nil {
		cancel()
		return "", err
	}
	msg, err := a.promptTaskFrom(pctx, p, wsID, sessionID, prompt, plugin)
	timedOut := err != nil && errors.Is(pctx.Err(), context.DeadlineExceeded)
	cancel()
	if timedOut {
		// The runtime may still run the prompt it never accepted: the
		// queue slot (this folder's turn) is let go only once it cannot,
		// so the wedged runtime is stopped first.
		_ = p.Stop(0)
		return "", fmt.Errorf("运行时在 %s 内没有接下这条消息，已停下它", humanWait(a.promptAckWait()))
	}
	if err != nil {
		return "", err
	}
	a.sessions.mu.Lock()
	// Only an accepted prompt transfers its slot to the watcher. A
	// failed follow-up releases its own reference while the watcher
	// still holds the running turn's reference.
	if slot != nil && !slices.Contains(s.queueSlots, slot) {
		s.queueSlots = append(s.queueSlots, slot)
		slot = nil
	}
	s.gen++
	watch := !s.waiting
	s.waiting = true
	a.sessions.mu.Unlock()
	if watch {
		go a.watchSession(p, s)
	}
	return msg, nil
}

func (a *App) livePluginRuntime(p *alrt.Process) bool {
	if p == nil || p.Stopping() {
		return false
	}
	select {
	case <-p.Exited():
		return false
	default:
	}
	return a.Runtimes.Get(p.Spec.Key()) == p
}

func (a *App) forgetPluginRuntime(id string) {
	a.sessions.mu.Lock()
	defer a.sessions.mu.Unlock()
	for child := range a.sessions.parents {
		if child.runtime == id {
			delete(a.sessions.parents, child)
		}
	}
	for g := range a.sessions.handles {
		if g.id == id {
			delete(a.sessions.handles, g)
		}
	}
	for key, s := range a.sessions.byID {
		if s.ws == "" && s.runtime == id {
			delete(a.sessions.byID, key)
		}
	}
}

func (a *App) pluginRuntime(plugin, id string) (*alrt.Process, error) {
	p := a.sessions.handles[runtimeGrant{plugin, id}]
	if !a.livePluginRuntime(p) {
		return nil, fmt.Errorf("%w: unknown or replaced runtime", sidecar.ErrNotPermitted)
	}
	return p, nil
}

func (a *App) promptPluginRuntime(ctx context.Context, plugin, id, session, text string, opts alrt.PromptOptions) (alrt.PromptResult, error) {
	a.sessions.mu.Lock()
	p, err := a.pluginRuntime(plugin, id)
	if err != nil {
		a.sessions.mu.Unlock()
		return alrt.PromptResult{}, err
	}
	if p.Spec.Kind != alrt.KindIndex {
		a.sessions.mu.Unlock()
		return alrt.PromptResult{}, invalidParams("runtime-addressed prompts require the Built-in executor")
	}
	// Register before sending so fast runtime events reach the view.
	key := "\x00" + id + "\x00" + plugin + "\x00" + session
	if a.sessions.byID == nil {
		a.sessions.byID = make(map[string]*pluginSession)
	}
	s := a.sessions.byID[key]
	if s == nil {
		s = &pluginSession{plugin: plugin, id: session, runtime: id, view: events.NewSession(session)}
		a.sessions.byID[key] = s
	}
	a.sessions.mu.Unlock()
	if plugin == dailyBrain && strings.HasPrefix(session, "orchestrator-") {
		if bot, _ := a.BotBrain(id); bot != "" && !isOrgBot(bot) {
			opts.Agent = a.dailyDispatchContext(bot, opts.Agent)
		}
	}
	result, err := p.PromptWith(ctx, session, []any{map[string]string{"type": "text", "text": text}}, opts)
	if err != nil && !a.livePluginRuntime(p) {
		return result, sidecar.ErrNotPermitted
	}
	if err == nil && result.Running {
		a.sessions.mu.Lock()
		s.gen++
		watch := !s.waiting
		s.waiting = true
		a.sessions.mu.Unlock()
		if watch {
			go a.watchSession(p, s)
		}
	}
	return result, err
}

func (a *App) cancelPluginRuntime(ctx context.Context, plugin, id, session string) (bool, error) {
	a.sessions.mu.Lock()
	p, err := a.pluginRuntime(plugin, id)
	a.sessions.mu.Unlock()
	if err != nil {
		return false, err
	}
	var result struct {
		Cancelled bool `json:"cancelled"`
	}
	err = a.Bridge.Call(ctx, id, "session.cancel", map[string]string{"sessionId": session}, &result)
	if err != nil && !a.livePluginRuntime(p) {
		return false, sidecar.ErrNotPermitted
	}
	return result.Cancelled, err
}

// watchSession waits for the session to go idle and tells the plugin. A
// prompt that arrived while it waited is waited for too.
func (a *App) watchSession(p *alrt.Process, s *pluginSession) {
	ctx := context.Background()
	for {
		a.sessions.mu.Lock()
		gen := s.gen
		a.sessions.mu.Unlock()
		err := p.Wait(ctx, s.id)
		if err == nil {
			a.settle(p, s)
		}
		a.sessions.mu.Lock()
		if err == nil && s.gen != gen {
			a.sessions.mu.Unlock()
			continue
		}
		s.waiting = false
		slots := s.queueSlots
		s.queueSlots = nil
		text, failed := lastAnswer(s.view)
		a.sessions.mu.Unlock()
		if why := a.timedOut(slots); why != "" {
			failed, err = why, nil
		}
		ev := map[string]any{"sessionId": s.id, "text": text}
		if s.ws == "" {
			ev["runtimeId"] = s.runtime
		} else {
			ev["workspaceId"] = s.ws
		}
		switch {
		case err != nil:
			ev["error"] = "the session did not finish: " + err.Error()
		case failed != "":
			ev["error"] = failed
			if strings.HasPrefix(failed, events.StoppedByUser) {
				ev["stopped"] = true
			}
		}
		if s.ws == "" {
			a.Sidecars.NotifyGranted(s.plugin, "background", "onSessionIdle", ev)
		} else {
			a.notifySessionIdle(s.plugin, ev)
		}
		for _, slot := range slots {
			a.queueRelease(slot, err, failed)
		}
		return
	}
}

// settle waits until the event goroutine has applied the turn's last
// events: session/wait is answered on the connection's reader,
// notifications are applied on another goroutine. It waits for exactly the
// notifications that came before the answer, then (as before, at most 3 s
// in all) for the view to leave running.
func (a *App) settle(p *alrt.Process, s *pluginSession) {
	end := time.Now().Add(3 * time.Second)
	ctx, cancel := context.WithDeadline(context.Background(), end)
	defer cancel()
	p.CatchUp(ctx)
	for ; time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
		a.sessions.mu.Lock()
		running := s.view.Running()
		a.sessions.mu.Unlock()
		if !running {
			break
		}
	}
}

// lastAnswer is the last turn's final assistant text, or why it ended
// otherwise (a notice after the last assistant text).
func lastAnswer(v *events.Session) (text, failed string) {
	if v == nil {
		return "", ""
	}
	for i := len(v.Entries) - 1; i >= 0; i-- {
		e := v.Entries[i]
		switch e.Kind {
		case events.Notice:
			if failed == "" {
				failed = e.Text
			}
		case events.Assistant:
			return e.Text, failed
		case events.User:
			return "", failed
		}
	}
	return "", failed
}

// cancelForPlugin cancels the plugin session's running turn (and drops what
// is queued). A session that is not running is fine, also once the plugin
// may no longer run it: refusing would have it ask again for ever.
func (a *App) cancelForPlugin(ctx context.Context, plugin, wsID, sessionID string) (bool, error) {
	// A task another device runs is stopped there (ADR 0019).
	if cancelled, ok, err := a.dispatchedCancel(ctx, plugin, wsID, sessionID); ok {
		return cancelled, err
	}
	if _, _, err := a.mayRun(plugin, wsID, sessionID); err != nil {
		if taskOf(plugin, sessionID) && !a.taskRunning(sessionID) && !a.TaskQueued(wsID, sessionID) {
			return false, nil
		}
		return false, err
	}
	removed := a.queueCancel(queueSession{plugin: plugin, ws: wsID, session: sessionID})
	a.sessions.mu.Lock()
	s := a.sessions.get(wsID, sessionID)
	var rt string
	if s != nil && s.plugin == plugin {
		rt = s.runtime
	}
	a.sessions.mu.Unlock()
	if rt == "" || !a.Bridge.Attached(rt) {
		return removed, nil
	}
	var out struct {
		Cancelled bool `json:"cancelled"`
	}
	if err := a.Bridge.Call(ctx, rt, "session.cancel", map[string]any{"sessionId": sessionID}, &out); err != nil {
		return false, errors.New("cannot cancel the session: " + err.Error())
	}
	return removed || out.Cancelled, nil
}

// tapEvent feeds runtime notifications to the plugin sessions they belong
// to.
func (a *App) tapEvent(runtimeID string, e alrt.Event) {
	id := events.SessionOf(e.Params)
	if id == "" {
		return
	}
	a.sessions.mu.Lock()
	defer a.sessions.mu.Unlock()
	for _, s := range a.sessions.byID {
		if s.runtime == runtimeID && s.id == id {
			s.view.Apply(e.Method, e.Params)
		}
	}
}

// RuntimeWorkspace is the workspace a runtime was opened for, if any (the
// UI uses it for approvals of runtimes a plugin started).
func (a *App) RuntimeWorkspace(runtimeID string) string {
	a.lifeMu.Lock()
	defer a.lifeMu.Unlock()
	if l := a.life[runtimeID]; l != nil && !l.closed {
		return l.ws.ID
	}
	// A terminal session the resident host runs (HostTerminals).
	if ht, ok := a.Terminals.(*HostTerminals); ok && strings.HasPrefix(runtimeID, "terminal:") {
		return ht.Workspace(runtimeID)
	}
	return ""
}
