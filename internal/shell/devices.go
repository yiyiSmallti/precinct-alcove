package shell

import (
	"context"
	"encoding/json"
	"fmt"
	"runtime"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/credentials"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/permission"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/personal"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/tasks"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/workspace"
	"github.com/yiyiSmallti/precinct-alcove/internal/mesh"
	"github.com/yiyiSmallti/precinct-alcove/internal/mesh/auth"
	"github.com/yiyiSmallti/precinct-alcove/internal/mesh/relay"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/host"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/sidecar"
	alrt "github.com/yiyiSmallti/precinct-alcove/internal/runtime"
	"github.com/yiyiSmallti/precinct-alcove/internal/runtime/events"
	"github.com/yiyiSmallti/precinct-alcove/internal/screen"
)

// localSnapshot saves the local device's UI state while the window is
// switched to a remote Alcove, so switching back is instant and lossless.
type localSnapshot struct {
	page          string
	curWS         string
	curProj       string
	scratchID     string
	workspaces    []workspace.Workspace
	views         map[string]*wsView
	byRuntime     map[string]string
	index         map[string][]tasks.Task
	creds         []credentials.Credential
	availRuntimes []alrt.ProviderInfo
	soul          personal.Soul
	settings      app.Settings
	installed     []host.Installed
	sidecars      map[string]sidecar.Status
}

// remoteState holds the UI state for multi-device E2EE switching and the
// 设置 › 设备 tab.
type remoteState struct {
	desktopMirror
	switcherOpen bool
	switching    bool
	switchGen    uint64
	local        *localSnapshot

	alerts          []mesh.TaskAlert
	activeID        string
	activeName      string
	goneNotice      string // what the window said when the connection ended
	activeTransport string
	activeRole      string
	activeSafety    string
	activeClient    *mesh.RemoteClient
	activeSnap      *mesh.Snapshot
	remoteRuntimes  []alrt.Info
	transcriptSeen  map[string]bool // wsID\x00taskID already fetched from remote
	// savedQueues preserves queued (and pending immediate) messages per remote
	// device across device switches (deviceID -> wsID+"\x00"+taskID -> msgs).
	savedQueues map[string]map[string][]queuedMsg

	// pendingTaskSession is a notified task to open once the device's
	// snapshot arrives (the click switched to another device first).
	pendingTaskSession string
	pendingTaskDevice  string

	// Inline form to create a workspace on the remote machine.
	newWSOpen  bool
	newWSFocus bool
	newWSName  string
	newWSDir   string
	newWSErr   string

	// Pending focus after creating a workspace and starting a host terminal.
	pendingFocusWS      string
	pendingFocusSession string

	// Settings › 设备 state.
	peers              []mesh.PeerStatus
	pairCode           string
	pairQR             ui.ImageSource
	pairExpires        time.Time
	pairInput          string
	pairBusy           bool
	pairErr            string
	pairMsg            string
	relayInput         string
	relayLoaded        bool
	screenRelay        screenRelayForm
	relayMsg           string
	punchConsent       bool // the consent shown before punching is turned on
	groupConsent       bool // the same consent, asked from「我的其他电脑」
	punchURLInput      string
	punchURLLoaded     bool
	punchMsg           string
	authProvider       string
	authIssuer         string
	authToken          string
	authCode           string
	authEmail          string
	authEmailCode      string
	authEmailSentUntil time.Time
	authEmailSending   bool
	authClientID       string
	authClientSecret   string
	authAgentID        string
	authAdvancedOpen   bool
	authDeviceCode     string
	authDeviceURI      string
	authBusy           bool
	authErr            string
	authMsg            string
	discovered         []relay.PeerPresence
	// The account group through the Alcove service (punch_view.go).
	groupBusy    bool
	groupLoaded  bool
	groupDevices []mesh.GroupDevice
	groupErr     string
	groupMsg     string
	discoverBusy bool
	discoverErr  string

	// macOS remote desktop permissions (屏幕录制 / 辅助功能).
	screenPermLoaded    bool
	screenPermBusy      bool
	screenPerm          mesh.ScreenPermissions
	screenPermErr       string
	screenPermRequested bool
}

func (s *Shell) isRemote() bool {
	return s.remote.activeID != ""
}

// withLocalState runs fn against the local device's workspace/task maps even
// while the window is mirroring a remote device, so local runtime events,
// exits, approvals, and questions are never dropped or applied to remote views.
// Caller must hold s.mu.
func (s *Shell) withLocalState(fn func()) {
	if !s.isRemote() || s.remote.local == nil {
		fn()
		return
	}
	loc := s.remote.local
	s.views, loc.views = loc.views, s.views
	s.workspaces, loc.workspaces = loc.workspaces, s.workspaces
	s.byRuntime, loc.byRuntime = loc.byRuntime, s.byRuntime
	s.index, loc.index = loc.index, s.index
	defer func() {
		s.views, loc.views = loc.views, s.views
		s.workspaces, loc.workspaces = loc.workspaces, s.workspaces
		s.byRuntime, loc.byRuntime = loc.byRuntime, s.byRuntime
		s.index, loc.index = loc.index, s.index
	}()
	fn()
}

// ActiveDeviceID returns "" when controlling the local device, or the active
// remote device's ID.
func (s *Shell) ActiveDeviceID() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.remote.activeID
}

// localDevice is the local installation's name as devices and records
// carry it; localDeviceName is how the window writes it.
func (s *Shell) localDevice() string {
	if s.App != nil && s.App.Identity != nil && s.App.Identity.Device != "" {
		return s.App.Identity.Device
	}
	return tx("本机")
}

// localDeviceName returns the local installation's display name.
func (s *Shell) localDeviceName() string { return deviceTitle(s.localDevice()) }

// deviceTitle is a computer's name as the window writes it.
var deviceTitle = app.DeviceTitle

// refreshPeers reloads the trusted peers list from App.Mesh asynchronously
// so callers holding s.mu (like View) never deadlock when s.Post is nil.
func (s *Shell) refreshPeers() {
	if s.App == nil || s.App.Mesh == nil {
		return
	}
	m := s.App.Mesh
	go func() {
		list, err := m.PeerStatuses()
		if err != nil {
			return
		}
		s.post(func() {
			s.remote.peers = list
			s.peersChanged()
			if !s.remote.relayLoaded {
				s.remote.relayInput = m.RelayAddr()
				s.remote.relayLoaded = true
			}
			if s.remote.authProvider == "" {
				s.remote.authProvider = auth.ProviderEmail
			}
		})
	}()
}

// SwitchToDevice switches the entire Alcove window to mirror deviceID (""
// switches back to the local Alcove). Safe to call outside s.mu.
func (s *Shell) SwitchToDevice(deviceID string) {
	s.mu.Lock()
	s.switchToDeviceLocked(deviceID)
	s.mu.Unlock()
	if s.Post != nil {
		s.Post(func() {})
	}
}

// switchToDeviceLocked switches devices while the caller already holds s.mu
// (such as UI click handlers inside View). A retry in the background
// connects to the device shown already: it leaves what the user has open and
// reads alone, also when it fails, as the window says that it is trying.
func (s *Shell) switchToDeviceLocked(deviceID string, background ...bool) {
	retry := len(background) > 0 && background[0]
	if !retry {
		// A removal still waiting on its undo is carried out on the device it
		// was made on, before the window shows another.
		s.commitUndo()
	}
	gen := s.remote.switchGen + 1
	// A window of a resident host has no device of its own to show (ADR
	// 0017 第 2 期): 本机 is the host.
	if deviceID == "" && s.hostID != "" {
		deviceID = s.hostID
	}
	if deviceID != s.remote.activeID && s.editsHoldDevice() {
		return
	}
	s.remote.switchGen = gen
	if deviceID == "" {
		s.remote.switching = false
		s.restoreLocalLocked()
		s.remote.switcherOpen = false
		return
	}
	if s.remote.activeID == deviceID && clientAlive(s.remote.activeClient) {
		s.remote.switching = false
		s.remote.switcherOpen = false
		return
	}
	if s.App == nil || s.App.Mesh == nil {
		s.notice = tx("多设备模块未初始化")
		return
	}
	s.remote.switching = true
	if !retry {
		s.remote.switcherOpen = false
		s.notice = ""
	}
	failed := func(why string) {
		if s.remote.switchGen != gen {
			return
		}
		s.remote.switching = false
		s.remote.pendingTaskSession, s.remote.pendingTaskDevice = "", ""
		s.retryDesktop()
		if !retry {
			s.notice = why
		}
	}
	m := s.App.Mesh
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		rc, err := m.Connect(ctx, deviceID)
		if err != nil {
			s.post(func() { failed(tx("无法连接到目标设备：") + describe(err)) })
			s.refreshPeers()
			return
		}
		var snap mesh.Snapshot
		if err := rc.Call(ctx, mesh.MethodSnapshot, nil, &snap); err != nil {
			s.post(func() { failed(tx("无法同步目标设备状态：") + describe(err)) })
			return
		}
		s.post(func() {
			if s.remote.switchGen != gen {
				return
			}
			if !clientAlive(rc) {
				// The connection dropped after the snapshot arrived; its
				// disconnect was handled before this result (while another
				// device was active), so mirroring now would leave a dead
				// client that is never reconnected.
				failed(tx("与目标设备的加密连接已断开。"))
				return
			}
			if deviceID != s.remote.activeID && s.editsHoldDevice() {
				failed(s.notice) // typed while it connected
				return
			}
			s.remote.switching = false
			if s.notice != "" && s.notice == s.remote.goneNotice {
				s.notice = ""
			}
			s.applyRemoteSnapshotLocked(rc, &snap)
		})
		s.refreshPeers()
	}()
}

// clientAlive reports whether rc is a connection that has not terminated.
// The mesh closes rc.Done() before it reports the disconnect.
func clientAlive(rc *mesh.RemoteClient) bool {
	if rc == nil {
		return false
	}
	select {
	case <-rc.Done():
		return false
	default:
		return true
	}
}

// retirePromptsLocked drops the remote approvals and questions of views for
// which keep returns false and ends the goroutines waiting for their answers.
func retirePromptsLocked(views map[string]*wsView, keepApproval, keepQuestion func(id string) bool) {
	for _, v := range views {
		kept := v.approvals[:0]
		for _, a := range v.approvals {
			if a.cancel == nil || keepApproval(a.req.RequestID) {
				kept = append(kept, a)
				continue
			}
			closeOnce(a.cancel)
		}
		v.approvals = kept
		keptQ := v.questions[:0]
		for _, q := range v.questions {
			if q.cancel == nil || keepQuestion(q.req.RequestID) {
				keptQ = append(keptQ, q)
				continue
			}
			closeOnce(q.cancel)
		}
		v.questions = keptQ
	}
}

