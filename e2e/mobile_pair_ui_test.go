//go:build e2e

// Pairing a second computer in the iOS app while a message waits for the
// first one: two real Alcove cores and the app in the iOS Simulator.
// Needs only ALCOVE_E2E_IOS_DEVICE and a full Xcode (no Index): without a
// runtime the first computer turns the message down, which still shows
// that the phone sent it.
//
// Failure modes checked:
//  1. Switching to the second computer closes the safety check before it
//     can be answered.
//  2. The first computer's message is still held back once it returns.
//  3. The English interface shows connection trouble in Chinese.
//  4. Opened while its computer is away, the app has no projects to start
//     a conversation in, or what was written there does not go out later.
package e2e

import (
	"context"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
)

func TestMobileSecondComputerUI(t *testing.T) {
	device := os.Getenv("ALCOVE_E2E_IOS_DEVICE")
	if device == "" {
		t.Skip("set ALCOVE_E2E_IOS_DEVICE to a simulator name to run the iOS app e2e")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 40*time.Minute)
	defer cancel()
	udid, err := simulatorUDID(ctx, device)
	if err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	ln.Close()
	// start opens a core; called again with the same folder and secrets it
	// is the same computer coming back.
	start := func(name, dir, listen string, secrets *memSecretStore) *app.App {
		a, err := app.New(app.Config{DataDir: dir, Secrets: secrets, MeshListenAddr: listen})
		if err != nil {
			t.Fatal(err)
		}
		a.Identity.Device = name
		if err := a.Start(ctx); err != nil {
			t.Fatal(err)
		}
		return a
	}
	dirA, secretsA := filepath.Join(shortTemp(t), "data"), newMemSecrets()
	first := start("First-Mac", dirA, addr, secretsA)
	defer func() { first.Close() }()
	if _, err := first.CreateWorkspace(ctx, "第一台的项目", shortTemp(t)); err != nil {
		t.Fatal(err)
	}
	second := start("Second-Mac", filepath.Join(shortTemp(t), "data"), "127.0.0.1:0", newMemSecrets())
	defer second.Close()
	codeA, _, err := first.Mesh.GeneratePairingCode(30 * time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	codeB, _, err := second.Mesh.GeneratePairingCode(30 * time.Minute)
	if err != nil {
		t.Fatal(err)
	}

	if out, err := exec.CommandContext(ctx, "xcrun", "simctl", "bootstatus", udid, "-b").CombinedOutput(); err != nil {
		t.Fatalf("booting %s: %v: %s", device, err, out)
	}
	if out, err := exec.CommandContext(ctx, "xcrun", "simctl", "uninstall", udid, "com.precinct.alcove.mobile").CombinedOutput(); err != nil {
		t.Fatalf("removing the app from %s: %v: %s", device, err, out)
	}
	out := os.Getenv("ALCOVE_E2E_REPORT_DIR")
	if out == "" {
		out = t.TempDir()
	}
	out, _ = filepath.Abs(filepath.Join(out, "mobile-pair"))
	os.RemoveAll(out)
	if err := os.MkdirAll(out, 0o755); err != nil {
		t.Fatal(err)
	}
	derived := os.Getenv("ALCOVE_E2E_IOS_DERIVED")
	if derived == "" {
		derived = filepath.Join(shortTemp(t), "dd")
	}
	project, _ := filepath.Abs("../mobile/ios/AlcoveMobile.xcodeproj")
	cmd := exec.CommandContext(ctx, "xcodebuild", "test",
		"-project", project, "-scheme", "AlcoveMobile",
		"-destination", "platform=iOS Simulator,id="+udid,
		"-derivedDataPath", derived,
		"-only-testing:AlcoveMobileUITests/PairAndApproveUITests/testPairSecondComputerKeepsTheFirstQueue")
	cmd.Env = append(os.Environ(),
		"TEST_RUNNER_ALCOVE_PAIR_FIRST="+codeA,
		"TEST_RUNNER_ALCOVE_PAIR_SECOND="+codeB,
		"TEST_RUNNER_ALCOVE_UI_OUT="+out)
	log, err := os.Create(filepath.Join(out, "xcodebuild.log"))
	if err != nil {
		t.Fatal(err)
	}
	defer log.Close()
	cmd.Stdout, cmd.Stderr = log, log
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()

	// The UI test asks for the first computer to leave and come back by
	// making a file, and goes on once it is gone.
	asked := func(name string) bool { return os.Remove(filepath.Join(out, name)) == nil }
	for {
		select {
		case err := <-done:
			if err != nil {
				raw, _ := os.ReadFile(log.Name())
				t.Fatalf("xcodebuild: %v\n%s", err, tail(string(raw), 60))
			}
			return
		case <-time.After(200 * time.Millisecond):
		}
		if _, err := os.Stat(filepath.Join(out, "first-stop")); err == nil {
			first.Close()
			asked("first-stop")
		}
		if _, err := os.Stat(filepath.Join(out, "first-start")); err == nil {
			first = start("First-Mac", dirA, addr, secretsA)
			asked("first-start")
		}
	}
}
