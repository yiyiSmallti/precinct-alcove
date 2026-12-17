package speech

import (
	"context"
	"errors"
	"fmt"
	"runtime"
	"strings"
	"sync"
	"time"
	"unsafe"

	"github.com/ebitengine/purego"
	"github.com/ebitengine/purego/objc"
)

// macOS records through an Audio Queue, which converts whatever the
// microphone gives to the format asked for. Releases are built without cgo,
// so the frameworks are called through purego.

type audioStreamBasicDescription struct {
	sampleRate       float64
	formatID         uint32
	formatFlags      uint32
	bytesPerPacket   uint32
	framesPerPacket  uint32
	bytesPerFrame    uint32
	channelsPerFrame uint32
	bitsPerChannel   uint32
	reserved         uint32
}

type audioQueueBuffer struct {
	audioDataBytesCapacity uint32
	audioData              unsafe.Pointer
	audioDataByteSize      uint32
	userData               uintptr
	packetDescCapacity     uint32
	packetDescs            uintptr
	packetDescCount        uint32
}

const (
	kAudioFormatLinearPCM            = 0x6C70636D // 'lpcm'
	kAudioFormatFlagIsSignedInteger  = 4
	kAudioFormatFlagIsPacked         = 8
	kAudioQueuePropertyCurrentDevice = 0x61716364 // 'aqcd'

	aqBuffers     = 6
	aqBufferBytes = SampleRate / 20 * 2 // 50 ms
)

var (
	aqLoad sync.Once
	aqErr  error

	audioQueueNewInput       func(format *audioStreamBasicDescription, callback, user, runLoop, runLoopMode uintptr, flags uint32, out *uintptr) int32
	audioQueueAllocateBuffer func(q uintptr, size uint32, out **audioQueueBuffer) int32
	audioQueueEnqueueBuffer  func(q uintptr, b *audioQueueBuffer, n uint32, descs uintptr) int32
	audioQueueSetProperty    func(q uintptr, id uint32, data unsafe.Pointer, size uint32) int32
	audioQueueStart          func(q uintptr, at uintptr) int32
	audioQueueStop           func(q uintptr, immediate bool) int32
	audioQueueDispose        func(q uintptr, immediate bool) int32

	// aqCallback is made once, as purego never frees one; aqQueues says whose
	// a queue is.
	aqCallback uintptr
	aqQueues   sync.Map // uintptr -> *pcmCollector
)

func loadAudio() error {
	aqLoad.Do(func() {
		lib, err := purego.Dlopen("/System/Library/Frameworks/AudioToolbox.framework/AudioToolbox", purego.RTLD_LAZY|purego.RTLD_GLOBAL)
		if err == nil {
			_, err = purego.Dlopen("/System/Library/Frameworks/AVFoundation.framework/AVFoundation", purego.RTLD_LAZY|purego.RTLD_GLOBAL)
		}
		if err != nil {
			aqErr = err
			return
		}
		purego.RegisterLibFunc(&audioQueueNewInput, lib, "AudioQueueNewInput")
		purego.RegisterLibFunc(&audioQueueAllocateBuffer, lib, "AudioQueueAllocateBuffer")
		purego.RegisterLibFunc(&audioQueueEnqueueBuffer, lib, "AudioQueueEnqueueBuffer")
		purego.RegisterLibFunc(&audioQueueSetProperty, lib, "AudioQueueSetProperty")
		purego.RegisterLibFunc(&audioQueueStart, lib, "AudioQueueStart")
		purego.RegisterLibFunc(&audioQueueStop, lib, "AudioQueueStop")
		purego.RegisterLibFunc(&audioQueueDispose, lib, "AudioQueueDispose")
		aqCallback = purego.NewCallback(func(_, q uintptr, b *audioQueueBuffer, _ uintptr, _ uint32, _ uintptr) {
			if aqFilled(q, b) {
				audioQueueEnqueueBuffer(q, b, 0, 0)
			}
		})
	})
	return aqErr
}

// aqFilled takes what buffer b of queue q holds, and reports whether the
// queue is still recording.
func aqFilled(q uintptr, b *audioQueueBuffer) bool {
	col, ok := aqQueues.Load(q)
	if !ok {
		return false
	}
	if n := int(b.audioDataByteSize) / 2; n > 0 && b.audioData != nil {
		col.(*pcmCollector).Push(append([]int16(nil), unsafe.Slice((*int16)(b.audioData), n)...))
	}
	return true
}

type darwinRecorder struct{}

// NewPlatformRecorder records from the Mac's microphones.
func NewPlatformRecorder(_ string) Recorder { return darwinRecorder{} }

func nsString(s string) objc.ID {
	return objc.ID(objc.GetClass("NSString")).Send(objc.RegisterName("stringWithUTF8String:"), s)
}

func goString(id objc.ID) string {
	if id == 0 {
		return ""
	}
	return objc.Send[string](id, objc.RegisterName("UTF8String"))
}

// withPool runs fn on one thread with an autorelease pool, which a
// goroutine's thread lacks.
func withPool(fn func()) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	pool := objc.ID(objc.GetClass("NSAutoreleasePool")).Send(objc.RegisterName("new"))
	defer pool.Send(objc.RegisterName("drain"))
	fn()
}

// mediaAudio is AVMediaTypeAudio.
const mediaAudio = "soun"