func closeOnce(ch chan struct{}) {
	select {
	case <-ch:
	default:
		close(ch)
	}
}

func never(string) bool { return false }

// saveLocalLocked snapshots the local device's Shell state before entering
// remote control mode (only once per remote session).
func (s *Shell) saveLocalLocked() {
	if s.remote.local != nil {
		return
	}
	s.remote.local = &localSnapshot{
		page:          s.page,
		curWS:         s.curWS,
		curProj:       s.curProj,
		scratchID:     s.scratchID,
		workspaces:    s.workspaces,
		views:         s.views,
		byRuntime:     s.byRuntime,
		index:         s.index,
		creds:         s.creds,
		availRuntimes: s.availRuntimes,
		soul:          s.soul,
		settings:      s.settings,
		installed:     s.plugins,
		sidecars:      s.sidecars,
	}
}

func (s *Shell) saveRemoteQueuesLocked(deviceID string) {
	if deviceID == "" {
		return
	}
	var bucket map[string][]queuedMsg
	for wsID, v := range s.views {
		for tid, tk := range v.tasks {
			var msgs []queuedMsg
			if tk.pendingImmediate != "" {
				msgs = append(msgs, queuedMsg{id: newID()[:8], text: tk.pendingImmediate})
			}
			if len(tk.queued) > 0 {
				msgs = append(msgs, tk.queued...)
			}
			if len(msgs) > 0 {
				if bucket == nil {
					bucket = map[string][]queuedMsg{}
				}
				bucket[wsID+"\x00"+tid] = msgs
			}
		}
	}
	if s.remote.savedQueues == nil {
		if len(bucket) == 0 {
			return
		}
		s.remote.savedQueues = map[string]map[string][]queuedMsg{}
	}
	if len(bucket) == 0 {
		delete(s.remote.savedQueues, deviceID)
	} else {
		s.remote.savedQueues[deviceID] = bucket
	}
}

func (s *Shell) restoreLocalLocked() {
	if s.remote.local == nil {
		s.remote.activeID = ""
		s.remote.activeClient = nil
		s.remote.activeSnap = nil
		return
	}
	s.saveRemoteQueuesLocked(s.remote.activeID)
	loc := s.remote.local
	s.remote.local = nil
	s.remote.offlineDraft = nil
	retirePromptsLocked(s.views, never, never)
	closeHostScreens(s.views)
	endPreviews(s.views)
	s.remote.activeID = ""
	s.remote.activeName = ""
	s.remote.activeTransport = ""
	s.remote.activeRole = ""
	s.remote.activeSafety = ""
	s.remote.activeClient = nil
	s.remote.activeSnap = nil
	s.remote.remoteRuntimes = nil
	s.remote.transcriptSeen = nil
	s.remote.pendingTaskSession, s.remote.pendingTaskDevice = "", ""
	s.remote.newWSOpen = false

	s.page = loc.page
	s.curWS = loc.curWS
	s.curProj = loc.curProj
	s.scratchID = loc.scratchID
	s.workspaces = loc.workspaces
	s.views = loc.views
	s.byRuntime = loc.byRuntime
	s.index = loc.index
	s.creds = loc.creds
	s.availRuntimes = loc.availRuntimes
	s.soul = loc.soul
	s.settings = loc.settings
	s.plugins = loc.installed
	s.sidecars = loc.sidecars
	s.releaseStrayWeb()
}

func (s *Shell) applyRemoteSnapshotLocked(rc *mesh.RemoteClient, snap *mesh.Snapshot) {
	if s.form.chatGPT != nil {
		s.dropForm()
	}
	wasRemote := s.remote.local != nil // s.views are mirrored views, not local ones
	s.saveLocalLocked()

	reconnected := s.remote.activeID == rc.DeviceID && s.remote.activeClient != rc
	seen := s.remote.transcriptSeen
	if reconnected || (s.remote.activeID == rc.DeviceID && s.remote.activeRole != snap.Role) {
		closeHostScreens(s.views)
		s.remote.transcriptSeen = map[string]bool{}
	}
	s.remote.retry = 0
	if s.remote.activeID != rc.DeviceID {
		s.remote.offlineDraft = nil
		s.remote.reconnecting = false
	}
	prevViews := map[string]*wsView{}
	snapWS := map[string]bool{}
	for _, w := range snap.Workspaces {
		snapWS[w.ID] = true
	}
	if s.remote.activeID == rc.DeviceID {
		prevViews = s.views
		if reconnected {
			s.pruneDesktop(snap)
		}
	} else {
		if wasRemote {
			s.saveRemoteQueuesLocked(s.remote.activeID)
		}
		// Switching to a different remote device creates fresh task views, so
		// clear fetched-transcript markers from the previous device.
		s.remote.transcriptSeen = map[string]bool{}
		// The host screens of the views left behind go with them.
		if wasRemote {
			closeHostScreens(s.views)
			endPreviews(s.views)
		}
	}
	// Pending prompts still pending in the new snapshot keep their view
	// state and answer goroutine if they were attached through this same
	// connection; every other mirrored prompt is retired, so refreshing does
	// not leave goroutines waiting for answers that can never come.
	if wasRemote {
		sameClient := s.remote.activeClient == rc && s.remote.activeID == rc.DeviceID
		pendingA, pendingQ := map[string]bool{}, map[string]bool{}
		for _, pa := range snap.PendingApprovals {
			pendingA[pa.Request.RequestID] = true
		}
		for _, pq := range snap.PendingQuestions {
			pendingQ[pq.Request.RequestID] = true
		}
		for id, v := range s.views {
			keep := sameClient && snapWS[id] && prevViews[id] == v
			retirePromptsLocked(map[string]*wsView{id: v},
				func(rid string) bool { return keep && pendingA[rid] },
				func(rid string) bool { return keep && pendingQ[rid] })
		}
	}
	s.remote.alerts = snap.TaskAlerts
	s.remote.activeID = rc.DeviceID
	s.remote.activeName = deviceTitle(snap.Device.DeviceName)
	if s.remote.activeName == "" {
		s.remote.activeName = deviceTitle(rc.DeviceName)
	}
	s.remote.activeTransport = rc.Transport
	if linkedTransport(rc.Transport) {
		s.remote.activeName = rc.DeviceName
	}
	s.remote.activeRole = snap.Role
	s.remote.activeSafety = rc.SafetyNumber
	if s.remote.activeClient != rc {
		s.watchDesktop(rc)
	}
	s.remote.activeClient = rc
	s.remote.activeSnap = snap
	s.remote.remoteRuntimes = snap.RunningRuntimes
	if s.remote.transcriptSeen == nil {
		s.remote.transcriptSeen = map[string]bool{}
	}

	s.scratchID = snap.ScratchID
	// A workspace waiting on its undo stays off the sidebar through a refresh.
	s.workspaces = s.shownWorkspaces(snap.Workspaces)
	s.index = map[string][]tasks.Task{}
	for wsID, list := range snap.Tasks {
		s.index[wsID] = list
	}
	// Views the snapshot no longer has end their previews before they go,
	// except those held below for unsaved files.
	dropped := map[string]*wsView{}
	for id, v := range prevViews {
		if snapWS[id] || v == nil || v.unsavedFiles() > 0 {
			continue
		}
		dropped[id] = v
	}
	endPreviews(dropped)
	if rc.DeviceID == s.hostID && s.App != nil {
		s.keepPRWatchesSnapshot(snap)
	}
	s.views = map[string]*wsView{}
	s.byRuntime = map[string]string{}
	for _, w := range snap.Workspaces {
		v := prevViews[w.ID]
		if v == nil {
			v = &wsView{ws: w, tasks: map[string]*taskView{}}
		} else {
			v.ws = w
		}
		for _, tk := range snap.Tasks[w.ID] {
			if v.tasks[tk.ID] == nil {
				v.tasks[tk.ID] = &taskView{meta: tk, session: events.NewSession(tk.ID), open: map[string]bool{}}
			} else {
				v.tasks[tk.ID].meta = tk
			}
			if bucket := s.remote.savedQueues[rc.DeviceID]; bucket != nil {
				qkey := w.ID + "\x00" + tk.ID
				if saved := bucket[qkey]; len(saved) > 0 {
					if len(v.tasks[tk.ID].queued) == 0 {
						v.tasks[tk.ID].queued = saved
					}
					delete(bucket, qkey)
				}
			}
		}
		// A session this window just opened on the device is the one shown.
		if v.pendingCurrent != "" && v.tasks[v.pendingCurrent] != nil {
			if v.pendingDraft != "" {
				nt := v.tasks[v.pendingCurrent]
				setDraft(&nt.input, joinDraft(nt.input, v.pendingDraft))
			}
			v.current, v.pendingCurrent, v.pendingDraft = v.pendingCurrent, "", ""
		}
		if s.remote.pendingFocusWS == w.ID && s.remote.pendingFocusSession != "" && v.tasks[s.remote.pendingFocusSession] != nil {
			v.current = s.remote.pendingFocusSession
			s.remote.pendingFocusWS, s.remote.pendingFocusSession = "", ""
			s.focus(w.ID)
		}
		s.views[w.ID] = v
	}
	// A workspace that left the snapshot while a file in it has unsaved
	// changes stays open with its notice; it goes once saved or discarded.
	for id, v := range prevViews {
		if _, ok := s.views[id]; ok || v == nil || v.unsavedFiles() == 0 {
			continue
		}
		s.views[id] = v
		s.unsavedHoldWorkspace(v)
		listed := false
		for _, w := range s.workspaces {
			if w.ID == id {
				listed = true
				break
			}
		}
		if !listed {
			s.workspaces = append(s.workspaces, v.ws)
		}
	}

	for _, pa := range snap.PendingApprovals {
		s.attachRemoteApprovalLocked(pa)
	}
	for _, pq := range snap.PendingQuestions {
		s.attachRemoteQuestionLocked(pq)
	}

	if sess := s.remote.pendingTaskSession; sess != "" {
		dev := s.remote.pendingTaskDevice
		if dev != "" && dev != rc.DeviceID {
			// The window went to another device; the click is stale.
			s.remote.pendingTaskSession, s.remote.pendingTaskDevice = "", ""
		} else if wsID := func() string {
			for wsID, list := range snap.Tasks {
				for _, tk := range list {
					if tk.ID == sess {
						return wsID
					}
				}
			}
			return ""
		}(); wsID != "" && s.views[wsID] != nil && s.views[wsID].tasks[sess] != nil {
			s.remote.pendingTaskSession, s.remote.pendingTaskDevice = "", ""
			s.openTaskSessionLocked(sess)
		}
	}
	// Terminal waits the shown device reports (host sessions included).
	waits := map[string]string{}
	for _, ts := range snap.TerminalSessions {
		if ts.NeedsTerminal {
			waits[ts.WorkspaceID+"\x00"+ts.SessionID] = ts.Why
		}
	}
	for wsID, v := range s.views {
		for id, tk := range v.tasks {
			tk.remoteWait = waits[wsID+"\x00"+id]
		}
	}
	s.creds = snap.Credentials
	s.availRuntimes = snap.AvailableRuntimes
	s.soul = snap.Soul
	var st app.Settings
	if len(snap.Settings) > 0 && json.Unmarshal(snap.Settings, &st) == nil {
		s.settings = st
	}
	if reconnected {
		s.resumeDesktop(snap, seen)
	}
	s.plugins = make([]host.Installed, 0, len(snap.Plugins))
	s.sidecars = map[string]sidecar.Status{}
	for _, p := range snap.Plugins {
		s.plugins = append(s.plugins, p.Installed)
		s.sidecars[p.Installed.Name] = p.Status
	}

	if s.curWS == "" || s.views[s.curWS] == nil {
		if s.scratchID != "" && s.views[s.scratchID] != nil {
			s.curWS = s.scratchID
			s.page = pageWS + s.scratchID
		} else if len(s.workspaces) > 0 {
			s.curWS = s.workspaces[0].ID
			s.page = pageWS + s.workspaces[0].ID
		} else {
			s.page = pageWS
		}
	}
	s.releaseStrayWeb()
}

