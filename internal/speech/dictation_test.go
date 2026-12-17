package speech

import (
	"context"
	"errors"
	"sync"
	"testing"
	"testing/synctest"
	"time"
)

// fakeMic is a microphone that sends what the test feeds it.
type fakeMic struct {
	mu       sync.Mutex
	col      *pcmCollector
	started  int
	stopped  int
	canceled int
	opening  time.Duration
	err      error
}

func (m *fakeMic) Permission() PermissionStatus                    { return PermissionAuthorized }
func (m *fakeMic) RequestPermission(context.Context) (bool, error) { return true, nil }
func (m *fakeMic) Devices() ([]AudioDevice, error)                 { return nil, nil }
func (m *fakeMic) Start(_ context.Context, _ string, onLevel func(LevelSnapshot), onLimit func()) (CaptureSession, error) {
	time.Sleep(m.opening)
	if m.err != nil {
		return nil, m.err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.started++
	m.col = newPCMCollector(onLevel, onLimit)
	return m, nil
}
func (m *fakeMic) Stop() ([]int16, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.stopped++
	return m.col.Take(), nil
}
func (m *fakeMic) Cancel() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.canceled++
	m.col.Cancel()
}

// feed sends a second of sound (or silence) in 100 ms pieces.
func (m *fakeMic) feed(seconds int, loud bool) {
	for range seconds * 10 {
		chunk := make([]int16, SampleRate/10)
		if loud {
			chunk = voicePCM(SampleRate / 10)
		}
		m.col.Push(chunk)
		time.Sleep(100 * time.Millisecond)
	}
}

type bench struct {
	*Dictation
	mic    *fakeMic
	cfg    Settings
	mu     sync.Mutex
	landed []string
	fail   error
	work   time.Duration
}

func newBench() *bench {
	b := &bench{mic: &fakeMic{}}
	b.Dictation = &Dictation{
		Recorder: func() Recorder { return b.mic },
		Settings: func() (Settings, error) { return b.cfg, nil },
		Ready:    func(Settings) error { return nil },
		Transcribe: func(ctx context.Context, _ DictationRequest, pcm []int16, _ func(Phase)) (TranscribeResult, error) {
			select {
			case <-time.After(b.work):
			case <-ctx.Done():
				return TranscribeResult{}, ctx.Err()
			}
			b.mu.Lock()
			defer b.mu.Unlock()
			return TranscribeResult{Text: "好"}, b.fail
		},
		Land: func(req DictationRequest, res TranscribeResult) {
			b.mu.Lock()
			defer b.mu.Unlock()
			b.landed = append(b.landed, req.Target+":"+res.Text)
		},
		Changed: func() {},
	}
	return b
}

func (b *bench) want(t *testing.T, phase Phase, landed int) {
	t.Helper()
	synctest.Wait()
	if st := b.State(); st.Phase != phase || len(b.landed) != landed {
		t.Fatalf("phase %s (%s), landed %v; want %s, %d", st.Phase, st.Err, b.landed, phase, landed)
	}
}

func TestDictation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		b := newBench()
		defer time.Sleep(time.Second) // the last tick of the level
		if !b.Start(DictationRequest{Target: "a"}, false) || b.Start(DictationRequest{Target: "b"}, false) {
			t.Fatal("one dictation at a time")
		}
		b.want(t, PhaseListening, 0)
		b.mic.feed(1, true)
		if b.State().Level.Peak == 0 {
			t.Fatal("no level")
		}
		b.Stop()
		b.want(t, PhaseIdle, 1)
		if b.landed[0] != "a:好" || b.mic.stopped != 1 {
			t.Fatalf("landed %v, stopped %d", b.landed, b.mic.stopped)
		}
	})
}

// What was cancelled never lands, wherever it was, and the microphone is let
// go even when it opens after that.
func TestDictationCancel(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		b := newBench()
		defer time.Sleep(time.Second) // the last tick of the level
		b.work, b.mic.opening = time.Second, time.Second
		b.Start(DictationRequest{}, false)
		b.Stop() // still opening
		b.want(t, PhaseIdle, 0)
		time.Sleep(2 * time.Second)
		b.want(t, PhaseIdle, 0)
		if b.mic.started != 1 || b.mic.canceled != 1 {
			t.Fatalf("started %d, canceled %d", b.mic.started, b.mic.canceled)
		}
		b.mic.opening = 0
		b.Start(DictationRequest{}, false)
		synctest.Wait()
		b.Cancel()
		b.want(t, PhaseIdle, 0)
		b.Start(DictationRequest{}, false)
		synctest.Wait()
		b.mic.feed(1, true)
		b.Stop()
		b.want(t, PhaseTranscribing, 0)
		b.Cancel()
		time.Sleep(2 * time.Second)
		b.want(t, PhaseIdle, 0)
	})
}

// Close ends what is under way wherever it is, waits for it, and takes no more.
func TestDictationClose(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		b := newBench()
		defer time.Sleep(time.Second) // the last tick of the level
		b.work = time.Hour
		b.Start(DictationRequest{}, false)
		synctest.Wait()
		if b.CancelOpening() {
			t.Fatal("the microphone was open")
		}
		b.mic.feed(1, true)
		b.Stop()
		b.want(t, PhaseTranscribing, 0)
		at := time.Now()
		b.Close(time.Minute)
		ended := time.Since(at) < time.Second
		b.want(t, PhaseIdle, 0)
		if !ended || b.Start(DictationRequest{}, false) {
			t.Fatalf("ended %v, or began again", ended)
		}
	})
}

