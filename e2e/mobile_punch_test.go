//go:build e2e

package e2e

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/mesh/signaltest"
)

// TestMobilePunch checks the phone's hole punching (AlcoveKit's
// Network.framework QUIC and URLSessionWebSocketTask) against the desktop's
// (quic-go) through a stand-in for the signaling service and STUN, all on
// this machine: the phone pairs from a code with its addresses removed, so
// the punch is the only way in, then connects again the same way. Real
// NATs are not in the picture; see the PR for what was tried on real
// networks.
func TestMobilePunch(t *testing.T) {
	bin := os.Getenv("ALCOVE_E2E_MOBILE_PROBE")
	if bin == "" {
		t.Skip("set ALCOVE_E2E_MOBILE_PROBE to the built alcove-mobile-probe to run the mobile e2e")
	}
	bin, _ = filepath.Abs(bin)
	ctx := t.Context()
	r := &report{t: t, title: "手机端打洞（AlcoveKit QUIC ↔ quic-go）e2e", file: "mobile-punch.md"}
	defer r.write(fmt.Sprintf("%s/%s · %s", runtime.GOOS, runtime.GOARCH, time.Now().UTC().Format(time.RFC3339)))

	sig := signaltest.Start()
	defer sig.Close()
	stun, err := signaltest.StartSTUN()
	if err != nil {
		t.Fatal(err)
	}
	defer stun.Close()
	t.Setenv("ALCOVE_STUN_SERVER", stun.Addr)
	// A desktop core without Index: the punch and the snapshot need none.
	dir := shortTemp(t)
	desk, err := app.New(app.Config{DataDir: filepath.Join(dir, "data"), Secrets: newMemSecrets(), MeshListenAddr: "127.0.0.1:0"})
	if err != nil {
		t.Fatal(err)
	}
	desk.Identity.Device = "Punch-Mac"
	if err := desk.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer desk.Close()
	desk.Mesh.SetSTUNServer(stun.Addr)
	st, _ := desk.Settings()
	st.Remote.Punch, st.Remote.SignalURL = true, sig.URL
	if err := desk.SaveSettings(st); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(10 * time.Second)
	for desk.Mesh.PunchStatus().State != "registered" {
		if time.Now().After(deadline) {
			t.Fatalf("desktop never registered: %+v", desk.Mesh.PunchStatus())
		}
		time.Sleep(50 * time.Millisecond)
	}
	r.step("电脑打开打洞后在协调服务登记", nil, fmt.Sprintf("UDP 端口 %d", desk.Mesh.PunchStatus().Port))

	phone := probe{bin: bin, state: filepath.Join(shortTemp(t), "punch-phone")}
	code, _, err := desk.Mesh.GeneratePairingCode(5 * time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	paired, err := phone.run(ctx, "pair", "--no-direct", code)
	if err == nil {
		switch {
		case paired.Transport.Kind != "punched":
			err = fmt.Errorf("transport %s (%s), want punched", paired.Transport.Kind, paired.Transport.Addr)
		case paired.DeviceID != desk.Identity.ID:
			err = fmt.Errorf("paired with %s", paired.DeviceID)
		}
	}
	r.step("手机只凭打洞完成配对（配对码里去掉了直连地址）", err, "经 "+paired.Transport.Addr)
	if err != nil {
		return
	}
	if peer, ok, _ := desk.Mesh.Peers.Get(paired.PhoneID); !ok || !peer.ControllerOnly {
		r.step("电脑把手机记为受信任的控制端", errors.New("phone not trusted as a controller"), "")
		return
	}

	snap, err := phone.run(ctx, "snapshot", "--no-direct")
	if err == nil && snap.Transport.Kind != "punched" {
		err = fmt.Errorf("transport %s, want punched", snap.Transport.Kind)
	}
	r.step("再次连接：直连地址不通时自动打洞，镜像电脑状态", err, "")
	offers, answers := sig.Counts()
	if offers != 2 || answers != 2 {
		r.step("协调服务只转了两次 offer / answer", fmt.Errorf("offers %d answers %d", offers, answers), "")
	}

	// The punch fails (here: skipped): the service relays, end-to-end
	// encrypted as ever (AlcoveKit's URLSessionWebSocketTask ↔ Go).
	t.Setenv("ALCOVE_RELAY_ONLY", "1")
	snap, err = phone.run(ctx, "snapshot", "--no-direct")
	if err == nil && snap.Transport.Kind != "alcove-relay" {
		err = fmt.Errorf("transport %s, want alcove-relay", snap.Transport.Kind)
	}
	sessions, frames, maxFrame := sig.RelayCounts()
	if err == nil && sessions != 1 {
		err = fmt.Errorf("%d relay sessions", sessions)
	}
	r.step("打洞不通时经 Alcove 中继连接，镜像电脑状态", err, fmt.Sprintf("%d 帧，最大 %d 字节", frames, maxFrame))

	// On the relay, a direct session opens beside it and takes over.
	snap, err = phone.run(ctx, "go-direct", "--no-direct")
	if err == nil && snap.Transport.Kind != "punched" {
		err = fmt.Errorf("transport %s, want punched", snap.Transport.Kind)
	}
	r.step("连上中继后再打洞，切到直连，中继会话收掉后照常可用", err, "")
	t.Setenv("ALCOVE_RELAY_ONLY", "")

	// The desktop turns punching off: the phone is told it is offline.
	st.Remote.Punch = false
	if err := desk.SaveSettings(st); err != nil {
		t.Fatal(err)
	}
	_, err = phone.run(ctx, "snapshot", "--no-direct")
	if err == nil {
		err = errors.New("connected with punching off")
	} else if !strings.Contains(err.Error(), "现在不在线") {
		err = fmt.Errorf("error does not say the desktop is offline: %v", err)
	} else {
		err = nil
	}
	r.step("电脑关掉打洞后，手机提示电脑不在线或没开打洞", err, "")
}
