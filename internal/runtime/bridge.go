package runtime

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/redact"
	"github.com/yiyiSmallti/precinct-alcove/internal/hostipc"
	"github.com/yiyiSmallti/precinct-alcove/internal/jsonrpc"
	"github.com/yiyiSmallti/precinct-alcove/internal/taskbrowser"
)

// Bridge is the host end of the @precinct/alcove-bridge bundle (SPEC 3.1):
// approval requests and ask_user_question calls from every runtime arrive
// here and are passed to the Answerer (the UI). Each decision is appended to
// an audit log (PRD F3: every approval decision has a local record).
type Bridge struct {
	browsers sync.Map // authenticated runtime id -> pinned isolated workspace
	remote   sync.Map // runtime id to authenticated task owner
	Answerer Answerer
	// Review gives a delegated task's dispatcher first refusal. A zero result
	// follows the normal local/remote path. Both paths share the audit log.
	Review func(context.Context, string, string, *ApprovalRequest, *QuestionRequest) ReviewResult
	// ChatGPTAccess resolves only the account bound to the authenticated Index process.
	ChatGPTAccess func(runtimeID string) (string, error)
	// ZCodeAccess resolves the short-lived ZCode 4.0 PAT bound to the authenticated Index process.
	ZCodeAccess func(runtimeID string) (string, error)
	// AuditLog is a JSONL file; empty disables the record.
	AuditLog string
	// Redact, when set, masks secret values in each audit record before it is
	// written.
	Redact func(string) string
	// OnLive receives the bundle's session.live notifications (what a
	// running command prints, the summary a compaction is writing) as
	// runtime events of the runtime that sent them; nil drops them.
	OnLive func(runtimeID string, e Event)
	// Host serves what other plugins ask of the window through the bundle's
	// alcoveHost service (pane.open, file.open, preview.register); nil
	// refuses them.
	Host PluginHost
	// Annotate, if set, adds fields (workspaceId, the repository's
	// sessionId) to a decision's record before it is written; OnDecision
	// hears each record once it is written (ADR 0013 §3).
	Annotate   func(runtimeID, sessionID string) map[string]any
	OnDecision func(runtimeID string, rec map[string]any)

	srv     hostipc.Server
	mu      sync.Mutex
	cancels map[string]pendingReq // requestId → open card
	// early holds request.cancel notifications that overtook their request
	// (requests are served on goroutines, notifications in order).
	early map[string]time.Time
	logMu sync.Mutex
}

type ReviewResult struct {
	By      string
	Outcome string
	Answers []Answer
}

// Approval outcomes the bundle accepts.
const (
	AllowedOnce = "allowed-once"
	Rejected    = "rejected"
	Cancelled   = "cancelled"
)

// ApprovalRequest is one permission question from dsh.
type ApprovalRequest struct {
	RequestID string `json:"requestId"`
	SessionID string `json:"sessionId"`
	ToolName  string `json:"toolName"`
	CallID    string `json:"callId,omitempty"`
	Reason    string `json:"reason"`
	// DisplayReason is the user-facing reason, localized (dsh sends
	// {"en": …, "zh": …}); Reason is the raw text the model sees.
	DisplayReason LocalText `json:"displayReason,omitempty"`
}

// LocalText is dsh localized text: a plain string or a map of language tag to
// text. A plain string is kept under the "" key.
type LocalText map[string]string

func (t *LocalText) UnmarshalJSON(data []byte) error {
	var s string
	if json.Unmarshal(data, &s) == nil {
		*t = LocalText{"": s}
		return nil
	}
	var m map[string]string
	if err := json.Unmarshal(data, &m); err != nil {
		return err
	}
	*t = m
	return nil
}

// Text returns the text for lang ("zh", "en"), falling back to English, then
// to any entry.
func (t LocalText) Text(lang string) string {
	for _, k := range []string{lang, "en", ""} {
		if v, ok := t[k]; ok {
			return v
		}
	}
	for _, v := range t {
		return v
	}
	return ""
}

