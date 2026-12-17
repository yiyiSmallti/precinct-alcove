package app

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/workspace"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/pkg"
	alrt "github.com/yiyiSmallti/precinct-alcove/internal/runtime"
)

// Plugin previews. A plugin that runs in a workspace's runtime (Quire) can
// show its own page in the workspace's pane: it serves the page on
// 127.0.0.1 from the dsh process and reaches the window through the
// bridge's alcoveHost service (runtime.PluginHost):
//
//   - pane.open shows a page of its in the pane;
//   - file.open opens a workspace file with its default application;
//   - preview.register says where files of a kind it declared in
//     alcove.previews are previewed.
//
// A click on such a file (OpenPreview) starts the runtime when needed and
// waits for the registration; the pane then shows the page. While it does,
// the runtime is held (PaneShows): the page's server lives in it.
//
// A registration belongs to one runtime, not to a workspace: the plugin
// registers while the runtime starts, before Alcove has it back from the
// launch, and the registration is void when the runtime's bridge goes.

// DefaultPreviewWait is how long after a runtime became ready a click waits
// for the plugin to register its page.
const DefaultPreviewWait = 20 * time.Second

var (
	// ErrNoPreview says no plugin previews the file in this workspace: open
	// it as before.
	ErrNoPreview = errors.New("no installed plugin previews this file")
	// ErrPreviewNotReady says the plugin that previews the file did not
	// register its page in time.
	ErrPreviewNotReady = errors.New("the plugin that previews this file did not say where its page is")
	// ErrPreviewStopped says the runtime exited while a click waited for
	// the preview.
	ErrPreviewStopped = errors.New("the runtime stopped before the preview was ready")
)

// Pane is the window's part in what plugins ask through alcoveHost.
type Pane interface {
	// OpenPane shows url in the workspace's pane for a plugin. It refuses
	// while the user has taken the pane over.
	OpenPane(ctx context.Context, workspaceID, url string) error
	// OpenFile opens path with its default application.
	OpenFile(ctx context.Context, path string) error
}

// previewState is what runtimes' plugins registered and what panes show.
type previewState struct {
	mu   sync.Mutex
	byRT map[string]*served // by runtime id
	gone map[string]bool    // runtime ids whose bridge already detached
	// panes is the address each workspace's pane shows, by workspace id.
	panes map[string]string
	// pins holds the pending preview annotations per workspace id.
	pins map[string]*workspacePinBucket
	// prior keeps, per workspace id and owner, the revision and
	// acknowledgements of an owner whose emptied bucket another owner took
	// over, so its delayed snapshots cannot resurrect consumed annotations.
	prior    map[string]map[string]*workspacePinBucket
	stageSeq uint64
	ackSeq   uint64
	// changed is closed, and replaced, when byRT changes.
	changed chan struct{}
	// holdMu makes reading the state and holding a runtime one step.
	holdMu sync.Mutex
}

type storedPin struct {
	alrt.SyncedPin
	fileHash string
}

// ackedPin records only a compact digest of a consumed annotation (never raw
// ImageBase64 bytes) until a subsequent snapshot confirms the preview removed it.
type ackedPin struct {
	id           string
	path         string
	where        string
	quote        string
	extra        string
	note         string
	mediaType    string
	imageOmitted string
	imgDigest    string
	gen          uint64
}

type workspacePinBucket struct {
	runtimeID string
	rev       int64
	inFlight  uint64
	items     []storedPin
	acked     map[string]ackedPin
	// seenAck is ackSeq as of the snapshot rev describes: acknowledgements
	// with a later gen were committed after that view, so a repeated or
	// delayed frame of the same rev must not prune them.
	seenAck uint64
}

func pinImageDigest(b64 string) string {
	if b64 == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(b64))
	return hex.EncodeToString(sum[:12])
}

func makeAckedPin(p storedPin, gen uint64) ackedPin {
	return ackedPin{
		id:           p.ID,
		path:         p.Path,
		where:        p.Where,
		quote:        p.Quote,
		extra:        p.Extra,
		note:         p.Note,
		mediaType:    p.MediaType,
		imageOmitted: p.ImageOmitted,
		imgDigest:    pinImageDigest(p.ImageBase64),
		gen:          gen,
	}
}

func matchesAckedPin(p storedPin, a ackedPin) bool {
	return p.ID == a.id &&
		p.Path == a.path &&
		p.Where == a.where &&
		p.Quote == a.quote &&
		p.Extra == a.extra &&
		p.Note == a.note &&
		p.MediaType == a.mediaType &&
		p.ImageOmitted == a.imageOmitted &&
		pinImageDigest(p.ImageBase64) == a.imgDigest
}

