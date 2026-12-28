package screen

import (
	"bufio"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sync"
	"sync/atomic"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/mesh"
)

const (
	frameControl = 0x01
	frameVideo   = 0x02
	frameAudio   = 0x03

	PermissionScreenRecording = "screenRecording"
	PermissionAccessibility   = "accessibility"
)

// Sink delivers live screen notifications over the active transport.
type Sink interface {
	NotifyPeer(deviceID, method string, params any) bool
}

// QueueStatsSink is optionally implemented by Sink to expose send-queue
// occupancy for real-time adaptive bitrate control.
type QueueStatsSink interface {
	QueueStats(deviceID string) (queued, capacity int)
}

const (
	abrInitialKbps = 8000
	abrMinKbps     = 500
	abrTickEvery   = 500 * time.Millisecond
)

// abrController implements AIMD adaptive bitrate control with no upper
// bandwidth cap but the viewer's own: it ramps up smoothly while the direct
// send queue is clear and backs off immediately when congestion builds.
type abrController struct {
	kbps       int
	max        int // the viewer's limit
	clearTicks int
}

// abrMaxKbps guards against overflow on very long idle streams.
const abrMaxKbps = 200_000

// maxKbps 0: the viewer set no limit.
func newABRController(initialKbps, maxKbps int) *abrController {
	if initialKbps < abrMinKbps {
		initialKbps = abrInitialKbps
	}
	if maxKbps <= 0 || maxKbps > abrMaxKbps {
		maxKbps = abrMaxKbps
	}
	return &abrController{kbps: min(initialKbps, maxKbps), max: maxKbps}
}

// capBitrate holds req to its own MaxKbps, never below what is watchable.
func capBitrate(req mesh.ScreenStartRequest) mesh.ScreenStartRequest {
	if req.MaxKbps <= 0 {
		req.MaxKbps = 0
		return req
	}
	req.MaxKbps = max(req.MaxKbps, abrMinKbps)
	req.BitrateKbps = min(req.BitrateKbps, req.MaxKbps)
	return req
}

func (a *abrController) step(queued, capacity int) (int, bool) {
	if capacity <= 0 {
		return a.kbps, false
	}
	prev := a.kbps
	switch {
	case queued*2 >= capacity:
		// Severe congestion (>=50% queue full): halve bitrate immediately.
		a.clearTicks = 0
		a.kbps = max(abrMinKbps, a.kbps/2)
	case queued*4 >= capacity:
		// Moderate congestion (>=25% queue full): back off by 30%.
		a.clearTicks = 0
		a.kbps = max(abrMinKbps, a.kbps*70/100)
	case queued <= 4:
		// Link is clear: after 2 consecutive healthy ticks (1s), ramp up +25%
		// (at least +1000 kbps) up to the viewer's limit.
		a.clearTicks++
		if a.clearTicks >= 2 {
			a.clearTicks = 0
			a.kbps = min(a.max, a.kbps+max(1000, a.kbps/4))
		}
	default:
		// Mild buffering (5..24%): hold steady.
		a.clearTicks = 0
	}
	return a.kbps, a.kbps != prev
}

// Manager runs alcove-screen-helper on demand and bridges its H.264/AAC
// streams and CGEvent input to the active viewer.
type Manager struct {
	sink Sink

	// Helper replies have no request IDs. Only one command can wait for
	// a reply at a time. Never hold mu across a wait: readLoop needs it.
	controlMu sync.Mutex

	mu           sync.Mutex
	cmd          *exec.Cmd
	stdin        io.WriteCloser
	route        mesh.ScreenRoute
	viewerID     string
	connID       uint64
	streaming    bool
	preview      bool
	inputAck     uint64
	pulseEnabled bool
	keyLayout    string
	inputSent    bool
	inputFailed  bool
	abrStop      chan struct{}
	waitCh       chan helperReply
	videoSeq     atomic.Uint64
	audioSeq     atomic.Uint64
	feedback     *frameFeedback
	probeID      uint64
	windowListID uint64
	clipboardID  uint64
	clipboard    bool // the running helper knows the clipboard commands
	recovery     videoRecovery
	sentSeq      uint64 // the last frame that went to the viewer
	asleep       bool
	// holding: the helper has windows or a display to put back, so it must
	// be let finish.
	holding   bool
	heardAt   time.Time
	pulseStop chan struct{}
}

