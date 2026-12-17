package speech

import (
	"context"
	"sync"
)

// CaptureSession represents an active microphone recording stream.
//
// Both methods wait for the platform to let the microphone go, so neither is
// for the UI thread.
type CaptureSession interface {
	// Stop finishes capturing (allowing a brief tail flush) and returns 16 kHz mono PCM.
	Stop() ([]int16, error)
	// Cancel aborts capturing immediately and discards audio.
	Cancel()
}

// Recorder abstracts platform-native audio capture and microphone permissions.
type Recorder interface {
	Permission() PermissionStatus
	RequestPermission(ctx context.Context) (bool, error)
	Devices() ([]AudioDevice, error)
	// Start opens the microphone, asking for permission when it was never
	// asked. onLevel runs on the capturing thread and must return at once;
	// onLimit runs on its own once MaxRecordingSamples are in, and may stop
	// the session.
	Start(ctx context.Context, deviceID string, onLevel func(LevelSnapshot), onLimit func()) (CaptureSession, error)
}

// pcmCollector buffers mono 16 kHz PCM samples, computes live level snapshots,
// and enforces MaxRecordingSamples.
type pcmCollector struct {
	mu       sync.Mutex
	samples  []int16
	meter    *Meter
	onLevel  func(LevelSnapshot)
	onLimit  func()
	limited  bool
	canceled bool
}

func newPCMCollector(onLevel func(LevelSnapshot), onLimit func()) *pcmCollector {
	return &pcmCollector{
		samples: make([]int16, 0, SampleRate*8),
		meter:   NewMeter(),
		onLevel: onLevel,
		onLimit: onLimit,
	}
}

func (c *pcmCollector) Push(chunk []int16) {
	if len(chunk) == 0 {
		return
	}
	c.mu.Lock()
	if c.canceled || c.limited {
		c.mu.Unlock()
		return
	}
	remain := MaxRecordingSamples - len(c.samples)
	hitLimit := false
	if len(chunk) >= remain {
		chunk = chunk[:remain]
		c.limited = true
		hitLimit = true
	}
	c.samples = append(c.samples, chunk...)
	snap := c.meter.Push(chunk)
	onLevel := c.onLevel
	onLimit := c.onLimit
	c.mu.Unlock()

	if onLevel != nil {
		onLevel(snap)
	}
	if hitLimit && onLimit != nil {
		// Not on the capturing thread, which stopping waits for.
		go onLimit()
	}
}

func (c *pcmCollector) Cancel() {
	c.mu.Lock()
	c.canceled = true
	c.samples = nil
	c.mu.Unlock()
}

func (c *pcmCollector) Take() []int16 {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.canceled {
		return nil
	}
	out := make([]int16, len(c.samples))
	copy(out, c.samples)
	return out
}
