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

// abrController implements AIMD adaptive bitrate control with no artificial
// upper bandwidth cap: it ramps up smoothly while the direct send queue is
// clear and backs off immediately when congestion builds.
type abrController struct {
	kbps       int
	clearTicks int
}

func newABRController(initialKbps int) *abrController {
	if initialKbps < abrMinKbps {
		initialKbps = abrInitialKbps
	}
	return &abrController{kbps: initialKbps}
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
		// (at least +1000 kbps) with no artificial cap.
		a.clearTicks++
		if a.clearTicks >= 2 {
			a.clearTicks = 0
			inc := max(1000, a.kbps/4)
			a.kbps += inc
			// Guard against int overflow on very long idle streams.
			if a.kbps > 200_000 {
				a.kbps = 200_000
			}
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

	mu          sync.Mutex
	cmd         *exec.Cmd
	stdin       io.WriteCloser
	route       mesh.ScreenRoute
	viewerID    string
	connID      uint64
	streaming   bool
	inputSent   bool
	inputFailed bool
	abrStop     chan struct{}
	waitCh      chan helperReply
	videoSeq    atomic.Uint64
	audioSeq    atomic.Uint64
}

type helperReply struct {
	Type        string                 `json:"type"`
	Displays    []mesh.ScreenDisplay   `json:"displays,omitempty"`
	Permissions mesh.ScreenPermissions `json:"permissions,omitempty"`
	DisplayID   uint32                 `json:"displayId,omitempty"`
	Width       int                    `json:"width,omitempty"`
	Height      int                    `json:"height,omitempty"`
	FPS         int                    `json:"fps,omitempty"`
	LocalCursor bool                   `json:"localCursor,omitempty"`
	VideoCodec  string                 `json:"videoCodec,omitempty"`
	AudioCodec  string                 `json:"audioCodec,omitempty"`
	SampleRate  int                    `json:"sampleRate,omitempty"`
	Channels    int                    `json:"channels,omitempty"`
	Error       string                 `json:"error,omitempty"`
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
		_ = m.cmd.Process.Kill()
	}
	m.cmd = nil
}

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
	var recovery videoRecovery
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
				if rep.Type == "started" && viewer != "" {
					recovery = videoRecovery{}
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
			viewer, route := m.viewerID, m.route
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
				send, refresh := recovery.step(busy, v.Keyframe, time.Now())
				if refresh {
					_ = m.Keyframe(viewer)
				}
				if send {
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
		m.stopABRLocked()
	}
	m.mu.Unlock()
}

func (m *Manager) stopABRLocked() {
	if m.abrStop != nil {
		close(m.abrStop)
		m.abrStop = nil
	}
}

func (m *Manager) startABRLocked(peerID string, initialKbps int) {
	m.stopABRLocked()
	qs, ok := m.sink.(QueueStatsSink)
	if !ok {
		return
	}
	stop := make(chan struct{})
	m.abrStop = stop
	abr := newABRController(initialKbps)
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
	timer := time.NewTimer(5 * time.Second)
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
	if !m.streaming && m.cmd != nil {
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
		Displays:    rep.Displays,
		Permissions: rep.Permissions,
		Reason:      rep.Error,
	}, nil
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
	if !m.streaming && m.cmd != nil {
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

// Leave room for AAC, base64, envelope overhead and control traffic on the
// 60 KiB/s relay, including for older clients asking for the direct profile.
func relayProfile(req mesh.ScreenStartRequest) mesh.ScreenStartRequest {
	if req.MaxWidth <= 0 || req.MaxWidth > 1600 {
		req.MaxWidth = 1600
	}
	if req.FPS <= 0 || req.FPS > 15 {
		req.FPS = 15
	}
	if req.BitrateKbps <= 0 || req.BitrateKbps > 210 {
		req.BitrateKbps = 210
	}
	return req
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
	if route.LimitedRelay {
		req = relayProfile(req)
	} else if route.FastRelay {
		if req.MaxWidth <= 0 || req.MaxWidth > 1920 {
			req.MaxWidth = 1920
		}
		if req.FPS <= 0 || req.FPS > 30 {
			req.FPS = 30
		}
		if req.BitrateKbps <= 0 || req.BitrateKbps > 4000 {
			req.BitrateKbps = 4000
		}
	}
	m.mu.Lock()
	if err := m.ensureHelperLocked(); err != nil {
		m.mu.Unlock()
		return mesh.ScreenStartResponse{}, err
	}
	m.stopABRLocked()
	m.route = route
	m.viewerID = peerID
	m.connID = connID
	m.inputSent, m.inputFailed = false, false
	m.streaming = true
	m.videoSeq.Store(0)
	m.audioSeq.Store(0)
	m.drainRepliesLocked()
	ch := m.waitCh
	err := m.sendCmdLocked(map[string]any{
		"cmd":          "start",
		"displayId":    req.DisplayID,
		"maxWidth":     req.MaxWidth,
		"fps":          req.FPS,
		"bitrateKbps":  req.BitrateKbps,
		"audio":        req.Audio,
		"limitedRelay": route.LimitedRelay,
		"localCursor":  req.LocalCursor,
	})
	m.mu.Unlock()
	var rep helperReply
	if err == nil {
		rep, err = m.awaitReply(ctx, ch, "started")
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
	if m.viewerID == peerID {
		m.streaming = true
		if req.BitrateKbps <= 0 {
			m.startABRLocked(peerID, abrInitialKbps)
		} else {
			m.stopABRLocked()
		}
	}
	m.mu.Unlock()
	log.Printf("screen: capture started, accessibility=%t size=%dx%d fps=%d limitedRelay=%t localCursor=%t", rep.Permissions.Accessibility, rep.Width, rep.Height, rep.FPS, route.LimitedRelay, rep.LocalCursor)
	return mesh.ScreenStartResponse{
		DisplayID:   rep.DisplayID,
		Width:       rep.Width,
		Height:      rep.Height,
		FPS:         rep.FPS,
		VideoCodec:  rep.VideoCodec,
		LocalCursor: rep.LocalCursor,
		AudioCodec:  rep.AudioCodec,
		SampleRate:  rep.SampleRate,
		Channels:    rep.Channels,
		Permissions: rep.Permissions,
	}, nil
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
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.streaming || m.viewerID != peerID {
		return errors.New("未在投屏中")
	}
	err := m.sendCmdLocked(map[string]any{
		"cmd":       "input",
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
	m.mu.Unlock()
	if stdin != nil {
		_ = stdin.Close()
	}
	if cmd != nil && cmd.Process != nil {
		_ = cmd.Process.Kill()
	}
}