// Question is one item of an ask_user_question call.
type Question struct {
	ID       string `json:"id"`
	Question string `json:"question"`
	Header   string `json:"header,omitempty"`
	Detail   string `json:"detail,omitempty"`
	Options  []struct {
		Label       string `json:"label"`
		Description string `json:"description,omitempty"`
	} `json:"options,omitempty"`
	MultiSelect bool `json:"multiSelect,omitempty"`
}

// QuestionRequest is one ask_user_question call.
type QuestionRequest struct {
	RequestID string     `json:"requestId"`
	SessionID string     `json:"sessionId"`
	CallID    string     `json:"callId,omitempty"`
	Questions []Question `json:"questions"`
}

// Answer is the user's answer to one question; empty Selected and Custom
// means the user skipped it.
type Answer struct {
	ID       string   `json:"id"`
	Selected []string `json:"selected"`
	Custom   string   `json:"custom,omitempty"`
}

// Answerer shows approval cards and question forms. ctx is cancelled when dsh
// withdraws the request or the runtime goes away; the card must close then.
type Answerer interface {
	Approve(ctx context.Context, runtimeID string, req ApprovalRequest) (outcome string, err error)
	AnswerQuestions(ctx context.Context, runtimeID string, req QuestionRequest) ([]Answer, error)
}

// SyncedPin is one preview annotation synced from a workspace plugin via pins.sync.
type SyncedPin struct {
	ID           string `json:"id"`
	Path         string `json:"path"`
	Where        string `json:"where"`
	Quote        string `json:"quote,omitempty"`
	Extra        string `json:"extra,omitempty"`
	Note         string `json:"note,omitempty"`
	Moved        bool   `json:"moved,omitempty"`
	ImageBase64  string `json:"imageBase64,omitempty"`
	MediaType    string `json:"mediaType,omitempty"`
	ImageOmitted string `json:"imageOmitted,omitempty"`
}

// PluginHost is the window as far as plugins may use it: the host end of
// the bundle's alcoveHost service. An error it returns is the reason the
// plugin is given; it never reaches the plugin as a failure of the call.
type PluginHost interface {
	// OpenPane shows url, a page a plugin of the runtime serves on this
	// machine, in the pane of the runtime's workspace.
	OpenPane(ctx context.Context, runtimeID, url string) error
	// OpenFile opens a file of the runtime's workspace with its default
	// application.
	OpenFile(ctx context.Context, runtimeID, path string) error
	// RegisterPreview records that files with these extensions are
	// previewed at url, in which {path} stands for the file's path inside
	// the workspace. It holds until RuntimeGone.
	RegisterPreview(ctx context.Context, runtimeID string, extensions []string, url string) error
	// SyncPins updates the pending preview annotations of the runtime's workspace.
	SyncPins(ctx context.Context, runtimeID string, rev int64, items []SyncedPin) error
	// RuntimeGone says the runtime's bundle disconnected: what it
	// registered is void.
	RuntimeGone(runtimeID string)
}

// LoopbackPage checks that raw is a page a plugin may ask the window to
// show, http://127.0.0.1:<port>/…, and returns it parsed. Other spellings of
// the loopback address (localhost, ::1, 2130706433) are refused: a page of
// the plugin's own server needs none of them.
func LoopbackPage(raw string) (*url.URL, error) {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "http" || u.Opaque != "" || u.User != nil || u.Hostname() != "127.0.0.1" {
		return nil, errors.New("only a page at http://127.0.0.1:<port>/ can be shown")
	}
	if port, err := strconv.Atoi(u.Port()); err != nil || port < 1 || port > 65535 {
		return nil, errors.New("the address needs a port: http://127.0.0.1:<port>/")
	}
	return u, nil
}

// hostResult is the answer to an alcoveHost call.
func hostResult(err error) (any, error) {
	if err != nil {
		return map[string]any{"ok": false, "reason": err.Error()}, nil
	}
	return map[string]any{"ok": true}, nil
}

// BridgeProtocol is the protocol name the bundle sends in host.hello.
const BridgeProtocol = "alcove-bridge"