type helperReply struct {
	Cursor        *mesh.ScreenCursor     `json:"cursor,omitempty"`
	InputFeedback bool                   `json:"inputFeedback,omitempty"`
	InputAck      uint64                 `json:"inputAck,omitempty"`
	KeyLayout     string                 `json:"keyLayout,omitempty"`
	Type          string                 `json:"type"`
	Displays      []mesh.ScreenDisplay   `json:"displays,omitempty"`
	Permissions   mesh.ScreenPermissions `json:"permissions,omitempty"`
	DisplayID     uint32                 `json:"displayId,omitempty"`
	Width         int                    `json:"width,omitempty"`
	Height        int                    `json:"height,omitempty"`
	FPS           int                    `json:"fps,omitempty"`
	LocalCursor   bool                   `json:"localCursor,omitempty"`
	VideoCodec    string                 `json:"videoCodec,omitempty"`
	AudioCodec    string                 `json:"audioCodec,omitempty"`
	SampleRate    int                    `json:"sampleRate,omitempty"`
	Channels      int                    `json:"channels,omitempty"`
	Clipboard     bool                   `json:"clipboard,omitempty"`
	ID            uint64                 `json:"id,omitempty"` // of the clipboard command answered
	Text          string                 `json:"text,omitempty"`
	Truncated     bool                   `json:"truncated,omitempty"`
	Concealed     bool                   `json:"concealed,omitempty"`
	Error         string                 `json:"error,omitempty"`
	CanWindow     bool                   `json:"canWindow,omitempty"`
	CanFocus      bool                   `json:"canFocus,omitempty"`
	CanPhone      bool                   `json:"canPhoneDisplay,omitempty"`
	Windows       []mesh.ScreenWindow    `json:"windows,omitempty"`
	PointWidth    int                    `json:"pointWidth,omitempty"`
	PointHeight   int                    `json:"pointHeight,omitempty"`
	WindowID      uint32                 `json:"windowId,omitempty"`
	OnPhone       bool                   `json:"phoneDisplay,omitempty"`
	Note          string                 `json:"note,omitempty"`
	Asleep        bool                   `json:"asleep,omitempty"`
	Holding       bool                   `json:"holding,omitempty"`
}

func (r *helperReply) source() *mesh.ScreenSource {
	if r.PointWidth <= 0 || r.PointHeight <= 0 {
		return nil
	}
	return &mesh.ScreenSource{DisplayID: r.DisplayID, WindowID: r.WindowID, PhoneDisplay: r.OnPhone, Width: r.PointWidth, Height: r.PointHeight}
}

// New creates a screen capture manager backed by sink.
func New(sink Sink) *Manager {
	return &Manager{sink: sink}
}

func findHelperBinary() string {
	if p := os.Getenv("ALCOVE_SCREEN_HELPER"); p != "" {
		if st, err := os.Stat(p); err == nil && !st.IsDir() {
			return p
		}
	}
	if exe, err := os.Executable(); err == nil {
		dir := filepath.Dir(exe)
		candidates := []string{
			filepath.Join(dir, "..", "Resources", "runtime", "alcove-screen-helper"),
			filepath.Join(dir, "alcove-screen-helper"),
			filepath.Join(dir, "runtime", "alcove-screen-helper"),
		}
		for _, c := range candidates {
			if st, err := os.Stat(c); err == nil && !st.IsDir() {
				return c
			}
		}
	}
	return ""
}

func (m *Manager) ensureHelperLocked() error {
	if m.cmd != nil {
		return nil
	}
	if runtime.GOOS != "darwin" {
		return errors.New("当前系统暂不支持屏幕共享（仅支持 macOS 13+）")
	}
	bin := findHelperBinary()
	if bin == "" {
		return errors.New("未找到屏幕共享组件（alcove-screen-helper），请更新到最新版桌面端")
	}
	cmd := exec.Command(bin)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		_ = stdin.Close()
		return err
	}
	if err := cmd.Start(); err != nil {
		_ = stdin.Close()
		return fmt.Errorf("启动屏幕共享组件失败：%w", err)
	}
	m.cmd = cmd
	m.stdin = stdin
	m.waitCh = make(chan helperReply, 8)
	go m.readLoop(cmd, stdout, m.waitCh)
	return nil
}

func (m *Manager) restartHelperLocked() {
	if m.stdin != nil {
		_ = m.stdin.Close()
		m.stdin = nil
	}
	if m.cmd != nil && m.cmd.Process != nil {
		p := m.cmd.Process
		if m.holding {
			// It puts the person's windows back before it ends.
			time.AfterFunc(helperGrace, func() { _ = p.Kill() })
		} else {
			_ = p.Kill()
		}
	}
	m.cmd = nil
	m.holding = false
}

const helperGrace = 6 * time.Second

// Once an H.264 reference is skipped, no dependent frame is usable until
// a fresh keyframe arrives. Wait for the transport to drain before asking.
type videoRecovery struct {
	waiting   bool
	requested time.Time
}

func (v *videoRecovery) step(busy, key bool, now time.Time) (send, refresh bool) {
	if busy {
		v.waiting = true
		return false, false
	}
	if key {
		v.waiting = false
	}
	if !v.waiting {
		return true, false
	}
	if now.Sub(v.requested) < time.Second {
		return false, false
	}
	v.requested = now
	return false, true
}