func samePinPayload(a, b storedPin) bool {
	return a.ID == b.ID &&
		a.Path == b.Path &&
		a.Where == b.Where &&
		a.Quote == b.Quote &&
		a.Extra == b.Extra &&
		a.Note == b.Note &&
		a.ImageBase64 == b.ImageBase64 &&
		a.MediaType == b.MediaType &&
		a.ImageOmitted == b.ImageOmitted
}

// served is what the plugins of one runtime serve.
type served struct {
	// templates are preview addresses with {path}, by extension.
	templates map[string]string
	// origins are the host:port of every page they gave the window.
	origins map[string]bool
}

func (ps *previewState) of(runtimeID string) *served {
	if ps.byRT == nil {
		ps.byRT = map[string]*served{}
	}
	sv := ps.byRT[runtimeID]
	if sv == nil {
		sv = &served{templates: map[string]string{}, origins: map[string]bool{}}
		ps.byRT[runtimeID] = sv
	}
	return sv
}

// wake tells waiting clicks to look again; call with mu held.
func (ps *previewState) wake() {
	if ps.changed != nil {
		close(ps.changed)
	}
	ps.changed = make(chan struct{})
}

// previewed reports whether an installed plugin of the workspace's profile
// declared ext in alcove.previews.
func (a *App) previewed(w *workspace.Workspace, ext string) bool {
	recs, err := a.Plugins.List()
	if err != nil {
		return false
	}
	for _, r := range recs {
		if pluginEnabled(r, w.OwnerName()) && slices.Contains(r.Previews, ext) {
			return true
		}
	}
	return false
}

// Previews reports whether a plugin previews path in the workspace, without
// starting anything: OpenPreview would not answer ErrNoPreview.
func (a *App) Previews(wsID, path string) bool {
	w, err := a.Workspaces.Find(wsID)
	if err != nil {
		return false
	}
	ext := strings.ToLower(filepath.Ext(path))
	_, inside := relInside(w.Dir, path)
	return ext != "" && inside && a.previewed(w, ext)
}

// OpenPreview is a click on a file of the workspace: it returns the address
// of the page that previews it, starting the workspace's runtime when it is
// not running and waiting until the plugin registered the page, at most
// PreviewWait after the runtime became ready. ErrNoPreview means nothing
// previews the file here (no plugin declared its kind, the plugin is not in
// this workspace's profile, or the file is outside the workspace); any
// other error says why the preview did not start. In both cases the caller
// opens the file with its default application.
func (a *App) OpenPreview(ctx context.Context, wsID, path string) (string, error) {
	w, err := a.Workspaces.Find(wsID)
	if err != nil {
		return "", err
	}
	ext := strings.ToLower(filepath.Ext(path))
	rel, inside := relInside(w.Dir, path)
	if ext == "" || !inside || !a.previewed(w, ext) {
		return "", ErrNoPreview
	}
	tmpl, expect := a.sidecarPreview(w, ext)
	if tmpl != "" {
		return fillPreview(tmpl, w.ID, rel), nil
	}
	for _, info := range a.Runtimes.List() {
		if info.Profile != w.Profile || info.Cwd != w.Dir || info.Worktree != "" {
			continue
		}
		a.preview.mu.Lock()
		if sv := a.preview.byRT[info.ID]; sv != nil {
			tmpl = sv.templates[ext]
		}
		a.preview.mu.Unlock()
		if tmpl != "" && a.ownerLive(info.ID) {
			return fillPreview(tmpl, w.ID, rel), nil
		}
		tmpl = ""
	}
	if expect {
		// The page comes from a plugin's sidecar, which runs anyway: wait for
		// it to register, without starting the workspace's runtime.
		return a.awaitSidecarPreview(ctx, w, ext, rel)
	}
	kind := alrt.KindIndex
	if w.OwnerName() == workspace.Personal {
		kind = a.DefaultRuntimeIn(w.ID)
	}
	p, err := a.OpenWorkspaceRuntime(ctx, wsID, kind)
	if err != nil {
		return "", err
	}
	wait := a.cfg.PreviewWait
	if wait == 0 {
		wait = DefaultPreviewWait
	}
	deadline := p.Started.Add(wait)
	for {
		a.preview.mu.Lock()
		var tmpl string
		if sv := a.preview.byRT[p.ID]; sv != nil {
			tmpl = sv.templates[ext]
		}
		if a.preview.changed == nil {
			a.preview.changed = make(chan struct{})
		}
		changed := a.preview.changed
		a.preview.mu.Unlock()
		if tmpl != "" {
			return fillPreview(tmpl, w.ID, rel), nil
		}
		left := time.Until(deadline)
		if left <= 0 {
			return "", fmt.Errorf("%w within %s of the runtime being ready", ErrPreviewNotReady, wait)
		}
		timer := time.NewTimer(left)
		select {
		case <-changed:
		case <-timer.C:
		case <-p.Exited():
			timer.Stop()
			return "", ErrPreviewStopped
		case <-ctx.Done():
			timer.Stop()
			return "", ctx.Err()
		}
		timer.Stop()
	}
}

