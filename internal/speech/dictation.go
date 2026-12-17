package speech

import (
	"context"
	"errors"
	"sync"
	"time"
)

// Dictation is the one voice input an app has at a time: it records, has the
// recording turned into text, and hands the text over. A recording that
// could not be turned into text is kept, in memory, to try again.
//
// Its methods return at once and never call back: they are safe under the
// caller's own locks. The fields are set before the first use; the functions
// run on goroutines of Dictation's own.
type Dictation struct {
	Recorder func() Recorder
	Settings func() (Settings, error)
	// Ready is why a recording could not be recognized, asked before the
	// microphone opens.
	Ready      func(Settings) error
	Transcribe func(ctx context.Context, req DictationRequest, pcm []int16, onStage func(Phase)) (TranscribeResult, error)
	// Land takes the text of a dictation that worked.
	Land func(DictationRequest, TranscribeResult)
	// Changed says that State has something new.
	Changed func()

	mu        sync.Mutex
	run       int // names the dictation under way; another's results are dropped
	state     DictationState
	cancel    context.CancelFunc
	session   CaptureSession
	pcm       []int16
	held      bool
	lastVoice time.Time
	lastAudio time.Time
	lost      bool // the microphone stopped sending
	closed    bool
	work      sync.WaitGroup // the goroutines under way
}

// DictationRequest is where a dictation's text goes.
type DictationRequest struct {
	Target    string // the caller's name for the input
	Workspace string // what it is about, as a hint for recognition
}

// DictationState is what there is to show of a Dictation.
type DictationState struct {
	DictationRequest
	Phase    Phase
	Level    LevelSnapshot
	Since    time.Time // when the microphone opened
	Err      string    // PhaseError
	Setup    bool      // Err is for the voice settings to solve
	CanRetry bool      // the recording is kept
}

const (
	dictationTick = 80 * time.Millisecond
	// audioTimeout without a single buffer means the microphone went.
	audioTimeout = 3 * time.Second
)

// State is how the dictation is going.
func (d *Dictation) State() DictationState {
	d.mu.Lock()
	defer d.mu.Unlock()
	st := d.state
	if st.Phase == "" {
		st.Phase = PhaseIdle
	}
	st.CanRetry = st.Phase == PhaseError && len(d.pcm) > 0
	return st
}

// Start opens the microphone for req, unless a dictation is under way. held
// says that a key or button is down for it: a held recording is not ended by
// silence.
func (d *Dictation) Start(req DictationRequest, held bool) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed || d.state.Phase.Active() {
		return false
	}
	ctx, run := d.beginLocked(req, PhaseStarting), d.run
	d.pcm, d.held, d.lost = nil, held, false
	d.work.Go(func() { d.record(ctx, run, req) })
	return true
}

// beginLocked starts a new run.
func (d *Dictation) beginLocked(req DictationRequest, phase Phase) context.Context {
	d.run++
	ctx, cancel := context.WithCancel(context.Background())
	d.cancel = cancel
	d.state = DictationState{DictationRequest: req, Phase: phase}
	return ctx
}

// Release says that the key or button a recording began with came up and the
// recording goes on.
func (d *Dictation) Release() {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.held, d.lastVoice = false, time.Now()
}

// Stop ends the recording and has it recognized. A microphone that is still
// opening has heard nothing, so that is given up.
func (d *Dictation) Stop() {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.stopLocked(d.run)
}

func (d *Dictation) stopLocked(run int) {
	switch {
	case d.run != run:
	case d.state.Phase == PhaseStarting:
		d.dropLocked()
	case d.state.Phase == PhaseListening:
		session := d.session
		d.session, d.state.Phase = nil, PhaseStopping
		d.work.Go(func() { d.finish(run, session) })
	}
}

// Cancel gives the dictation up. Text that is only being polished lands as
// it was heard instead.
func (d *Dictation) Cancel() {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.state.Phase == PhaseCleaning {
		d.cancel()
		return
	}
	d.dropLocked()
}

// CancelOpening gives up a microphone that is still opening, which has heard
// nothing, and reports whether there was one.
func (d *Dictation) CancelOpening() bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.state.Phase != PhaseStarting {
		return false
	}
	d.dropLocked()
	return true
}

// Close gives up whatever is under way, for good, and waits at most wait for
// it to have let go of the microphone and of the recording's file. Unlike
// the other methods it calls back, so not under the caller's locks.
func (d *Dictation) Close(wait time.Duration) {
	d.mu.Lock()
	d.closed = true
	d.dropLocked()
	d.mu.Unlock()
	done := make(chan struct{})
	go func() { d.work.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(wait):
	}
}

func (d *Dictation) dropLocked() {
	d.run++
	if d.cancel != nil {
		d.cancel()
	}
	if d.session != nil {
		d.work.Go(d.session.Cancel)
	}
	d.session, d.pcm, d.state = nil, nil, DictationState{Phase: PhaseIdle}
}

// Retry has a recording that failed recognized again.
func (d *Dictation) Retry() {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.state.Phase != PhaseError || len(d.pcm) == 0 {
		return
	}
	ctx, run, pcm := d.beginLocked(d.state.DictationRequest, PhaseTranscribing), d.run, d.pcm
	d.work.Go(func() { d.recognize(ctx, run, pcm) })
}

// fail ends run with err, which the voice settings solve when setup.
func (d *Dictation) fail(run int, err error, setup bool) {
	d.mu.Lock()
	if d.run == run {
		d.cancel()
		d.state = DictationState{DictationRequest: d.state.DictationRequest, Phase: PhaseError, Err: err.Error(), Setup: setup}
	}
	d.mu.Unlock()
	d.Changed()
}