func (s *Shell) attachRemoteApprovalLocked(pa mesh.PendingApproval) {
	v := s.views[pa.WorkspaceID]
	if v == nil {
		for _, cand := range s.views {
			v = cand
			break
		}
	}
	if v == nil {
		return
	}
	for _, existing := range v.approvals {
		if existing.req.RequestID == pa.Request.RequestID {
			return
		}
	}
	a := &approval{
		runtimeID: pa.RuntimeID,
		req:       pa.Request,
		answer:    make(chan string, 1),
		cancel:    make(chan struct{}),
	}
	v.approvals = append(v.approvals, a)
	rc := s.remote.activeClient
	reqID := pa.Request.RequestID
	go func() {
		// The slip left when the user answered; if the device does not take
		// the answer it comes back, to be answered again.
		for {
			var outcome string
			select {
			case outcome = <-a.answer:
			case <-a.cancel:
				return
			}
			if rc == nil {
				return
			}
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			err := rc.Call(ctx, mesh.MethodApprovalAnswer, mesh.ApprovalAnswerRequest{
				RequestID: reqID,
				Outcome:   outcome,
			}, nil)
			cancel()
			if err == nil {
				return
			}
			s.post(func() {
				a.answered = false
				s.notice = tx("远程审批提交失败：") + describe(err)
			})
		}
	}()
}

func (s *Shell) attachRemoteQuestionLocked(pq mesh.PendingQuestion) {
	v := s.views[pq.WorkspaceID]
	if v == nil {
		for _, cand := range s.views {
			v = cand
			break
		}
	}
	if v == nil {
		return
	}
	for _, existing := range v.questions {
		if existing.req.RequestID == pq.Request.RequestID {
			return
		}
	}
	q := &question{
		runtimeID: pq.RuntimeID,
		req:       pq.Request,
		choice:    make([]int, len(pq.Request.Questions)),
		multi:     make([][]bool, len(pq.Request.Questions)),
		custom:    make([]string, len(pq.Request.Questions)),
		answer:    make(chan []alrt.Answer, 1),
		cancel:    make(chan struct{}),
	}
	for i, qq := range pq.Request.Questions {
		q.multi[i] = make([]bool, len(qq.Options))
	}
	v.questions = append(v.questions, q)
	rc := s.remote.activeClient
	reqID := pq.Request.RequestID
	go func() {
		for {
			select {
			case answers := <-q.answer:
				if rc == nil {
					return
				}
				ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
				err := rc.Call(ctx, mesh.MethodQuestionAnswer, mesh.QuestionAnswerRequest{
					RequestID: reqID,
					Answers:   answers,
				}, nil)
				cancel()
				if err == nil {
					return
				}
				s.post(func() {
					q.answered = false
					s.notice = tx("远程回答提交失败：") + describe(err)
				})
			case <-q.cancel:
				return
			}
		}
	}()
}

// OnMeshNotification handles live push notifications from the currently
// mirrored remote Alcove.
func (s *Shell) OnMeshNotification(n mesh.RemoteNotification) {
	s.post(func() {
		// The resident host's plugin UI counts whatever device is shown,
		// from the moment the window attached.
		if n.Method == mesh.NotifyUI {
			var p mesh.UIPush
			if n.DeviceID == s.hostID && json.Unmarshal(n.Params, &p) == nil {
				s.applyHostUI(p)
			}
			return
		}
		if s.remote.activeID != n.DeviceID {
			return
		}
		switch n.Method {
		case mesh.NotifyTerminalFrame:
			var p mesh.TerminalFramePush
			if json.Unmarshal(n.Params, &p) != nil {
				return
			}
			if v := s.views[p.WorkspaceID]; v != nil {
				if tk := v.tasks[p.SessionID]; tk != nil && tk.hostScreen != nil {
					s.hostFramePush(tk.hostScreen, p)
				}
			}
			return
		case mesh.NotifyTerminalUpdate:
			// A terminal session the shown device runs (the resident host's):
			// its conversation as it grows.
			var p mesh.TerminalUpdatePush
			if json.Unmarshal(n.Params, &p) != nil {
				return
			}
			if v := s.views[p.WorkspaceID]; v != nil {
				if tk := v.tasks[p.SessionID]; tk != nil {
					if p.Info.NeedsTerminal {
						tk.remoteWait = p.Info.Why
					} else {
						tk.remoteWait = ""
					}
					if p.Snapshot != nil {
						tk.session.RestoreLive(*p.Snapshot)
					}
					// The program ended: the task offers 继续. It runs again
					// (resumed from another window): its screen is the new one's.
					if tk.meta.Terminal != nil && !p.Info.Alive {
						tk.meta.Terminal.Exited = true
					} else if tk.meta.Terminal != nil && tk.meta.Terminal.Exited {
						tk.meta.Terminal.Exited = false
						if tk.hostScreen != nil {
							tk.hostScreen.close()
							tk.hostScreen = nil
						}
					}
					// The host's program waits on its own dialog: show its screen.
					if p.Info.NeedsTerminal && strings.Contains(p.Info.Why, "终端") {
						tk.hostScreenOn = true
					}
				}
			}
			return
		case mesh.NotifyEvent:
			var p mesh.EventPush
			if json.Unmarshal(n.Params, &p) != nil {
				return
			}
			v := s.views[p.WorkspaceID]
			if v == nil {
				return
			}
			sid := events.SessionOf(p.Event.Params)
			tk := v.tasks[sid]
			if tk == nil && !taskSession(sid) {
				// Route subagent.started / subagent.finished and child-session
				// progress into the parent task that spawned the subagent.
				applied := false
				for _, cand := range v.tasks {
					if cand.mirror.take(p.N, n) && !applied {
						applied = cand.session.Apply(p.Event.Method, p.Event.Params)
					}
				}
				return
			}
			if sid == "" {
				return
			}
			if tk == nil {
				tk = &taskView{
					meta:    tasks.Task{ID: sid, CreatedAt: time.Now().UTC(), UpdatedAt: time.Now().UTC()},
					session: events.NewSession(sid),
					open:    map[string]bool{},
				}
				v.tasks[sid] = tk
			}
			if !tk.mirror.take(p.N, n) {
				return
			}
			wasRunning := tk.session.Running()
			prevEntries := len(tk.session.Entries)
			tk.starting = false
			tk.applyRuntimeEvent(p.RuntimeID, p.Event)
			tk.clearSteeredEntries(prevEntries)
			var dispatchNext string
			if wasRunning && !tk.session.Running() {
				dispatchNext = tk.nextQueuedOnIdle()
				if tk.mirror.behind {
					s.readBehind(p.WorkspaceID, tk)
				}
			}
			if tk.session.Title != "" && tk.meta.Title != tk.session.Title {
				tk.meta.Title = tk.session.Title
			}
			if dispatchNext != "" {
				s.remoteSend(v, tk, dispatchNext, "", true)
			}

		case mesh.NotifyApprovalNew:
			var pa mesh.PendingApproval
			if json.Unmarshal(n.Params, &pa) == nil {
				s.attachRemoteApprovalLocked(pa)
			}

		case mesh.NotifyApprovalResolved:
			var r mesh.ResolvedPush
			if json.Unmarshal(n.Params, &r) == nil {
				for _, v := range s.views {
					for i, a := range v.approvals {
						if a.req.RequestID == r.RequestID {
							if a.cancel != nil {
								closeOnce(a.cancel)
							}
							v.approvals = append(v.approvals[:i], v.approvals[i+1:]...)
							break
						}
					}
				}
			}

		case mesh.NotifyQuestionNew:
			var pq mesh.PendingQuestion
			if json.Unmarshal(n.Params, &pq) == nil {
				s.attachRemoteQuestionLocked(pq)
			}

		case mesh.NotifyQuestionResolved:
			var r mesh.ResolvedPush
			if json.Unmarshal(n.Params, &r) == nil {
				for _, v := range s.views {
					for i, q := range v.questions {
						if q.req.RequestID == r.RequestID {
							closeOnce(q.cancel)
							v.questions = append(v.questions[:i], v.questions[i+1:]...)
							break
						}
					}
				}
			}

		case mesh.NotifyRuntimeExit:
			var p mesh.RuntimeExitPush
			if json.Unmarshal(n.Params, &p) == nil {
				exitedKind := alrt.NormalizeKind(p.Key.Kind)
				for _, v := range s.views {
					if v.ws.Profile != p.Key.Profile && v.runtimeID != p.RuntimeID {
						continue
					}
					if v.runtimeID == p.RuntimeID {
						v.runtimeID = ""
					}
					for _, tk := range v.tasks {
						fresh := tk.mirror.take(p.N, n)
						if tk.runtimeID != p.RuntimeID && !(tk.runtimeID == "" && tk.meta.RuntimeKind() == exitedKind) {
							continue
						}
						if fresh {
							tk.runtimeExited(p.Error)
						}
					}
				}
			}
			s.refreshActiveRemote()

		case mesh.NotifyTaskAlert:
			var alert mesh.TaskAlert
			if json.Unmarshal(n.Params, &alert) == nil {
				for _, old := range s.remote.alerts {
					if old.ID == alert.ID {
						return
					}
				}
				s.remote.alerts = append([]mesh.TaskAlert{alert}, s.remote.alerts...)
				if len(s.remote.alerts) > 50 {
					s.remote.alerts = s.remote.alerts[:50]
				}
				s.showTaskAlertFrom(alert, n.DeviceID)
			}
		case mesh.NotifyStateChanged:
			s.refreshActiveRemote()
		}
	})
}