func (darwinRecorder) Permission() PermissionStatus {
	if loadAudio() != nil {
		return PermissionUnknown
	}
	status := -1
	withPool(func() {
		status = objc.Send[int](objc.ID(objc.GetClass("AVCaptureDevice")), objc.RegisterName("authorizationStatusForMediaType:"), nsString(mediaAudio))
	})
	switch status {
	case 0:
		return PermissionNotAsked
	case 1:
		return PermissionRestricted
	case 2:
		return PermissionDenied
	case 3:
		return PermissionAuthorized
	}
	return PermissionUnknown
}

// explained reports whether macOS may ask for the microphone: it kills an app
// that asks without saying why in its Info.plist. A program outside an app
// asks in the name of what started it, such as a terminal.
func explained() bool {
	ok := true
	withPool(func() {
		bundle := objc.ID(objc.GetClass("NSBundle")).Send(objc.RegisterName("mainBundle"))
		if strings.HasSuffix(goString(bundle.Send(objc.RegisterName("bundlePath"))), ".app") {
			ok = bundle.Send(objc.RegisterName("objectForInfoDictionaryKey:"), nsString("NSMicrophoneUsageDescription")) != 0
		}
	})
	return ok
}

func (r darwinRecorder) RequestPermission(ctx context.Context) (bool, error) {
	if err := loadAudio(); err != nil {
		return false, err
	}
	if !explained() {
		return false, errors.New("这个版本的 Alcove 没有声明麦克风用途，无法录音，请更新到最新版")
	}
	answer := make(chan bool, 1)
	// The block is left to the framework, which calls it after this returns.
	block := objc.NewBlock(func(_ objc.Block, granted bool) { answer <- granted })
	withPool(func() {
		objc.ID(objc.GetClass("AVCaptureDevice")).Send(objc.RegisterName("requestAccessForMediaType:completionHandler:"), nsString(mediaAudio), block)
	})
	select {
	case ok := <-answer:
		block.Release()
		return ok, nil
	case <-ctx.Done():
		return false, ctx.Err()
	}
}

func (darwinRecorder) Devices() ([]AudioDevice, error) {
	if err := loadAudio(); err != nil {
		return nil, err
	}
	var out []AudioDevice
	withPool(func() {
		class := objc.ID(objc.GetClass("AVCaptureDevice"))
		id, name := objc.RegisterName("uniqueID"), objc.RegisterName("localizedName")
		def := goString(class.Send(objc.RegisterName("defaultDeviceWithMediaType:"), nsString(mediaAudio)).Send(id))
		list := class.Send(objc.RegisterName("devicesWithMediaType:"), nsString(mediaAudio))
		for i := range objc.Send[int](list, objc.RegisterName("count")) {
			d := list.Send(objc.RegisterName("objectAtIndex:"), i)
			uid := goString(d.Send(id))
			out = append(out, AudioDevice{ID: uid, Name: goString(d.Send(name)), IsDefault: uid == def})
		}
	})
	return out, nil
}

func (r darwinRecorder) Start(ctx context.Context, deviceID string, onLevel func(LevelSnapshot), onLimit func()) (CaptureSession, error) {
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
	if err := loadAudio(); err != nil {
		return nil, fmt.Errorf("无法打开麦克风：%w", err)
	}

	desc := audioStreamBasicDescription{
		sampleRate:       SampleRate,
		formatID:         kAudioFormatLinearPCM,
		formatFlags:      kAudioFormatFlagIsSignedInteger | kAudioFormatFlagIsPacked,
		bytesPerPacket:   Channels * BitsPerSample / 8,
		framesPerPacket:  1,
		bytesPerFrame:    Channels * BitsPerSample / 8,
		channelsPerFrame: Channels,
		bitsPerChannel:   BitsPerSample,
	}
	var q uintptr
	if st := audioQueueNewInput(&desc, aqCallback, 0, 0, 0, 0, &q); st != 0 {
		return nil, fmt.Errorf("无法打开麦克风（系统错误 %d）", st)
	}
	if uid := strings.TrimSpace(deviceID); uid != "" {
		// A microphone no longer there leaves the queue on the default one.
		withPool(func() {
			id := nsString(uid)
			audioQueueSetProperty(q, kAudioQueuePropertyCurrentDevice, unsafe.Pointer(&id), uint32(unsafe.Sizeof(id)))
		})
	}
	col := newPCMCollector(onLevel, onLimit)
	aqQueues.Store(q, col)
	fail := func(what string, st int32) (CaptureSession, error) {
		aqQueues.Delete(q)
		audioQueueDispose(q, true)
		return nil, fmt.Errorf("%s（系统错误 %d）", what, st)
	}
	for range aqBuffers {
		var b *audioQueueBuffer
		if st := audioQueueAllocateBuffer(q, aqBufferBytes, &b); st != 0 {
			return fail("准备录音缓冲区失败", st)
		}
		if st := audioQueueEnqueueBuffer(q, b, 0, 0); st != 0 {
			return fail("准备录音缓冲区失败", st)
		}
	}
	if st := audioQueueStart(q, 0); st != 0 {
		return fail("启动麦克风失败，请检查麦克风是否接好", st)
	}
	return &darwinSession{q: q, col: col}, nil
}

type darwinSession struct {
	q    uintptr
	col  *pcmCollector
	once sync.Once
}

func (s *darwinSession) Stop() ([]int16, error) {
	// A short tail, so that the last syllable is not clipped.
	time.Sleep(200 * time.Millisecond)
	s.close()
	return s.col.Take(), nil
}

func (s *darwinSession) Cancel() {
	s.col.Cancel()
	s.close()
}

func (s *darwinSession) close() {
	s.once.Do(func() {
		audioQueueStop(s.q, true)
		aqQueues.Delete(s.q)
		audioQueueDispose(s.q, true)
	})
}