func (m *Manager) readLoop(cmd *exec.Cmd, stdout io.Reader, replies chan helperReply) {
	defer close(replies)
	r := bufio.NewReaderSize(stdout, 256<<10)
	var hdr [5]byte
	for {
		if _, err := io.ReadFull(r, hdr[:]); err != nil {
			break
		}
		typ := hdr[0]
		n := binary.BigEndian.Uint32(hdr[1:5])
		if n > 8<<20 {
			break
		}
		payload := make([]byte, n)
		if _, err := io.ReadFull(r, payload); err != nil {
			break
		}
		switch typ {
		case frameControl:
			var rep helperReply
			if err := json.Unmarshal(payload, &rep); err == nil {
				m.mu.Lock()
				if m.cmd != cmd {
					m.mu.Unlock()
					continue
				}
				viewer := m.viewerID
				m.heardAt = time.Now()
				switch rep.Type {
				case "state":
					m.asleep, m.holding = rep.Asleep, rep.Holding
					// Don't make the phone wait for a second, unrelated timer.
					// Periodic pulses repeat the high-water mark on congestion.
					changed := rep.InputAck > m.inputAck || rep.Cursor != nil
					m.inputAck, m.keyLayout = rep.InputAck, rep.KeyLayout
					send := m.route.Send
					push := changed && m.pulseEnabled && m.streaming && !m.preview && viewer != "" && m.pulseStop != nil
					p := m.pulseLocked()
					if push && rep.Cursor != nil && len(rep.Cursor.PNG) <= 32<<10 {
						p.Cursor = rep.Cursor
					}
					m.mu.Unlock()
					if push && send != nil {
						send(mesh.NotifyScreenPulse, p)
					}
					continue
				case "changed":
					m.recovery = videoRecovery{}
					send := m.route.Send
					active := m.streaming && viewer != ""
					m.mu.Unlock()
					if active && send != nil {
						send(mesh.NotifyScreenState, mesh.ScreenStatePush{Running: true, Permissions: rep.Permissions, Source: rep.source(), Note: rep.Note})
					}
					continue
				}
				if rep.Type == "started" && viewer != "" {
					m.recovery = videoRecovery{}
					m.streaming = true
				} else if rep.Type == "error" || rep.Type == "stopped" {
					m.streaming = false
				}
				m.mu.Unlock()
				select {
				case replies <- rep:
				default:
				}
				if rep.Type == "error" && viewer != "" && m.sink != nil {
					m.sink.NotifyPeer(viewer, mesh.NotifyScreenState, mesh.ScreenStatePush{
						Running:     false,
						Error:       rep.Error,
						Permissions: rep.Permissions,
					})
				}
			}
		case frameVideo, frameAudio:
			m.mu.Lock()
			viewer, route, feedback := m.viewerID, m.route, m.feedback
			active := m.cmd == cmd && m.streaming
			m.mu.Unlock()
			if !active || viewer == "" || route.Send == nil {
				continue
			}
			busy := route.Busy != nil && route.Busy()
			if typ == frameAudio {
				if a, ok := parseAudioFrame(payload, m.audioSeq.Add(1)); ok && !busy {
					route.Send(mesh.NotifyScreenAudio, a)
				}
				continue
			}
			if v, ok := parseVideoFrame(payload, m.videoSeq.Add(1)); ok {
				m.mu.Lock()
				send, refresh := m.recovery.step(busy, v.Keyframe, time.Now())
				if send {
					m.sentSeq = v.Seq
				}
				m.mu.Unlock()
				if refresh {
					_ = m.Keyframe(viewer)
				}
				if send {
					m.markVideo(feedback, &v, time.Now())
					route.Send(mesh.NotifyScreenVideo, v)
				}
			}
		}
	}
	_ = cmd.Wait()
	m.mu.Lock()
	if m.cmd == cmd {
		m.cmd = nil
		m.stdin = nil
		m.streaming = false
		m.holding = false
		m.stopABRLocked()
	}
	m.mu.Unlock()
}

const (
	pulseEvery = time.Second
	// helperSilence: it says something every second, except while it moves
	// windows of apps that are slow to answer.
	helperSilence = 20 * time.Second
	helperStuck   = "电脑的抓屏没有响应，正在重新启动"
)

// startPulseLocked looks after the picture once a second for as long as it
// runs, and tells a viewer that asked for it that it does.
func (m *Manager) startPulseLocked(tell bool) {
	m.stopPulseLocked()
	m.pulseEnabled = tell
	stop := make(chan struct{})
	m.pulseStop = stop
	m.heardAt = time.Now()
	go func() {
		ticker := time.NewTicker(pulseEvery)
		defer ticker.Stop()
		for {
			select {
			case <-stop:
				return
			case now := <-ticker.C:
				if !m.pulse(stop, tell, now) {
					return
				}
			}
		}
	}()
}

func (m *Manager) stopPulseLocked() {
	if m.pulseStop != nil {
		close(m.pulseStop)
		m.pulseStop = nil
	}
}

func (m *Manager) pulse(stop chan struct{}, tell bool, now time.Time) bool {
	m.mu.Lock()
	if m.pulseStop != stop || !m.streaming || m.viewerID == "" {
		m.mu.Unlock()
		return false
	}
	send, busy := m.route.Send, m.route.Busy != nil && m.route.Busy()
	if now.Sub(m.heardAt) > helperSilence {
		m.streaming = false
		m.pulseStop = nil
		m.stopABRLocked()
		m.restartHelperLocked()
		m.mu.Unlock()
		log.Print("screen: helper stopped answering, restarting it")
		if send != nil {
			send(mesh.NotifyScreenState, mesh.ScreenStatePush{Error: helperStuck, Permissions: mesh.ScreenPermissions{ScreenRecording: true, Accessibility: true}})
		}
		return false
	}
	// Frames were dropped and then the screen went still: no next frame
	// comes to notice it.
	if m.recovery.waiting && !busy && now.Sub(m.recovery.requested) >= pulseEvery {
		m.recovery.requested = now
		_ = m.sendCmdLocked(map[string]any{"cmd": "keyframe"})
	}
	p := m.pulseLocked()
	m.mu.Unlock()
	if tell && send != nil {
		send(mesh.NotifyScreenPulse, p)
	}
	return true
}