// OnMeshPeerConnected updates live status when an E2EE peer connects or drops.
func (s *Shell) OnMeshPeerConnected(deviceID, transport string, connected bool) {
	if transport == mesh.TransportLocal && !connected && s.AttachHost != nil {
		go s.reattachHost()
	}
	s.post(func() {
		rc := s.remote.activeClient
		if s.remote.activeID == deviceID && !connected && rc != nil && (rc.Done() == nil || !clientAlive(rc)) {
			s.desktopGone(rc)
		}
	})
	s.refreshPeers()
}

// UseHost makes this window a client of the resident host: attach connects
// to it and gives its device id, again after it restarted; the window shows
// it and treats it as 本机 (ADR 0017 第 2 期).
func (s *Shell) UseHost(attach func(context.Context) (string, error)) error {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	id, err := attach(ctx)
	if err != nil {
		// The host may be restarting: keep trying.
		s.mu.Lock()
		s.AttachHost = attach
		s.mu.Unlock()
		go s.reattachHost()
		return err
	}
	s.mu.Lock()
	s.AttachHost = attach
	s.mu.Unlock()
	s.attached(id)
	return nil
}

// attached shows the resident host id the window just connected to: its
// plugins take the window's plugin calls, and their UI shows.
func (s *Shell) attached(id string) {
	s.mu.Lock()
	s.hostID = id
	if s.sidecarCalls == nil {
		s.sidecarCalls = hostCalls{s}
	}
	s.mu.Unlock()
	go s.loadHostUI(id)
	s.SwitchToDevice(id)
}

// applyHostUI shows a change of the resident host's plugin UI as this
// window's own (ADR 0017 第 2 期). The caller holds s.mu (post).
func (s *Shell) applyHostUI(p mesh.UIPush) {
	if s.hostID == "" {
		return
	}
	if s.hostContribs == nil {
		s.hostContribs, s.hostUISeq = map[string]bool{}, map[string]int64{}
	}
	key := p.Plugin + "#" + p.ID
	if p.Contribution != nil {
		key = p.Plugin + "#" + p.Contribution.ID
	}
	// A restarted host counts afresh.
	if p.Epoch != "" && p.Epoch != s.hostUIEpoch {
		s.hostUIEpoch, s.hostUISeq = p.Epoch, map[string]int64{}
	}
	// Older than what this element already shows (a list read before a push).
	if p.Seq != 0 && p.Seq <= s.hostUISeq[key] {
		return
	}
	// An update of an element not shown yet is carried by the registration
	// still to come (the list holds the updated object): it moves no seq.
	if _, shown := s.contribs[key]; p.Op == "update" && !shown {
		return
	}
	s.hostUISeq[key] = p.Seq
	switch p.Op {
	case "register":
		if p.Contribution != nil {
			s.hostContribs[p.Plugin+"#"+p.Contribution.ID] = true
			s.registerLocked(p.Plugin, sidecar.Contribution{ID: p.Contribution.ID, Type: p.Contribution.Type, Raw: p.Contribution.Raw})
		}
	case "update":
		s.updateLocked(p.Plugin, p.ID, p.Data)
	case "unregister":
		delete(s.hostContribs, p.Plugin+"#"+p.ID)
		s.unregisterLocked(p.Plugin, p.ID)
	}
}

// loadHostUI reads the resident host's whole plugin UI once attached.
func (s *Shell) loadHostUI(id string) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	rc, err := s.App.Mesh.Connect(ctx, id)
	if err != nil {
		return
	}
	var list mesh.UIList
	if rc.Call(ctx, mesh.MethodUIList, nil, &list) != nil {
		return
	}
	s.post(func() {
		if list.Epoch != s.hostUIEpoch {
			s.hostUIEpoch, s.hostUISeq = list.Epoch, map[string]int64{}
		}
		// What the host no longer has goes (it may have restarted meanwhile),
		// unless a push newer than the list brought it.
		now := map[string]bool{}
		for _, p := range list.Items {
			if p.Contribution != nil {
				now[p.Plugin+"#"+p.Contribution.ID] = true
			}
		}
		for key := range s.hostContribs {
			if !now[key] && s.hostUISeq[key] <= list.Seq {
				plugin, id, _ := strings.Cut(key, "#")
				delete(s.hostContribs, key)
				s.unregisterLocked(plugin, id)
			}
		}
		for _, p := range list.Items {
			s.applyHostUI(p)
		}
	})
}

// HostID is the resident host this window shows, "" when none.
func (s *Shell) HostID() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.hostID
}

// reattachHost connects again to a resident host whose connection ended
// (it restarted, say), trying every two seconds until it answers.
func (s *Shell) reattachHost() {
	for {
		time.Sleep(2 * time.Second)
		s.mu.Lock()
		attach := s.AttachHost
		s.mu.Unlock()
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		id, err := attach(ctx)
		cancel()
		if err == nil {
			s.attached(id)
			return
		}
	}
}

func (s *Shell) refreshActiveRemote() { s.refreshRemoteAndFocus("") }

func (s *Shell) refreshRemoteAndFocus(id string) {
	rc := s.remote.activeClient
	if rc == nil {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		var snap mesh.Snapshot
		if err := rc.Call(ctx, mesh.MethodSnapshot, nil, &snap); err != nil {
			return
		}
		s.post(func() {
			// Only refresh through the connection that is still the active
			// one: a disconnect handled meanwhile cleared activeClient and
			// must not be undone with the dead client.
			if s.remote.activeID == rc.DeviceID && s.remote.activeClient == rc && clientAlive(rc) {
				s.applyRemoteSnapshotLocked(rc, &snap)
				if id != "" {
					s.openPersonalWorkspace(id)
				}
			}
		})
	}()
}

// fetchRemoteTranscript lazily loads a remote task's transcript when opened.
func (s *Shell) fetchRemoteTranscript(wsID, taskID string) {
	if !s.isRemote() || s.remote.activeClient == nil {
		return
	}
	key := wsID + "\x00" + taskID
	if s.remote.transcriptSeen[key] {
		return
	}
	s.remote.transcriptSeen[key] = true
	task := func() *taskView {
		if v := s.views[wsID]; v != nil {
			return v.tasks[taskID]
		}
		return nil
	}
	if tk := task(); tk != nil {
		tk.mirror.loading, tk.mirror.pending = true, nil
	}
	rc := s.remote.activeClient
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		// A linked host that predates TranscriptRequest.Live answers with
		// HostTranscript, whose Running says whether the turn goes on.
		var raw struct {
			mesh.TranscriptResponse
			Running bool `json:"running,omitempty"`
		}
		err := rc.Call(ctx, mesh.MethodTranscriptGet, mesh.TranscriptRequest{WorkspaceID: wsID, TaskID: taskID, Live: true}, &raw)
		s.post(func() {
			if s.remote.activeID != rc.DeviceID || s.remote.activeClient != rc {
				return
			}
			if err != nil {
				delete(s.remote.transcriptSeen, key)
				if tk := task(); tk != nil {
					s.transcriptFailed(wsID, tk)
				}
				return
			}
			resp := raw.TranscriptResponse
			if raw.Running && resp.Status == "" {
				resp.Status = "running"
			}
			if tk := task(); tk != nil {
				s.restoreRemoteTranscript(s.views[wsID], tk, key, resp)
			}
		})
	}()
}

// remoteSend sends a prompt to a remote workspace/task over E2EE.
func (s *Shell) remoteSend(v *wsView, t *taskView, text, mode string, restoreOnErr bool) {
	restore := func() {
		if restoreOnErr && t != nil {
			t.prependQueued(text)
		}
	}
	rc := s.remote.activeClient
	if rc == nil && s.remote.activeRole == mesh.RoleFull && s.remote.activeSnap != nil {
		s.queueOffline(v, t, text, mode, restoreOnErr)
		return
	}
	if rc == nil {
		s.notice = tx("远程连接已断开")
		if t != nil && mode == "steer" {
			t.dropSteering(text)
		}
		restore()
		return
	}
	if s.remote.activeRole == mesh.RoleReadOnly {
		s.notice = tx("当前对「") + s.remote.activeName + tx("」仅有只读权限")
		if t != nil && mode == "steer" {
			t.dropSteering(text)
		}
		restore()
		return
	}
	wsID := v.ws.ID
	sid := ""
	rtKind := v.draftRuntime
	steerWhileRunning := t != nil && mode == "steer" && t.session.Running()
	if t != nil {
		sid = t.meta.ID
		rtKind = t.meta.RuntimeKind()
		if !steerWhileRunning {
			t.startTurn(s.nowT())
		}
		t.err = ""
	} else {
		v.err = ""
		if rtKind == "" {
			rtKind = s.settings.ProjectRuntime(v.ws.ID)
		}
		if !s.isRuntimeReady(rtKind) {
			v.err = s.runtimeTitle(rtKind) + tx(" 运行时未安装或未就绪，请安装该运行时或显式选择其它运行时。")
			return
		}
	}
	if t != nil && rtKind == "dsh" && s.legacyDSHState() != legacyReady {
		if !steerWhileRunning {
			t.starting = false
		}
		if mode == "steer" {
			t.dropSteering(text)
		}
		t.err = s.legacyDSHMessage()
		restore()
		return
	}
	// A new task takes the mode its draft's chip shows, sent as it is:
	// 工作区内放行 included, for an empty one is the other device's
	// default. A task has its own there.
	perm, metaPerm := "", ""
	if t == nil {
		perm = s.taskPermission(v, nil)
		if metaPerm = perm; metaPerm == permission.Workspace {
			metaPerm = ""
		}
	}
	epoch := ""
	if s.remote.activeSnap != nil {
		epoch = s.remote.activeSnap.DesktopEpoch
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		var resp mesh.TaskSendResponse
		err := s.callDesktopPrompt(ctx, rc, epoch, mesh.TaskSendRequest{
			WorkspaceID: wsID,
			SessionID:   sid,
			Text:        text,
			RuntimeKind: rtKind,
			Mode:        mode,
			Permission:  perm,
		}, &resp)
		s.post(func() {
			if s.remote.activeID != rc.DeviceID || s.views[wsID] != v {
				return
			}
			if err != nil {
				if t != nil {
					if !steerWhileRunning {
						t.starting = false
					} else {
						t.dropSteering(text)
					}
					t.err = describe(err)
					restore()
					if !restoreOnErr && t.input == "" {
						setDraft(&t.input, text)
					}
				} else {
					if v.draft == "" {
						setDraft(&v.draft, text)
					}
					v.err = describe(err)
				}
				return
			}
			if rv := s.views[wsID]; rv != nil {
				tk := rv.tasks[resp.SessionID]
				if tk == nil {
					now := time.Now().UTC()
					tk = &taskView{
						meta:    tasks.Task{ID: resp.SessionID, Title: titleFrom(text), Runtime: rtKind, Permission: metaPerm, CreatedAt: now, UpdatedAt: now},
						session: events.NewSession(resp.SessionID),
						open:    map[string]bool{},
					}
					rv.tasks[resp.SessionID] = tk
					s.index[wsID] = append([]tasks.Task{tk.meta}, s.index[wsID]...)
				}
				if !steerWhileRunning {
					tk.starting = false
				}
				if t == nil {
					rv.current = resp.SessionID
					if rv.draft == "" || rv.draft == text {
						setDraft(&rv.draft, "")
						rv.draftPermission = ""
					}
				}
			}
		})
	}()
}

