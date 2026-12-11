package mesh

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/mesh/auth"
)

// probeOut is what alcove-mobile-probe prints for the account commands.
type probeOut struct {
	OK        bool   `json:"ok"`
	Error     string `json:"error"`
	Rejected  bool   `json:"rejected"`
	PhoneID   string `json:"phoneId"`
	DeviceID  string `json:"deviceId"`
	Granted   bool   `json:"granted"`
	Reason    string `json:"reason"`
	Account   string `json:"account"`
	AccKey    string `json:"accountKey"`
	Transport struct {
		Kind string `json:"kind"`
	} `json:"transport"`
	Members []struct {
		DeviceID string `json:"deviceId"`
		Name     string `json:"name"`
	} `json:"members"`
}

// The phone's real client code (AlcoveKit, through alcove-mobile-probe)
// against desktops of one account: it is handed the account by the desktop
// it paired with, lists the account's group, and joins another desktop,
// which accepts it only once it trusts the desktop that vouched for it.
// Set ALCOVE_E2E_MOBILE_PROBE to the built probe to run it.
func TestGroupMobileProbe(t *testing.T) {
	bin := os.Getenv("ALCOVE_E2E_MOBILE_PROBE")
	if bin == "" {
		t.Skip("set ALCOVE_E2E_MOBILE_PROBE to the built alcove-mobile-probe")
	}
	w := newGroupWorld(t)
	// Named before they start, so their first cards carry the names.
	a := w.device(t, "aaaa", "tok-host", "pass", false)
	b := w.device(t, "bbbb", "tok-lap", "pass", false)
	a.Identity.Device, b.Identity.Device = "Studio", "Laptop"
	for _, m := range []*Manager{a, b} {
		m.listenAddr = "127.0.0.1:0"
		if err := m.Start(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	waitGroupListed(t, a)
	waitGroupListed(t, b)

	state := t.TempDir()
	run := func(args ...string) probeOut {
		t.Helper()
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, bin, append([]string{"--state", filepath.Join(state, "phone")}, args...)...)
		cmd.Env = append(os.Environ(), "ALCOVE_STUN_SERVER="+w.stun.Addr)
		var stdout, stderr bytes.Buffer
		cmd.Stdout, cmd.Stderr = &stdout, &stderr
		_ = cmd.Run()
		var out probeOut
		line := strings.TrimSpace(stdout.String())
		if i := strings.LastIndex(line, "\n"); i >= 0 {
			line = line[i+1:]
		}
		if err := json.Unmarshal([]byte(line), &out); err != nil {
			t.Fatalf("probe %v: %v\nstdout: %s\nstderr: %s", args, err, stdout.String(), stderr.String())
		}
		return out
	}

	code, _, err := a.GeneratePairingCode(5 * time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	linked := run("link", code)
	if !linked.OK {
		t.Fatalf("pair: %+v", linked)
	}
	phoneID := linked.PhoneID

	// Not handed over yet: the desktop says how to.
	if g := run("account"); !g.OK || g.Granted || !strings.Contains(g.Reason, "把我的账号给这部手机") {
		t.Fatalf("account before the grant: %+v", g)
	}
	if err := a.GrantAccount(phoneID, true); err != nil {
		t.Fatal(err)
	}
	if g := run("account"); !g.OK || !g.Granted || g.AccKey != a.binding.AccountKey {
		t.Fatalf("account after the grant: %+v", g)
	}

	// The phone opens the group's cards itself.
	g := run("group")
	names := map[string]string{}
	for _, m := range g.Members {
		names[m.DeviceID] = m.Name
	}
	if !g.OK || names["aaaa"] != "Studio" || names["bbbb"] != "Laptop" || len(names) != 2 {
		t.Fatalf("group: %+v", g)
	}

	// B does not trust A: being in the group, with the secret, is not enough.
	if j := run("join", "--device", "bbbb"); j.OK || !j.Rejected {
		t.Fatalf("join before B trusts A: %+v", j)
	}
	if _, ok, _ := b.Peers.Get(phoneID); ok {
		t.Fatal("B trusted the phone")
	}
	aOnB := makeTrustedPeer(b.PrivateKey.Public().(ed25519.PublicKey), "aaaa", "Studio", a.PrivateKey.Public().(ed25519.PublicKey), nil, "", "github", "u")
	if err := b.Peers.Upsert(aOnB); err != nil {
		t.Fatal(err)
	}
	j := run("join", "--device", "bbbb")
	if !j.OK || j.DeviceID != "bbbb" {
		t.Fatalf("join: %+v", j)
	}
	p, ok, _ := b.Peers.Get(phoneID)
	if !ok || !p.ControllerOnly || p.AuthProvider != auth.ProviderGitHub {
		t.Fatalf("phone on B = %+v %v", p, ok)
	}
	t.Logf("joined B over %s", j.Transport.Kind)
}