func (m *Manager) pulseLocked() mesh.ScreenPulse {
	p := mesh.ScreenPulse{Seq: m.sentSeq, Asleep: m.asleep}
	if !m.preview {
		p.InputAck, p.KeyLayout = m.inputAck, m.keyLayout
	}
	return p
}

func (m *Manager) stopABRLocked() {
	if m.abrStop != nil {
		close(m.abrStop)
		m.abrStop = nil
	}
}

func (m *Manager) startABRLocked(peerID string, maxKbps int) {
	m.stopABRLocked()
	qs, ok := m.sink.(QueueStatsSink)
	if !ok {
		return
	}
	stop := make(chan struct{})
	m.abrStop = stop
	abr := newABRController(abrInitialKbps, maxKbps)
	go func() {
		ticker := time.NewTicker(abrTickEvery)
		defer ticker.Stop()
		for {
			select {
			case <-stop:
				return
			case <-ticker.C:
				q, c := qs.QueueStats(peerID)
				nextKbps, changed := abr.step(q, c)
				if !changed {
					continue
				}
				m.mu.Lock()
				stillActive := m.abrStop == stop && m.streaming && m.viewerID == peerID && m.stdin != nil
				if stillActive {
					_ = m.sendCmdLocked(map[string]any{
						"cmd":         "setBitrate",
						"bitrateKbps": nextKbps,
					})
				}
				m.mu.Unlock()
				if !stillActive {
					return
				}
			}
		}
	}()
}

func parseVideoFrame(payload []byte, seq uint64) (mesh.ScreenVideoPush, bool) {
	if len(payload) < 17 {
		return mesh.ScreenVideoPush{}, false
	}
	ptsUs := int64(binary.BigEndian.Uint64(payload[0:8]))
	flags := payload[8]
	w := int(binary.BigEndian.Uint16(payload[9:11]))
	h := int(binary.BigEndian.Uint16(payload[11:13]))
	spsLen := int(binary.BigEndian.Uint16(payload[13:15]))
	ppsLen := int(binary.BigEndian.Uint16(payload[15:17]))
	off := 17
	if off+spsLen+ppsLen > len(payload) {
		return mesh.ScreenVideoPush{}, false
	}
	var sps, pps []byte
	if spsLen > 0 {
		sps = append([]byte(nil), payload[off:off+spsLen]...)
		off += spsLen
	}
	if ppsLen > 0 {
		pps = append([]byte(nil), payload[off:off+ppsLen]...)
		off += ppsLen
	}
	data := append([]byte(nil), payload[off:]...)
	if len(data) == 0 {
		return mesh.ScreenVideoPush{}, false
	}
	return mesh.ScreenVideoPush{
		Seq:      seq,
		PTSUs:    ptsUs,
		Keyframe: (flags & 1) != 0,
		Width:    w,
		Height:   h,
		SPS:      sps,
		PPS:      pps,
		Data:     data,
	}, true
}

func parseAudioFrame(payload []byte, seq uint64) (mesh.ScreenAudioPush, bool) {
	if len(payload) < 14 {
		return mesh.ScreenAudioPush{}, false
	}
	ptsUs := int64(binary.BigEndian.Uint64(payload[0:8]))
	sr := int(binary.BigEndian.Uint32(payload[8:12]))
	ch := int(payload[12])
	data := append([]byte(nil), payload[13:]...)
	if len(data) == 0 {
		return mesh.ScreenAudioPush{}, false
	}
	return mesh.ScreenAudioPush{
		Seq:        seq,
		PTSUs:      ptsUs,
		SampleRate: sr,
		Channels:   ch,
		Data:       data,
	}, true
}

func (m *Manager) sendCmdLocked(v any) error {
	if m.stdin == nil {
		return errors.New("screen helper not running")
	}
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	b = append(b, '\n')
	_, err = m.stdin.Write(b)
	return err
}

func (m *Manager) drainRepliesLocked() {
	if m.waitCh == nil {
		return
	}
	for {
		select {
		case _, ok := <-m.waitCh:
			if !ok {
				return
			}
		default:
			return
		}
	}
}

func (m *Manager) awaitReply(ctx context.Context, ch chan helperReply, wantType string) (helperReply, error) {
	return m.awaitReplyFor(ctx, ch, wantType, 5*time.Second)
}

