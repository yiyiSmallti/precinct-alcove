package app

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/tasks"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/workspace"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/worktree"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/sidecar"
	alrt "github.com/yiyiSmallti/precinct-alcove/internal/runtime"
	"github.com/yiyiSmallti/precinct-alcove/internal/runtime/events"
	"github.com/yiyiSmallti/precinct-alcove/internal/sessexport"
)

// Session export (session_export capability, Charter ADR 0013): every
// conversation of a workspace a plugin owns is folded here, independent of
// the window, and at each turn end (and finished compaction) its new
// finished entries go to the ledger (internal/sessexport). Approvals of the
// conversation and the diff of its worktree join the same ledger. The
// owning plugin hears onSessionChanged and reads the masked events with
// sessions.read. Personal workspaces have no owner, so nothing of theirs is
// folded, written or readable.

const sessionExportCap = "session_export"

type exporter struct {
	mu    sync.Mutex
	views map[string]*expView     // runtime id + "\x00" + session id
	cfg   map[string]exportConfig // by workspace id
	// secrets are the secret-looking values seen injected into runtimes
	// (value → variable name), kept for the life of the process: a runtime
	// that exited, or a token that was rotated, is still masked.
	secrets map[string]string
	secMu   sync.Mutex // guards secrets; taken last, after Store's lock too
	// wmu orders ledger writes against a workspace's ledger being removed:
	// writers hold it shared and check the owner, removal holds it alone.
	wmu sync.RWMutex
}

type expView struct {
	ws, owner, task, runtime string
	view                     *events.Session
	// base is how many transcript entries of the conversation were
	// exported before this view started (a runtime does not replay a
	// resumed conversation, so the view only holds what came since).
	base        int
	compactions int
	flushMu     sync.Mutex
}

type exportConfig struct {
	upload  string
	notice  string
	pending int
}

// exportable reports whether a runtime session is a workspace task.
func exportable(session string) bool {
	return strings.HasPrefix(session, "chat-") || strings.HasPrefix(session, "task-") || strings.HasPrefix(session, "main-")
}

// runtimeWorkspace is the workspace a runtime runs for, even before the
// lifecycle event that records it.
func (a *App) runtimeWorkspace(runtimeID string) (sidecar.Workspace, bool) {
	a.lifeMu.Lock()
	l := a.life[runtimeID]
	a.lifeMu.Unlock()
	if l != nil {
		return l.ws, true
	}
	for _, k := range a.Runtimes.Keys() {
		p := a.Runtimes.Get(k)
		if p == nil || p.ID != runtimeID {
			continue
		}
		w, err := a.Workspaces.ByDir(k.Cwd)
		if err != nil || w == nil {
			// A runtime a plugin started outside any workspace.
			return sidecar.Workspace{}, false
		}
		return sidecarView(w), true
	}
	return sidecar.Workspace{}, false
}

func (a *App) processByID(id string) *alrt.Process {
	for _, k := range a.Runtimes.Keys() {
		if p := a.Runtimes.Get(k); p != nil && p.ID == id {
			return p
		}
	}
	return nil
}

// pluginHas reports whether an installed plugin declared a capability.
func (a *App) pluginHas(plugin, capability string) bool {
	recs, err := a.Plugins.List()
	if err != nil {
		return false
	}
	for _, r := range recs {
		if r.Name == plugin {
			for _, c := range r.Capabilities {
				if c == capability {
					return true
				}
			}
		}
	}
	return false
}

func orgOwned(ws sidecar.Workspace) bool {
	return ws.Owner != "" && ws.Owner != workspace.Personal
}

// exportEvent folds one runtime event into the conversation it belongs to
// and exports at turn ends and finished compactions.
func (a *App) exportEvent(runtimeID string, e alrt.Event) {
	sid := events.SessionOf(e.Params)
	if sid == "" || !exportable(sid) {
		a.exportSubagentEvent(runtimeID, e)
		return
	}
	ws, ok := a.runtimeWorkspace(runtimeID)
	if !ok || !orgOwned(ws) {
		return
	}
	key := runtimeID + "\x00" + sid
	a.exp.mu.Lock()
	if a.exp.views == nil {
		a.exp.views = map[string]*expView{}
	}
	v := a.exp.views[key]
	if v == nil {
		v = &expView{ws: ws.ID, owner: ws.Owner, task: sid, runtime: runtimeID, view: events.NewSession(sid),
			base: a.Export.Exported(ws.ID, sid)}
		a.exp.views[key] = v
		a.rememberSecrets(a.processByID(runtimeID))
	}
	was := v.view.Running()
	v.view.Apply(e.Method, e.Params)
	reason := ""
	if n := finishedCompactions(v.view); n > v.compactions {
		v.compactions, reason = n, "compaction"
	}
	if was && !v.view.Running() {
		reason = "turn"
	}
	a.exp.mu.Unlock()
	if reason != "" {
		a.exportFlush(v, reason)
	}
}

