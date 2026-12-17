//go:build windows

package speech

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	winmmDLL                  = windows.NewLazySystemDLL("winmm.dll")
	procWaveInGetNumDevs      = winmmDLL.NewProc("waveInGetNumDevs")
	procWaveInGetDevCapsW     = winmmDLL.NewProc("waveInGetDevCapsW")
	procWaveInOpen            = winmmDLL.NewProc("waveInOpen")
	procWaveInPrepareHeader   = winmmDLL.NewProc("waveInPrepareHeader")
	procWaveInUnprepareHeader = winmmDLL.NewProc("waveInUnprepareHeader")
	procWaveInAddBuffer       = winmmDLL.NewProc("waveInAddBuffer")
	procWaveInStart           = winmmDLL.NewProc("waveInStart")
	procWaveInStop            = winmmDLL.NewProc("waveInStop")
	procWaveInReset           = winmmDLL.NewProc("waveInReset")
	procWaveInClose           = winmmDLL.NewProc("waveInClose")
)

const (
	waveFormatPCM = 1
	waveMapper    = ^uintptr(0) // WAVE_MAPPER = (UINT)-1
	callbackEvent = 0x00050000
	whdrDone      = 0x00000001
	winNumBuffers = 4
	winBufBytes   = SampleRate / 10 * 2 // 100ms at 16 kHz mono 16-bit = 3200 bytes
)

type waveFormatEx struct {
	FormatTag      uint16
	Channels       uint16
	SamplesPerSec  uint32
	AvgBytesPerSec uint32
	BlockAlign     uint16
	BitsPerSample  uint16
	Size           uint16
}

type waveHdr struct {
	Data          uintptr
	BufferLength  uint32
	BytesRecorded uint32
	User          uintptr
	Flags         uint32
	Loops         uint32
	Next          uintptr
	Reserved      uintptr
}

type waveInCapsW struct {
	Mid           uint16
	Pid           uint16
	DriverVersion uint32
	Pname         [32]uint16
	Formats       uint32
	Channels      uint16
	Reserved1     uint16
}

type windowsRecorder struct{}

// NewPlatformRecorder returns Windows's native winmm/waveIn system recorder
// (backed by the Windows audio engine / WASAPI with zero CGO dependencies).
func NewPlatformRecorder(_ string) Recorder {
	return &windowsRecorder{}
}

func (r *windowsRecorder) Permission() PermissionStatus {
	return PermissionAuthorized
}

func (r *windowsRecorder) RequestPermission(_ context.Context) (bool, error) {
	return true, nil
}

func (r *windowsRecorder) Devices() ([]AudioDevice, error) {
	n, _, _ := procWaveInGetNumDevs.Call()
	count := int(n)
	if count <= 0 {
		return nil, nil
	}
	out := make([]AudioDevice, 0, count)
	for i := range count {
		var caps waveInCapsW
		ret, _, _ := procWaveInGetDevCapsW.Call(uintptr(i), uintptr(unsafe.Pointer(&caps)), unsafe.Sizeof(caps))
		if ret != 0 {
			continue
		}
		name := strings.TrimSpace(windows.UTF16ToString(caps.Pname[:]))
		if name == "" {
			name = fmt.Sprintf("麦克风 %d", i+1)
		}
		out = append(out, AudioDevice{
			ID:        strconv.Itoa(i),
			Name:      name,
			IsDefault: i == 0,
		})
	}
	return out, nil
}

