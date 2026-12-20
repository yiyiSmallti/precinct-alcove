package android_test

import (
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net"
	"os"
	"os/exec"
	"testing"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/mesh"
	"github.com/yiyiSmallti/precinct-alcove/internal/mesh/crypto"
)

func TestAndroidUnits(t *testing.T) {
	cp := os.Getenv("ALCOVE_ANDROID_TEST_CP")
	if cp == "" {
		t.Skip("run mobile/android/build.sh test")
	}
	if out, err := exec.Command("java", "-cp", cp, "cloud.precinct.alcovego.Units").CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
}

func TestAndroidClient(t *testing.T) {
	cp := os.Getenv("ALCOVE_ANDROID_TEST_CP")
	if cp == "" {
		t.Skip("run mobile/android/build.sh test")
	}
	l, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	l.SetDeadline(time.Now().Add(20 * time.Second))
	pub, key, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	local := crypto.LocalPeer{DeviceID: "desktop", DeviceName: "Office", PrivateKey: key, RequireKnock: true}
	inv := mesh.PairingInvite{DeviceID: local.DeviceID, DeviceName: local.DeviceName, PublicKey: base64.StdEncoding.EncodeToString(pub), Token: "test", Addrs: []string{l.Addr().String()}, ExpiresAt: time.Now().Add(time.Minute)}
	code, _ := mesh.EncodeInvite(inv)
	inv.ExpiresAt = time.Now().Add(-time.Minute)
	expired, _ := mesh.EncodeInvite(inv)
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "java", "-cp", cp, "cloud.precinct.alcovego.Interop", code, expired)
	cmd.Stderr = os.Stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	var first crypto.RemotePeer
	for i := 0; i < 2; i++ {
		raw, err := l.Accept()
		if err != nil {
			t.Fatal(err)
		}
		raw.SetDeadline(time.Now().Add(10 * time.Second))
		defer raw.Close()
		c, err := crypto.HandshakeServer(raw, local, func(p crypto.RemotePeer) error {
			if !p.Controller || (i == 0 && p.PairToken != inv.Token) || (i == 1 && (p.PairToken != "" || !p.PublicKey.Equal(first.PublicKey) || p.DeviceID != first.DeviceID)) {
				return errors.New("unexpected phone identity")
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		first = c.Peer()
		dec, enc := json.NewDecoder(c), json.NewEncoder(c)
		for _, method := range []string{"remote.snapshot", "remote.files.list", "remote.task.send"} {
			var req struct {
				ID     int
				Method string
				Params map[string]string
			}
			if err := dec.Decode(&req); err != nil || req.Method != method {
				t.Fatalf("%s: %v", req.Method, err)
			}
			if req.ID == 1 {
				enc.Encode(map[string]any{"jsonrpc": "2.0", "method": "remote.stateChanged"})
			}
			result := map[string]string{"number": first.SafetyNumber, "text": req.Params["text"]}
			reply := map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": result}
			if method == "remote.files.list" { // an older desktop
				reply = map[string]any{"jsonrpc": "2.0", "id": req.ID, "error": map[string]any{"code": -32601, "message": "unknown"}}
			}
			if err := enc.Encode(reply); err != nil {
				t.Fatal(err)
			}
		}
		c.Close()
	}
	if err := cmd.Wait(); err != nil {
		t.Fatal(err)
	}
}

func TestAndroidConcurrentCalls(t *testing.T) {
	cp := os.Getenv("ALCOVE_ANDROID_TEST_CP")
	if cp == "" {
		t.Skip("run mobile/android/build.sh test")
	}
	l, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	l.SetDeadline(time.Now().Add(20 * time.Second))
	pub, key, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	local := crypto.LocalPeer{DeviceID: "desktop", DeviceName: "Office", PrivateKey: key, RequireKnock: true}
	inv := mesh.PairingInvite{DeviceID: local.DeviceID, DeviceName: local.DeviceName, PublicKey: base64.StdEncoding.EncodeToString(pub), Token: "test", Addrs: []string{l.Addr().String()}, ExpiresAt: time.Now().Add(time.Minute)}
	code, _ := mesh.EncodeInvite(inv)
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "java", "-cp", cp, "cloud.precinct.alcovego.Concurrent", code)
	cmd.Stderr = os.Stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	raw, err := l.Accept()
	if err != nil {
		t.Fatal(err)
	}
	raw.SetDeadline(time.Now().Add(15 * time.Second))
	defer raw.Close()
	c, err := crypto.HandshakeServer(raw, local, func(p crypto.RemotePeer) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	dec, enc := json.NewDecoder(c), json.NewEncoder(c)
	var slow struct {
		ID     int
		Method string
	}
	if err := dec.Decode(&slow); err != nil || slow.Method != "remote.pr.list" {
		t.Fatalf("slow request: %s %v", slow.Method, err)
	}
	var fast struct {
		ID     int
		Method string
	}
	if err := dec.Decode(&fast); err != nil || fast.Method != "remote.snapshot" {
		t.Fatalf("fast request while slow pending: %s %v", fast.Method, err)
	}
	if err := enc.Encode(map[string]any{"jsonrpc": "2.0", "id": fast.ID, "result": map[string]string{"text": "fast"}}); err != nil {
		t.Fatal(err)
	}
	if err := enc.Encode(map[string]any{"jsonrpc": "2.0", "id": slow.ID, "result": map[string]string{"text": "slow"}}); err != nil {
		t.Fatal(err)
	}
	if err := cmd.Wait(); err != nil {
		t.Fatal(err)
	}
	c.Close()
}
