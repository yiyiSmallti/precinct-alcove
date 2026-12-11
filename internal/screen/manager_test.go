package screen

import (
	"encoding/binary"
	"testing"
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