// fillPreview fills a preview address template: {path} is the file's path
// inside the workspace, {workspace} the workspace id (a sidecar's page needs
// it for its host calls).
func fillPreview(tmpl, wsID, rel string) string {
	return strings.NewReplacer("{path}", escapeComponent(rel), "{workspace}", escapeComponent(wsID)).Replace(tmpl)
}

// awaitSidecarPreview waits up to PreviewWait for a sidecar to register
// the page for ext.
func (a *App) awaitSidecarPreview(ctx context.Context, w *workspace.Workspace, ext, rel string) (string, error) {
	wait := a.cfg.PreviewWait
	if wait == 0 {
		wait = DefaultPreviewWait
	}
	deadline := time.Now().Add(wait)
	for {
		a.preview.mu.Lock()
		if a.preview.changed == nil {
			a.preview.changed = make(chan struct{})
		}
		changed := a.preview.changed
		a.preview.mu.Unlock()
		if tmpl, _ := a.sidecarPreview(w, ext); tmpl != "" {
			return fillPreview(tmpl, w.ID, rel), nil
		}
		left := time.Until(deadline)
		if left <= 0 {
			return "", fmt.Errorf("%w within %s", ErrPreviewNotReady, wait)
		}
		timer := time.NewTimer(left)
		select {
		case <-changed:
		case <-timer.C:
		case <-ctx.Done():
			timer.Stop()
			return "", ctx.Err()
		}
		timer.Stop()
	}
}

// PaneShows tells Alcove what the workspace's pane shows ("" when it is
// hidden or closed) and reports whether that is a page served from the
// workspace's runtime. While it is, the runtime is held: it does not exit
// idle and a change of model waits, since the page's server would go with
// it. Looking at another workspace does not release it; hiding the pane or
// going to another page does.
func (a *App) PaneShows(wsID, shown string) bool {
	a.preview.holdMu.Lock()
	defer a.preview.holdMu.Unlock()
	a.preview.mu.Lock()
	if a.preview.panes == nil {
		a.preview.panes = map[string]string{}
	}
	if shown == "" {
		delete(a.preview.panes, wsID)
	} else {
		a.preview.panes[wsID] = shown
	}
	a.preview.mu.Unlock()
	w, err := a.Workspaces.Find(wsID)
	if err != nil {
		return false
	}
	u, pageErr := alrt.LoopbackPage(shown)
	held := false
	for _, info := range a.Runtimes.List() {
		if info.Profile != w.Profile || info.Cwd != w.Dir {
			continue
		}
		p := a.Runtimes.Get(info.Key)
		if p == nil || p.ID != info.ID {
			continue
		}
		hold := false
		if pageErr == nil {
			a.preview.mu.Lock()
			sv := a.preview.byRT[p.ID]
			hold = sv != nil && sv.origins[u.Host]
			// Pages an MCP server opened belong to this runtime too: the
			// server is its child and stops with it.
			for owner, sv := range a.preview.byRT {
				if _, ws, ok := splitMCPOwner(owner); ok && ws == wsID && sv.origins[u.Host] && envValue(p.Spec.Env, MCPConfigEnv) != "" {
					hold = true
				}
			}
			a.preview.mu.Unlock()
		}
		p.Hold(hold)
		held = held || hold
	}
	return held
}

// pluginHost is the bridge's PluginHost.
type pluginHost struct{ a *App }

// workspaceOf is the workspace a runtime was opened for.
func (h pluginHost) workspaceOf(runtimeID string) (*workspace.Workspace, error) {
	id := h.a.RuntimeWorkspace(runtimeID)
	if id == "" {
		return nil, errors.New("this runtime has no workspace open in the window")
	}
	return h.a.Workspaces.Find(id)
}

