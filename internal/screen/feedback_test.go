package screen

import (
	"strings"
	"testing"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/mesh"
)

func TestFrameFeedback(t *testing.T) {
	req := mesh.ScreenStartRequest{BitrateKbps: 4000}
	if newFrameFeedback(req, true) != nil {
		t.Fatal("legacy viewer should keep its profile")
	}
	req.FrameFeedback = true
	if newFrameFeedback(req, false).rate != 4000 {
		t.Fatal("reduced direct rate")
	}
	f := newFrameFeedback(req, true)
	buf := new(inputBuffer)
	m := &Manager{feedback: f, streaming: true, viewerID: "phone", stdin: buf}
	now := time.Now()
	sample := func(delay time.Duration) {
		t.Helper()
		var v, other mesh.ScreenVideoPush
		m.markVideo(f, &v, now)
		m.markVideo(f, &other, now.Add(15*time.Millisecond))
		if v.ProbeID == 0 || other.ProbeID != 0 || v.RoundTripMs != f.latest.Milliseconds() {
			t.Fatalf("wrong probe metadata: %+v %+v", v, other)
		}
		if err := m.frameAckLocked(v.ProbeID, now.Add(delay)); err != nil {
			t.Fatal(err)
		}
		if ok, _ := f.acknowledge(v.ProbeID, now.Add(time.Second)); ok {
			t.Fatal("duplicate ack")
		}
		now = now.Add(500 * time.Millisecond)
	}
	sample(400 * time.Millisecond)
	sample(500 * time.Millisecond)
	if f.rate != 2400 || buf.Len() > 0 {
		t.Fatal("backed off on a single jitter spike")
	}
	sample(500 * time.Millisecond)
	if f.rate != 1600 || !strings.Contains(buf.String(), `"cmd":"setBitrate"`) || strings.Contains(buf.String(), `"cmd":"input"`) {
		t.Fatalf("wrong helper command: %s", buf)
	}
	for range 20 {
		sample(500 * time.Millisecond)
	}
	if f.rate != abrMinKbps {
		t.Fatal("rate floor", f.rate)
	}
	for range 200 {
		sample(400 * time.Millisecond)
	}
	if f.rate != 4000 {
		t.Fatal("did not recover to ceiling", f.rate)
	}
}

func TestFrameAckBoundToStream(t *testing.T) {
	req := mesh.ScreenStartRequest{FrameFeedback: true, BitrateKbps: 4000}
	m := &Manager{streaming: true, viewerID: "phone", feedback: newFrameFeedback(req, true)}
	var frame mesh.ScreenVideoPush
	m.markVideo(m.feedback, &frame, time.Now().Add(-time.Second))
	ack := mesh.ScreenInputRequest{Kind: "frameAck", ProbeID: frame.ProbeID}
	if m.Input("other", ack) == nil {
		t.Fatal("other viewer accepted")
	}
	old := m.feedback
	m.feedback = newFrameFeedback(req, true)
	var next mesh.ScreenVideoPush
	m.markVideo(m.feedback, &next, time.Now().Add(-time.Millisecond))
	if err := m.Input("phone", ack); err != nil || m.feedback.lastAck != 0 {
		t.Fatal("stale ack")
	}
	ack.ProbeID = next.ProbeID
	if err := m.Input("phone", ack); err != nil || m.feedback.lastAck != next.ProbeID || m.inputSent || old.lastAck != 0 {
		t.Fatal("ack must not inject input")
	}
}
