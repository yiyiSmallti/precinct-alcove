package screen

import (
	"context"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/mesh"
)

// Opt-in only: exercise the macOS helper with an actual capture. Discard
// media immediately, retaining just a signal that the first frame arrived.
type frameSignal chan struct{}

func (s frameSignal) NotifyPeer(_ string, method string, data any) bool {
	if method == mesh.NotifyScreenVideo && len(data.(mesh.ScreenVideoPush).Data) > 0 {
		select {
		case s <- struct{}{}:
		default:
		}
	}
	return true
}

func TestLiveHelper(t *testing.T) {
	if os.Getenv("ALCOVE_LIVE_HELPER") != "1" {
		t.Skip("set ALCOVE_LIVE_HELPER=1 and ALCOVE_SCREEN_HELPER to test with macOS capture")
	}
	ctx := context.Background()
	video := make(frameSignal, 1)
	m := New(video)
	defer m.Close()
	start := time.Now()
	list, err := m.List(ctx)
	t.Log("list", time.Since(start), len(list.Displays), list.Permissions, err)
	if err != nil || len(list.Displays) == 0 {
		t.Fatalf("display list failed: %v %s", err, list.Reason)
	}
	start = time.Now()
	out, err := m.Start(ctx, "local-test", 1, mesh.ScreenStartRequest{DisplayID: list.Displays[0].ID, MaxWidth: 1280, FPS: 15, BitrateKbps: 200, Audio: true})
	t.Log("start", time.Since(start), out.Width, out.Height, err)
	if err != nil {
		t.Fatal(err)
	}
	defer m.Stop("local-test")
	select {
	case <-video:
		t.Log("first frame", time.Since(start))
	case <-time.After(3 * time.Second):
		t.Fatal("no video after start")
	}
}

func TestLiveHelperOverlap(t *testing.T) {
	if os.Getenv("ALCOVE_LIVE_HELPER") != "1" {
		t.Skip("set ALCOVE_LIVE_HELPER=1 and ALCOVE_SCREEN_HELPER to test with macOS capture")
	}
	ctx := context.Background()
	m := New(nil)
	defer m.Close()
	ch := make(chan error, 2)
	for range 2 {
		go func() { _, err := m.List(ctx); ch <- err }()
	}
	for range 2 {
		if err := <-ch; err != nil {
			t.Error(err)
		}
	}
}

type liveRelay struct{ frameSignal }

func (s liveRelay) ScreenRoute(peer string, _ uint64) mesh.ScreenRoute {
	return mesh.ScreenRoute{FastRelay: true, Send: func(method string, data any) {
		if method == mesh.NotifyScreenVideo && data.(mesh.ScreenVideoPush).Keyframe {
			s.NotifyPeer(peer, method, data)
		}
	}}
}

func TestLiveHelperRelay(t *testing.T) {
	if os.Getenv("ALCOVE_LIVE_HELPER") != "1" {
		t.Skip("opt-in macOS screen capture")
	}
	video := make(frameSignal, 1)
	m := New(liveRelay{video})
	defer m.Close()
	start := time.Now()
	out, err := m.Start(context.Background(), "local-test", 1, mesh.ScreenStartRequest{MaxWidth: 1920, FPS: 60, BitrateKbps: 4000, Audio: true, LocalCursor: true, FrameFeedback: true})
	if err != nil {
		t.Fatal(err)
	}
	defer m.Stop("local-test")
	if out.Width > 1920 || out.FPS != 60 || out.LocalCursor != out.Permissions.Accessibility || !out.OrderedInput {
		t.Fatalf("bad relay profile: %+v", out)
	}
	select {
	case <-video:
		t.Log("first keyframe", time.Since(start))
	case <-time.After(3 * time.Second):
		t.Fatal("no keyframe after start")
	}
}

// What reached the viewer, by when.
type liveLog struct {
	mu     sync.Mutex
	frames []mesh.ScreenVideoPush
	at     []time.Time
	pulses int
	states []mesh.ScreenStatePush
}

func (l *liveLog) NotifyPeer(_ string, _ string, data any) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	switch v := data.(type) {
	case mesh.ScreenVideoPush:
		v.Data = nil
		l.frames, l.at = append(l.frames, v), append(l.at, time.Now())
	case mesh.ScreenPulse:
		l.pulses++
	case mesh.ScreenStatePush:
		l.states = append(l.states, v)
	}
	return true
}

// A keyframe comes at once even from a still screen, time never runs
// backwards through the helper's own restarts, and one window can be shown.
func TestLiveHelperStillAndWindow(t *testing.T) {
	if os.Getenv("ALCOVE_LIVE_HELPER") != "1" {
		t.Skip("opt-in macOS screen capture")
	}
	ctx := context.Background()
	got := new(liveLog)
	m := New(got)
	defer m.Close()
	list, err := m.List(ctx)
	if err != nil || !list.Windows {
		t.Fatalf("%+v %v", list, err)
	}
	req := mesh.ScreenStartRequest{FPS: 30, BitrateKbps: 4000, MaxKbps: 12000, FrameFeedback: true, Pulse: true}
	out, err := m.Start(ctx, "local-test", 1, req)
	if err != nil {
		t.Fatal(err)
	}
	defer m.Stop("local-test")
	t.Logf("%d displays, picture %dx%d of %+v %s", len(list.Displays), out.Width, out.Height, out.Source, out.Note)
	time.Sleep(12 * time.Second)
	for i := range 3 {
		asked := time.Now()
		if err := m.Keyframe("local-test"); err != nil {
			t.Fatal(err)
		}
		time.Sleep(400 * time.Millisecond)
		got.mu.Lock()
		n := len(got.frames) - 1
		for n >= 0 && !(got.frames[n].Keyframe && got.at[n].After(asked)) {
			n--
		}
		if n < 0 {
			t.Errorf("no keyframe on request %d", i)
		} else {
			t.Log("keyframe after", got.at[n].Sub(asked))
		}
		got.mu.Unlock()
	}
	got.mu.Lock()
	for i := 1; i < len(got.frames); i++ {
		if got.frames[i].PTSUs <= got.frames[i-1].PTSUs || got.frames[i].Seq != got.frames[i-1].Seq+1 {
			t.Fatalf("frame %d: %+v after %+v", i, got.frames[i], got.frames[i-1])
		}
	}
	t.Logf("%d frames, %d pulses, states %+v", len(got.frames), got.pulses, got.states)
	if got.pulses < 10 || len(got.states) != 0 {
		t.Error("pulses or states")
	}
	got.mu.Unlock()

	windows, err := m.Windows(ctx, "local-test")
	if err != nil {
		t.Fatal(err)
	}
	t.Log(len(windows.Windows), "windows")
	if len(windows.Windows) == 0 {
		return
	}
	// The one in front, so nothing on the desktop changes.
	w := windows.Windows[0]
	req.WindowID = w.ID
	out, err = m.Start(ctx, "local-test", 1, req)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("window %dx%d: picture %dx%d of %+v %s", w.Width, w.Height, out.Width, out.Height, out.Source, out.Note)
	if out.Source == nil || out.Source.WindowID != w.ID || out.Source.Width > w.Width || out.Source.Height > w.Height {
		t.Error("not that window")
	}
	req.WindowID = 0xfffffff0
	out, err = m.Start(ctx, "local-test", 1, req)
	if err != nil || out.Source == nil || out.Source.WindowID != 0 || out.Note == "" {
		t.Errorf("a window that is gone: %+v %v", out, err)
	}
}