func (h pluginHost) OpenPane(ctx context.Context, runtimeID, raw string) error {
	w, err := h.workspaceOf(runtimeID)
	if err != nil {
		return err
	}
	return h.a.openPane(ctx, runtimeID, w, raw)
}

// openPane shows owner's loopback page in w's pane.
func (a *App) openPane(ctx context.Context, runtimeID string, w *workspace.Workspace, raw string) error {
	h := pluginHost{a}
	u, err := alrt.LoopbackPage(raw)
	if err != nil {
		return err
	}
	if h.a.cfg.Pane == nil {
		return errors.New("this Alcove has no pane")
	}
	// The page is this runtime's from now on: the pane showing it holds
	// the runtime.
	h.a.preview.mu.Lock()
	h.a.preview.of(runtimeID).origins[u.Host] = true
	h.a.preview.mu.Unlock()
	return h.a.cfg.Pane.OpenPane(ctx, w.ID, u.String())
}

func (h pluginHost) OpenFile(ctx context.Context, runtimeID, path string) error {
	w, err := h.workspaceOf(runtimeID)
	if err != nil {
		return err
	}
	return h.a.openFile(ctx, w, path)
}

// openFile opens a regular file inside w with its default application.
func (a *App) openFile(ctx context.Context, w *workspace.Workspace, path string) error {
	h := pluginHost{a}
	if path == "" {
		return errors.New("path is empty")
	}
	abs := filepath.FromSlash(path)
	if !filepath.IsAbs(abs) {
		abs = filepath.Join(w.Dir, abs)
	}
	abs = filepath.Clean(abs)
	// Where the file really is decides: a link inside the workspace to a
	// file outside it is a file outside it.
	real, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return fmt.Errorf("no file %s in the workspace", path)
	}
	root, err := filepath.EvalSymlinks(w.Dir)
	if err != nil {
		return err
	}
	if _, inside := relInside(root, real); !inside {
		return fmt.Errorf("%s is outside the workspace", path)
	}
	if fi, err := os.Stat(real); err != nil || !fi.Mode().IsRegular() {
		return fmt.Errorf("%s is not a file", path)
	}
	if h.a.cfg.Pane == nil {
		return errors.New("this Alcove cannot open files")
	}
	return h.a.cfg.Pane.OpenFile(ctx, abs)
}

func (h pluginHost) RegisterPreview(ctx context.Context, runtimeID string, extensions []string, raw string) error {
	return h.a.registerPreview(runtimeID, "", extensions, raw)
}

// registerPreview records owner's preview page for extensions. plugin, when
// set, is the only plugin whose alcove.previews count (a sidecar registers
// for itself); the bridge speaks for every plugin of its runtime.
func (a *App) registerPreview(runtimeID, plugin string, extensions []string, raw string) error {
	h := pluginHost{a}
	u, err := alrt.LoopbackPage(raw)
	if err != nil {
		return err
	}
	if !strings.Contains(raw, "{path}") {
		return errors.New("the address needs {path} where the file's path inside the workspace goes")
	}
	if len(extensions) == 0 || len(extensions) > 32 {
		return errors.New("extensions must name 1 to 32 file extensions")
	}
	recs, err := h.a.Plugins.List()
	if err != nil {
		return err
	}
	declared := map[string]bool{}
	for _, r := range recs {
		if !r.Incomplete && (plugin == "" || r.Name == plugin) {
			for _, e := range r.Previews {
				declared[e] = true
			}
		}
	}
	for _, e := range extensions {
		if !pkg.ValidPreview(e) {
			return fmt.Errorf("extension %q must look like \".docx\" (lower case, with the dot)", e)
		}
		if !declared[e] {
			return fmt.Errorf("no installed plugin declares %s in alcove.previews of its package.json", e)
		}
	}
	h.a.preview.mu.Lock()
	sv := h.a.preview.of(runtimeID)
	for _, e := range extensions {
		sv.templates[e] = raw
	}
	sv.origins[u.Host] = true
	h.a.preview.wake()
	h.a.preview.mu.Unlock()
	return nil
}

func (h pluginHost) SyncPins(ctx context.Context, runtimeID string, rev int64, items []alrt.SyncedPin) error {
	if ctx.Err() != nil || !h.a.ownerLive(runtimeID) {
		return errors.New("this runtime is no longer connected")
	}
	w, err := h.workspaceOf(runtimeID)
	if err != nil {
		return err
	}
	return h.a.syncPins(ctx, runtimeID, w, rev, items)
}