// exportSubagentEvent routes what a subagent sends (subagent.started and
// .finished, which name the parent and child sessions, and the child
// session's own events) to the conversations of the runtime that started
// it, as the window does. A subagent that finishes after its parent's turn
// ended is written at once (a revise of its entry).
func (a *App) exportSubagentEvent(runtimeID string, e alrt.Event) {
	a.exp.mu.Lock()
	var flush []*expView
	for _, v := range a.exp.views {
		if v.runtime != runtimeID {
			continue
		}
		finished := v.view.Finished
		applied := v.view.Apply(e.Method, e.Params)
		if (applied || v.view.Finished != finished) && e.Method == "subagent.finished" && !v.view.Running() {
			flush = append(flush, v)
		}
	}
	a.exp.mu.Unlock()
	for _, v := range flush {
		a.exportFlush(v, "turn")
	}
}

// exportWrite runs a ledger write for workspace ws only while ws still
// belongs to owner, and keeps the workspace's ledger from being removed
// meanwhile: a write that comes late (a runtime's last events, after the
// workspace was detached or removed) is dropped instead of recreating it.
func (a *App) exportWrite(ws, owner string, write func()) {
	a.exp.wmu.RLock()
	defer a.exp.wmu.RUnlock()
	w, err := a.Workspaces.Find(ws)
	if err != nil || w.OwnerName() != owner || owner == workspace.Personal {
		return
	}
	write()
}

// exportRemove drops a workspace's ledger once no write is under way. The
// caller has already taken the workspace from its owner.
func (a *App) exportRemove(ws string) {
	a.exp.wmu.Lock()
	defer a.exp.wmu.Unlock()
	a.Export.Remove(ws)
}

func finishedCompactions(s *events.Session) int {
	n := 0
	for _, e := range s.Entries {
		if e.Kind == events.Compaction && !e.Streaming {
			n++
		}
	}
	return n
}

// exportFlush writes the view's finished entries to the ledger and tells
// the owner.
func (a *App) exportFlush(v *expView, reason string) {
	v.flushMu.Lock()
	defer v.flushMu.Unlock()
	a.exp.mu.Lock()
	var entries []events.Entry
	for _, e := range v.view.Entries {
		if e.Streaming {
			break // keep indexes stable: only the finished prefix
		}
		c := *e
		c.AgentEntries, c.AgentSeq = nil, 0 // the export ledger contains the summary only
		c.Key = ""
		entries = append(entries, c)
	}
	status := sessexport.StatusIdle
	if v.view.Running() {
		status = sessexport.StatusRunning
	}
	a.exp.mu.Unlock()
	if !a.pluginHas(v.owner, sessionExportCap) {
		return
	}
	a.exportWrite(v.ws, v.owner, func() {
		rec, n, err := a.Export.AppendEntries(v.ws, v.task, v.base, entries, a.exportMeta(v.ws, v.task, v.runtime), status)
		if err != nil {
			a.pluginLog("host", "warn", "session export: "+err.Error())
			return
		}
		if n > 0 {
			a.notifySession(v.owner, rec, reason)
		}
	})
}

func (a *App) exportMeta(ws, task, runtimeID string) sessexport.Meta {
	var m sessexport.Meta
	if t, ok := a.Tasks.Get(ws, task); ok {
		m.Title, m.Source, m.Runtime = t.Title, t.Source, t.RuntimeKind()
		m.SessionID = t.RepoSession
		m.Kind = taskKind(task, t.Source)
		if t.Terminal != nil {
			m.SessionID = t.Terminal.RepoSession
		}
		if t.Worktree != nil {
			m.Worktree, m.Branch, m.Base = t.Worktree.Name, t.Worktree.Branch, t.Worktree.Base
		}
	}
	if p := a.processByID(runtimeID); p != nil {
		if m.Runtime == "" {
			m.Runtime = alrt.NormalizeKind(p.Spec.Kind)
		}
		m.Model = p.Spec.Model
	}
	// A coding card's Issue, while its hand is here: kept in the record
	// for reads after the card ended.
	if link, ok := a.orgTaskLink(ws, task); ok {
		m.Link = link
	}
	return m
}