func (d *Dictation) record(ctx context.Context, run int, req DictationRequest) {
	cfg, err := d.Settings()
	if err != nil {
		d.fail(run, err, false)
		return
	}
	if err := d.Ready(cfg); err != nil {
		d.fail(run, err, true)
		return
	}
	session, err := d.Recorder().Start(ctx, cfg.Device, func(level LevelSnapshot) {
		d.mu.Lock()
		defer d.mu.Unlock()
		if d.run != run {
			return
		}
		d.state.Level, d.lastAudio = level, time.Now()
		if level.Speaking {
			d.lastVoice = d.lastAudio
		}
	}, func() {
		d.mu.Lock()
		d.stopLocked(run)
		d.mu.Unlock()
		d.Changed()
	})
	if err != nil {
		d.fail(run, err, false)
		return
	}
	d.mu.Lock()
	if d.run != run {
		d.mu.Unlock()
		session.Cancel()
		return
	}
	now := time.Now()
	d.session, d.lastVoice, d.lastAudio = session, now, now
	d.state.Phase, d.state.Since = PhaseListening, now
	d.mu.Unlock()
	d.Changed()
	d.watch(run, time.Duration(cfg.SilenceStopSeconds())*time.Second)
}

// watch shows the level while run records, and ends it after a silence or
// when the microphone is gone.
func (d *Dictation) watch(run int, silence time.Duration) {
	tick := time.NewTicker(dictationTick)
	defer tick.Stop()
	for now := range tick.C {
		d.mu.Lock()
		if d.run != run || d.state.Phase != PhaseListening {
			d.mu.Unlock()
			return
		}
		switch {
		case now.Sub(d.lastAudio) >= audioTimeout:
			d.lost = true
			d.stopLocked(run)
		case silence > 0 && !d.held && now.Sub(d.lastVoice) >= silence:
			d.stopLocked(run)
		}
		d.mu.Unlock()
		d.Changed()
	}
}

func (d *Dictation) finish(run int, session CaptureSession) {
	pcm, err := session.Stop()
	d.mu.Lock()
	if d.run != run {
		d.mu.Unlock()
		return
	}
	if d.lost && len(pcm) < SampleRate/5 {
		err = errors.New("麦克风没有送来声音，请检查它是否还连着")
	}
	if err == nil {
		err = ValidateAudio(pcm)
	}
	if err != nil {
		d.mu.Unlock()
		d.fail(run, err, false)
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	d.cancel, d.pcm, d.state.Phase = cancel, pcm, PhaseTranscribing
	d.mu.Unlock()
	d.Changed()
	d.recognize(ctx, run, pcm)
}

func (d *Dictation) recognize(ctx context.Context, run int, pcm []int16) {
	d.mu.Lock()
	req := d.state.DictationRequest
	d.mu.Unlock()
	res, err := d.Transcribe(ctx, req, pcm, func(p Phase) {
		d.mu.Lock()
		if d.run == run {
			d.state.Phase = p
		}
		d.mu.Unlock()
		d.Changed()
	})
	if err != nil {
		d.fail(run, err, errors.Is(err, ErrNoConsent) || errors.Is(err, ErrNoEngine))
		return
	}
	d.mu.Lock()
	if d.run != run {
		d.mu.Unlock()
		return
	}
	d.cancel()
	d.pcm, d.state = nil, DictationState{Phase: PhaseIdle}
	d.mu.Unlock()
	d.Land(req, res)
	d.Changed()
}

// Gesture turns presses of the dictation key or button into what to do with
// the recording, by the mode the user chose (ModeAuto, ModeHold, ModeToggle).
type Gesture struct {
	down     bool
	started  bool // this press started the recording
	pressed  time.Time
	lastDown time.Time
}

// GestureAction is what a press or release asks for.
type GestureAction int

const (
	GestureNone GestureAction = iota
	GestureStart
	GestureStop
	GestureRelease // the recording goes on with nothing held
)

// keyRepeatGap is the longest time between two repeats of a key held down:
// one that comes later was pressed again, with the modifiers still down.
const keyRepeatGap = 700 * time.Millisecond

// Down is the key or button going down at now, or a key repeating, while a
// dictation is in phase.
func (g *Gesture) Down(now time.Time, phase Phase) GestureAction {
	if g.down && now.Sub(g.lastDown) <= keyRepeatGap {
		g.lastDown = now
		return GestureNone
	}
	g.down, g.pressed, g.lastDown = true, now, now
	g.started = !phase.Active()
	switch {
	case g.started:
		return GestureStart
	case phase.Recording():
		return GestureStop
	}
	return GestureNone
}

// Held reports whether the key or button is down.
func (g *Gesture) Held() bool { return g.down }

// Up is the button coming up at now. For a key it is its modifiers coming
// up, which is all the system tells: byKey then goes by how long the key
// repeated.
func (g *Gesture) Up(now time.Time, mode string, byKey bool) GestureAction {
	if !g.down {
		return GestureNone
	}
	g.down = false
	if !g.started {
		return GestureNone
	}
	held := now.Sub(g.pressed) >= AutoHoldThreshold
	if byKey {
		held = g.lastDown.Sub(g.pressed) >= AutoHoldThreshold || now.Sub(g.pressed) >= time.Second
	}
	if mode == ModeHold || mode != ModeToggle && held {
		return GestureStop
	}
	return GestureRelease
}
