package screen

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"testing"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/mesh"
)

func TestParseVideoAndAudioFrames(t *testing.T) {
	// Video frame: pts=123456, keyframe=1, 1920x1080, sps=[0x67,0x42], pps=[0x68,0xce], data=[0x00,0x00,0x00,0x02,0x65,0x88]
	vp := make([]byte, 17+2+2+6)
	binary.BigEndian.PutUint64(vp[0:8], 123456)
	vp[8] = 1
	binary.BigEndian.PutUint16(vp[9:11], 1920)
	binary.BigEndian.PutUint16(vp[11:13], 1080)
	binary.BigEndian.PutUint16(vp[13:15], 2)
	binary.BigEndian.PutUint16(vp[15:17], 2)
	copy(vp[17:19], []byte{0x67, 0x42})
	copy(vp[19:21], []byte{0x68, 0xce})
	copy(vp[21:27], []byte{0x00, 0x00, 0x00, 0x02, 0x65, 0x88})

	vf, ok := parseVideoFrame(vp, 7)
	if !ok {
		t.Fatal("parseVideoFrame failed")
	}
	if vf.Seq != 7 || vf.PTSUs != 123456 || !vf.Keyframe || vf.Width != 1920 || vf.Height != 1080 {
		t.Fatalf("unexpected video frame: %+v", vf)
	}
	if len(vf.SPS) != 2 || len(vf.PPS) != 2 || len(vf.Data) != 6 {
		t.Fatalf("unexpected lengths: sps=%d pps=%d data=%d", len(vf.SPS), len(vf.PPS), len(vf.Data))
	}

	// Audio frame: pts=654321, 48000Hz, 2ch, data=[0xde,0xad,0xbe,0xef]
	ap := make([]byte, 13+4)
	binary.BigEndian.PutUint64(ap[0:8], 654321)
	binary.BigEndian.PutUint32(ap[8:12], 48000)
	ap[12] = 2
	copy(ap[13:17], []byte{0xde, 0xad, 0xbe, 0xef})

	af, ok := parseAudioFrame(ap, 9)
	if !ok {
		t.Fatal("parseAudioFrame failed")
	}
	if af.Seq != 9 || af.PTSUs != 654321 || af.SampleRate != 48000 || af.Channels != 2 || len(af.Data) != 4 {
		t.Fatalf("unexpected audio frame: %+v", af)
	}
}

func TestPermissionSettingsURL(t *testing.T) {
	if got := permissionSettingsURL(PermissionScreenRecording); got != "x-apple.systempreferences:com.apple.preference.security?Privacy_ScreenCapture" {
		t.Fatalf("unexpected screen recording url: %s", got)
	}
	if got := permissionSettingsURL(PermissionAccessibility); got != "x-apple.systempreferences:com.apple.preference.security?Privacy_Accessibility" {
		t.Fatalf("unexpected accessibility url: %s", got)
	}
	if got := permissionSettingsURL("unknown"); got != "x-apple.systempreferences:com.apple.preference.security?Privacy" {
		t.Fatalf("unexpected fallback url: %s", got)
	}
}

func TestABRControllerAIMD(t *testing.T) {
	abr := newABRController(8000, 0)

	// Clear link: first tick holds, second tick ramps up +25% (8000 -> 10000).
	if kbps, changed := abr.step(0, 128); changed || kbps != 8000 {
		t.Fatalf("tick 1 clear: got (%d, %v), want (8000, false)", kbps, changed)
	}
	if kbps, changed := abr.step(2, 128); !changed || kbps != 10000 {
		t.Fatalf("tick 2 clear: got (%d, %v), want (10000, true)", kbps, changed)
	}

	// Moderate congestion (>=25%): backs off 30% (10000 -> 7000).
	if kbps, changed := abr.step(32, 128); !changed || kbps != 7000 {
		t.Fatalf("moderate congestion: got (%d, %v), want (7000, true)", kbps, changed)
	}

	// Severe congestion (>=50%): halves bitrate (7000 -> 3500).
	if kbps, changed := abr.step(64, 128); !changed || kbps != 3500 {
		t.Fatalf("severe congestion: got (%d, %v), want (3500, true)", kbps, changed)
	}

	// Repeated severe congestion floors at abrMinKbps (500).
	for i := 0; i < 10; i++ {
		abr.step(100, 128)
	}
	if abr.kbps != abrMinKbps {
		t.Fatalf("floor: got %d, want %d", abr.kbps, abrMinKbps)
	}

	// Sustained clear link ramps smoothly above the old 12 Mbps cap.
	for i := 0; i < 40; i++ {
		abr.step(0, 128)
	}
	if abr.kbps <= 12000 {
		t.Fatalf("expected uncapped ramp above 12000 kbps, got %d", abr.kbps)
	}
}

