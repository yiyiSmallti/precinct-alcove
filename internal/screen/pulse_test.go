package screen

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"io"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/mesh"
)

type sent struct {
	method string
	data   any
}

func watched(buf *inputBuffer) (*Manager, *[]sent, chan struct{}) {
	var out []sent
	stop := make(chan struct{})
	m := &Manager{viewerID: "phone", streaming: true, stdin: buf, pulseStop: stop, heardAt: time.Now()}
	m.route = mesh.ScreenRoute{Send: func(method string, data any) { out = append(out, sent{method, data}) }}
	return m, &out, stop
}

func TestPulse(t *testing.T) {
	buf := new(inputBuffer)
	m, out, stop := watched(buf)
	m.sentSeq, m.asleep = 41, true
	now := time.Now()
	if !m.pulse(stop, true, now) || len(*out) != 1 || (*out)[0] != (sent{mesh.NotifyScreenPulse, mesh.ScreenPulse{Seq: 41, Asleep: true}}) {
		t.Fatalf("pulse: %+v", *out)
	}
	// An older phone did not ask for it.
	if !m.pulse(stop, false, now) || len(*out) != 1 {
		t.Fatal("told a viewer that did not ask")
	}
	if buf.Len() != 0 {
		t.Fatalf("a healthy stream was disturbed: %s", buf)
	}

	// A dropped frame, then a still screen: the keyframe is asked for here.
	m.recovery.waiting = true
	m.pulse(stop, true, now)
	m.pulse(stop, true, now.Add(100*time.Millisecond))
	if n := strings.Count(buf.String(), `"keyframe"`); n != 1 {
		t.Fatalf("asked %d times: %s", n, buf)
	}
	m.route.Busy = func() bool { return true }
	m.pulse(stop, true, now.Add(5*time.Second))
	if n := strings.Count(buf.String(), `"keyframe"`); n != 1 {
		t.Fatal("asked while the link was full")
	}

	// Another start has its own.
	m.pulseStop = make(chan struct{})
	if m.pulse(stop, true, now) {
		t.Fatal("the pulse of an earlier start went on")
	}
}

func TestSilentHelperIsRestarted(t *testing.T) {
	buf := new(inputBuffer)
	m, out, stop := watched(buf)
	now := time.Now()
	m.heardAt = now.Add(-helperSilence + time.Second)
	if !m.pulse(stop, true, now) {
		t.Fatal("gave up too soon")
	}
	*out = nil
	if m.pulse(stop, true, now.Add(2*time.Second)) || m.streaming || m.stdin != nil {
		t.Fatal("kept a helper that says nothing")
	}
	st, ok := (*out)[0].data.(mesh.ScreenStatePush)
	if len(*out) != 1 || !ok || st.Running || st.Error != helperStuck || !st.Permissions.ScreenRecording {
		t.Fatalf("viewer was told %+v", *out)
	}
}

// What the helper reports between a start and a stop.
func TestHelperReports(t *testing.T) {
	buf := new(inputBuffer)
	m, out, _ := watched(buf)
	m.pulseEnabled = true
	arrived := make(chan struct{}, 8)
	send := m.route.Send
	m.route.Send = func(method string, data any) {
		send(method, data)
		arrived <- struct{}{}
	}
	m.cmd = exec.Command("true")
	var wire bytes.Buffer
	write := func(typ byte, payload []byte) {
		wire.WriteByte(typ)
		_ = binary.Write(&wire, binary.BigEndian, uint32(len(payload)))
		wire.Write(payload)
	}
	report := func(v any) {
		b, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		write(frameControl, b)
	}
	perms := mesh.ScreenPermissions{ScreenRecording: true, Accessibility: true}
	report(map[string]any{"type": "state", "asleep": true, "holding": true})
	report(map[string]any{"type": "changed", "permissions": perms, "displayId": 7, "windowId": 9, "pointWidth": 500, "pointHeight": 900, "note": "why"})
	frame := make([]byte, 18)
	frame[8] = 1
	write(frameVideo, frame)
	report(helperReply{Type: "state", Holding: true, Asleep: true, InputAck: 6, KeyLayout: "browser",
		Cursor: &mesh.ScreenCursor{PNG: []byte("icon"), X: 4, Y: 7}})
	replies := make(chan helperReply, 8)
	// Not to its end, where the helper is gone and all of it is forgotten.
	r, w := io.Pipe()
	go func() { m.readLoop(m.cmd, r, replies) }()
	if _, err := w.Write(wire.Bytes()); err != nil {
		t.Fatal(err)
	}
	for range 3 {
		select {
		case <-arrived:
		case <-time.After(5 * time.Second):
			t.Fatal("nothing was sent on")
		}
	}
	m.mu.Lock()
	asleep, holding, seq := m.asleep, m.holding, m.sentSeq
	m.mu.Unlock()
	if !asleep || !holding || seq != 1 {
		t.Fatalf("asleep=%t holding=%t seq=%d", asleep, holding, seq)
	}
	if len(*out) != 3 || len(replies) != 0 {
		t.Fatalf("sent %+v, %d taken for answers", *out, len(replies))
	}
	p := (*out)[2].data.(mesh.ScreenPulse)
	if p.InputAck != 6 || p.KeyLayout != "browser" || p.Seq != 1 || p.Cursor == nil || p.Cursor.X != 4 || p.Cursor.Y != 7 {
		t.Fatalf("missing immediate feedback: %+v", p)
	}
	st := (*out)[0].data.(mesh.ScreenStatePush)
	if !st.Running || st.Note != "why" || st.Permissions != perms || *st.Source != (mesh.ScreenSource{DisplayID: 7, WindowID: 9, Width: 500, Height: 900}) {
		t.Fatalf("state: %+v", st)
	}
	_ = w.Close()
}

// A sharp picture may take more than 4000 where the link gives it, not
// over a relay, and never from a phone that did not say so.
func TestBitrateCeiling(t *testing.T) {
	for _, c := range []struct {
		max, want int
		relay     bool
	}{{0, 4000, false}, {12000, 12000, false}, {90000, feedbackMaxKbps, false}, {12000, 4000, true}} {
		req := mesh.ScreenStartRequest{FrameFeedback: true, BitrateKbps: 4000, MaxKbps: c.max}
		if c.relay {
			req = fastRelayProfile(req)
		}
		f := newFrameFeedback(capBitrate(req), c.relay)
		now := time.Now()
		for id := uint64(1); id < 2000; id++ {
			f.probes[id%32] = frameProbe{id, now}
			f.acknowledge(id, now.Add(20*time.Millisecond))
			now = now.Add(200 * time.Millisecond)
		}
		if f.rate != c.want {
			t.Errorf("max %d relay %t: %d, want %d", c.max, c.relay, f.rate, c.want)
		}
	}
}