func (a *App) notifySession(owner string, rec sessexport.Record, reason string) {
	a.exp.mu.Lock()
	off := a.exp.cfg[rec.Workspace].upload == "off"
	a.exp.mu.Unlock()
	if off {
		return
	}
	a.Sidecars.NotifyGranted(owner, sessionExportCap, "onSessionChanged", map[string]any{
		"workspaceId": rec.Workspace, "sessionId": rec.SessionID, "seq": rec.Seq, "reason": reason,
	})
}

// exportRuntimeExited settles the runtime's conversations (an interrupted
// reply is kept as far as it came), writes what they still held and
// forgets their views.
func (a *App) exportRuntimeExited(runtimeID string) {
	a.exp.mu.Lock()
	var gone []*expView
	for k, v := range a.exp.views {
		if v.runtime == runtimeID {
			// The runtime is gone mid-turn or not: what streamed so far is
			// all there will be, its subagents stopped, the turn over.
			for _, e := range v.view.Entries {
				e.Streaming = false
			}
			v.view.Exited()
			if v.view.Running() {
				v.view.Status = "idle"
			}
			gone = append(gone, v)
			delete(a.exp.views, k)
		}
	}
	a.exp.mu.Unlock()
	for _, v := range gone {
		a.exportFlush(v, "turn")
	}
}

// annotateDecision adds the workspace and repository session of an
// approval to its decisions.jsonl record.
func (a *App) annotateDecision(runtimeID, session string) map[string]any {
	ws, ok := a.runtimeWorkspace(runtimeID)
	if !ok {
		return nil
	}
	out := map[string]any{"workspaceId": ws.ID}
	// The tier the approval was asked under (ADR 0018 决定 1): an Index
	// session's own mode, within its runtime's cap.
	tier := a.RuntimePermission(runtimeID)
	if p := a.runtimeProcess(runtimeID); p != nil && alrt.NormalizeKind(p.Spec.Kind) == alrt.KindIndex {
		tier = a.IndexMode(runtimeID, a.taskMode(p, ws.ID, session))
	}
	if tier != "" {
		out["permission"] = tier
	}
	if orgOwned(ws) && exportable(session) && a.pluginHas(ws.Owner, sessionExportCap) {
		a.exportWrite(ws.ID, ws.Owner, func() {
			if rec, err := a.Export.Ensure(ws.ID, session, a.exportMeta(ws.ID, session, runtimeID)); err == nil {
				out["sessionId"] = rec.SessionID
			}
		})
	}
	return out
}

// exportDecision puts a recorded approval into its conversation's ledger.
func (a *App) exportDecision(runtimeID string, rec map[string]any) {
	if rec["kind"] != "approval" || rec["sessionId"] == nil {
		return
	}
	ws, ok := a.runtimeWorkspace(runtimeID)
	if !ok || !orgOwned(ws) {
		return
	}
	req, _ := rec["request"].(alrt.ApprovalRequest)
	outcome, _ := rec["outcome"].(string)
	result := map[string]string{alrt.AllowedOnce: "allow", alrt.Rejected: "deny", alrt.Cancelled: "cancelled"}[outcome]
	if result == "" {
		result = "unknown"
	}
	ev := map[string]any{"type": "approval", "tool": req.ToolName, "callId": req.CallID, "reason": req.DisplayReason.Text("zh"),
		"outcome": result, "answeredIn": "alcove", "device": a.Identity.ID}
	if ev["reason"] == "" {
		ev["reason"] = req.Reason
	}
	a.exportWrite(ws.ID, ws.Owner, func() {
		r, err := a.Export.AppendEvent(ws.ID, req.SessionID, ev, a.exportMeta(ws.ID, req.SessionID, runtimeID))
		if err != nil {
			a.pluginLog("host", "warn", "session export: "+err.Error())
			return
		}
		a.notifySession(ws.Owner, r, "approval")
	})
}