func (s *Shell) remoteCreateWorkspace(name, dir string, focus bool) {
	rc := s.remote.activeClient
	if rc == nil {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		var w workspace.Workspace
		err := rc.Call(ctx, mesh.MethodWorkspaceCreate, mesh.WorkspaceCreateRequest{Name: name, Dir: dir}, &w)
		s.post(func() {
			if s.remote.activeClient != rc {
				return
			}
			if err != nil && !s.remote.newWSOpen {
				s.notice = tx("无法添加项目：") + describe(err)
				return
			}

			if err != nil {
				s.remote.newWSErr = describe(err)
				return
			}
			s.remote.newWSOpen = false
			s.remote.newWSName = ""
			s.remote.newWSDir = ""
			s.remote.newWSErr = ""
			if focus {
				s.refreshRemoteAndFocus(w.ID)
			} else {
				s.refreshActiveRemote()
			}
		})
	}()
}

func (s *Shell) activeDeviceLabel() string {
	if s.isRemote() && s.remote.activeName != "" {
		return s.remote.activeName
	}
	return s.localDeviceName()
}

// deviceSwitcher renders the compact device selector at the foot of the
// sidebar, letting the user switch between the local Alcove and any paired
// remote Alcove; deviceMenu, drawn above it, lists them.
func (s *Shell) deviceSwitcher(c *ui.Context, pal *palette) {
	t := c.Theme()
	currentName := s.activeDeviceLabel()
	statusColor := pal.running
	subtitle := tx("本机")
	if s.isRemote() && !s.showsHost() {
		subtitle = tx("远程 · E2EE · ") + transportLabel(s.remote.activeTransport)
		if linkedTransport(s.remote.activeTransport) {
			subtitle = transportLabel(s.remote.activeTransport)
		}
		if s.remote.activeClient == nil {
			subtitle = tx("远程 · 正在重连…")
			statusColor = pal.waiting
		}
	}

	b := ui.Row(c).Key("device-switcher").Grow(1).MinWidth(0).Height(36).Padding(0, 8).Gap(8).AlignItems(ui.Center).Radius(radL).Cursor(ui.CursorPointer).Focusable().Label(tx("切换设备")).Transition(fade)
	if b.Hovered() {
		b.Background(pal.hover)
	}
	b.Children(func() {
		ui.Box(c).Size(8, 8).Radius(4).Background(statusColor).Shrink(0)
		ui.Column(c).Grow(1).MinWidth(0).Gap(1).Children(func() {
			ui.Text(c, currentName).FontSize(12.5).FontWeight(600).SingleLine().Ellipsis("…")
			ui.Text(c, subtitle).FontSize(10.5).TextColor(t.TextMuted).SingleLine()
		})
		if s.remote.switching {
			ui.Spinner(c)
		} else {
			rot := float32(180)
			if s.remote.switcherOpen {
				rot = 0
			}
			ui.Icon(c, icChevron).Size(12, 12).Rotate(rot).TextColor(t.TextMuted).Shrink(0)
		}
	})
	if b.Clicked() {
		s.remote.switcherOpen = !s.remote.switcherOpen
		if s.remote.switcherOpen {
			s.refreshPeers()
		}
	}
	s.deviceMenu(c, pal, b)
}

// Float above the switcher without taking height from the task list.
func (s *Shell) deviceMenu(c *ui.Context, pal *palette, anchor ui.Element) {
	t := c.Theme()
	ui.PopoverBase(c, anchor, &s.remote.switcherOpen, func(panel ui.Element) {
		floatSurface(c, pal, panel.Width(s.sidebarWidth()-16).Margin(8, 0, 0).Padding(4).Gap(2))
		ui.Scroll(c).MaxHeight(196).Shrink(1).MinHeight(0).Children(func() {
			ui.Column(c).Gap(2).Children(func() {
				if listRow(c, pal, "dev:local", tx("本机"), !s.isRemote() || s.showsHost(), func() {
					ui.Box(c).Size(7, 7).Radius(4).Background(pal.running).Shrink(0)
					ui.Text(c, s.localDeviceName()).FontSize(12.5).SingleLine().Grow(1).MinWidth(0).Ellipsis("…").Tooltip(s.localDeviceName())
					tagLabel(c, pal, tx("本机"))
				}) {
					s.switchToDeviceLocked("")
				}
				for _, target := range s.linkTargets() {
					rc := s.links.sessions[target].client
					if clientAlive(rc) && listRow(c, pal, "dev:"+target.ID(), target.Label(), s.remote.activeID == rc.DeviceID, func() {
						ui.Text(c, target.Label()).FontSize(12.5).SingleLine().Ellipsis("…")
					}) {
						s.openLinked(rc)
					}
				}
				for _, ps := range s.remote.peers {
					p := ps.Peer
					if p.ControllerOnly || p.DeviceID == s.hostID {
						continue // a phone controls this device; there is nothing to switch to
					}
					sel := s.remote.activeID == p.DeviceID
					dot := pal.subtle
					tag := tx("未连接")
					if ps.Connected {
						dot = pal.running
						tag = transportLabel(ps.Transport)
						if ps.Transport == mesh.TransportAlcoveRelay {
							tag = tx("加密中继")
						}
						if ps.Inbound {
							tag = tx("双向连接")
						}
					} else if ps.Inbound {
						dot = pal.running
						tag = tx("对方已连接")
					}
					name := deviceTitle(p.DeviceName)
					if listRow(c, pal, "dev:"+p.DeviceID, name, sel, func() {
						ui.Box(c).Size(7, 7).Radius(4).Background(dot).Shrink(0)
						ui.Text(c, name).FontSize(12.5).SingleLine().Grow(1).MinWidth(0).Ellipsis("…").Tooltip(name)
						tagLabel(c, pal, tag)
					}) {
						s.switchToDeviceLocked(p.DeviceID)
					}
				}
			})
		})
		ui.Box(c).Height(1).Background(pal.hairline)
		if listRow(c, pal, "dev:manage", tx("配对与管理设备…"), false, func() {
			ui.Icon(c, icPlus).Size(13, 13).TextColor(t.Accent)
			ui.Text(c, tx("配对与管理设备…")).FontSize(12.5).TextColor(t.Accent).Grow(1)
		}) {
			s.remote.switcherOpen = false
			if s.isRemote() {
				s.switchToDeviceLocked("")
			}
			s.page = PageSettings
			s.prefs.tab = tabDevices
			s.refreshPeers()
		}
	})
}

// remoteBanner is shown at the top of the sheet whenever mirroring a remote Alcove.
func (s *Shell) remoteBanner(c *ui.Context, pal *palette) {
	if !s.isRemote() {
		return
	}
	t := c.Theme()
	tr := transportLabel(s.remote.activeTransport)
	if s.remote.activeClient == nil {
		tr = tx("正在重连…")
	}
	roleLabel := tx("完全控制")
	if s.remote.activeRole == mesh.RoleReadOnly {
		roleLabel = tx("只读")
	}
	ui.Column(c).Children(func() {
		ui.Row(c).Padding(8, 12, 8, 16).Gap(8).AlignItems(ui.Center).Background(t.Accent.Alpha(0.10)).BorderWidth(0, 0, 1, 0).BorderColor(t.Accent.Alpha(0.22)).Children(func() {
			ui.Box(c).Size(8, 8).Radius(4).Background(t.Accent).Shrink(0)
			info := fmt.Sprintf(tx("远程控制「%s」 · %s · %s"), s.remote.activeName, tr, roleLabel)
			ui.Text(c, info).FontSize(12.5).FontWeight(500).TextColor(t.Text).Grow(1).SingleLine().Ellipsis("…")
			if button(c, btnSecondary, tx("刷新")).Clicked() {
				if s.remote.activeClient == nil && linkedTransport(s.remote.activeTransport) {
					s.reconnectLinked()
				} else if s.remote.activeClient == nil && s.remote.activeID != "" {
					s.switchToDeviceLocked(s.remote.activeID)
				} else {
					s.refreshActiveRemote()
				}
			}
			if button(c, btnPrimary, tx("切回本机")).Clicked() {
				s.switchToDeviceLocked("")
			}
		})
		if s.remote.newWSOpen {
			ui.Row(c).Padding(8, 16).Gap(8).AlignItems(ui.Center).Background(pal.code).BorderWidth(0, 0, 1, 0).BorderColor(pal.hairline).Children(func() {
				ui.Text(c, tx("在远程设备新建项目：")).FontSize(12.5).FontWeight(600)
				textField(c, pal, &s.remote.newWSDir, btnS, true).Placeholder(tx("远程设备目录路径（如 /Users/me/project）")).Grow(1)
				textField(c, pal, &s.remote.newWSName, btnS, true).Placeholder(tx("名称（可选）")).Width(140)
				if smallButton(c, btnSecondary, tx("创建")).Clicked() {
					s.remoteCreateWorkspace(s.remote.newWSName, s.remote.newWSDir, s.remote.newWSFocus)
				}
				if button(c, btnSecondary, tx("取消")).Clicked() {
					s.remote.newWSOpen = false
					s.remote.newWSErr = ""
				}
			})
			if s.remote.newWSErr != "" {
				ui.Text(c, s.remote.newWSErr).FontSize(12).TextColor(t.Danger).Padding(4, 16)
			}
		}
	})
}