type inputBuffer struct{ bytes.Buffer }

func (*inputBuffer) Close() error { return nil }

func TestViewerInputToHelper(t *testing.T) {
	buf := new(inputBuffer)
	m := &Manager{viewerID: "phone", streaming: true, stdin: buf}
	if err := m.Input("other", mesh.ScreenInputRequest{Kind: "move"}); err == nil || buf.Len() != 0 {
		t.Fatal("accepted another viewer's input")
	}
	for _, kind := range []string{"move", "leftDown", "leftDrag", "leftUp", "scroll"} {
		req := mesh.ScreenInputRequest{Kind: kind, X: 0.4, Y: 0.8}
		if kind == "scroll" {
			req.DeltaY = 3
		}
		if err := m.Input("phone", req); err != nil {
			t.Fatal(err)
		}
		line, err := buf.ReadBytes('\n')
		if err != nil {
			t.Fatal(err)
		}
		var cmd struct {
			Cmd string `json:"cmd"`
			mesh.ScreenInputRequest
		}
		if err := json.Unmarshal(line, &cmd); err != nil || cmd.Cmd != "input" || cmd.ScreenInputRequest != req {
			t.Fatalf("wrong helper frame %s (%v)", line, err)
		}
	}
}

func TestHelperExitWakesWaiter(t *testing.T) {
	ch := make(chan helperReply)
	close(ch)
	m := New(nil)
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if _, err := m.awaitReply(ctx, ch, "started"); err == nil || ctx.Err() != nil {
		t.Fatalf("helper exit did not wake waiter: %v", err)
	}
}

func TestVideoRecovery(t *testing.T) {
	var recovery videoRecovery
	start := time.Now()
	for _, event := range []struct {
		ms                       int
		busy, key, send, refresh bool
	}{
		{0, false, true, true, false},
		{60, true, false, false, false},
		{120, true, true, false, false},
		{180, false, false, false, true},
		{240, false, false, false, false},
		{1200, false, false, false, true},
		{1260, false, true, true, false},
		{1320, false, false, true, false},
	} {
		send, refresh := recovery.step(event.busy, event.key, start.Add(time.Duration(event.ms)*time.Millisecond))
		if send != event.send || refresh != event.refresh {
			t.Fatalf("at %dms got send=%t refresh=%t", event.ms, send, refresh)
		}
	}
}

func TestFastRelayProfile(t *testing.T) {
	for _, req := range []mesh.ScreenStartRequest{{}, {MaxWidth: 3840, FPS: 120, BitrateKbps: 12000, LocalCursor: true, Audio: true}} {
		got := fastRelayProfile(req)
		if got.MaxWidth != 1920 || got.FPS != 60 || got.BitrateKbps != 4000 || got.LocalCursor != req.LocalCursor || got.Audio != req.Audio {
			t.Fatalf("unexpected relay profile %+v", got)
		}
	}
	old := mesh.ScreenStartRequest{MaxWidth: 1280, FPS: 15, BitrateKbps: 200, Audio: true}
	if fastRelayProfile(old) != old {
		t.Fatal("raised the old viewer's requested limits")
	}
}
