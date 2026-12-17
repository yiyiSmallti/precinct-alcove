//go:build darwin && cgo

package speech

/*
#cgo darwin LDFLAGS: -framework AVFoundation -framework AudioToolbox -framework CoreAudio -framework Foundation
#include <stdlib.h>
#include "recorder_darwin.h"
*/
import "C"

import (
	"context"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unsafe"
)

var (
	darwinHandlesMu sync.RWMutex
	darwinHandles   = map[uintptr]*pcmCollector{}
	darwinNextID    atomic.Uintptr
)

//export alcoveGoOnPCM
func alcoveGoOnPCM(handleID C.uintptr_t, samples *C.int16_t, count C.int) {
	if count <= 0 || samples == nil {
		return
	}
	darwinHandlesMu.RLock()
	col := darwinHandles[uintptr(handleID)]
	darwinHandlesMu.RUnlock()
	if col == nil {
		return
	}
	raw := unsafe.Slice((*int16)(unsafe.Pointer(samples)), int(count))
	cp := make([]int16, len(raw))
	copy(cp, raw)
	col.Push(cp)
}

type darwinRecorder struct{}

// NewPlatformRecorder returns macOS's native AVFoundation + AudioToolbox recorder.
func NewPlatformRecorder(_ string) Recorder {
	return &darwinRecorder{}
}

func (r *darwinRecorder) Permission() PermissionStatus {
	switch int(C.alcove_mic_permission_status()) {
	case 0:
		return PermissionNotAsked
	case 1:
		return PermissionRestricted
	case 2:
		return PermissionDenied
	case 3:
		return PermissionAuthorized
	default:
		return PermissionUnknown
	}
}

func (r *darwinRecorder) RequestPermission(ctx context.Context) (bool, error) {
	ch := make(chan bool, 1)
	go func() {
		ch <- int(C.alcove_mic_request_permission()) == 1
	}()
	select {
	case ok := <-ch:
		return ok, nil
	case <-ctx.Done():
		return false, ctx.Err()
	}
}

func (r *darwinRecorder) Devices() ([]AudioDevice, error) {
	raw := C.alcove_mic_list_devices()
	if raw == nil {
		return nil, nil
	}
	defer C.free(unsafe.Pointer(raw))
	s := C.GoString(raw)
	var out []AudioDevice
	for _, line := range strings.Split(s, "\n") {
		if line == "" {
			continue
		}
		uid, name, ok := strings.Cut(line, "\t")
		if !ok || uid == "" {
			continue
		}
		out = append(out, AudioDevice{ID: uid, Name: name})
	}
	return out, nil
}

func (r *darwinRecorder) Start(ctx context.Context, deviceID string, onLevel func(LevelSnapshot), onLimit func()) (CaptureSession, error) {
	switch r.Permission() {
	case PermissionDenied, PermissionRestricted:
		return nil, errors.New("没有麦克风权限，请在「系统设置 → 隐私与安全性 → 麦克风」中允许 Alcove")
	case PermissionNotAsked:
		ok, err := r.RequestPermission(ctx)
		if err != nil {
			return nil, err
		}
		if !ok {
			return nil, errors.New("未授予麦克风权限，无法开始语音输入")
		}
	}

	col := newPCMCollector(onLevel, onLimit)
	id := darwinNextID.Add(1)
	darwinHandlesMu.Lock()
	darwinHandles[id] = col
	darwinHandlesMu.Unlock()

	var cUID *C.char
	if strings.TrimSpace(deviceID) != "" {
		cUID = C.CString(deviceID)
		defer C.free(unsafe.Pointer(cUID))
	}
	var cErr *C.char
	capPtr := C.alcove_mic_start(cUID, C.uintptr_t(id), &cErr)
	if capPtr == nil {
		darwinHandlesMu.Lock()
		delete(darwinHandles, id)
		darwinHandlesMu.Unlock()
		msg := "无法打开麦克风"
		if cErr != nil {
			msg = C.GoString(cErr)
			C.free(unsafe.Pointer(cErr))
		}
		return nil, errors.New(msg)
	}
	return &darwinSession{cap: capPtr, id: id, col: col}, nil
}

type darwinSession struct {
	mu     sync.Mutex
	cap    *C.AlcoveAudioCapture
	id     uintptr
	col    *pcmCollector
	closed bool
}

func (s *darwinSession) Stop() ([]int16, error) {
	// Capture brief stop tail (200ms) so final syllables aren't clipped.
	time.Sleep(200 * time.Millisecond)
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return s.col.Take(), nil
	}
	s.closed = true
	capPtr := s.cap
	s.cap = nil
	s.mu.Unlock()

	C.alcove_mic_stop(capPtr, 0)
	darwinHandlesMu.Lock()
	delete(darwinHandles, s.id)
	darwinHandlesMu.Unlock()
	return s.col.Take(), nil
}

func (s *darwinSession) Cancel() {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	s.closed = true
	capPtr := s.cap
	s.cap = nil
	s.mu.Unlock()

	s.col.Cancel()
	C.alcove_mic_stop(capPtr, 1)
	darwinHandlesMu.Lock()
	delete(darwinHandles, s.id)
	darwinHandlesMu.Unlock()
}
