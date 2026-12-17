package ports

import (
	"strings"
	"testing"
	"time"
)

func TestStripTerminalControlsAndExtract(t *testing.T) {
	line := "Local: \x1b[1mhttp://localhost:3000\x1b(B\x1b[m \x1b7http://localhost:5173/app\x1b8\n"
	got := ExtractURLCandidates(StripTerminalControls(line))
	if len(got) != 2 || got[0].String() != "http://localhost:3000" || got[1].String() != "http://localhost:5173/app" {
		t.Fatalf("urls = %v", got)
	}
	ipv6 := ExtractURLCandidates("http://[::1] (http://[::1]). [https://[::1]] http://localhost] http://[::1]/x]")
	want := []string{"http://[::1]", "http://[::1]", "https://[::1]", "http://localhost", "http://[::1]/x"}
	if len(ipv6) != len(want) {
		t.Fatalf("ipv6 urls = %v", ipv6)
	}
	for i := range want {
		if ipv6[i].String() != want[i] {
			t.Errorf("url[%d] = %q, want %q", i, ipv6[i].String(), want[i])
		}
	}
	cursor := StripTerminalControls("http://local\x1b[1Chost:3000\n")
	if !strings.Contains(cursor, "local[host") {
		t.Fatalf("cursor move should leave a guard: %q", cursor)
	}
	if urls := ExtractURLCandidates(cursor); len(urls) != 0 {
		t.Fatalf("cursor move fused split fragments into %v", urls)
	}
}

func TestPtyBufferSplitsAcrossChunks(t *testing.T) {
	var buffer PtyBuffer
	if out := buffer.Ingest("starting http://local"); out != "" {
		t.Fatalf("incomplete chunk finalized early: %q", out)
	}
	out := buffer.Ingest("host:3000\nready\n")
	if out == "" {
		t.Fatal("completed chunk was not finalized")
	}
	urls := ExtractURLCandidates(out)
	if len(urls) != 1 || urls[0].String() != "http://localhost:3000" {
		t.Fatalf("urls = %v", urls)
	}
}

func TestClassifyHost(t *testing.T) {
	cases := map[string]HostKind{
		"localhost":        HostLoopback,
		"127.0.0.1":        HostLoopback,
		"127.0.0.2":        HostLoopback,
		"127.255.255.254":  HostLoopback,
		"127.example.com":  HostCustom,
		"::1":              HostLoopback,
		"[::1]":            HostLoopback,
		"10.1.2.3":         HostPrivateIP,
		"172.16.0.1":       HostPrivateIP,
		"192.168.1.9":      HostPrivateIP,
		"169.254.1.1":      HostPrivateIP,
		"172.32.0.1":       HostPublicIP,
		"8.8.8.8":          HostPublicIP,
		"[fc00::1]":        HostPrivateIP,
		"[fdff::1]":        HostPrivateIP,
		"[fe80::1]":        HostPrivateIP,
		"[fc::1]":          HostPublicIP,
		"[fd1::1]":         HostPublicIP,
		"[fec0::1]":        HostPublicIP,
		"dev.example.test": HostCustom,
	}
	for host, want := range cases {
		if got := ClassifyHost(host); got != want {
			t.Errorf("ClassifyHost(%q) = %q, want %q", host, got, want)
		}
	}
	if !IsUnspecifiedHost("[::]") || !IsUnspecifiedHost("0.0.0.0") || !IsUnspecifiedHost("*") || IsUnspecifiedHost("localhost") {
		t.Error("unspecified host classification wrong")
	}
}

func TestURLWatcherPrioritiesAndCache(t *testing.T) {
	base := time.Unix(1000, 0)
	now := base
	watcher := NewURLWatcher(func() time.Time { return now })
	var events []URLChangeEvent
	watcher.OnDidChange(func(e URLChangeEvent) { events = append(events, e) })
	watcher.BindPTY("pty1", "ws1")

	watcher.Ingest("pty1", "http://10.0.0.5:3000\n")
	if adv := watcher.Lookup("ws1", 3000, 0); adv == nil || adv.Origin != "http://10.0.0.5:3000" {
		t.Fatalf("private candidate = %+v", adv)
	}
	now = base.Add(time.Second)
	watcher.Ingest("pty1", "http://127.0.0.1:3000\n")
	if adv := watcher.Lookup("ws1", 3000, 0); adv == nil || adv.Origin != "http://127.0.0.1:3000" || adv.HostKind != HostLoopback {
		t.Fatalf("loopback should beat private: %+v", adv)
	}
	now = base.Add(2 * time.Second)
	watcher.Ingest("pty1", "http://dev.local:3000\n")
	if adv := watcher.Lookup("ws1", 3000, 0); adv == nil || adv.Origin != "http://dev.local:3000" || adv.HostKind != HostCustom {
		t.Fatalf("custom should beat loopback: %+v", adv)
	}
	now = base.Add(3 * time.Second)
	watcher.Ingest("pty1", "http://127.0.0.1:3000\n")
	if adv := watcher.Lookup("ws1", 3000, 0); adv == nil || adv.Origin != "http://dev.local:3000" {
		t.Fatalf("lower priority replaced custom: %+v", adv)
	}
	now = base.Add(4 * time.Second)
	watcher.Ingest("pty1", "https://dev.local:3000\n")
	if adv := watcher.Lookup("ws1", 3000, 0); adv == nil || adv.Origin != "https://dev.local:3000" || adv.Protocol != ProtocolHTTPS {
		t.Fatalf("https should beat http: %+v", adv)
	}
	now = base.Add(5 * time.Second)
	watcher.Ingest("pty1", "https://other.local:3000\n")
	if adv := watcher.Lookup("ws1", 3000, 0); adv == nil || adv.Origin != "https://other.local:3000" {
		t.Fatalf("newer https should replace: %+v", adv)
	}
	now = base.Add(6 * time.Second)
	watcher.Ingest("pty1", "http://0.0.0.0:3000\nhttp://[::]:3000\n")
	if adv := watcher.Lookup("ws1", 3000, 0); adv == nil || adv.Origin != "https://other.local:3000" {
		t.Fatalf("unspecified host changed cache: %+v", adv)
	}
	if len(events) == 0 {
		t.Fatal("no change events emitted")
	}

	watcher.maxCacheEntries = 2
	watcher.Ingest("pty1", "http://127.0.0.1:4000\n", base.Add(7*time.Second))
	watcher.Ingest("pty1", "http://127.0.0.1:5000\n", base.Add(8*time.Second))
	if watcher.Lookup("ws1", 3000, 0) != nil {
		t.Error("oldest cache entry should be evicted")
	}
	if watcher.Lookup("ws1", 5000, 0) == nil {
		t.Error("newest cache entry should stay")
	}
}