// syncPins stores owner's annotations of w. owner is a runtime id (the
// bridge) or a plugin owner (pluginOwner, mcpOwner).
func (a *App) syncPins(ctx context.Context, runtimeID string, w *workspace.Workspace, rev int64, items []alrt.SyncedPin) error {
	h := pluginHost{a}
	if len(items) > maxWorkspacePins {
		items = items[:maxWorkspacePins]
	}
	// ownerLive may take the plugin host's lock: never call it under preview.mu.
	if ctx.Err() != nil || !h.a.ownerLive(runtimeID) {
		return errors.New("this runtime is no longer connected")
	}
	h.a.preview.mu.Lock()
	if h.a.preview.gone[runtimeID] {
		h.a.preview.mu.Unlock()
		return errors.New("this runtime is no longer connected")
	}
	entryAckSeq := h.a.preview.ackSeq
	prevHash := map[string]string{}
	prevAcked := map[string]ackedPin{}
	if cur := h.a.preview.ownerBucket(w.ID, runtimeID); cur != nil {
		if rev < cur.rev {
			h.a.preview.mu.Unlock()
			return nil
		}
		for _, p := range cur.items {
			if p.ID != "" && p.fileHash != "" {
				prevHash[p.ID] = p.fileHash
			}
		}
		for id, ap := range cur.acked {
			prevAcked[id] = ap
		}
	}
	h.a.preview.mu.Unlock()

	stored := make([]storedPin, 0, len(items))
	stillPresentAcked := map[string]ackedPin{}
	for _, it := range items {
		if it.Path == "" || it.Where == "" {
			continue
		}
		rel, inside := relInside(w.Dir, it.Path)
		if !inside {
			continue
		}
		if it.ID == "" {
			it.ID = safePinID("")
		}
		it.Path = rel
		if len(it.ImageBase64) > maxPinImageBase64 {
			it.ImageBase64, it.MediaType = "", ""
			if it.ImageOmitted == "" {
				it.ImageOmitted = "单张截图超过传输上限"
			}
		}
		sp := storedPin{SyncedPin: it}
		if ack, ok := prevAcked[sp.ID]; ok && matchesAckedPin(sp, ack) {
			// Retain acknowledgement only while the incoming snapshot still carries the unremoved pin;
			// once a newer snapshot omits it, the acknowledgement is automatically pruned!
			stillPresentAcked[sp.ID] = ack
			continue
		}
		if !it.Moved {
			if prev, ok := prevHash[it.ID]; ok {
				sp.fileHash = prev
			} else if fh, ok := fileVersion(filepath.Join(w.Dir, filepath.FromSlash(rel))); ok {
				sp.fileHash = fh
			} else {
				sp.Moved = true
			}
		}
		stored = append(stored, sp)
	}

	// Revalidate runtime lifecycle and workspace binding before acquiring preview.mu.
	if isRuntimeOwner(runtimeID) {
		h.a.lifeMu.Lock()
		life := h.a.life[runtimeID]
		if life == nil || life.closed || life.ws.ID != w.ID {
			h.a.lifeMu.Unlock()
			return nil
		}
		key := life.key
		h.a.lifeMu.Unlock()
		if h.a.Runtimes != nil {
			if curProc := h.a.Runtimes.Get(key); curProc != nil && curProc.ID != runtimeID {
				return nil
			}
		}
	}
	if ctx.Err() != nil || !h.a.ownerLive(runtimeID) {
		return nil
	}
	// Whether the bucket's current owner is live, decided outside preview.mu.
	var other string
	otherLive := false
	for attempt := 0; ; attempt++ {
		h.a.preview.mu.Lock()
		cur := h.a.preview.pins[w.ID]
		owner := ""
		if cur != nil && cur.runtimeID != runtimeID {
			owner = cur.runtimeID
		}
		if owner == other || attempt == 3 {
			break // preview.mu stays held
		}
		h.a.preview.mu.Unlock()
		other, otherLive = owner, owner != "" && h.a.ownerLive(owner)
	}
	if ctx.Err() != nil || h.a.preview.gone[runtimeID] {
		h.a.preview.mu.Unlock()
		return nil
	}
	if h.a.preview.pins == nil {
		h.a.preview.pins = map[string]*workspacePinBucket{}
	}
	var prevInFlight uint64
	seenAck := entryAckSeq
	if cur := h.a.preview.pins[w.ID]; cur != nil {
		if cur.runtimeID == runtimeID {
			if rev < cur.rev {
				h.a.preview.mu.Unlock()
				return nil
			}
			prevInFlight = cur.inFlight
			// Merge ONLY acknowledgements committed while SyncPins was hashing (ap.gen > entryAckSeq),
			// or, for a repeat of the stored rev, after that rev was first seen (ap.gen > cur.seenAck);
			// acknowledgements older than the view this snapshot describes that have disappeared from
			// items stay pruned!
			if rev == cur.rev {
				seenAck = cur.seenAck
			}
			var concurrentAck bool
			for id, ap := range cur.acked {
				if ap.gen > entryAckSeq || (rev == cur.rev && ap.gen > cur.seenAck) {
					stillPresentAcked[id] = ap
					concurrentAck = true
				}
			}
			if concurrentAck {
				filtered := stored[:0]
				for _, sp := range stored {
					if ack, ok := stillPresentAcked[sp.ID]; ok && matchesAckedPin(sp, ack) {
						continue
					}
					filtered = append(filtered, sp)
				}
				stored = filtered
			}
		} else if !h.a.preview.gone[cur.runtimeID] && (cur.runtimeID != other || otherLive) && (len(cur.items) > 0 || cur.inFlight != 0) {
			// Do not overwrite unsent annotations of another live owner. An
			// owner whose annotations all went out leaves the bucket free:
			// a workspace has its runtime, sidecars and MCP servers taking
			// turns.
			h.a.preview.mu.Unlock()
			if isRuntimeOwner(runtimeID) {
				return nil
			}
			return errors.New("这个工作区还有别处的标注没发出")
		} else {
			if old := h.a.preview.prior[w.ID][runtimeID]; old != nil {
				if rev < old.rev {
					h.a.preview.mu.Unlock()
					return nil
				}
				if rev == old.rev {
					// A repeat of the rev this owner last stored: keep what
					// was acknowledged after that view.
					seenAck = old.seenAck
					for id, ap := range old.acked {
						if ap.gen > old.seenAck {
							stillPresentAcked[id] = ap
						}
					}
					filtered := stored[:0]
					for _, sp := range stored {
						if ack, ok := stillPresentAcked[sp.ID]; ok && matchesAckedPin(sp, ack) {
							continue
						}
						filtered = append(filtered, sp)
					}
					stored = filtered
				}
			}
			// Taking over: remember the previous owner's acknowledgements.
			if h.a.preview.prior == nil {
				h.a.preview.prior = map[string]map[string]*workspacePinBucket{}
			}
			if h.a.preview.prior[w.ID] == nil {
				h.a.preview.prior[w.ID] = map[string]*workspacePinBucket{}
			}
			h.a.preview.prior[w.ID][cur.runtimeID] = &workspacePinBucket{runtimeID: cur.runtimeID, rev: cur.rev, acked: cur.acked, seenAck: cur.seenAck}
		}
	}
	delete(h.a.preview.prior[w.ID], runtimeID)
	h.a.preview.pins[w.ID] = &workspacePinBucket{
		runtimeID: runtimeID,
		rev:       rev,
		inFlight:  prevInFlight,
		items:     stored,
		acked:     stillPresentAcked,
		seenAck:   seenAck,
	}
	h.a.preview.mu.Unlock()
	return nil
}