func (m *Manager) awaitReplyFor(ctx context.Context, ch chan helperReply, wantType string, patience time.Duration) (helperReply, error) {
	timer := time.NewTimer(patience)
	defer timer.Stop()
	for {
		select {
		case rep, ok := <-ch:
			if !ok {
				return helperReply{}, errors.New("屏幕共享组件已退出，请重试")
			}
			if rep.Type == wantType || rep.Type == "error" {
				return rep, nil
			}
		case <-timer.C:
			log.Printf("screen: timed out waiting for helper reply %s", wantType)
			return helperReply{}, errors.New("屏幕共享组件响应超时")
		case <-ctx.Done():
			return helperReply{}, ctx.Err()
		}
	}
}

// List returns available displays and macOS permission state.
func (m *Manager) List(ctx context.Context) (mesh.ScreenListResponse, error) {
	m.controlMu.Lock()
	defer m.controlMu.Unlock()
	if err := ctx.Err(); err != nil {
		return mesh.ScreenListResponse{}, err
	}
	if runtime.GOOS != "darwin" {
		return mesh.ScreenListResponse{Supported: false, Reason: "当前系统暂不支持屏幕共享（仅支持 macOS 13+）"}, nil
	}
	m.mu.Lock()
	// Restart idle helper so freshly granted macOS TCC permissions
	// (Screen Recording / Accessibility) are picked up immediately.
	if !m.streaming && m.cmd != nil && !m.holding {
		m.restartHelperLocked()
	}
	if err := m.ensureHelperLocked(); err != nil {
		m.mu.Unlock()
		return mesh.ScreenListResponse{Supported: false, Reason: err.Error()}, nil
	}
	m.drainRepliesLocked()
	ch := m.waitCh
	err := m.sendCmdLocked(map[string]any{"cmd": "list"})
	m.mu.Unlock()
	if err != nil {
		return mesh.ScreenListResponse{}, err
	}
	rep, err := m.awaitReply(ctx, ch, "list")
	if err != nil {
		return mesh.ScreenListResponse{}, err
	}
	return mesh.ScreenListResponse{
		Supported:   true,
		CanPreview:  true,
		Displays:    rep.Displays,
		Permissions: rep.Permissions,
		Reason:      rep.Error,
		Clipboard:   rep.Clipboard,

		Windows:      rep.CanWindow,
		FocusWindow:  rep.CanFocus && rep.Permissions.Accessibility,
		PhoneDisplay: rep.CanPhone,
	}, nil
}

// Zero is reserved for callers local to this process.
func (m *Manager) isViewerLocked(peerID string, connID uint64) bool {
	return m.streaming && peerID != "" && m.viewerID == peerID && (connID == 0 || m.connID == connID)
}

func (m *Manager) canControlLocked(peerID string, connID uint64) bool {
	return !m.preview && m.isViewerLocked(peerID, connID)
}

// Windows lists what the active viewer could see alone. Titles tell a lot,
// so nobody else is told, and none are logged.
func (m *Manager) Windows(ctx context.Context, peerID string) (mesh.ScreenWindowsResponse, error) {
	return m.ViewerWindows(ctx, peerID, 0, mesh.ScreenWindowsRequest{})
}

// ViewerWindows only sends window images on the connection carrying the screen.
func (m *Manager) ViewerWindows(ctx context.Context, peerID string, connID uint64, req mesh.ScreenWindowsRequest) (mesh.ScreenWindowsResponse, error) {
	if req.Scope != "" && req.Scope != "apps" && req.Scope != "switcher" {
		return mesh.ScreenWindowsResponse{}, errors.New("未知窗口范围")
	}
	apps := req.Scope == "apps"
	rep, err := m.viewerWindowCommand(ctx, peerID, connID, "windows", map[string]any{
		"thumbnails": req.Thumbnails && !apps, "scope": req.Scope,
	})
	if err != nil {
		return mesh.ScreenWindowsResponse{}, err
	}
	if apps && len(rep.Windows) > 12 {
		rep.Windows = rep.Windows[:12]
	}
	for i := range rep.Windows {
		if apps {
			rep.Windows[i].Title = ""
		}
		if req.Scope == "" || i >= 12 || len(rep.Windows[i].Icon) > 12<<10 {
			rep.Windows[i].Icon = nil
		}
		if apps || !req.Thumbnails || i >= 8 || len(rep.Windows[i].Thumbnail) > 16<<10 {
			rep.Windows[i].Thumbnail = nil
		}
	}
	if rep.Windows == nil {
		rep.Windows = []mesh.ScreenWindow{}
	}
	return mesh.ScreenWindowsResponse{Windows: rep.Windows}, nil
}

// FocusWindow raises one visible window without changing the capture source.
func (m *Manager) FocusWindow(ctx context.Context, peerID string, connID uint64, req mesh.ScreenFocusRequest) error {
	if req.Previous == (req.WindowID != 0) {
		return errors.New("请选择一个窗口")
	}
	_, err := m.viewerWindowCommand(ctx, peerID, connID, "focus", map[string]any{"windowId": req.WindowID, "previous": req.Previous})
	return err
}