func TestDictationRetry(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		b := newBench()
		defer time.Sleep(time.Second) // the last tick of the level
		b.fail = errors.New("断网了")
		b.Start(DictationRequest{Target: "a"}, false)
		synctest.Wait()
		b.mic.feed(1, true)
		b.Stop()
		b.want(t, PhaseError, 0)
		if st := b.State(); !st.CanRetry || st.Err != "断网了" || st.Target != "a" {
			t.Fatalf("%+v", st)
		}
		b.fail = nil
		b.Retry()
		b.want(t, PhaseIdle, 1)
		if b.mic.started != 1 {
			t.Fatal("recorded again")
		}
	})
}

func TestDictationEndsItself(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		b := newBench()
		defer time.Sleep(time.Second) // the last tick of the level
		b.cfg.StopAfterSilenceSeconds = IntPtr(10)
		b.Start(DictationRequest{}, false)
		synctest.Wait()
		b.mic.feed(2, true)
		b.mic.feed(9, false)
		b.want(t, PhaseListening, 0)
		b.mic.feed(3, false)
		b.want(t, PhaseIdle, 1)

		// Held, a pause is the speaker's.
		b.Start(DictationRequest{}, true)
		synctest.Wait()
		b.mic.feed(1, true)
		b.mic.feed(30, false)
		b.want(t, PhaseListening, 1)
		b.Stop()
		b.want(t, PhaseIdle, 2)

		// A microphone pulled out: what was heard still lands.
		b.Start(DictationRequest{}, true)
		synctest.Wait()
		b.mic.feed(1, true)
		time.Sleep(4 * time.Second)
		b.want(t, PhaseIdle, 3)
		b.Start(DictationRequest{}, true)
		time.Sleep(4 * time.Second)
		b.want(t, PhaseError, 3)
	})
}

// At the longest recording the session stops itself. The limit is reported
// off the capturing thread, which Stop waits for.
func TestRecordingLimit(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		b := newBench()
		defer time.Sleep(time.Second) // the last tick of the level
		b.Start(DictationRequest{}, true)
		synctest.Wait()
		b.mic.col.Push(voicePCM(MaxRecordingSamples + 5))
		b.want(t, PhaseIdle, 1)
	})
	done := make(chan struct{})
	var capture sync.WaitGroup
	capture.Add(1)
	c := newPCMCollector(nil, func() {
		capture.Wait() // as a platform's Stop waits for its capturing loop
		close(done)
	})
	go func() {
		defer capture.Done()
		c.Push(make([]int16, MaxRecordingSamples))
	}()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("stopping from onLimit deadlocks")
	}
	if got := len(c.Take()); got != MaxRecordingSamples {
		t.Fatalf("kept %d samples", got)
	}
}

func TestDictationNotReady(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		b := newBench()
		defer time.Sleep(time.Second) // the last tick of the level
		b.Ready = func(Settings) error { return ErrNoConsent }
		b.Start(DictationRequest{}, false)
		b.want(t, PhaseError, 0)
		if st := b.State(); !st.Setup || st.CanRetry || b.mic.started != 0 {
			t.Fatalf("%+v, microphone opened %d times", st, b.mic.started)
		}
	})
}

func TestGesture(t *testing.T) {
	t0 := time.Unix(100, 0)
	at := func(ms int) time.Time { return t0.Add(time.Duration(ms) * time.Millisecond) }
	for _, c := range []struct {
		name, mode string
		byKey      bool
		up         int
		repeats    []int
		want       GestureAction
	}{
		{"auto tap", ModeAuto, false, 120, nil, GestureRelease},
		{"auto hold", ModeAuto, false, 400, nil, GestureStop},
		{"hold tap", ModeHold, false, 50, nil, GestureStop},
		{"toggle hold", ModeToggle, false, 900, nil, GestureRelease},
		{"key tap, modifier let go late", ModeAuto, true, 450, nil, GestureRelease},
		{"key held", ModeAuto, true, 600, []int{400, 480, 560}, GestureStop},
		{"key held without repeats", ModeAuto, true, 1500, nil, GestureStop},
	} {
		var g Gesture
		if got := g.Down(t0, PhaseIdle); got != GestureStart {
			t.Errorf("%s: down = %v", c.name, got)
		}
		for _, ms := range c.repeats {
			if got := g.Down(at(ms), PhaseListening); got != GestureNone {
				t.Errorf("%s: a repeat = %v", c.name, got)
			}
		}
		if got := g.Up(at(c.up), c.mode, c.byKey); got != c.want {
			t.Errorf("%s: up = %v, want %v", c.name, got, c.want)
		}
		if got := g.Up(at(c.up+1), c.mode, c.byKey); got != GestureNone {
			t.Errorf("%s: a second up = %v", c.name, got)
		}
	}
	var g Gesture
	g.Down(t0, PhaseIdle)
	g.Up(at(100), ModeAuto, true)
	if g.Down(at(5000), PhaseListening) != GestureStop || g.Up(at(6500), ModeAuto, true) != GestureNone {
		t.Error("the second tap ends the recording, once")
	}
	// Pressed again with the modifier still down.
	g = Gesture{}
	g.Down(t0, PhaseIdle)
	if g.Down(at(2000), PhaseListening) != GestureStop {
		t.Error("a new press with ⌘ still down")
	}
	if g.Up(at(2100), ModeAuto, true); g.Down(at(3000), PhaseTranscribing) != GestureNone {
		t.Error("nothing to do while the words are on their way")
	}
}