func (h pluginHost) RuntimeGone(runtimeID string) {
	h.a.preview.mu.Lock()
	if h.a.preview.gone == nil {
		h.a.preview.gone = map[string]bool{}
	}
	h.a.preview.gone[runtimeID] = true
	delete(h.a.preview.byRT, runtimeID)
	for wsID, b := range h.a.preview.pins {
		if b.runtimeID == runtimeID {
			delete(h.a.preview.pins, wsID)
		}
	}
	for _, owners := range h.a.preview.prior {
		delete(owners, runtimeID)
	}
	h.a.preview.wake()
	h.a.preview.mu.Unlock()
}

// ownerBucket is owner's pin state in workspace wsID: its live bucket, or
// what it left when another owner took the bucket over. Call with mu held.
func (ps *previewState) ownerBucket(wsID, owner string) *workspacePinBucket {
	if cur := ps.pins[wsID]; cur != nil && cur.runtimeID == owner {
		return cur
	}
	return ps.prior[wsID][owner]
}

const (
	maxWorkspacePins  = 50
	maxPinPictures    = 8
	maxPinImageBase64 = 12 * 1024 * 1024 // > 8 MB binary in base64
	pinIntroLead      = "用户在文件预览里给这些位置加了标注，和用户这条消息一起处理。"
	pinIntro          = pinIntroLead + "方括号里是 office_read 的 ref；带截图的标注，截图就是用户框选的范围："
)