// devicesSettings renders 设置 › 设备: local device E2EE identity, relay
// configuration, one-time pairing codes, OIDC/OAuth identity binding, and
// trusted peer management.
func (s *Shell) devicesSettings(c *ui.Context, pal *palette) {
	t := c.Theme()
	if s.App == nil || s.App.Mesh == nil {
		ui.Text(c, tx("多设备模块未初始化。")).FontSize(13).TextColor(t.TextMuted)
		return
	}
	s.linkedSettings(c, pal)
	// A window of a resident host: devices are the host's, managed where it
	// runs (alcove --host prints its pairing codes, a new one on SIGUSR1).
	if s.hostID != "" {
		ui.Text(c, tx("这个窗口连着本机的常驻宿主（alcove --host）。在宿主上运行 alcove --host pair 可生成配对码，运行 alcove --host status 可查看设备。")).FontSize(13).TextColor(t.TextMuted).Selectable()
		return
	}
	m := s.App.Mesh
	if !s.remote.relayLoaded {
		s.remote.relayInput = m.RelayAddr()
		s.remote.relayLoaded = true
	}
	if s.remote.authProvider == "" {
		s.remote.authProvider = auth.ProviderEmail
	}

	// 1. Local device.
	settingsGroup(c, pal, tx("本机设备"), func() {
		prefRow(c, pal, tx("设备名称"), "", func() {
			ui.Text(c, s.localDeviceName()).FontSize(13).FontWeight(600).Selectable()
		})
		allow := !s.settings.Remote.Disabled
		prefRow(c, pal, tx("允许远程控制本机"), "", func() {
			if toggle(c, &allow).Label(tx("允许远程控制本机")).Changed() {
				st := s.settings
				st.Remote.Disabled = !allow
				s.settings = st
				s.saveSettings(st)
			}
		})
	})

	if !s.isRemote() {
		s.webClientSettings(c, pal)
	}
	// 1b. macOS permissions for remote desktop (Screen Recording & Accessibility).
	if runtime.GOOS == "darwin" {
		s.screenPermissionSettings(c, pal)
		if !s.isRemote() {
			s.screenRelaySettings(c, pal, m)
		}
	}

	// 2. Hole punching through the signaling service (opt-in).
	s.punchSettings(c, pal, m)

	// 3. Trusted peers list (moved up since it's the most frequently inspected).
	settingsGroup(c, pal, tx("已信任设备"), func() {
		if len(s.remote.peers) == 0 {
			ui.Text(c, tx("暂无已信任设备")).FontSize(13).TextColor(t.TextMuted).Padding(12, 0)
			return
		}
		for _, ps := range s.remote.peers {
			ps := ps
			p := ps.Peer
			stateText := tx("未连接")
			if ps.Connected && ps.Inbound {
				stateText = tx("双向连接 · ") + transportLabel(ps.Transport)
			} else if ps.Connected {
				stateText = tx("已连接 · ") + transportLabel(ps.Transport)
			} else if ps.Inbound {
				stateText = tx("正在控制本机")
			}
			name := deviceTitle(p.DeviceName)
			if p.ControllerOnly {
				name += tx("（手机）")
			}
			roleText := tx("完全控制")
			nextRole := mesh.RoleReadOnly
			nextRoleLabel := tx("改为只读")
			if p.Role == mesh.RoleReadOnly {
				roleText = tx("只读")
				nextRole = mesh.RoleFull
				nextRoleLabel = tx("改为完全控制")
			}
			desc := fmt.Sprintf("%s · %s", stateText, roleText)
			if p.AccountGranted {
				desc += tx(" · 已交给它我的账号，它能直接连同一账号的其他电脑")
			}
			prefRow(c, pal, name, desc, func() {
				ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
					if !p.ControllerOnly && smallButton(c, btnSecondary, tx("切换到此设备")).Key("sw:"+p.DeviceID).Clicked() {
						s.switchToDeviceLocked(p.DeviceID)
					}
					if p.ControllerOnly && m.AccountBinding() != nil {
						label, on := tx("把我的账号给这部手机"), true
						if p.AccountGranted {
							label, on = tx("收回账号"), false
						}
						if smallButton(c, btnSecondary, label).Key("grant:" + p.DeviceID).Clicked() {
							_ = m.GrantAccount(p.DeviceID, on)
							s.refreshPeers()
						}
					}
					if button(c, btnSecondary, nextRoleLabel).Key("role:" + p.DeviceID).Clicked() {
						_ = m.SetPeerRole(p.DeviceID, nextRole)
						s.refreshPeers()
					}
					label := tx("撤销信任")
					if s.danger.waiting("peer:" + p.DeviceID) {
						label = tx("确认撤销信任")
					}
					if removalButton(c, label).Key("rev:"+p.DeviceID).Clicked() && s.danger.press("peer:"+p.DeviceID) {
						if s.remote.activeID == p.DeviceID {
							s.switchToDeviceLocked("")
						}
						_ = m.RevokePeer(p.DeviceID)
						s.refreshPeers()
					}
				})
			})
		}
	})

	// 4. One-time pairing code (collapsed until needed).
	pairOpen := s.remote.pairCode != "" || s.remote.pairBusy || s.remote.pairErr != "" || s.remote.pairMsg != ""
	s.collapsibleGroup(c, pal, "devices:pair", tx("快速配对"), tx("生成或输入配对码"), pairOpen, func() {
		prefBlock(c, pal, tx("生成本机配对码"), tx("生成本机配对码"), "", func() {
			ui.Column(c).Gap(8).Grow(1).MinWidth(0).Children(func() {
				ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
					if button(c, btnSecondary, tx("生成配对码")).Clicked() {
						code, exp, err := m.GeneratePairingCode(10 * time.Minute)
						if err != nil {
							s.remote.pairErr = describe(err)
						} else {
							s.remote.pairCode = code
							s.remote.pairExpires = exp
							s.remote.pairErr = ""
							s.remote.pairQR, _ = pairQR(code) // the text code below still works without it
						}
					}
					if s.remote.pairCode != "" {
						ui.Text(c, tx("有效期至 ")+s.remote.pairExpires.Local().Format("15:04:05")).FontSize(12).TextColor(t.TextMuted)
					}
				})
				if s.remote.pairCode != "" {
					if s.remote.pairQR != nil {
						ui.Image(c, s.remote.pairQR).Fit(ui.Contain).Size(220, 220).Radius(8)
					}
					ui.Text(c, s.remote.pairCode).FontSize(11.5).Font(pal.mono).Background(pal.code).Padding(8, 8).Radius(radL).Selectable()
				}
				ui.Text(c, pairReachNote(m)).FontSize(12).TextColor(t.TextMuted).Selectable()
			})
		})
		s.pairingAddressRows(c, pal, m)
		prefRow(c, pal, tx("配对另一台设备"), "", func() {
			ui.Column(c).Gap(8).Shrink(1).MinWidth(0).AlignItems(ui.End).Children(func() {
				ui.Row(c).MaxWidthPercent(100).Gap(8).AlignItems(ui.Center).Children(func() {
					textField(c, pal, &s.remote.pairInput, btnS, true).Placeholder(tx("粘贴配对码")).Width(prefFieldW).Shrink(1).MinWidth(0)
					if smallUsableButton(c, btnSecondary, tx("配对并连接"), !s.remote.pairBusy).Clicked() && !s.remote.pairBusy {
						code := strings.TrimSpace(s.remote.pairInput)
						s.remote.pairBusy = true
						s.remote.pairErr = ""
						s.remote.pairMsg = ""
						go func() {
							ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
							defer cancel()
							rc, err := m.PairWithCode(ctx, code)
							s.post(func() {
								s.remote.pairBusy = false
								if err != nil {
									s.remote.pairErr = describe(err)
									return
								}
								s.remote.pairInput = ""
								s.remote.pairMsg = fmt.Sprintf(tx("已配对「%s」"), deviceTitle(rc.DeviceName))
							})
							s.refreshPeers()
						}()
					}
				})
				if s.remote.pairErr != "" {
					ui.Text(c, s.remote.pairErr).FontSize(12).TextColor(t.Danger)
				}
				if s.remote.pairMsg != "" {
					ui.Text(c, s.remote.pairMsg).FontSize(12).TextColor(pal.running)
				}
			})
		})
	})

	// 5. Identity Provider Binding (collapsed until needed).
	binding := m.AccountBinding()
	authSummary := tx("未绑定")
	if binding != nil {
		authSummary = binding.Display
	}
	authOpen := binding != nil || s.remote.authBusy || s.remote.authErr != "" || s.remote.authMsg != "" || s.remote.authEmailSending || !s.remote.authEmailSentUntil.IsZero()
	s.collapsibleGroup(c, pal, "devices:auth", tx("账号绑定"), authSummary, authOpen, func() {
		if binding != nil {
			prefBlock(c, pal, tx("已绑定账号"), tx("已绑定账号"), binding.Provider, func() {
				ui.Column(c).Gap(8).Grow(1).MinWidth(0).Children(func() {
					ui.Text(c, binding.Display).FontSize(13).FontWeight(600).Selectable()
					// Automatic discovery and the optional outside directory.
					s.groupDevicesView(c, pal, m)
					// The older discovery goes through a self-hosted relay
					// only; without one it could only fail.
					if m.RelayAddr() != "" {
						ui.Row(c).Gap(8).Wrap().Children(func() {
							if binding.AutoTrustSameAccount {
								if usableButton(c, btnSecondary, tx("经自建中继自动关联"), !s.remote.discoverBusy).Clicked() && !s.remote.discoverBusy {
									s.remote.discoverBusy = true
									s.remote.discoverErr = ""
									s.remote.authMsg = ""
									go func() {
										ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
										defer cancel()
										n := m.AutoPairAccountPeers(ctx)
										list, err := m.DiscoverAccountPeers(ctx)
										s.post(func() {
											s.remote.discoverBusy = false
											if err != nil {
												s.remote.discoverErr = describe(err)
												return
											}
											s.remote.discovered = list
											if n > 0 {
												s.remote.authMsg = txn("已自动关联 %d 台同账号设备", n)
											} else {
												s.remote.authMsg = tx("已完成扫描，暂无新的同账号在线设备")
											}
										})
										s.refreshPeers()
									}()
								}
							}
							if usableButton(c, btnSecondary, tx("经自建中继查找"), !s.remote.discoverBusy).Clicked() && !s.remote.discoverBusy {
								s.remote.discoverBusy = true
								s.remote.discoverErr = ""
								go func() {
									ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
									defer cancel()
									list, err := m.DiscoverAccountPeers(ctx)
									s.post(func() {
										s.remote.discoverBusy = false
										if err != nil {
											s.remote.discoverErr = describe(err)
											return
										}
										s.remote.discovered = list
									})
								}()
							}
						})
					}
					ui.Row(c).Gap(8).Wrap().Children(func() {
						label := tx("解除绑定")
						if s.danger.waiting("unbind") {
							label = tx("确认解除绑定")
						}
						if removalButton(c, label).Clicked() && s.danger.press("unbind") {
							_ = m.UnbindAccount()
							s.remote.discovered = nil
							s.remote.groupDevices, s.remote.groupLoaded = nil, false
						}
					})
					if s.remote.discoverErr != "" {
						ui.Text(c, s.remote.discoverErr).FontSize(12).TextColor(t.Danger)
					}
					if s.remote.authMsg != "" {
						ui.Text(c, s.remote.authMsg).FontSize(12).TextColor(pal.running)
					}
					// Filled only by the self-hosted relay's buttons above.
					for _, dp := range s.remote.discovered {
						dp := dp
						ui.Row(c).Padding(4, 8).Gap(8).AlignItems(ui.Center).Background(pal.code).Radius(8).Children(func() {
							ui.Text(c, deviceTitle(dp.DeviceName)).FontSize(12.5).Grow(1)
							if smallButton(c, btnSecondary, tx("信任并连接")).Clicked() {
								go func() {
									ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
									defer cancel()
									rc, err := m.PairAccountPeer(ctx, dp)
									s.post(func() {
										if err != nil {
											s.remote.discoverErr = describe(err)
											return
										}
										s.remote.authMsg = tx("已连接：") + deviceTitle(rc.DeviceName)
									})
									s.refreshPeers()
								}()
							}
						})
					}
				})
			})
		} else {
			prefBlock(c, pal, tx("绑定账号"), tx("绑定账号"), "", func() {
				ui.Column(c).Gap(8).Grow(1).MinWidth(0).Children(func() {
					primaryProviders := []struct{ id, label string }{
						{auth.ProviderEmail, tx("邮箱验证码")},
						{auth.ProviderGitHub, "GitHub"},
						{auth.ProviderGoogle, "Google"},
					}
					enterpriseProviders := []struct{ id, label string }{
						{auth.ProviderWeCom, tx("企业微信")},
						{auth.ProviderFeishu, tx("飞书")},
						{auth.ProviderOIDC, tx("自定义 OIDC")},
					}
					ui.Row(c).Gap(4).Wrap().AlignItems(ui.Center).Children(func() {
						segmentTrack(c, pal, "auth-primary", func() {
							for _, p := range primaryProviders {
								if tabButton(c, pal, p.label, s.remote.authProvider == p.id) {
									s.selectAccountProvider(p.id)
									s.remote.authErr = ""
									s.remote.authDeviceCode = ""
									s.remote.authDeviceURI = ""
								}
							}
						})
						advLabel := tx("更多 / 企业自建")
						if s.remote.authAdvancedOpen {
							advLabel = tx("收起高级选项")
						}
						if disclosureButton(c, advLabel, s.remote.authAdvancedOpen).Clicked() {
							s.remote.authAdvancedOpen = !s.remote.authAdvancedOpen
						}
					})
					if s.remote.authAdvancedOpen {
						segmentTrack(c, pal, "auth-enterprise", func() {
							for _, p := range enterpriseProviders {
								if tabButton(c, pal, p.label, s.remote.authProvider == p.id) {
									s.selectAccountProvider(p.id)
									s.remote.authErr = ""
								}
							}
						})
					}

					// What signing in does, on the buttons that do it.
					login := func(b ui.Element) ui.Element {
						tip := ""
						if s.remote.authProvider != auth.ProviderEmail {
							tip = tx("Alcove 认证服务会向登录平台核验授权，并为本机签发设备证明。其他电脑不会收到登录令牌。")
						}
						if !s.settings.Remote.AccountLocalOnly && !s.settings.Remote.Disabled {
							tip += tx("登录后通过 Alcove 服务自动发现同账号电脑。优先直连，无法直连时中继只转发密文。可随时关闭外网连接。")
						}
						if tip != "" {
							b.Tooltip(tip)
						}
						return b
					}

					switch s.remote.authProvider {
					case auth.ProviderEmail:
						rem := int(time.Until(s.remote.authEmailSentUntil).Seconds())
						sendLabel := tx("发送验证码")
						if s.remote.authEmailSending {
							sendLabel = tx("发送中...")
						} else if rem > 0 {
							sendLabel = fmt.Sprintf(tx("%ds 后重发"), rem)
						}
						ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
							textField(c, pal, &s.remote.authEmail, btnM, true).Placeholder(tx("输入邮箱地址（支持 QQ / 163 / Gmail / 企业邮箱）")).Width(prefFieldW).Shrink(1).MinWidth(0)
							canSend := !s.remote.authEmailSending && rem <= 0 && strings.Contains(strings.TrimSpace(s.remote.authEmail), "@")
							if usableButton(c, btnSecondary, sendLabel, canSend).Clicked() && canSend {
								s.runSendEmailCode()
							}
						})
						ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
							textField(c, pal, &s.remote.authEmailCode, btnM, true).Placeholder(tx("输入 6 位邮箱验证码")).Width(prefFieldW).Shrink(1).MinWidth(0)
							canVerify := !s.remote.authBusy && strings.TrimSpace(s.remote.authEmail) != "" && strings.TrimSpace(s.remote.authEmailCode) != ""
							if login(usableButton(c, btnPrimary, tx("验证并登录"), canVerify)).Clicked() && canVerify {
								s.runAccountBind(false)
							}
						})
						if s.remote.authAdvancedOpen {
							textField(c, pal, &s.remote.authIssuer, btnM, true).Placeholder(tx("自定义认证服务地址（默认 ") + auth.ResolvedEmailAuthEndpoint("") + "）")
						}

					case auth.ProviderGitHub, auth.ProviderGoogle:
						isGitHub := s.remote.authProvider == auth.ProviderGitHub
						resolvedCID := auth.ResolvedClientID(s.remote.authProvider, s.remote.authClientID)
						btnLabel := tx("使用 Google 登录")
						if isGitHub {
							btnLabel = tx("使用 GitHub 登录")
						}
						if s.remote.authBusy {
							btnLabel = tx("等待浏览器授权...")
						}
						ui.Row(c).Gap(8).AlignItems(ui.Center).Wrap().Children(func() {
							canLogin := !s.remote.authBusy && resolvedCID != ""
							if login(usableButton(c, btnPrimary, btnLabel, canLogin)).Clicked() && canLogin {
								s.runAccountBind(true)
							}
							if resolvedCID == "" {
								ui.Text(c, tx("未内置 OAuth Client ID，请点击上方「更多 / 企业自建」填入 Client ID 或 PAT。")).FontSize(12).TextColor(t.TextMuted)
							}
						})
						if s.remote.authDeviceCode != "" {
							ui.Row(c).Padding(8, 8).Gap(8).AlignItems(ui.Center).Background(pal.code).Radius(8).Children(func() {
								ui.Text(c, tx("请在浏览器中输入授权码：")+s.remote.authDeviceCode).FontSize(13).FontWeight(600).Selectable().Grow(1)
								if smallButton(c, btnSecondary, tx("复制授权码")).Clicked() {
									mygo.Clipboard.WriteText(s.remote.authDeviceCode)
									s.remote.authMsg = tx("已复制授权码")
								}
								if s.remote.authDeviceURI != "" && smallButton(c, btnSecondary, tx("打开授权页")).Clicked() {
									_ = mygo.Shell.OpenExternal(s.remote.authDeviceURI)
								}
							})
						}
						if s.remote.authAdvancedOpen {
							textField(c, pal, &s.remote.authClientID, btnM, true).Placeholder(tx("自定义 OAuth Client ID（可选，覆盖内置配置）"))
							textField(c, pal, &s.remote.authToken, btnM, true).Placeholder(tx("或直接填入 Access Token / PAT（快速验证）")).Password()
							if login(smallUsableButton(c, btnSecondary, tx("使用令牌验证并绑定"), !(s.remote.authBusy || strings.TrimSpace(s.remote.authToken) == ""))).Clicked() && !s.remote.authBusy {
								s.runAccountBind(false)
							}
						}

					default:
						switch s.remote.authProvider {
						case auth.ProviderOIDC:
							textField(c, pal, &s.remote.authIssuer, btnM, true).Placeholder(tx("OIDC Issuer URL（如 https://auth.example.com）"))
						case auth.ProviderFeishu:
							textField(c, pal, &s.remote.authIssuer, btnM, true).Placeholder(tx("接口地址（可选，留空默认飞书 https://open.feishu.cn，国际版填 https://open.larksuite.com）"))
						case auth.ProviderWeCom:
							textField(c, pal, &s.remote.authIssuer, btnM, true).Placeholder(tx("接口地址（可选，留空默认 https://qyapi.weixin.qq.com）"))
						}
						tokenPH := tx("Access Token（快速验证）")
						clientIDPH := tx("OAuth Client ID（浏览器登录）")
						browserBtnLabel := tx("浏览器 OAuth 登录")
						switch s.remote.authProvider {
						case auth.ProviderFeishu:
							tokenPH = tx("飞书 user_access_token（快速验证）")
							clientIDPH = tx("飞书 App ID（浏览器登录）")
							browserBtnLabel = tx("飞书浏览器登录")
						case auth.ProviderWeCom:
							tokenPH = tx("企业微信 access_token:code（快速验证）")
							clientIDPH = tx("企业微信 CorpID（扫码登录）")
							browserBtnLabel = tx("企业微信扫码登录")
						}
						textField(c, pal, &s.remote.authClientID, btnM, true).Label(clientIDPH).Placeholder(clientIDPH)
						if s.remote.authProvider == auth.ProviderWeCom || s.remote.authProvider == auth.ProviderFeishu {
							secPH := tx("飞书 App Secret（浏览器登录可选）")
							if s.remote.authProvider == auth.ProviderWeCom {
								secPH = tx("企业微信 CorpSecret（认证服务已配置时留空）")
							}
							textField(c, pal, &s.remote.authClientSecret, btnM, true).Placeholder(secPH).Password()
						}
						if s.remote.authProvider == auth.ProviderWeCom {
							textField(c, pal, &s.remote.authAgentID, btnM, true).Placeholder(tx("企业微信 AgentID（扫码登录）"))
						}
						textField(c, pal, &s.remote.authToken, btnM, true).Label(tokenPH).Placeholder(tokenPH).Password()
						ui.Row(c).Gap(8).Children(func() {
							if login(usableButton(c, btnPrimary, browserBtnLabel, !(s.remote.authBusy || strings.TrimSpace(s.remote.authClientID) == ""))).Clicked() && !s.remote.authBusy {
								s.runAccountBind(true)
							}
							if login(smallUsableButton(c, btnSecondary, tx("验证令牌并绑定"), !(s.remote.authBusy || strings.TrimSpace(s.remote.authToken) == ""))).Clicked() && !s.remote.authBusy {
								s.runAccountBind(false)
							}
						})
					}
					if s.remote.authErr != "" {
						ui.Text(c, s.remote.authErr).FontSize(12).TextColor(t.Danger)
					}
					if s.remote.authMsg != "" {
						ui.Text(c, s.remote.authMsg).FontSize(12).TextColor(pal.running)
					}
				})
			})
		}
	})

	// 6. Advanced network settings (relay & custom signaling URL).
	netSummary := tx("默认直连")
	if addr := m.RelayAddr(); addr != "" {
		if m.RelayConnected() {
			netSummary = tx("中继已连接")
		} else {
			netSummary = tx("中继连接中…")
		}
	}
	s.collapsibleGroup(c, pal, "devices:network", tx("网络高级设置"), netSummary, false, func() {
		status := ""
		if addr := m.RelayAddr(); addr != "" {
			if m.RelayConnected() {
				status = tx("已连接")
			} else {
				status = tx("连接中…")
			}
		}
		prefRow(c, pal, tx("中继地址"), status, func() {
			ui.Column(c).Gap(8).Shrink(1).MinWidth(0).AlignItems(ui.End).Children(func() {
				ui.Row(c).MaxWidthPercent(100).Gap(8).AlignItems(ui.Center).Children(func() {
					textField(c, pal, &s.remote.relayInput, btnS, true).Placeholder(tx("relay.example.com:9443（留空仅直连）")).Width(prefFieldW).Shrink(1).MinWidth(0)
					if smallButton(c, btnSecondary, tx("保存")).Clicked() {
						st := s.settings
						st.Remote.RelayAddr = strings.TrimSpace(s.remote.relayInput)
						s.settings = st
						s.remote.relayMsg = tx("已保存")
						s.saveSettings(st)
					}
				})
				if s.remote.relayMsg != "" {
					ui.Text(c, s.remote.relayMsg).FontSize(12).TextColor(t.TextMuted)
				}
			})
		})
		s.punchAdvancedRow(c, pal, m)
	})
}

