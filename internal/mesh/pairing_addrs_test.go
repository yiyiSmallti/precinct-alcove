package mesh

import (
	"net"
	"slices"
	"strings"
	"testing"
)

func TestPairAddress(t *testing.T) {
	for in, want := range map[string]string{
		"": "", " home.example.com ": "home.example.com", "home.example.com:7443": "home.example.com:7443",
		"203.0.113.5": "203.0.113.5", "[2001:db8::1]:99": "[2001:db8::1]:99", "2001:db8::1": "2001:db8::1",
	} {
		if got, err := PairAddress(in); err != nil || got != want {
			t.Errorf("%q: %q, %v", in, got, err)
		}
	}
	for _, in := range []string{"https://home.example.com", "a b", "host:0", "host:99999", "host:x", ":80", "a/b"} {
		if got, err := PairAddress(in); err == nil {
			t.Errorf("%q was taken as %q", in, got)
		}
	}
}

// A pairing code names what the user chose, and everything again when the
// chosen network is gone.
func TestPairingAddrs(t *testing.T) {
	m, _ := newInvManager(t, "host")
	ln, err := net.Listen("tcp", ":0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	m.mu.Lock()
	m.ln = ln
	m.mu.Unlock()
	_, port, _ := net.SplitHostPort(ln.Addr().String())
	code := func() []string {
		c, _, err := m.GeneratePairingCode(0)
		if err != nil {
			t.Fatal(err)
		}
		inv, err := DecodeInvite(c)
		if err != nil {
			t.Fatal(err)
		}
		return inv.Addrs
	}
	all := code()
	if err := m.SetPairing("", "home.example.com"); err != nil {
		t.Fatal(err)
	}
	if got := code(); got[0] != "home.example.com:"+port || len(got) != len(all)+1 {
		t.Fatal(got)
	}
	if got := m.DirectAddrs(); got[0] != "home.example.com:"+port {
		t.Fatal("paired devices are not told:", got)
	}
	if err := m.SetPairing("no-such-interface", ""); err != nil {
		t.Fatal(err)
	}
	if got := code(); !slices.Equal(got, all) {
		t.Fatal(got, all)
	}
	nets := PairingInterfaces()
	if len(nets) == 0 {
		t.Skip("this computer has no network")
	}
	m.SetPairing(nets[0].Name, "")
	got := code()
	if !slices.Contains(got, net.JoinHostPort(nets[0].Addr, port)) && !strings.Contains(nets[0].Addr, ":") {
		t.Fatal(nets[0], got)
	}
	for _, n := range nets[1:] {
		if n.Addr != nets[0].Addr && slices.Contains(got, net.JoinHostPort(n.Addr, port)) {
			t.Fatal("names another network:", n, got)
		}
	}
	if err := m.SetPairing("", "a b"); err == nil {
		t.Fatal("a bad address was taken")
	}
	if got := code(); !slices.Equal(got, all) {
		t.Fatal(got)
	}
}