// IsPinIntroTitle reports whether a runtime-derived session title or message
// starts with the cross-runtime preview annotation preamble.
func IsPinIntroTitle(s string) bool {
	return strings.HasPrefix(strings.TrimSpace(s), pinIntroLead)
}

var pinRegionRe = regexp.MustCompile(` 区域 [\d%,.–-]+$`)

func (a *App) clearWorkspacePins(wsID string) {
	a.preview.mu.Lock()
	delete(a.preview.pins, wsID)
	delete(a.preview.prior, wsID)
	a.preview.mu.Unlock()
}

func fileVersion(abs string) (string, bool) {
	b, err := os.ReadFile(abs)
	if err != nil {
		return "", false
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:12]), true
}

func safePinID(id string) string {
	var b strings.Builder
	for i := 0; i < len(id) && b.Len() < 64; i++ {
		c := id[i]
		if c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '_' {
			b.WriteByte(c)
		}
	}
	if b.Len() > 0 {
		return b.String()
	}
	var rnd [8]byte
	_, _ = rand.Read(rnd[:])
	return hex.EncodeToString(rnd[:])
}

func pinImageExt(mediaType string) (string, bool) {
	switch mediaType {
	case "image/png":
		return ".png", true
	case "image/jpeg":
		return ".jpg", true
	case "image/webp":
		return ".webp", true
	default:
		return "", false
	}
}

// StageWorkspacePins reserves and snapshots the pending preview annotations of
// wsID, writes any cropped pin images into <RunDir>/pins/pin-<seq>-<id>.<ext>
// (0600), and returns commit and abort callbacks. While reserved, concurrent
// submissions in the same workspace do not consume the same annotations a
// second time. Calling commit after PromptText succeeds consumes only items
// whose content still matches the staged snapshot (retaining any edits or new
// pins added while PromptText was in flight) and notifies pins.clear when none
// remain; calling abort releases the reservation and cleans up staged files so
// a retry resends them.
func (a *App) StageWorkspacePins(wsID string) (prefix string, count int, commit func(), abort func()) {
	nop := func() {}
	a.preview.mu.Lock()
	b := a.preview.pins[wsID]
	if b == nil || len(b.items) == 0 || b.inFlight != 0 {
		a.preview.mu.Unlock()
		return "", 0, nop, nop
	}
	a.preview.stageSeq++
	seq := a.preview.stageSeq
	b.inFlight = seq
	items := slices.Clone(b.items)
	rtID := b.runtimeID
	snapRev := b.rev
	a.preview.mu.Unlock()

	w, _ := a.Workspaces.Find(wsID)
	pinsDir := filepath.Join(a.Layout.RunDir(), "pins")
	pictured := 0
	var writtenFiles []string
	stagedByID := make(map[string]storedPin, len(items))
	lines := make([]string, 0, len(items))
	for i, p := range items {
		if p.ID != "" {
			stagedByID[p.ID] = p
		}
		hasImg := p.ImageBase64 != "" && p.MediaType != ""
		where := p.Where
		if hasImg || p.ImageOmitted != "" {
			where = pinRegionRe.ReplaceAllString(where, " 框选区域")
		}
		moved := p.Moved
		if !moved && w != nil && p.fileHash != "" {
			if cur, ok := fileVersion(filepath.Join(w.Dir, filepath.FromSlash(p.Path))); !ok || cur != p.fileHash {
				moved = true
			}
		}
		var imgLine string
		if hasImg {
			ext, ok := pinImageExt(p.MediaType)
			switch {
			case !ok:
				imgLine = "（截图没能附上：不支持的图片格式）"
			case pictured >= maxPinPictures:
				imgLine = fmt.Sprintf("（截图没能附上：一条消息最多带 %d 张截图）", maxPinPictures)
			default:
				raw, err := base64.StdEncoding.DecodeString(p.ImageBase64)
				if err != nil || len(raw) == 0 {
					imgLine = "（截图没能附上：图片数据无效）"
				} else if err := os.MkdirAll(pinsDir, 0o700); err != nil {
					imgLine = "（截图没能附上：" + err.Error() + "）"
				} else {
					outPath := filepath.Join(pinsDir, fmt.Sprintf("pin-%d-%s%s", seq, safePinID(p.ID), ext))
					if err := os.WriteFile(outPath, raw, 0o600); err != nil {
						imgLine = "（截图没能附上：" + err.Error() + "）"
					} else {
						pictured++
						writtenFiles = append(writtenFiles, outPath)
						imgLine = "（框选区域截图：" + outPath + "）"
					}
				}
			}
		} else if p.ImageOmitted != "" {
			imgLine = "（截图没能附上：" + p.ImageOmitted + "）"
		}

		var line strings.Builder
		fmt.Fprintf(&line, "%d. %s · %s", i+1, p.Path, where)
		if p.Quote != "" {
			line.WriteString("「")
			line.WriteString(p.Quote)
			line.WriteString("」")
		}
		if p.Extra != "" {
			line.WriteString("（")
			line.WriteString(p.Extra)
			line.WriteString("）")
		}
		note := strings.ReplaceAll(p.Note, "\n\n", "\n")
		if note == "" {
			note = "（没有写说明）"
		}
		line.WriteString("：")
		line.WriteString(note)
		if moved {
			line.WriteString("\n（标注之后文件又被改过，编号可能已经错位，请按原文找）")
		}
		if imgLine != "" {
			line.WriteByte('\n')
			line.WriteString(imgLine)
		}
		lines = append(lines, line.String())
	}

	var once sync.Once
	commit = func() {
		once.Do(func() {
			var ackItems []map[string]string
			a.preview.mu.Lock()
			if cur := a.preview.pins[wsID]; cur != nil && cur.runtimeID == rtID {
				if cur.inFlight == seq {
					cur.inFlight = 0
				}
				if cur.acked == nil {
					cur.acked = map[string]ackedPin{}
				}
				a.preview.ackSeq++
				ackGen := a.preview.ackSeq
				for id, st := range stagedByID {
					cur.acked[id] = makeAckedPin(st, ackGen)
					ackItems = append(ackItems, map[string]string{
						"id":    st.ID,
						"path":  st.Path,
						"where": st.Where,
						"quote": st.Quote,
						"extra": st.Extra,
						"note":  st.Note,
					})
				}
				if cur.rev == snapRev {
					cur.items = nil
				} else {
					kept := cur.items[:0]
					for _, it := range cur.items {
						staged, ok := stagedByID[it.ID]
						if !ok || !samePinPayload(it, staged) {
							kept = append(kept, it)
						}
					}
					cur.items = kept
				}
			}
			a.preview.mu.Unlock()
			if len(ackItems) > 0 && rtID != "" {
				a.notifyPinsCleared(rtID, wsID, ackItems)
			}
		})
	}

	abort = func() {
		once.Do(func() {
			a.preview.mu.Lock()
			if cur := a.preview.pins[wsID]; cur != nil && cur.inFlight == seq {
				cur.inFlight = 0
			}
			a.preview.mu.Unlock()
			for _, fp := range writtenFiles {
				_ = os.Remove(fp)
			}
		})
	}

	return pinIntro + "\n" + strings.Join(lines, "\n"), len(items), commit, abort
}