// Start listens on the per-user endpoint name and serves until ctx ends.
func (b *Bridge) Start(ctx context.Context, name string) error {
	b.srv = hostipc.Server{Protocol: BridgeProtocol, Majors: []string{"1"}, Handler: b}
	b.cancels = map[string]pendingReq{}
	b.early = map[string]time.Time{}
	if err := b.srv.Listen(name); err != nil {
		return fmt.Errorf("bridge: %w", err)
	}
	go b.srv.Serve(ctx)
	go func() { <-ctx.Done(); b.srv.Close() }()
	return nil
}

// launchEnv issues a token for runtimeID and returns the bundle's env pair.
func (b *Bridge) launchEnv(runtimeID string) []string {
	return []string{
		"ALCOVE_BRIDGE_HOST=" + b.srv.Endpoint(),
		"ALCOVE_BRIDGE_HOST_TOKEN=" + b.srv.Issue(runtimeID),
	}
}

// Call sends runtimeID's bundle a request (e.g. session.cancel).
func (b *Bridge) Call(ctx context.Context, runtimeID, method string, params, out any) error {
	if v, ok := b.remote.Load(runtimeID); ok {
		return v.(*taskClient).link().Call(ctx, "bridge."+method, params, out)
	}
	a := b.srv.Attachment(runtimeID)
	if a == nil {
		return fmt.Errorf("the bridge of runtime %s is not connected", runtimeID)
	}
	return a.Conn.Call(ctx, method, params, out)
}

// SendNotify sends runtimeID's bundle a notification (e.g. pins.clear).
func (b *Bridge) SendNotify(ctx context.Context, runtimeID, method string, params any) error {
	if v, ok := b.remote.Load(runtimeID); ok {
		return v.(*taskClient).link().Notify(ctx, "bridge."+method, params)
	}
	a := b.srv.Attachment(runtimeID)
	if a == nil {
		return fmt.Errorf("the bridge of runtime %s is not connected", runtimeID)
	}
	return a.Conn.Notify(ctx, method, params)
}

// Endpoint is the address bundles dial.
func (b *Bridge) Endpoint() string { return b.srv.Endpoint() }

// Attached reports whether runtimeID's bundle is connected.
func (b *Bridge) Attached(runtimeID string) bool {
	if v, ok := b.remote.Load(runtimeID); ok {
		return v.(*taskClient).attached.Load() == bundleAttached
	}
	return b.srv.Attachment(runtimeID) != nil
}

const renderHTMLMethod = "task.renderHtml"

func (b *Bridge) bindTaskBrowser(id string, spec LaunchSpec) error {
	if spec.BotMemory.TaskHome == "" || spec.Kind != KindIndex || spec.ReadOnly {
		return nil
	}
	browser, err := taskbrowser.Open(spec.BotMemory.Own, spec.Node, spec.RuntimeModules)
	if err != nil {
		return err
	}
	b.browsers.Store(id, browser)
	return nil
}

func (b *Bridge) revoke(id string) {
	b.srv.Revoke(id)
	if v, ok := b.browsers.LoadAndDelete(id); ok {
		v.(*taskbrowser.Browser).Close()
	}
}

// Only Launch can bind a workspace. The caller cannot select a task, root,
// runtime executable, or browser profile in its request.
func (b *Bridge) renderHTML(ctx context.Context, id string, raw json.RawMessage) (any, error) {
	browser, ok := b.browsers.Load(id)
	if !ok {
		return nil, errors.New("仅隔离任务可以使用任务浏览器")
	}
	var req struct{ Options json.RawMessage }
	if err := json.Unmarshal(raw, &req); err != nil {
		return nil, err
	}
	return browser.(*taskbrowser.Browser).Render(ctx, req.Options)
}

// hostipc.Handler.

func (b *Bridge) OnAttach(a *hostipc.Attachment) {}