func (m *Manager) viewerWindowCommand(ctx context.Context, peerID string, connID uint64, method string, cmd map[string]any) (helperReply, error) {
	m.controlMu.Lock()
	defer m.controlMu.Unlock()
	if err := ctx.Err(); err != nil {
		return helperReply{}, err
	}
	m.mu.Lock()
	if !m.canControlLocked(peerID, connID) {
		m.mu.Unlock()
		return helperReply{}, errors.New("未在投屏中")
	}
	m.drainRepliesLocked()
	ch := m.waitCh
	m.windowListID++
	id := m.windowListID
	cmd["cmd"], cmd["id"] = method, id
	err := m.sendCmdLocked(cmd)
	m.mu.Unlock()
	if err != nil {
		return helperReply{}, errors.New("屏幕共享组件已退出，请重试")
	}
	var rep helperReply
	for {
		rep, err = m.awaitReply(ctx, ch, method)
		if err != nil {
			return helperReply{}, err
		}
		if rep.Type == "error" || (rep.ID == 0 && method == "windows") || rep.ID == id {
			break
		}
	}
	if rep.Type == "error" || rep.Error != "" {
		return helperReply{}, errors.New(rep.Error)
	}
	// A disconnect can race the capture. Never give the new viewer the old list.
	m.mu.Lock()
	still := m.canControlLocked(peerID, connID)
	m.mu.Unlock()
	if !still {
		return helperReply{}, errors.New("未在投屏中")
	}
	return rep, nil
}

// Permissions checks macOS Screen Recording and Accessibility authorization
// without triggering a system permission prompt.
func (m *Manager) Permissions(ctx context.Context) (mesh.ScreenPermissions, error) {
	m.controlMu.Lock()
	defer m.controlMu.Unlock()
	if err := ctx.Err(); err != nil {
		return mesh.ScreenPermissions{}, err
	}
	if runtime.GOOS != "darwin" {
		return mesh.ScreenPermissions{}, errors.New("当前系统暂不支持屏幕共享（仅支持 macOS 13+）")
	}
	m.mu.Lock()
	// Restart idle helper so macOS re-evaluates cached TCC permission state.
	if !m.streaming && m.cmd != nil && !m.holding {
		m.restartHelperLocked()
	}
	if err := m.ensureHelperLocked(); err != nil {
		m.mu.Unlock()
		return mesh.ScreenPermissions{}, err
	}
	m.drainRepliesLocked()
	ch := m.waitCh
	err := m.sendCmdLocked(map[string]any{"cmd": "permissions"})
	m.mu.Unlock()
	if err != nil {
		return mesh.ScreenPermissions{}, err
	}
	rep, err := m.awaitReply(ctx, ch, "permissions")
	if err != nil {
		return mesh.ScreenPermissions{}, err
	}
	return rep.Permissions, nil
}

// RequestPermission triggers the macOS permission prompt (when the helper is
// available) so Alcove appears in System Settings, and opens the corresponding
// Privacy & Security pane.
func (m *Manager) RequestPermission(ctx context.Context, kind string) (mesh.ScreenPermissions, error) {
	m.controlMu.Lock()
	defer m.controlMu.Unlock()
	if err := ctx.Err(); err != nil {
		return mesh.ScreenPermissions{}, err
	}
	if runtime.GOOS != "darwin" {
		return mesh.ScreenPermissions{}, errors.New("当前系统暂不支持屏幕共享（仅支持 macOS 13+）")
	}
	var perms mesh.ScreenPermissions
	var helperErr error
	m.mu.Lock()
	if err := m.ensureHelperLocked(); err != nil {
		m.mu.Unlock()
		helperErr = err
	} else {
		m.drainRepliesLocked()
		ch := m.waitCh
		err := m.sendCmdLocked(map[string]any{"cmd": "requestPermission", "kind": kind})
		m.mu.Unlock()
		if err != nil {
			helperErr = err
		} else if rep, err := m.awaitReply(ctx, ch, "permissions"); err != nil {
			helperErr = err
		} else {
			perms = rep.Permissions
		}
	}
	if err := OpenPermissionSettings(kind); err != nil {
		return perms, err
	}
	return perms, helperErr
}

// permissionSettingsURL returns the macOS System Settings deep link for kind.
func permissionSettingsURL(kind string) string {
	switch kind {
	case PermissionScreenRecording:
		return "x-apple.systempreferences:com.apple.preference.security?Privacy_ScreenCapture"
	case PermissionAccessibility:
		return "x-apple.systempreferences:com.apple.preference.security?Privacy_Accessibility"
	default:
		return "x-apple.systempreferences:com.apple.preference.security?Privacy"
	}
}

// OpenPermissionSettings opens the macOS System Settings pane for kind.
func OpenPermissionSettings(kind string) error {
	if runtime.GOOS != "darwin" {
		return nil
	}
	return exec.Command("open", permissionSettingsURL(kind)).Start()
}

func (m *Manager) screenRoute(peerID string, connID uint64) mesh.ScreenRoute {
	if router, ok := m.sink.(interface {
		ScreenRoute(string, uint64) mesh.ScreenRoute
	}); ok {
		return router.ScreenRoute(peerID, connID)
	}
	if m.sink == nil {
		return mesh.ScreenRoute{}
	}
	return mesh.ScreenRoute{Send: func(method string, data any) { m.sink.NotifyPeer(peerID, method, data) }}
}