// A token, endpoint or app secret entered for one provider must never
// follow a tab switch into another provider's login request.
func (s *Shell) selectAccountProvider(id string) {
	if id == s.remote.authProvider {
		return
	}
	s.remote.authProvider = id
	s.remote.authIssuer, s.remote.authToken, s.remote.authCode = "", "", ""
	s.remote.authClientID, s.remote.authClientSecret, s.remote.authAgentID = "", "", ""
	s.remote.authEmailCode, s.remote.authDeviceCode, s.remote.authDeviceURI = "", "", ""
	s.remote.authMsg, s.remote.authErr = "", ""
}

func (s *Shell) runSendEmailCode() {
	email := strings.TrimSpace(s.remote.authEmail)
	issuer := strings.TrimSpace(s.remote.authIssuer)
	s.remote.authEmailSending = true
	s.remote.authErr = ""
	s.remote.authMsg = ""
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		err := auth.RequestEmailCode(ctx, issuer, email, nil)
		s.post(func() {
			s.remote.authEmailSending = false
			if err != nil {
				s.remote.authErr = describe(err)
				return
			}
			s.remote.authEmailSentUntil = time.Now().Add(60 * time.Second)
			s.remote.authMsg = tx("验证码已发送至 ") + email + tx("，请查收邮件")
		})
	}()
}

