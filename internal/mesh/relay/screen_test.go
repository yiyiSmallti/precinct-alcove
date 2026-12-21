package relay

import (
	"bufio"
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"io"
	"net"
	"strings"
	"testing"
	"time"
)

func testScreenServer(t *testing.T, window time.Duration) (string, ed25519.PrivateKey) {
	t.Helper()
	pub, key, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	srv := NewScreenServer(pub)
	srv.screen.joinWindow = window
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go srv.Serve(l)
	t.Cleanup(func() { l.Close() })
	return l.Addr().String(), key
}

func TestScreenRelayAdmission(t *testing.T) {
	addr, key := testScreenServer(t, screenJoinWindow)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	_, wrong, _ := ed25519.GenerateKey(nil)
	if _, c, err := PrepareScreen(ctx, addr, wrong); err == nil {
		c.Close()
		t.Fatal("foreign host accepted")
	}
	ticket, c, err := PrepareScreen(ctx, addr, key)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if _, err := Dial(ctx, addr, "", "", strings.Repeat("x", 32)); err == nil {
		t.Fatal("bad ticket")
	}
	v, err := Dial(ctx, addr, "", "", ticket)
	if err != nil {
		t.Fatal(err)
	}
	defer v.Close()
	if err := AwaitScreen(c); err != nil {
		t.Fatal(err)
	}
	if _, err := Dial(ctx, addr, "", "", ticket); err == nil {
		t.Fatal("ticket reused")
	}
	if _, _, err := PrepareScreen(ctx, addr, key); err == nil {
		t.Fatal("two active sessions")
	}
	for _, pair := range [][2]net.Conn{{c, v}, {v, c}} {
		pair[1].SetReadDeadline(time.Now().Add(time.Second))
		if _, err := pair[0].Write([]byte("test")); err != nil {
			t.Fatal(err)
		}
		var buf [4]byte
		if _, err := io.ReadFull(pair[1], buf[:]); err != nil || string(buf[:]) != "test" {
			t.Fatal("forwarding failed", err)
		}
	}
}

func TestScreenRelayExpiryAndReplay(t *testing.T) {
	addr, key := testScreenServer(t, 50*time.Millisecond)
	reg := ctrlMsg{Type: "register", DeviceID: randHex(16), PublicKey: base64.StdEncoding.EncodeToString(key.Public().(ed25519.PublicKey))}
	signRegistration(&reg, key, time.Now())
	send := func(want bool) {
		t.Helper()
		c, err := net.DialTimeout("tcp", addr, time.Second)
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		c.SetDeadline(time.Now().Add(time.Second))
		if err := writeJSONLine(c, reg); err != nil {
			t.Fatal(err)
		}
		r := bufio.NewReader(c)
		if ok := screenAck(r, "registered") == nil; ok != want {
			t.Fatalf("registration=%v want %v", ok, want)
		}
		if want {
			if _, err := r.ReadByte(); err != io.EOF {
				t.Fatal("did not expire", err)
			}
		}
	}
	send(false)
	reg.Type = "screen"
	send(false) // ordinary registration proof
	ticket := reg.DeviceID
	reg.DeviceID = "screen/" + ticket
	signRegistration(&reg, key, time.Now())
	reg.DeviceID = ticket
	send(true)
	send(false)
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if _, err := Dial(ctx, addr, "", "", ticket); err == nil {
		t.Fatal("expired ticket accepted")
	}
}
