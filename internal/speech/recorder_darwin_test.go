package speech

import (
	"testing"
	"unsafe"
)

// None of these opens the microphone.

func TestDarwinAudioLoads(t *testing.T) {
	if err := loadAudio(); err != nil {
		t.Fatal(err)
	}
	if aqCallback == 0 || audioQueueNewInput == nil {
		t.Fatal("AudioToolbox is not bound")
	}
	r := NewPlatformRecorder("")
	if st := r.Permission(); st == PermissionUnknown {
		t.Error("macOS does not say whether the microphone is allowed")
	}
	if _, err := r.Devices(); err != nil {
		t.Error(err)
	}
	if !explained() {
		t.Error("a test binary is in no app")
	}
}

func TestDarwinBufferReachesItsSession(t *testing.T) {
	const q = uintptr(0xA1C0)
	col := newPCMCollector(nil, nil)
	aqQueues.Store(q, col)
	samples := []int16{1, -2, 3}
	b := &audioQueueBuffer{audioData: unsafe.Pointer(&samples[0]), audioDataByteSize: 6}
	if !aqFilled(q, b) {
		t.Fatal("the queue is not known")
	}
	samples[0] = 99 // the system reuses the buffer
	if got := col.Take(); len(got) != 3 || got[0] != 1 || got[1] != -2 {
		t.Fatalf("got %v", got)
	}
	aqQueues.Delete(q)
	if aqFilled(q, b) {
		t.Fatal("a closed queue still records")
	}
}
