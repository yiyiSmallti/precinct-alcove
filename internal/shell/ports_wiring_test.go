//go:build !windows

package shell

import (
	"context"
	"fmt"
	"net"
	"os"
	"os/signal"
	"syscall"
	"testing"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/ports"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/workspace"
	"github.com/yiyiSmallti/precinct-alcove/internal/mesh"
	"github.com/yiyiSmallti/precinct-alcove/internal/progstatus"
)

// TestPortsHelperServer is the server the tests below run in a terminal: it
// listens, prints an address of its own and waits to be ended.
func TestPortsHelperServer(t *testing.T) {
	if os.Getenv("ALCOVE_PORTS_SERVE") == "" {
		t.Skip("run by the port tests")
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	fmt.Printf("ready at https://app.wiring.test:%d/login?token=secret\n", ln.Addr().(*net.TCPAddr).Port)
	stop := make(chan os.Signal, 1)
	signal.Notify(stop, syscall.SIGTERM, syscall.SIGHUP)
	select {
	case <-stop:
	case <-time.After(2 * time.Minute):
	}
}

// helperLine starts the server from outside any workspace.
func helperLine(t *testing.T) string {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	return "cd / && ALCOVE_PORTS_SERVE=1 '" + exe + "' -test.run='^TestPortsHelperServer$' -test.v"
}

// waitTaskPort scans until a port of the task shows with the address its
// terminal printed.
func waitTaskPort(t *testing.T, s *Shell, taskID string) ports.Port {
	t.Helper()
	for deadline := time.Now().Add(time.Minute); ; time.Sleep(300 * time.Millisecond) {
		s.portScanNow()
		s.mu.Lock()
		list := append([]ports.Port(nil), s.ports.scan.Ports...)
		s.mu.Unlock()
		for _, p := range list {
			if p.Owner != nil && p.Owner.TaskID == taskID && p.AdvertisedURL == fmt.Sprintf("https://app.wiring.test:%d", p.Port) {
				return p
			}
		}
		if time.Now().After(deadline) {
			for _, p := range list {
				t.Logf("%d %s pid %d owner %+v url %q", p.Port, p.Kind, p.PID, p.Owner, p.AdvertisedURL)
			}
			t.Fatal("the server never showed as the task's")
		}
	}
}

func noProbe(context.Context, string, int, ports.Protocol) (ports.PageProbe, bool) {
	return ports.PageProbe{}, false
}

// TestPortsTrackARunningTerminal: a program's process is known while it
// runs, so a server it starts outside the workspace is still the task's.
func TestPortsTrackARunningTerminal(t *testing.T) {
	s, _ := newShell(t)
	defer s.ClosePreviewServer()
	v := taskPage(t, s, t.TempDir())
	openPage(s, v, "chat-run")
	s.ports.probeFn = noProbe

	conn, err := progstatus.NewConn([]string{"/bin/sh", "-c", helperLine(t) + "; true"}, v.ws.Dir, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	s.mu.Lock()
	conn.SetOnOutput(s.portTerminalOutput("pty-run"))
	s.portBindTerminal("w1", "chat-run", "pty-run")
	s.mu.Unlock()
	go s.portTrackProgram(conn, "w1", "chat-run", "pty-run")
	go func() {
		for b := make([]byte, 4096); ; {
			if _, err := conn.Read(b); err != nil {
				return
			}
		}
	}()

	p := waitTaskPort(t, s, "chat-run")
	if p.Kind != ports.KindWorkspace || p.Owner.Confidence != ports.ConfidenceProcess || p.PID == conn.Pid() {
		t.Fatalf("port %+v owner %+v (terminal's process %d)", p, p.Owner, conn.Pid())
	}
	select {
	case <-conn.Exited():
		t.Fatal("the program had ended already")
	default:
	}
}

// TestPortsLeaveAnotherComputerAlone: while the window shows another
// computer, whose project has the same folder, this computer's ports are
// neither matched to it nor can its processes be ended from there.
func TestPortsLeaveAnotherComputerAlone(t *testing.T) {
	s, tt := newShell(t)
	defer s.ClosePreviewServer()
	tt.SetSize(1280, 860)
	dir := t.TempDir()
	v := taskPage(t, s, dir)
	openPage(s, v, "chat-away")
	owner := ports.Owner{WorkspaceID: "w1", WorkspaceName: "项目", DisplayName: "项目", Confidence: ports.ConfidenceCwd}
	port := testWorkspacePort("port-3000", 3000, 4242, owner)
	scans := make(chan ports.ScanRequest, 16)
	s.ports.scanFn = func(_ context.Context, req ports.ScanRequest) ports.Result {
		scans <- req
		return ports.Result{Ports: []ports.Port{port}}
	}
	s.ports.probeFn = noProbe
	s.ports.killFn = func(req ports.KillRequest) error { t.Errorf("ended %+v", req); return nil }
	railOpen(t, tt, "端口")
	until(t, tt, s, func() bool { return !s.ports.scanning && len(s.ports.scan.Ports) == 1 })
	tt.Frame()
	if !tt.HasText(":3000") {
		t.Fatalf("no port at home; texts %v", tt.Texts())
	}
	for len(scans) > 0 {
		<-scans
	}

	s.mu.Lock()
	s.remote.activeID = "other-device"
	s.ports.toast = &portToastState{wsID: "w1", text: "发现新端口 :3000"}
	s.mu.Unlock()
	s.portScanNow()
	tt.Frame()
	if tt.HasText(":3000") || tt.HasText("结束进程") || tt.HasText("发现新端口 :3000") {
		t.Errorf("this computer's port shows as the other's; texts %v", tt.Texts())
	}
	if !tt.HasText("端口面板只显示这台电脑上的端口，切回本机后可以查看。") {
		t.Errorf("the panel does not say why; texts %v", tt.Texts())
	}
	s.portKill(port)
	if len(scans) != 0 {
		t.Error("scanned against the other computer's workspaces")
	}

	// Back home the scan that was due is made.
	s.mu.Lock()
	s.remote.activeID = ""
	s.mu.Unlock()
	tt.Frame()
	select {
	case req := <-scans:
		if len(req.Targets) == 0 || req.Targets[0].Path != dir {
			t.Errorf("targets %+v", req.Targets)
		}
	case <-time.After(5 * time.Second):
		t.Error("no scan after coming back")
	}
	until(t, tt, s, func() bool { return !s.ports.scanning })
}

// TestPortsTakeTheHostsTerminals: what the resident host tells of its
// terminals reaches attribution and the URL watcher, once, and goes with them.
func TestPortsTakeTheHostsTerminals(t *testing.T) {
	s := &Shell{views: map[string]*wsView{}}
	s.workspaces = []workspace.Workspace{{ID: "w1", Name: "项目", Dir: "/work/alpha"}}
	apply := func(p mesh.TerminalPorts) {
		s.mu.Lock()
		defer s.mu.Unlock()
		s.portApplyHostLocked(p)
	}
	// Not shown by any test scan: the change events only schedule one.
	s.ports.scanFn = func(context.Context, ports.ScanRequest) ports.Result { return ports.Result{} }
	term := mesh.TerminalPortInfo{WorkspaceID: "w1", SessionID: "term-1", Run: 1, PID: 77,
		URLs: []mesh.TerminalURL{{Seq: 5, URL: "https://app.test:3000"}}}
	apply(mesh.TerminalPorts{Epoch: "a", HostPID: 9, Terminals: []mesh.TerminalPortInfo{term}})
	w := s.ports.watcher
	if u := w.Lookup("w1", 3000, 0); u == nil || u.Origin != "https://app.test:3000" {
		t.Fatalf("address %+v", u)
	}
	s.mu.Lock()
	pids, host := s.portTerminalPIDs(portTaskKey("w1", "term-1")), s.ports.host.hostP
	s.mu.Unlock()
	if len(pids) != 1 || pids[0] != 77 || host != 9 {
		t.Fatalf("processes %v, host %d", pids, host)
	}
	// An address whose server went is not brought back by the next answer,
	// only by being printed again, or by a host that counts afresh.
	w.Invalidate("w1", 3000)
	apply(mesh.TerminalPorts{Epoch: "a", Terminals: []mesh.TerminalPortInfo{term}})
	if u := w.Lookup("w1", 3000, 0); u != nil {
		t.Fatalf("an old address came back: %+v", u)
	}
	term.URLs[0].Seq = 6
	apply(mesh.TerminalPorts{Epoch: "a", Terminals: []mesh.TerminalPortInfo{term}})
	if w.Lookup("w1", 3000, 0) == nil {
		t.Fatal("an address printed again is missing")
	}
	term.URLs[0] = mesh.TerminalURL{Seq: 1, URL: "http://localhost:4000"}
	apply(mesh.TerminalPorts{Epoch: "b", Terminals: []mesh.TerminalPortInfo{term}})
	if w.Lookup("w1", 4000, 0) == nil || w.Lookup("w1", 3000, 0) != nil {
		t.Fatal("a restarted host's addresses were not taken in place of the old")
	}
	apply(mesh.TerminalPorts{Epoch: "b"})
	s.mu.Lock()
	left := s.portTerminalPIDs(portTaskKey("w1", "term-1"))
	s.mu.Unlock()
	if len(left) != 0 || w.Lookup("w1", 4000, 0) != nil {
		t.Fatalf("an ended terminal left %v and its address", left)
	}
}