func (r *windowsRecorder) Start(_ context.Context, deviceID string, onLevel func(LevelSnapshot), onLimit func()) (CaptureSession, error) {
	devIdx := waveMapper
	if s := strings.TrimSpace(deviceID); s != "" {
		if n, err := strconv.Atoi(s); err == nil && n >= 0 {
			devIdx = uintptr(n)
		}
	}

	ev, err := windows.CreateEvent(nil, 0, 0, nil)
	if err != nil {
		return nil, fmt.Errorf("创建录音事件失败：%w", err)
	}

	wfx := waveFormatEx{
		FormatTag:      waveFormatPCM,
		Channels:       Channels,
		SamplesPerSec:  SampleRate,
		AvgBytesPerSec: SampleRate * Channels * (BitsPerSample / 8),
		BlockAlign:     Channels * (BitsPerSample / 8),
		BitsPerSample:  BitsPerSample,
	}

	var hwi uintptr
	ret, _, _ := procWaveInOpen.Call(
		uintptr(unsafe.Pointer(&hwi)),
		devIdx,
		uintptr(unsafe.Pointer(&wfx)),
		uintptr(ev),
		0,
		callbackEvent,
	)
	if ret != 0 && devIdx != waveMapper {
		// Selected device may be unplugged; retry with system default.
		ret, _, _ = procWaveInOpen.Call(
			uintptr(unsafe.Pointer(&hwi)),
			waveMapper,
			uintptr(unsafe.Pointer(&wfx)),
			uintptr(ev),
			0,
			callbackEvent,
		)
	}
	if ret != 0 {
		windows.CloseHandle(ev)
		return nil, errors.New("无法打开麦克风，请在 Windows「设置 → 隐私和安全性 → 麦克风」中允许桌面应用访问")
	}

	hdrs := make([]waveHdr, winNumBuffers)
	bufs := make([][]byte, winNumBuffers)
	for i := range winNumBuffers {
		bufs[i] = make([]byte, winBufBytes)
		hdrs[i] = waveHdr{
			Data:         uintptr(unsafe.Pointer(&bufs[i][0])),
			BufferLength: uint32(len(bufs[i])),
		}
		if r1, _, _ := procWaveInPrepareHeader.Call(hwi, uintptr(unsafe.Pointer(&hdrs[i])), unsafe.Sizeof(hdrs[i])); r1 != 0 {
			closeWaveIn(hwi, ev, hdrs[:i])
			return nil, errors.New("准备录音缓冲区失败")
		}
		if r1, _, _ := procWaveInAddBuffer.Call(hwi, uintptr(unsafe.Pointer(&hdrs[i])), unsafe.Sizeof(hdrs[i])); r1 != 0 {
			closeWaveIn(hwi, ev, hdrs[:i+1])
			return nil, errors.New("排队录音缓冲区失败")
		}
	}

	if r1, _, _ := procWaveInStart.Call(hwi); r1 != 0 {
		closeWaveIn(hwi, ev, hdrs)
		return nil, errors.New("启动麦克风录音失败")
	}

	sess := &windowsSession{
		hwi:   hwi,
		event: ev,
		hdrs:  hdrs,
		bufs:  bufs,
		col:   newPCMCollector(onLevel, onLimit),
		stop:  make(chan struct{}),
		done:  make(chan struct{}),
	}
	go sess.loop()
	return sess, nil
}

type windowsSession struct {
	mu     sync.Mutex
	hwi    uintptr
	event  windows.Handle
	hdrs   []waveHdr
	bufs   [][]byte
	col    *pcmCollector
	stop   chan struct{}
	done   chan struct{}
	closed bool
}

func (s *windowsSession) loop() {
	defer close(s.done)
	for {
		_, _ = windows.WaitForSingleObject(s.event, 100)
		select {
		case <-s.stop:
			s.drainCompleted(false)
			return
		default:
			s.drainCompleted(true)
		}
	}
}

func (s *windowsSession) drainCompleted(requeue bool) {
	for i := range s.hdrs {
		if s.hdrs[i].Flags&whdrDone == 0 {
			continue
		}
		n := int(s.hdrs[i].BytesRecorded)
		if n >= 2 && n <= len(s.bufs[i]) {
			s.col.Push(DecodePCM16LE(s.bufs[i][:n]))
		}
		s.hdrs[i].BytesRecorded = 0
		s.hdrs[i].Flags &^= whdrDone
		if requeue {
			procWaveInAddBuffer.Call(s.hwi, uintptr(unsafe.Pointer(&s.hdrs[i])), unsafe.Sizeof(s.hdrs[i]))
		}
	}
}

func (s *windowsSession) Stop() ([]int16, error) {
	time.Sleep(200 * time.Millisecond)
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return s.col.Take(), nil
	}
	s.closed = true
	s.mu.Unlock()

	procWaveInStop.Call(s.hwi)
	close(s.stop)
	_ = windows.SetEvent(s.event)
	<-s.done
	closeWaveIn(s.hwi, s.event, s.hdrs)
	return s.col.Take(), nil
}

func (s *windowsSession) Cancel() {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	s.closed = true
	s.mu.Unlock()

	s.col.Cancel()
	procWaveInReset.Call(s.hwi)
	close(s.stop)
	_ = windows.SetEvent(s.event)
	<-s.done
	closeWaveIn(s.hwi, s.event, s.hdrs)
}

func closeWaveIn(hwi uintptr, ev windows.Handle, hdrs []waveHdr) {
	procWaveInReset.Call(hwi)
	for i := range hdrs {
		procWaveInUnprepareHeader.Call(hwi, uintptr(unsafe.Pointer(&hdrs[i])), unsafe.Sizeof(hdrs[i]))
	}
	procWaveInClose.Call(hwi)
	_ = windows.CloseHandle(ev)
}