// exportDiff records a task worktree's diff against its base as an
// artifact (before a merge, or before the worktree goes away).
func (a *App) exportDiff(w *workspace.Workspace, task *tasks.Task, why string) {
	if task.Worktree == nil || w.OwnerName() == workspace.Personal || !a.pluginHas(w.OwnerName(), sessionExportCap) {
		return
	}
	if _, ok := a.Export.Lookup(w.ID, task.ID, ""); !ok {
		return
	}
	d, err := worktree.DiffWorktree(task.Worktree)
	if err != nil {
		a.pluginLog("host", "warn", "session export diff: "+err.Error())
		return
	}
	ev := diffEvent(d, task.Worktree, why)
	a.exportWrite(w.ID, w.OwnerName(), func() {
		rec, err := a.Export.AppendEvent(w.ID, task.ID, ev, sessexport.Meta{})
		if err != nil {
			a.pluginLog("host", "warn", "session export: "+err.Error())
			return
		}
		a.notifySession(w.OwnerName(), rec, "turn")
	})
}

// diffEvent is the artifact event of a diff against wt's base.
func diffEvent(d *worktree.Diff, wt *worktree.Info, why string) map[string]any {
	files := make([]map[string]any, 0, len(d.Files))
	for _, f := range d.Files {
		files = append(files, map[string]any{"path": f.Path, "oldPath": f.OldPath, "status": f.Status, "added": f.Added,
			"removed": f.Removed, "binary": f.Binary, "tooBig": f.TooBig, "text": f.Text})
	}
	return map[string]any{"type": "artifact", "kind": "diff", "reason": why, "base": wt.Base,
		"branch": wt.Branch, "uncommitted": d.Uncommitted, "files": files}
}

// exportLayer records a session layer's merge-back event (ADR 0015) in the
// conversation of taskID: {type:"layer", kind:"merge", result: merged|
// waiting|conflict|resolved|error, ...} (layerEventOut); seq and at come
// from the ledger.
func (a *App) exportLayer(wsID, taskID string, ev map[string]any) {
	w, err := a.Workspaces.Find(wsID)
	if err != nil || w.OwnerName() == workspace.Personal || !a.pluginHas(w.OwnerName(), sessionExportCap) {
		return
	}
	if _, ok := a.Export.Lookup(w.ID, taskID, ""); !ok {
		return
	}
	out := map[string]any{}
	for k, v := range ev {
		if k != "seq" && k != "at" {
			out[k] = v
		}
	}
	out["type"] = "layer"
	a.exportWrite(w.ID, w.OwnerName(), func() {
		rec, err := a.Export.AppendEvent(w.ID, taskID, out, sessexport.Meta{})
		if err != nil {
			a.pluginLog("host", "warn", "session export: "+err.Error())
			return
		}
		a.notifySession(w.OwnerName(), rec, "turn")
	})
}

// exportEnd marks a deleted task's conversation over.
func (a *App) exportEnd(w *workspace.Workspace, task *tasks.Task) {
	if w.OwnerName() == workspace.Personal {
		return
	}
	a.exportWrite(w.ID, w.OwnerName(), func() {
		rec, ok, err := a.Export.End(w.ID, task.ID, "", sessexport.StatusDone, sessexport.Meta{}, a.exportHeld(w.ID))
		if err != nil || !ok {
			return
		}
		a.notifySession(w.OwnerName(), rec, "end")
	})
}

// SessionNotice is the line over an organization workspace's composer
// (ADR 0013 §3), and how many events wait to go up; "" when none.
func (a *App) SessionNotice(wsID string) (string, int) {
	// Read on every frame: only what the owner configured, no disk.
	a.exp.mu.Lock()
	c, set := a.exp.cfg[wsID]
	a.exp.mu.Unlock()
	if !set || c.upload == "off" {
		return "", 0
	}
	if c.notice == "" {
		return "这个工作区里的会话会上传到组织", c.pending
	}
	return c.notice, c.pending
}