func TestURLWatcherPendingBindAndUnbind(t *testing.T) {
	watcher := NewURLWatcher(nil)
	watcher.Ingest("pty1", "Local: http://localhost:4000\n")
	watcher.BindPTY("pty1", "ws1")
	if adv := watcher.Lookup("ws1", 4000, 0); adv == nil || adv.Origin != "http://localhost:4000" {
		t.Fatalf("pending output not replayed: %+v", adv)
	}
	watcher.UnbindPTY("pty1")
	if watcher.Lookup("ws1", 4000, 0) != nil {
		t.Fatal("unbind did not remove URL")
	}
}

func TestURLWatcherReconcileAndValidation(t *testing.T) {
	watcher := NewURLWatcher(nil)
	watcher.BindPTY("pty1", "ws1")
	watcher.Ingest("pty1", "http://localhost:3000\n")
	adv := watcher.Lookup("ws1", 3000, 55)
	if adv == nil || adv.ValidatedListenerPID != 55 {
		t.Fatalf("lookup did not pin pid: %+v", adv)
	}
	watcher.ReconcileWorkspaces(map[string][]ListenerObservation{
		"ws1": {{Port: 3000, PID: 55}},
	})
	if watcher.Lookup("ws1", 3000, 55) == nil {
		t.Fatal("reconcile evicted a matching listener")
	}
	watcher.ReconcileWorkspaces(map[string][]ListenerObservation{"ws1": {}})
	if watcher.Lookup("ws1", 3000, 0) != nil {
		t.Fatal("reconcile kept a vanished listener")
	}

	watcher.Ingest("pty1", "http://localhost:3001\n")
	watcher.Lookup("ws1", 3001, 66)
	if watcher.Lookup("ws1", 3001, 77) != nil {
		t.Fatal("changed listener pid should invalidate")
	}

	watcher.Ingest("pty1", "http://localhost:3002\n")
	watcher.Lookup("ws1", 3002, 88)
	watcher.ReconcileWorkspaces(map[string][]ListenerObservation{
		"ws1": {{Port: 3002, PID: 99}},
	})
	if watcher.Lookup("ws1", 3002, 0) != nil {
		t.Fatal("reconcile kept entry after listener pid changed")
	}
}

func TestURLWatcherStartupAbsentAllowance(t *testing.T) {
	watcher := NewURLWatcher(nil)
	watcher.BindPTY("pty1", "ws1")
	watcher.Ingest("pty1", "http://localhost:5000\n")
	watcher.ReconcileWorkspaces(map[string][]ListenerObservation{"ws1": {}})
	if watcher.Lookup("ws1", 5000, 0) == nil {
		t.Fatal("first absent scan should be allowed while a server starts")
	}
	watcher.ReconcileWorkspaces(map[string][]ListenerObservation{"ws1": {}})
	if watcher.Lookup("ws1", 5000, 0) != nil {
		t.Fatal("second absent scan should evict")
	}
}

func TestURLWatcherLookupBestAndForget(t *testing.T) {
	watcher := NewURLWatcher(nil)
	watcher.BindPTY("p1", "ws1")
	watcher.Ingest("p1", "http://127.0.0.1:6000\n")
	watcher.BindPTY("p2", "ws2")
	watcher.Ingest("p2", "http://dev.local:6000\n")
	best := watcher.LookupBest([]string{"ws1", "ws2"}, 6000, 12)
	if best == nil || best.Origin != "http://dev.local:6000" {
		t.Fatalf("best = %+v", best)
	}
	watcher.ForgetWorktree("ws2")
	if watcher.Lookup("ws2", 6000, 0) != nil {
		t.Fatal("forget did not clear workspace")
	}
	if watcher.Lookup("ws1", 6000, 0) == nil {
		t.Fatal("forget cleared another workspace")
	}
}
