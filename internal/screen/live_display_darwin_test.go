package screen

import (
	"context"
	"math"
	"os"
	"strconv"
	"testing"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/mesh"
)

// Moves every window on the desktop onto a display of a phone's shape and
// back, so it has a switch of its own. ALCOVE_LIVE_WINDOW is a window made for
// this test: the only one that is resized alone and clicked.
func TestLiveDisplay(t *testing.T) {
	own, _ := strconv.ParseUint(os.Getenv("ALCOVE_LIVE_WINDOW"), 10, 32)
	if os.Getenv("ALCOVE_LIVE_DISPLAY") != "1" || own == 0 {
		t.Skip("rearranges the desktop: set ALCOVE_LIVE_DISPLAY=1 and ALCOVE_LIVE_WINDOW")
	}
	ctx := context.Background()
	got := new(liveLog)
	m := New(got)
	defer m.Close()
	list, err := m.List(ctx)
	if err != nil || !list.PhoneDisplay || !list.Permissions.Accessibility {
		t.Fatalf("%+v %v", list, err)
	}
	frames := func() int {
		got.mu.Lock()
		defer got.mu.Unlock()
		return len(got.frames)
	}
	show := func(name string, window uint32, w, h int) mesh.ScreenStartResponse {
		t.Helper()
		before, at := frames(), time.Now()
		out, err := m.Start(ctx, "local-test", 1, mesh.ScreenStartRequest{FPS: 30, BitrateKbps: 4000, FrameFeedback: true, Pulse: true,
			WindowID: window, FitWidth: w, FitHeight: h})
		if err != nil || out.Source == nil {
			t.Fatalf("%s: %+v %v", name, out, err)
		}
		t.Logf("%s after %v: picture %dx%d of %+v %q", name, time.Since(at).Round(time.Millisecond), out.Width, out.Height, *out.Source, out.Note)
		time.Sleep(3 * time.Second)
		if frames() == before {
			t.Errorf("%s: no picture", name)
		}
		return out
	}
	for _, turn := range []struct {
		name string
		w, h int
	}{{"upright", 510, 980}, {"on its side", 980, 480}} {
		out := show(turn.name, 0, turn.w, turn.h)
		s := out.Source
		if shape := float64(turn.w) / float64(turn.h); !s.PhoneDisplay || out.Width != 2*s.Width || out.Note != "" ||
			math.Abs(float64(s.Width)/float64(s.Height)/shape-1) > .01 {
			t.Errorf("%s: not the phone's shape", turn.name)
		}
	}
	id := uint32(own)
	out := show("window", id, 510, 980)
	s := out.Source
	if s.WindowID != id || s.PhoneDisplay || out.Note != "" || math.Abs(float64(s.Width)/float64(s.Height)-510.0/980) > .03 {
		t.Errorf("window: not the phone's shape")
	}
	if front, err := m.Windows(ctx, "local-test"); err != nil || len(front.Windows) == 0 || front.Windows[0].ID != id {
		t.Errorf("window: not in front, clicks go elsewhere: %v", err)
	}
	if s.WindowID == id {
		// The launcher notes where these arrive.
		for _, p := range [][2]float64{{.25, .3}, {.5, .5}, {.8, .75}} {
			for _, kind := range []string{"move", "leftDown", "leftUp"} {
				if err := m.Input("local-test", mesh.ScreenInputRequest{Kind: kind, X: p[0], Y: p[1]}); err != nil {
					t.Error(err)
				}
			}
			time.Sleep(700 * time.Millisecond)
		}
	}
	if s := show("whole", 0, 0, 0).Source; s.PhoneDisplay || s.WindowID != 0 {
		t.Errorf("whole: %+v", s)
	}
	// Left without a word, as when the phone is gone: all is put back after a while.
	show("again", 0, 510, 980)
	m.Stop("local-test")
	time.Sleep(15 * time.Second)
	if m.isHolding() {
		t.Error("still holding")
	}
}