// knownSecrets are the values Alcove holds as secrets: stored credential
// keys and the secret-looking variables injected into runtimes, running
// ones and those seen since the process started. The ledger is masked with
// them as it is written, and each read again.
func (a *App) knownSecrets() []sessexport.Secret {
	var out []sessexport.Secret
	if cs, err := a.Creds.List(); err == nil {
		for _, c := range cs {
			if k, err := a.Creds.Key(c.ID); err == nil && k != "" {
				out = append(out, sessexport.Secret{Name: c.Label, Value: k})
			}
		}
	}
	procs := []*alrt.Process{}
	for _, k := range a.Runtimes.Keys() {
		if p := a.Runtimes.Get(k); p != nil {
			procs = append(procs, p)
		}
	}
	for _, p := range procs {
		a.rememberSecrets(p)
	}
	a.exp.secMu.Lock()
	defer a.exp.secMu.Unlock()
	for val, name := range a.exp.secrets {
		out = append(out, sessexport.Secret{Name: name, Value: val})
	}
	for _, p := range a.projectSecretPairs() {
		out = append(out, sessexport.Secret{Name: p.Name, Value: p.Value})
	}
	return out
}

// rememberSecrets keeps the secret-looking variables of a runtime.
func (a *App) rememberSecrets(p *alrt.Process) {
	if p == nil {
		return
	}
	a.exp.secMu.Lock()
	defer a.exp.secMu.Unlock()
	for _, kv := range append(append([]string(nil), p.Spec.Env...), p.Spec.HostEnv...) {
		name, val, _ := strings.Cut(kv, "=")
		if secretEnvName(name) && val != "" {
			if a.exp.secrets == nil {
				a.exp.secrets = map[string]string{}
			}
			a.exp.secrets[val] = name
		}
	}
}

func secretEnvName(name string) bool {
	u := strings.ToUpper(name)
	for _, s := range []string{"_API_KEY", "_KEY", "_TOKEN", "_SECRET", "_PASSWORD"} {
		if strings.HasSuffix(u, s) {
			return true
		}
	}
	return strings.HasPrefix(u, "ALCOVE_") && strings.Contains(u, "TOKEN")
}