func fastRelayProfile(req mesh.ScreenStartRequest) mesh.ScreenStartRequest {
	if req.MaxWidth <= 0 || req.MaxWidth > 1920 {
		req.MaxWidth = 1920
	}
	if req.FPS <= 0 || req.FPS > 60 {
		req.FPS = 60
	}
	if req.BitrateKbps <= 0 || req.BitrateKbps > 4000 {
		req.BitrateKbps = 4000
	}
	req.MaxKbps = min(req.MaxKbps, 4000)
	return req
}

// viewerReplaced tells a viewer that another one took its place. The phones
// know it by 另一台设备, so as not to take the screen back by themselves.
const viewerReplaced = "另一台设备开始观看这台电脑，这里的画面已停止"

// A peek never requests a different window layout, audio or pointer.
func previewProfile(req mesh.ScreenStartRequest) mesh.ScreenStartRequest {
	return mesh.ScreenStartRequest{Preview: true, DisplayID: req.DisplayID, MaxWidth: 800,
		FPS: 10, BitrateKbps: 650, MaxKbps: 650, FrameFeedback: req.FrameFeedback, Pulse: req.Pulse}
}

// Start begins screen + audio capture for peerID.
func (m *Manager) Start(ctx context.Context, peerID string, connID uint64, req mesh.ScreenStartRequest) (mesh.ScreenStartResponse, error) {
	m.controlMu.Lock()
	defer m.controlMu.Unlock()
	if err := ctx.Err(); err != nil {
		return mesh.ScreenStartResponse{}, err
	}
	route := m.screenRoute(peerID, connID)
	if route.Send == nil && m.sink != nil {
		return mesh.ScreenStartResponse{}, errors.New("远程桌面连接已断开")
	}
	if req.Preview {
		req = previewProfile(req)
	}
	if route.FastRelay {
		req = fastRelayProfile(req)
	}
	req = capBitrate(req)
	m.mu.Lock()
	if req.Preview && m.streaming && m.viewerID != "" && (m.viewerID != peerID || !m.preview) {
		m.mu.Unlock()
		return mesh.ScreenStartResponse{}, errors.New("另一台设备正在使用远程桌面，无法预览")
	}
	if err := m.ensureHelperLocked(); err != nil {
		m.mu.Unlock()
		return mesh.ScreenStartResponse{}, err
	}
	if m.streaming && m.viewerID != "" && m.viewerID != peerID && m.sink != nil {
		// Off this goroutine: the old viewer's connection must not hold up
		// the new one. The permissions are fine: it was watching.
		go m.sink.NotifyPeer(m.viewerID, mesh.NotifyScreenState, mesh.ScreenStatePush{
			Error:       viewerReplaced,
			Permissions: mesh.ScreenPermissions{ScreenRecording: true, Accessibility: true},
		})
	}
	m.stopABRLocked()
	m.stopPulseLocked()
	m.sentSeq, m.asleep = 0, false
	m.route = route
	m.feedback = newFrameFeedback(req, route.FastRelay)
	if m.feedback != nil {
		req.BitrateKbps = m.feedback.rate
	}
	m.viewerID = peerID
	m.connID = connID
	m.preview = req.Preview
	m.inputAck, m.keyLayout = 0, ""
	m.inputSent, m.inputFailed = false, false
	m.streaming = true
	m.videoSeq.Store(0)
	m.audioSeq.Store(0)
	m.drainRepliesLocked()
	ch := m.waitCh
	initial := req.BitrateKbps
	if initial <= 0 && req.MaxKbps > 0 {
		initial = min(abrInitialKbps, req.MaxKbps)
	}
	err := m.sendCmdLocked(map[string]any{
		"cmd":         "start",
		"localCursor": req.LocalCursor,
		"preview":     req.Preview,
		"displayId":   req.DisplayID,
		"maxWidth":    req.MaxWidth,
		"fps":         req.FPS,
		"bitrateKbps": initial,
		"audio":       req.Audio,
		"windowId":    req.WindowID,
		"fitWidth":    req.FitWidth,
		"fitHeight":   req.FitHeight,
	})
	m.mu.Unlock()
	var rep helperReply
	if err == nil {
		patience := 5 * time.Second
		if req.FitWidth > 0 || m.isHolding() {
			// macOS takes its time to bring a display up or down.
			patience = 25 * time.Second
		}
		rep, err = m.awaitReplyFor(ctx, ch, "started", patience)
	}
	if err != nil {
		// A stuck start cannot process a queued stop. Discard this helper
		// so neither a late reply nor a hung capture affects the next start.
		m.mu.Lock()
		if m.waitCh == ch {
			m.streaming = false
			m.route = mesh.ScreenRoute{}
			m.viewerID = ""
			m.connID = 0
			m.stopABRLocked()
			m.stopPulseLocked()
			m.restartHelperLocked()
		}
		m.mu.Unlock()
		return mesh.ScreenStartResponse{}, err
	}
	if rep.Type == "error" {
		m.Stop(peerID)
		return mesh.ScreenStartResponse{}, errors.New(rep.Error)
	}
	m.mu.Lock()
	m.clipboard = rep.Clipboard
	if m.viewerID == peerID {
		m.streaming = true
		m.startPulseLocked(req.Pulse)
		if req.BitrateKbps <= 0 {
			m.startABRLocked(peerID, req.MaxKbps)
		} else {
			m.stopABRLocked()
		}
	}
	m.mu.Unlock()
	log.Printf("screen: capture started, accessibility=%t size=%dx%d fps=%d fastRelay=%t localCursor=%t", rep.Permissions.Accessibility, rep.Width, rep.Height, rep.FPS, route.FastRelay, rep.LocalCursor)
	return mesh.ScreenStartResponse{
		OrderedInput:  true,
		InputFeedback: req.Pulse && rep.InputFeedback && !req.Preview,
		DisplayID:     rep.DisplayID,
		Width:         rep.Width,
		Height:        rep.Height,
		FPS:           rep.FPS,
		VideoCodec:    rep.VideoCodec,
		LocalCursor:   req.LocalCursor && rep.LocalCursor,
		AudioCodec:    rep.AudioCodec,
		SampleRate:    rep.SampleRate,
		Channels:      rep.Channels,
		Permissions:   rep.Permissions,
		Clipboard:     rep.Clipboard && !req.Preview,
		Source:        rep.source(),
		Note:          rep.Note,
	}, nil
}

