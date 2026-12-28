package android_test

import (
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"net"
	"os"
	"os/exec"
	"testing"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/mesh"
	"github.com/yiyiSmallti/precinct-alcove/internal/mesh/crypto"
	"github.com/yiyiSmallti/precinct-alcove/internal/mesh/relay"
)

func TestAndroidScreenRelay(t *testing.T) {
	cp := os.Getenv("ALCOVE_ANDROID_TEST_CP")
	if cp == "" {
		t.Skip("run mobile/android/build.sh test")
	}
	pub, key, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	go relay.NewScreenServer(pub).Serve(l)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	ticket, conn, err := relay.PrepareScreen(ctx, l.Addr().String(), key)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	cmd := exec.CommandContext(ctx, "java", "-cp", cp, "cloud.precinct.alcovego.ScreenInterop",
		l.Addr().String(), ticket, "desktop", base64.StdEncoding.EncodeToString(pub))
	cmd.Stderr = os.Stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	if err := relay.AwaitScreen(conn); err != nil {
		t.Fatal(err)
	}
	conn.SetDeadline(time.Now().Add(10 * time.Second))
	local := crypto.LocalPeer{DeviceID: "desktop", DeviceName: "Office", PrivateKey: key}
	c, err := crypto.HandshakeServer(conn, local, func(p crypto.RemotePeer) error {
		// The ticket is no pairing code, and none may travel with it.
		if !p.Controller || p.PairToken != "" {
			t.Errorf("unexpected phone: %+v", p)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	var req struct {
		ID     int
		Method string
		Params json.RawMessage
	}
	dec, enc := json.NewDecoder(c), json.NewEncoder(c)
	if err := dec.Decode(&req); err != nil || req.Method != mesh.MethodScreenStart {
		t.Fatalf("%s: %v", req.Method, err)
	}
	var start mesh.ScreenStartRequest
	if json.Unmarshal(req.Params, &start) != nil || !start.Pulse {
		t.Fatal("client did not request feedback")
	}
	if err := enc.Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": mesh.ScreenStartResponse{VideoCodec: "h264", InputFeedback: true}}); err != nil {
		t.Fatal(err)
	}
	for id := uint64(1); id <= 10; id++ {
		var input mesh.ScreenInputRequest
		if err := dec.Decode(&req); err != nil || req.Method != mesh.MethodScreenInput || json.Unmarshal(req.Params, &input) != nil || input.InputID != id {
			t.Fatalf("input %d: %v", id, err)
		}
		if id%2 == 0 {
			if err := enc.Encode(map[string]any{"jsonrpc": "2.0", "method": mesh.NotifyScreenPulse, "params": mesh.ScreenPulse{InputAck: id}}); err != nil {
				t.Fatal(err)
			}
		}
	}
	var selection mesh.ScreenFocusRequest
	if err := dec.Decode(&req); err != nil || req.Method != mesh.MethodScreenFocus || json.Unmarshal(req.Params, &selection) != nil || selection.WindowID != 42 {
		t.Fatal("missing window selection")
	}
	if err := enc.Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": map[string]bool{"ok": true}}); err != nil {
		t.Fatal(err)
	}
	if err := cmd.Wait(); err != nil {
		t.Fatal(err)
	}
}