// sessionsCall serves sessions.configure, sessions.list and sessions.read.
func (a *App) sessionsCall(ctx context.Context, plugin, method string, raw json.RawMessage) (any, error) {
	var q struct {
		WorkspaceID string `json:"workspaceId"`
		SessionID   string `json:"sessionId"`
		FromSeq     int    `json:"fromSeq"`
		Limit       int    `json:"limit"`
		Since       string `json:"since"`
		Upload      string `json:"upload"`
		Notice      string `json:"notice"`
		Pending     int    `json:"pending"`
		Redaction   *struct {
			Key              string            `json:"key"`
			Kinds            map[string]string `json:"kinds"`
			IncludeReasoning bool              `json:"includeReasoning"`
		} `json:"redaction"`
	}
	if err := json.Unmarshal(raw, &q); err != nil {
		return nil, invalidParams("%s", err.Error())
	}
	w, err := a.Workspaces.Find(q.WorkspaceID)
	if errors.Is(err, workspace.ErrNotFound) || err == nil && w.OwnerName() != plugin {
		// No back door: a workspace the caller does not own (personal ones
		// have no owner) is refused the same way as an unknown one.
		return nil, fmt.Errorf("%w: workspace %s is not one of %s's", sidecar.ErrNotPermitted, q.WorkspaceID, plugin)
	}
	if err != nil {
		return nil, err
	}
	switch method {
	case "sessions.configure":
		if q.Upload != "required" && q.Upload != "off" {
			return nil, invalidParams(`upload is "required" or "off"`)
		}
		a.exp.mu.Lock()
		if a.exp.cfg == nil {
			a.exp.cfg = map[string]exportConfig{}
		}
		a.exp.cfg[w.ID] = exportConfig{upload: q.Upload, notice: q.Notice, pending: q.Pending}
		a.exp.mu.Unlock()
		if a.OnSessionNotice != nil {
			a.OnSessionNotice(w.ID)
		}
		return map[string]any{}, nil
	case "sessions.list":
		var since time.Time
		if q.Since != "" {
			if since, err = time.Parse(time.RFC3339Nano, q.Since); err != nil {
				return nil, invalidParams("since must be RFC 3339")
			}
		}
		recs, err := a.Export.List(w.ID, since)
		if err != nil {
			return nil, err
		}
		out := make([]map[string]any, 0, len(recs))
		for _, r := range recs {
			out = append(out, map[string]any{"sessionId": r.SessionID, "taskId": r.Task, "seq": r.Seq, "status": r.Status,
				"updatedAt": r.UpdatedAt.Format(time.RFC3339Nano)})
		}
		return map[string]any{"sessions": out}, nil
	}
	// sessions.read
	if q.SessionID == "" || q.Redaction == nil {
		return nil, invalidParams("sessions.read needs sessionId and redaction")
	}
	key, err := base64.StdEncoding.DecodeString(q.Redaction.Key)
	if err != nil {
		return nil, invalidParams("redaction.key must be base64")
	}
	red, err := sessexport.NewRedactor(a.knownSecrets(), sessexport.Policy{Key: key, Kinds: q.Redaction.Kinds, IncludeReasoning: q.Redaction.IncludeReasoning})
	if err != nil {
		return nil, invalidParams("%s", err.Error())
	}
	limit := q.Limit
	if limit <= 0 || limit > 2000 {
		limit = 500
	}
	from := max(q.FromSeq, 1)
	rec, ok, raws, more, err := a.Export.ReadPage(w.ID, q.SessionID, from, limit, 1<<20)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, invalidParams("no session %s in this workspace", q.SessionID)
	}
	evs := make([]map[string]any, 0, len(raws))
	for _, r := range raws {
		ev, err := red.Event(r)
		if err != nil {
			return nil, fmt.Errorf("session %s ledger: %w", rec.SessionID, err)
		}
		evs = append(evs, ev)
	}
	agents := rec.AgentSessions
	if agents == nil {
		agents = []string{}
	}
	kind := rec.Kind
	if kind == "" {
		// A record from before kinds were kept.
		kind = taskKind(rec.Task, rec.Source)
	}
	kinds := rec.Kinds
	if len(kinds) == 0 {
		kinds = []string{kind}
	}
	// kind is the current one, as the contract has it; kinds (additive)
	// lists every kind a conversation that went terminal ↔ task had.
	man := map[string]any{"id": rec.SessionID, "workspace": rec.Workspace, "tasks": recordTasks(rec), "agentSessions": agents,
		"kind": kind, "kinds": kinds, "runtime": rec.Runtime, "executor": rec.Runtime, "mode": "local", "status": rec.Status,
		"startedAt": rec.StartedAt.Format(time.RFC3339Nano), "title": red.Text(rec.Title)}
	link, ok := a.orgTaskLink(w.ID, rec.Task)
	if !ok && rec.Link != nil {
		// The card ended and its hand is gone: what the record kept.
		link, ok = rec.Link, true
	}
	if ok {
		// A coding task of an organisation Issue (ADR 0013 S5): its lead and
		// its reviewers hang on the same Issue.
		maps.Copy(man, link)
		if k, _ := link["kind"].(string); k != "" && len(rec.Kinds) == 0 {
			man["kinds"] = []string{k}
		}
	}
	for k, v := range map[string]string{"model": rec.Model, "worktree": rec.Worktree, "branch": rec.Branch, "base": rec.Base} {
		if v != "" {
			man[k] = v
		}
	}
	if rec.EndedAt != nil {
		man["endedAt"] = rec.EndedAt.Format(time.RFC3339Nano)
	}
	return map[string]any{"manifest": man, "events": evs, "lastSeq": rec.Seq, "more": more,
		"redaction": map[string]any{"version": sessexport.Version, "hits": red.Hits}}, nil
}

// taskKind is the manifest kind of a host task: an Issue's run, or a task.
func taskKind(task, source string) string {
	if strings.HasPrefix(task, "task-") && source != "" {
		return "issue-run"
	}
	return "task"
}

// recordTasks are the task ids a conversation had, oldest first, each once:
// a terminal session and the task it was turned into (ADR 0014 决定 6).
func recordTasks(rec sessexport.Record) []string {
	out := []string{}
	for _, t := range append(append([]string{}, rec.Earlier...), rec.Task) {
		if !slices.Contains(out, t) {
			out = append(out, t)
		}
	}
	return out
}

// exportState is the session repository ledger kept on App.
type exportState struct {
	// Export is the session repository ledger (ADR 0013); exp folds the
	// conversations of plugin-owned workspaces into it.
	Export *sessexport.Store
	exp    exporter
	// OnSessionNotice, if set, hears that a workspace's upload notice
	// changed (sessions.configure).
	OnSessionNotice func(wsID string)
}
