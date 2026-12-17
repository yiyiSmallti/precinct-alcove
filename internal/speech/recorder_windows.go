//go:build windows

package speech

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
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
	waveMapper    = uintptr(0xFFFFFFFF) // WAVE_MAPPER = (UINT)-1
	waveMapped    = 0x00000004          // let the mapper convert to the device's format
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

// Permission reads the switches of Windows's microphone privacy page, where
// a refused desktop program otherwise records silence.
func (r *windowsRecorder) Permission() PermissionStatus {
	const store = `Software\Microsoft\Windows\CurrentVersion\CapabilityAccessManager\ConsentStore\microphone`
	for _, at := range []struct {
		root registry.Key
		path string
	}{{registry.LOCAL_MACHINE, store}, {registry.CURRENT_USER, store}, {registry.CURRENT_USER, store + `\NonPackaged`}} {
		k, err := registry.OpenKey(at.root, at.path, registry.QUERY_VALUE)
		if err != nil {
			continue
		}
		v, _, err := k.GetStringValue("Value")
		k.Close()
		if err == nil && strings.EqualFold(v, "Deny") {
			return PermissionDenied
		}
	}
	return PermissionAuthorized
}

func (r *windowsRecorder) RequestPermission(_ context.Context) (bool, error) {
	return r.Permission() == PermissionAuthorized, nil
}

func (r *windowsRecorder) Devices() ([]AudioDevice, error) {
	n, _, _ := procWaveInGetNumDevs.Call()
	count := int(n)
	if count <= 0 {
		return nil, nil
	}
	out := make([]AudioDevice, 0, count)
	seen := map[string]bool{}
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
		// Numbers change as devices come and go, so a device is known by
		// its name; two of one name cannot be told apart.
		if !seen[name] {
			seen[name] = true
			out = append(out, AudioDevice{ID: name, Name: name})
		}
	}
	return out, nil
}

// deviceIndex is the number winmm has for the device called name now.
func deviceIndex(name string) uintptr {
	n, _, _ := procWaveInGetNumDevs.Call()
	for i := range int(n) {
		var caps waveInCapsW
		ret, _, _ := procWaveInGetDevCapsW.Call(uintptr(i), uintptr(unsafe.Pointer(&caps)), unsafe.Sizeof(caps))
		if ret == 0 && strings.TrimSpace(windows.UTF16ToString(caps.Pname[:])) == name {
			return uintptr(i)
		}
	}
	return waveMapper
}

var errWindowsMic = errors.New("无法打开麦克风，请在 Windows「设置 → 隐私和安全性 → 麦克风」中允许桌面应用访问")

func (r *windowsRecorder) Start(_ context.Context, deviceID string, onLevel func(LevelSnapshot), onLimit func()) (CaptureSession, error) {
	if r.Permission() == PermissionDenied {
		return nil, errWindowsMic
	}
	if n, _, _ := procWaveInGetNumDevs.Call(); n == 0 {
		return nil, errors.New("没有找到麦克风")
	}
	devIdx, flags := waveMapper, uintptr(callbackEvent)
	if name := strings.TrimSpace(deviceID); name != "" {
		if devIdx = deviceIndex(name); devIdx != waveMapper {
			flags |= waveMapped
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
		flags,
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
		return nil, errWindowsMic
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
	next   int // the buffer that fills next; they fill in turn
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
	for range s.hdrs {
		i := s.next
		h := &s.hdrs[i]
		flags := atomic.LoadUint32(&h.Flags)
		if flags&whdrDone == 0 {
			return
		}
		s.next = (i + 1) % len(s.hdrs)
		n := int(h.BytesRecorded)
		if n >= 2 && n <= len(s.bufs[i]) {
			s.col.Push(DecodePCM16LE(s.bufs[i][:n]))
		}
		h.BytesRecorded = 0
		atomic.StoreUint32(&h.Flags, flags&^whdrDone)
		if requeue {
			procWaveInAddBuffer.Call(s.hwi, uintptr(unsafe.Pointer(h)), unsafe.Sizeof(*h))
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