func (s *Shell) runAccountBind(usePKCE bool) {
	m := s.App.Mesh
	provider := s.remote.authProvider
	req := auth.LoginRequest{
		Provider:      provider,
		Issuer:        strings.TrimSpace(s.remote.authIssuer),
		AccessToken:   strings.TrimSpace(s.remote.authToken),
		AuthCode:      strings.TrimSpace(s.remote.authCode),
		Email:         strings.TrimSpace(s.remote.authEmail),
		EmailCode:     strings.TrimSpace(s.remote.authEmailCode),
		ClientID:      strings.TrimSpace(s.remote.authClientID),
		ClientSecret:  strings.TrimSpace(s.remote.authClientSecret),
		AgentID:       strings.TrimSpace(s.remote.authAgentID),
		UseDeviceFlow: provider == auth.ProviderGitHub && usePKCE && strings.TrimSpace(s.remote.authClientSecret) == "",
		OnDeviceCode: func(p auth.DeviceCodePrompt) {
			s.post(func() {
				s.remote.authDeviceCode = p.UserCode
				s.remote.authDeviceURI = p.VerificationURI
				s.remote.authMsg = tx("已打开浏览器，请输入授权码 ") + p.UserCode
			})
		},
		BrowserOpener: func(u string) error {
			return mygo.Shell.OpenExternal(u)
		},
	}
	s.remote.authBusy = true
	s.remote.authErr = ""
	s.remote.authMsg = ""
	s.remote.authDeviceCode = ""
	s.remote.authDeviceURI = ""
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
		defer cancel()
		b, err := m.BindAccount(ctx, req, usePKCE, true)
		s.post(func() {
			s.remote.authBusy = false
			if err != nil {
				s.remote.authErr = describe(err)
				return
			}
			s.remote.authToken = ""
			s.remote.authClientSecret = ""
			s.remote.authEmailCode = ""
			s.remote.authDeviceCode = ""
			s.remote.authDeviceURI = ""
			s.remote.authMsg = tx("已绑定账号：") + b.Display
		})
		s.refreshPeers()
	}()
}

// refreshScreenPermissions queries macOS Screen Recording and Accessibility
// status asynchronously via App.Screen without triggering a system prompt.
func (s *Shell) refreshScreenPermissions() {
	if s.remote.screenPermBusy {
		return
	}
	if s.App == nil || s.App.Screen == nil {
		s.remote.screenPermLoaded = true
		return
	}
	sc := s.App.Screen
	s.remote.screenPermBusy = true
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		perms, err := sc.Permissions(ctx)
		s.post(func() {
			s.remote.screenPermBusy = false
			s.remote.screenPermLoaded = true
			if err != nil {
				s.remote.screenPermErr = tx(err.Error())
				return
			}
			s.remote.screenPermErr = ""
			s.remote.screenPerm = perms
		})
	}()
}

// requestScreenPermission triggers the macOS TCC permission request (so Alcove
// appears in System Settings) and opens the matching Privacy & Security pane.
func (s *Shell) requestScreenPermission(kind string) {
	s.remote.screenPermRequested = true
	sc := (*screen.Manager)(nil)
	if s.App != nil {
		sc = s.App.Screen
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		var perms mesh.ScreenPermissions
		var err error
		if sc != nil {
			perms, err = sc.RequestPermission(ctx, kind)
		} else {
			err = screen.OpenPermissionSettings(kind)
		}
		s.post(func() {
			if err == nil {
				s.remote.screenPermLoaded = true
				s.remote.screenPermErr = ""
				s.remote.screenPerm = perms
			}
		})
	}()
}

// screenPermissionSettings renders the macOS 屏幕录制 / 辅助功能 authorization
// controls in 设置 › 设备 so users can grant remote desktop permissions in one click.
func (s *Shell) screenPermissionSettings(c *ui.Context, pal *palette) {
	if !s.remote.screenPermLoaded && !s.remote.screenPermBusy {
		s.refreshScreenPermissions()
	}
	perms := s.remote.screenPerm
	checked := s.remote.screenPermLoaded && s.remote.screenPermErr == ""

	settingsGroup(c, pal, tx("远程桌面权限"), func() {
		srHint := ""
		if checked && !perms.ScreenRecording {
			srHint = tx("未授权")
		}
		prefRow(c, pal, tx("屏幕录制"), srHint, func() {
			ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
				if checked && perms.ScreenRecording {
					ui.Text(c, tx("已授权")).FontSize(12).FontWeight(600).TextColor(pal.running)
				} else if smallButton(c, btnPrimary, tx("添加权限")).Key("perm:screen").Clicked() {
					s.requestScreenPermission(screen.PermissionScreenRecording)
				}
			})
		}).Tooltip(tx("手机直连查看本机画面和系统声音需要此权限"))

		axHint := ""
		if checked && !perms.Accessibility {
			axHint = tx("未授权")
		}
		prefRow(c, pal, tx("辅助功能"), axHint, func() {
			ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
				if checked && perms.Accessibility {
					ui.Text(c, tx("已授权")).FontSize(12).FontWeight(600).TextColor(pal.running)
				} else if smallButton(c, btnSecondary, tx("添加权限")).Key("perm:ax").Clicked() {
					s.requestScreenPermission(screen.PermissionAccessibility)
				}
			})
		}).Tooltip(tx("手机远程控制本机鼠标和键盘需要此权限"))

		// How to grant it, only while something still is not.
		how := ""
		if checked && !(perms.ScreenRecording && perms.Accessibility) {
			how = tx("点击「添加权限」会打开系统设置的隐私与安全性页；授权后点右侧刷新状态。若更新版本后仍显示未授权，请在系统设置里关闭再重新开启 Alcove 的开关。")
			if s.remote.screenPermRequested {
				how = tx("在系统设置里开启权限后点「重新检查」；若更新版本后仍显示未授权，请先关闭再重新开启 Alcove 的开关，必要时重启 Alcove。")
			}
		}
		prefRow(c, pal, tx("权限状态"), how, func() {
			label := tx("重新检查")
			if s.remote.screenPermBusy {
				label = tx("检查中…")
			}
			if smallButton(c, btnSecondary, label).Key("perm:refresh").Clicked() && !s.remote.screenPermBusy {
				s.refreshScreenPermissions()
			}
		})
	})
}

// hostLink is how a window of a resident host reaches it, kept on Shell.
type hostLink struct {
	// AttachHost and hostID are set on a window of a resident host
	// (UseHost): how to connect to it, and its device.
	AttachHost   func(context.Context) (string, error)
	hostID       string
	sidecarCalls sidecarCalls // nil: App.Sidecars
}