func (b *Bridge) Request(ctx context.Context, a *hostipc.Attachment, method string, params json.RawMessage) (any, error) {
	switch method {
	case renderHTMLMethod:
		ctx, done := b.track(ctx, a.Target, requestID(params))
		defer done()
		return b.renderHTML(ctx, a.Target, params)
	case "model.chatgptAccess":
		if b.ChatGPTAccess == nil {
			return nil, errors.New("ChatGPT 登录不可用")
		}
		token, err := b.ChatGPTAccess(a.Target)
		if err != nil {
			return nil, err
		}
		return map[string]string{"access": token}, nil
	case "model.zcodeAccess":
		if b.ZCodeAccess == nil {
			return nil, errors.New("ZCode 登录不可用")
		}
		token, err := b.ZCodeAccess(a.Target)
		if err != nil {
			return nil, err
		}
		return map[string]string{"access": token}, nil
	case "approval.ask":
		var req ApprovalRequest
		if err := json.Unmarshal(params, &req); err != nil {
			return nil, &jsonrpc.Error{Code: jsonrpc.CodeInvalidParams, Message: err.Error()}
		}
		link := ctx
		ctx, done := b.track(ctx, a.Target, req.RequestID)
		defer done()
		var review ReviewResult
		if b.Review != nil {
			review = b.Review(ctx, a.Target, req.SessionID, &req, nil)
		}
		outcome := review.Outcome
		var err error
		if review.By == "" && ctx.Err() == nil {
			outcome, err = b.Answerer.Approve(ctx, a.Target, req)
		}
		if a.Conn == nil && link.Err() != nil {
			// Only this window's connection to the background task is gone.
			// The request is still open there and is asked again: nothing
			// was decided, so nothing is recorded.
			return nil, link.Err()
		}
		if ctx.Err() != nil {
			outcome, err = Cancelled, nil
		}
		if err != nil {
			return nil, err
		}
		if outcome != AllowedOnce && outcome != Rejected && outcome != Cancelled {
			outcome = Rejected
		}
		// No record, no grant (PRD F3): the bundle turns an error into
		// "unavailable", which dsh treats as not allowed.
		rec := map[string]any{"kind": "approval", "runtime": a.Target, "request": req, "outcome": outcome}
		if review.By != "" {
			rec["reviewedBy"] = review.By
		}
		if b.Annotate != nil {
			for k, v := range b.Annotate(a.Target, req.SessionID) {
				rec[k] = v
			}
		}
		if err := b.audit(rec); err != nil {
			return nil, &jsonrpc.Error{Code: jsonrpc.CodeInternal, Message: "cannot record the decision: " + err.Error()}
		}
		if b.OnDecision != nil {
			b.OnDecision(a.Target, rec)
		}
		return map[string]string{"outcome": outcome}, nil
	case "questions.ask":
		var req QuestionRequest
		if err := json.Unmarshal(params, &req); err != nil {
			return nil, &jsonrpc.Error{Code: jsonrpc.CodeInvalidParams, Message: err.Error()}
		}
		ctx, done := b.track(ctx, a.Target, req.RequestID)
		defer done()
		var review ReviewResult
		if b.Review != nil {
			review = b.Review(ctx, a.Target, req.SessionID, nil, &req)
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		answers := review.Answers
		var err error
		if review.By == "" {
			answers, err = b.Answerer.AnswerQuestions(ctx, a.Target, req)
		}
		if err != nil {
			return nil, err
		}
		rec := map[string]any{"kind": "questions", "runtime": a.Target, "request": req, "answers": answers}
		if review.By != "" {
			rec["reviewedBy"] = review.By
		}
		if b.Annotate != nil {
			for k, v := range b.Annotate(a.Target, req.SessionID) {
				rec[k] = v
			}
		}
		if err := b.audit(rec); err != nil {
			return nil, &jsonrpc.Error{Code: jsonrpc.CodeInternal, Message: "cannot record the answers: " + err.Error()}
		}
		return map[string]any{"answers": answers}, nil
	case "pane.open", "file.open", "preview.register":
		if b.Host == nil {
			return hostResult(errors.New("this Alcove has no window for plugins"))
		}
		// A value of the wrong type is the plugin's mistake: say which.
		var p struct {
			URL        *string   `json:"url"`
			Path       *string   `json:"path"`
			Extensions *[]string `json:"extensions"`
		}
		if err := json.Unmarshal(params, &p); err != nil {
			return hostResult(errors.New("url and path must be strings, extensions a list of strings"))
		}
		switch {
		case method == "file.open" && p.Path == nil:
			return hostResult(errors.New("path is required"))
		case method != "file.open" && p.URL == nil:
			return hostResult(errors.New("url is required"))
		case method == "preview.register" && p.Extensions == nil:
			return hostResult(errors.New("extensions is required"))
		}
		switch method {
		case "pane.open":
			return hostResult(b.Host.OpenPane(ctx, a.Target, *p.URL))
		case "file.open":
			return hostResult(b.Host.OpenFile(ctx, a.Target, *p.Path))
		}
		return hostResult(b.Host.RegisterPreview(ctx, a.Target, *p.Extensions, *p.URL))
	case "pins.sync":
		if b.Host == nil {
			return hostResult(errors.New("this Alcove has no window for plugins"))
		}
		var p struct {
			Rev   *int64       `json:"rev"`
			Items *[]SyncedPin `json:"items"`
		}
		if err := json.Unmarshal(params, &p); err != nil || p.Rev == nil || p.Items == nil {
			return hostResult(errors.New("rev must be a number and items a list of pins"))
		}
		return hostResult(b.Host.SyncPins(ctx, a.Target, *p.Rev, *p.Items))
	}
	return nil, &jsonrpc.Error{Code: hostipc.CodeUnsupported, Message: "unsupported: " + method}
}

func (b *Bridge) Notify(a *hostipc.Attachment, method string, params json.RawMessage) {
	if method == "session.live" {
		if b.OnLive != nil {
			b.OnLive(a.Target, Event{Method: method, Params: params})
		}
		return
	}
	if method != "request.cancel" {
		return
	}
	var p struct {
		RequestID string `json:"requestId"`
	}
	if json.Unmarshal(params, &p) != nil || p.RequestID == "" {
		return
	}
	b.mu.Lock()
	pr, ok := b.cancels[p.RequestID]
	if !ok {
		now := time.Now()
		for id, t := range b.early {
			if now.Sub(t) > time.Minute {
				delete(b.early, id)
			}
		}
		b.early[p.RequestID] = now
	}
	b.mu.Unlock()
	if ok {
		pr.cancel()
	}
}

// OnDetach cancels the runtime's open cards, and voids what its plugins
// registered with the window: its process is gone or going.
func (b *Bridge) OnDetach(a *hostipc.Attachment) {
	b.mu.Lock()
	for _, pr := range b.cancels {
		if pr.runtime == a.Target {
			pr.cancel()
		}
	}
	b.mu.Unlock()
	if b.Host != nil {
		b.Host.RuntimeGone(a.Target)
	}
}

type pendingReq struct {
	runtime string
	cancel  context.CancelFunc
	ctx     context.Context // which ask this is: an id may be asked again
}

func (b *Bridge) track(ctx context.Context, runtime, id string) (context.Context, func()) {
	if id == "" {
		id = randomID()
	}
	ctx, cancel := context.WithCancel(ctx)
	b.mu.Lock()
	b.cancels[id] = pendingReq{runtime: runtime, cancel: cancel, ctx: ctx}
	if _, ok := b.early[id]; ok {
		delete(b.early, id)
		cancel() // withdrawn before it got here
	}
	b.mu.Unlock()
	return ctx, func() {
		b.mu.Lock()
		if b.cancels[id].ctx == ctx {
			delete(b.cancels, id)
		}
		b.mu.Unlock()
		cancel()
	}
}

// audit appends rec to AuditLog and syncs it; an error means the record may
// be lost.
func (b *Bridge) audit(rec map[string]any) error {
	if b.AuditLog == "" {
		return nil
	}
	rec["time"] = time.Now().UTC().Format(time.RFC3339Nano)
	line, err := json.Marshal(rec)
	if err != nil {
		return err
	}
	if b.Redact != nil {
		line = redact.Bytes(line, b.Redact)
	}
	b.logMu.Lock()
	defer b.logMu.Unlock()
	if err := os.MkdirAll(filepath.Dir(b.AuditLog), 0o755); err != nil {
		return err
	}
	f, err := os.OpenFile(b.AuditLog, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	if _, err := f.Write(append(line, '\n')); err != nil {
		f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

func randomID() string {
	b := make([]byte, 12)
	rand.Read(b)
	return hex.EncodeToString(b)
}
