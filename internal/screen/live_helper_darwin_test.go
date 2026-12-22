package screen

import (
	"context"
	"os"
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
	if out.Width > 1920 || out.FPS != 60 || out.LocalCursor || !out.OrderedInput {
		t.Fatalf("bad relay profile: %+v", out)
	}
	select {
	case <-video:
		t.Log("first keyframe", time.Since(start))
	case <-time.After(3 * time.Second):
		t.Fatal("no keyframe after start")
	}
}
