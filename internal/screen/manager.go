package screen

import (
	"bufio"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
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

// Sink delivers live screen notifications strictly over direct/P2P sessions.
type Sink interface {
	NotifyPeerDirect(deviceID, method string, params any) bool
}

// Manager runs alcove-screen-helper on demand and bridges its H.264/AAC
// streams and CGEvent input to a direct-only mesh peer.
type Manager struct {
	sink Sink

	mu        sync.Mutex
	cmd       *exec.Cmd
	stdin     io.WriteCloser
	viewerID  string
	connID    uint64
	streaming bool
	waitCh    chan helperReply
	videoSeq  atomic.Uint64
	audioSeq  atomic.Uint64
}

type helperReply struct {
	Type        string                 `json:"type"`
	Displays    []mesh.ScreenDisplay   `json:"displays,omitempty"`
	Permissions mesh.ScreenPermissions `json:"permissions,omitempty"`
	DisplayID   uint32                 `json:"displayId,omitempty"`
	Width       int                    `json:"width,omitempty"`
	Height      int                    `json:"height,omitempty"`
	FPS         int                    `json:"fps,omitempty"`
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
	go m.readLoop(cmd, stdout)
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

func (m *Manager) readLoop(cmd *exec.Cmd, stdout io.Reader) {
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
				ch := m.waitCh
				viewer := m.viewerID
				if rep.Type == "started" && viewer != "" {
					m.streaming = true
				} else if rep.Type == "error" || rep.Type == "stopped" {
					m.streaming = false
				}
				m.mu.Unlock()
				select {
				case ch <- rep:
				default:
				}
				if rep.Type == "error" && viewer != "" && m.sink != nil {
					m.sink.NotifyPeerDirect(viewer, mesh.NotifyScreenState, mesh.ScreenStatePush{
						Running:     false,
						Error:       rep.Error,
						Permissions: rep.Permissions,
					})
				}
			}
		case frameVideo:
			if v, ok := parseVideoFrame(payload, m.videoSeq.Add(1)); ok {
				m.mu.Lock()
				viewer := m.viewerID
				active := m.streaming
				m.mu.Unlock()
				if active && viewer != "" && m.sink != nil {
					m.sink.NotifyPeerDirect(viewer, mesh.NotifyScreenVideo, v)
				}
			}
		case frameAudio:
			if a, ok := parseAudioFrame(payload, m.audioSeq.Add(1)); ok {
				m.mu.Lock()
				viewer := m.viewerID
				active := m.streaming
				m.mu.Unlock()
				if active && viewer != "" && m.sink != nil {
					m.sink.NotifyPeerDirect(viewer, mesh.NotifyScreenAudio, a)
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
	}
	m.mu.Unlock()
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
		case <-m.waitCh:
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
		case rep := <-ch:
			if rep.Type == wantType || rep.Type == "error" {
				return rep, nil
			}
		case <-timer.C:
			return helperReply{}, errors.New("屏幕共享组件响应超时")
		case <-ctx.Done():
			return helperReply{}, ctx.Err()
		}
	}
}

// List returns available displays and macOS permission state.
func (m *Manager) List(ctx context.Context) (mesh.ScreenListResponse, error) {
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

// Start begins screen + audio capture for peerID (direct/P2P session only).
func (m *Manager) Start(ctx context.Context, peerID string, connID uint64, req mesh.ScreenStartRequest) (mesh.ScreenStartResponse, error) {
	m.mu.Lock()
	if err := m.ensureHelperLocked(); err != nil {
		m.mu.Unlock()
		return mesh.ScreenStartResponse{}, err
	}
	m.viewerID = peerID
	m.connID = connID
	m.streaming = true
	m.videoSeq.Store(0)
	m.audioSeq.Store(0)
	m.drainRepliesLocked()
	ch := m.waitCh
	err := m.sendCmdLocked(map[string]any{
		"cmd":         "start",
		"displayId":   req.DisplayID,
		"maxWidth":    req.MaxWidth,
		"fps":         req.FPS,
		"bitrateKbps": req.BitrateKbps,
		"audio":       req.Audio,
	})
	m.mu.Unlock()
	if err != nil {
		return mesh.ScreenStartResponse{}, err
	}
	rep, err := m.awaitReply(ctx, ch, "started")
	if err != nil {
		m.Stop(peerID)
		return mesh.ScreenStartResponse{}, err
	}
	if rep.Type == "error" {
		m.Stop(peerID)
		return mesh.ScreenStartResponse{}, errors.New(rep.Error)
	}
	m.mu.Lock()
	if m.viewerID == peerID {
		m.streaming = true
	}
	m.mu.Unlock()
	return mesh.ScreenStartResponse{
		DisplayID:   rep.DisplayID,
		Width:       rep.Width,
		Height:      rep.Height,
		FPS:         rep.FPS,
		VideoCodec:  rep.VideoCodec,
		AudioCodec:  rep.AudioCodec,
		SampleRate:  rep.SampleRate,
		Channels:    rep.Channels,
		Permissions: rep.Permissions,
	}, nil
}

// Stop halts active screen capture if peerID owns it (or always when peerID == "").
func (m *Manager) Stop(peerID string) {
	m.mu.Lock()
	if peerID != "" && m.viewerID != peerID {
		m.mu.Unlock()
		return
	}
	m.streaming = false
	m.viewerID = ""
	m.connID = 0
	if m.stdin != nil {
		_ = m.sendCmdLocked(map[string]any{"cmd": "stop"})
	}
	m.mu.Unlock()
}

// OnPeerDisconnected stops capture when the viewing connection drops.
func (m *Manager) OnPeerDisconnected(peerID string, connID uint64) {
	m.mu.Lock()
	match := m.viewerID == peerID && (connID == 0 || m.connID == connID)
	m.mu.Unlock()
	if match {
		m.Stop(peerID)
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
	return m.sendCmdLocked(map[string]any{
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
}

// Close shuts down the screen helper process.
func (m *Manager) Close() {
	m.mu.Lock()
	cmd := m.cmd
	stdin := m.stdin
	m.cmd = nil
	m.stdin = nil
	m.streaming = false
	m.viewerID = ""
	m.mu.Unlock()
	if stdin != nil {
		_ = stdin.Close()
	}
	if cmd != nil && cmd.Process != nil {
		_ = cmd.Process.Kill()
	}
}