func (m *Manager) isHolding() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.holding
}

// Stop halts active screen capture if peerID owns it (or always when peerID == "").
func (m *Manager) Stop(peerID string) {
	m.StopSession(peerID, 0)
}

// StopSession ignores delayed stop requests from a previous viewer connection.
func (m *Manager) StopSession(peerID string, connID uint64) {
	m.mu.Lock()
	if (peerID != "" && m.viewerID != peerID) || (connID != 0 && m.connID != connID) {
		m.mu.Unlock()
		return
	}
	m.streaming = false
	m.route = mesh.ScreenRoute{}
	m.viewerID = ""
	m.connID = 0
	m.stopABRLocked()
	m.stopPulseLocked()
	if m.stdin != nil {
		_ = m.sendCmdLocked(map[string]any{"cmd": "stop"})
	}
	m.mu.Unlock()
}

// OnPeerDisconnected stops capture when the viewing connection drops.
func (m *Manager) OnPeerDisconnected(peerID string, connID uint64) {
	if peerID != "" {
		m.StopSession(peerID, connID)
	}
}

// Keyframe requests an immediate H.264 IDR frame.
func (m *Manager) Keyframe(peerID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.streaming || m.viewerID != peerID {
		return errors.New("未在投屏中")
	}
	return m.sendCmdLocked(map[string]any{"cmd": "keyframe"})
}

// Input injects a mouse/keyboard event from the active viewer.
func (m *Manager) Input(peerID string, req mesh.ScreenInputRequest) error {
	return m.ViewerInput(peerID, 0, req)
}

// ViewerInput also checks the connection: packets from an old path must not
// reach a fresh viewer on the same phone.
func (m *Manager) ViewerInput(peerID string, connID uint64, req mesh.ScreenInputRequest) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.isViewerLocked(peerID, connID) {
		return errors.New("未在投屏中")
	}
	if req.Kind == "frameAck" {
		return m.frameAckLocked(req.ProbeID, time.Now())
	}
	if m.preview {
		return errors.New("预览时不能操作电脑")
	}
	err := m.sendCmdLocked(map[string]any{
		"cmd":       "input",
		"inputID":   req.InputID,
		"kind":      req.Kind,
		"x":         req.X,
		"y":         req.Y,
		"deltaX":    req.DeltaX,
		"deltaY":    req.DeltaY,
		"keyCode":   req.KeyCode,
		"modifiers": req.Modifiers,
		"text":      req.Text,
	})
	// Record only the first delivery and first failure per stream. Never
	// log the input payload, which can contain typed text or key codes.
	if err == nil && !m.inputSent {
		m.inputSent = true
		log.Print("screen: first input written to helper")
	} else if err != nil && !m.inputFailed {
		m.inputFailed = true
		log.Print("screen: input write to helper failed")
	}
	return err
}

// Close shuts down the screen helper process.
func (m *Manager) Close() {
	m.mu.Lock()
	cmd := m.cmd
	stdin := m.stdin
	m.cmd = nil
	m.stdin = nil
	m.streaming = false
	m.route = mesh.ScreenRoute{}
	m.viewerID = ""
	m.stopABRLocked()
	m.stopPulseLocked()
	holding, gone := m.holding, m.waitCh
	m.holding = false
	m.mu.Unlock()
	if stdin != nil {
		_ = stdin.Close()
	}
	if cmd != nil && cmd.Process != nil {
		if holding {
			// It puts the person's windows back; its replies end with it.
			timer := time.NewTimer(3 * time.Second)
			defer timer.Stop()
			for open := true; open; {
				select {
				case _, open = <-gone:
				case <-timer.C:
					open = false
				}
			}
		}
		_ = cmd.Process.Kill()
	}
}