// TakeWorkspacePins stages and immediately commits the pending preview
// annotations of wsID. Callers that send a prompt over RPC should prefer
// StageWorkspacePins so a failed send leaves the annotations waiting.
func (a *App) TakeWorkspacePins(wsID string) (prefix string, count int) {
	prefix, count, commit, _ := a.StageWorkspacePins(wsID)
	if count > 0 {
		commit()
	}
	return prefix, count
}

// relInside returns path relative to dir, with forward slashes, when path
// is inside dir. A relative path is taken as inside dir. When the two are
// spelled through different links (/tmp and /private/tmp), where they
// really are decides.
func relInside(dir, path string) (string, bool) {
	if !filepath.IsAbs(path) {
		path = filepath.Join(dir, path)
	}
	if rel, ok := relUnder(dir, path); ok {
		return rel, true
	}
	rd, err1 := filepath.EvalSymlinks(dir)
	rp, err2 := filepath.EvalSymlinks(path)
	if err1 != nil || err2 != nil {
		return "", false
	}
	return relUnder(rd, rp)
}

func relUnder(dir, path string) (string, bool) {
	rel, err := filepath.Rel(dir, path)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return "", false
	}
	return filepath.ToSlash(rel), true
}

// escapeComponent percent-encodes s for any place in an address: every
// byte but letters, digits and - _ . ~ is escaped, so a path with spaces,
// +, #, ? or / reads back whole from a query value or a path segment.
func escapeComponent(s string) string {
	const hex = "0123456789ABCDEF"
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '_' || c == '.' || c == '~' {
			b.WriteByte(c)
			continue
		}
		b.WriteByte('%')
		b.WriteByte(hex[c>>4])
		b.WriteByte(hex[c&15])
	}
	return b.String()
}
