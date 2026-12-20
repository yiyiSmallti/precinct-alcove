package shell

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/ports"
)

func testWorkspacePort(id string, port, pid int, owner ports.Owner) ports.Port {
	return ports.Port{
		ID: id, BindHost: "127.0.0.1", ConnectHost: "127.0.0.1", Port: port,
		PID: pid, ProcessName: "node", CommandLine: "node server.js",
		Protocol: ports.ProtocolHTTP, Kind: ports.KindWorkspace, Owner: &owner,
	}
}

func TestPortsPanelShowsPortsAndActions(t *testing.T) {
	s, tt := newShell(t)
	defer s.ClosePreviewServer()
	tt.SetSize(1280, 860)
	v := taskPage(t, s, t.TempDir())
	openPage(s, v, "chat-ports")
	tt.Frame()

	owner := ports.Owner{
		WorkspaceID: "w1", WorkspaceName: "项目", TaskID: "chat-ports", TaskName: "改问候",
		DisplayName: "改问候", Path: v.ws.Dir, Confidence: ports.ConfidenceCwd,
	}
	wsPort := testWorkspacePort("port-3000", 3000, 4242, owner)
	external := ports.Port{
		ID: "port-9999", BindHost: "127.0.0.1", ConnectHost: "127.0.0.1", Port: 9999,
		PID: 100, ProcessName: "postgres", Protocol: ports.ProtocolUnknown, Kind: ports.KindExternal,
	}

	var scansMu sync.Mutex
	scans := 0
	s.ports.scanFn = func(context.Context, ports.ScanRequest) ports.Result {
		scansMu.Lock()
		scans++
		scansMu.Unlock()
		return ports.Result{Platform: "darwin", ScannedAt: time.Now(), Ports: []ports.Port{wsPort, external}}
	}
	s.ports.probeFn = func(context.Context, string, int, ports.Protocol) (ports.PageProbe, bool) {
		return ports.PageProbe{Title: "开发服务器"}, true
	}

	oldOpen := openURL
	var opened []string
	openURL = func(raw string) { opened = append(opened, raw) }
	t.Cleanup(func() { openURL = oldOpen })
	var copied string
	s.CopyText = func(text string) { copied = text }

	killed := make(chan ports.KillRequest, 1)
	s.ports.killFn = func(req ports.KillRequest) error {
		killed <- req
		return nil
	}

	railOpen(t, tt, "端口")
	until(t, tt, s, func() bool {
		if s.ports.scanning || s.ports.lastScan.IsZero() {
			return false
		}
		for _, st := range s.ports.titles {
			if st.ok && st.probe.Title == "开发服务器" {
				return true
			}
		}
		return false
	})
	tt.Frame()

	for _, want := range []string{":3000", "改问候 · 项目", "node · PID 4242", "开发服务器", "外部与容器", "postgres · PID 100", "外部进程"} {
		if !tt.HasText(want) {
			t.Errorf("the ports panel has no %q; texts: %v", want, tt.Texts())
		}
	}
	if frontTitle(t, s, v) != "端口" {
		t.Fatalf("front tab = %q, want 端口", frontTitle(t, s, v))
	}

	if err := tt.Click("复制地址"); err != nil {
		t.Fatalf("no copy button: %v", err)
	}
	tt.Frame()
	if copied != "127.0.0.1:3000" {
		t.Fatalf("copied %q, want the workspace port's address", copied)
	}

	if err := tt.Click("在系统浏览器打开"); err != nil {
		t.Fatalf("no system browser button: %v", err)
	}
	tt.Frame()
	if len(opened) != 1 || opened[0] != "http://127.0.0.1:3000" {
		t.Fatalf("opened %v, want the workspace port's URL", opened)
	}

	if err := tt.Click("打开端口 3000"); err != nil {
		t.Fatalf("the port itself does not open: %v", err)
	}
	// A test has no browser to open it in, which the shell says.
	until(t, tt, s, func() bool { return strings.HasPrefix(s.notice, "打不开内置浏览器") })

	if err := tt.Click("详情"); err != nil {
		t.Fatalf("no details button: %v", err)
	}
	tt.Frame()
	if !tt.HasText("node server.js") || !tt.HasText("工作目录") {
		t.Fatalf("details did not show command and evidence; texts: %v", tt.Texts())
	}
	if err := tt.Click("收起详情"); err != nil {
		t.Fatalf("no collapse button: %v", err)
	}
	tt.Frame()

	if err := tt.Click("结束进程"); err != nil {
		t.Fatalf("no stop button: %v", err)
	}
	tt.Frame()
	select {
	case req := <-killed:
		t.Fatalf("the first press already killed %+v", req)
	case <-time.After(60 * time.Millisecond):
	}
	if !tt.HasText("确认结束") {
		t.Fatalf("the second confirmation did not show; texts: %v", tt.Texts())
	}
	if err := tt.Click("确认结束"); err != nil {
		t.Fatalf("no confirm button: %v", err)
	}
	tt.Frame()
	select {
	case req := <-killed:
		if req.PID != 4242 || req.Port != 3000 {
			t.Fatalf("killed %+v, want pid 4242 port 3000", req)
		}
		foundTask := false
		for _, target := range req.Targets {
			if target.TaskID == "chat-ports" && target.TaskName == "改问候" {
				foundTask = true
			}
		}
		if !foundTask {
			t.Fatalf("kill target list has no task: %+v", req.Targets)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("confirming did not kill the process")
	}

	scansMu.Lock()
	before := scans
	scansMu.Unlock()
	if err := tt.Click("刷新端口"); err != nil {
		t.Fatalf("no refresh button: %v", err)
	}
	tt.Frame()
	until(t, tt, s, func() bool {
		scansMu.Lock()
		defer scansMu.Unlock()
		return scans > before && !s.ports.scanning
	})
}

func TestPortsNewPortToastAndUnavailable(t *testing.T) {
	s, tt := newShell(t)
	defer s.ClosePreviewServer()
	tt.SetSize(1280, 860)
	v := taskPage(t, s, t.TempDir())
	openPage(s, v, "chat-new-port")
	tt.Frame()

	var mu sync.Mutex
	list := []ports.Port{}
	unavailable := ""
	s.ports.scanFn = func(context.Context, ports.ScanRequest) ports.Result {
		mu.Lock()
		defer mu.Unlock()
		if unavailable != "" {
			return ports.Result{Platform: "darwin", ScannedAt: time.Now(), UnavailableReason: unavailable}
		}
		return ports.Result{Platform: "darwin", ScannedAt: time.Now(), Ports: append([]ports.Port(nil), list...)}
	}

	s.portScanNow()
	until(t, tt, s, func() bool { return !s.ports.scanning && !s.ports.lastScan.IsZero() })
	tt.Frame()
	if tt.HasText("发现新端口") {
		t.Fatalf("the first scan should not toast; texts: %v", tt.Texts())
	}

	owner := ports.Owner{WorkspaceID: "w1", WorkspaceName: "项目", DisplayName: "项目", Confidence: ports.ConfidenceCwd}
	mu.Lock()
	list = []ports.Port{testWorkspacePort("port-3000", 3000, 500, owner)}
	mu.Unlock()
	s.portScanNow()
	until(t, tt, s, func() bool {
		return !s.ports.scanning && s.ports.toast != nil
	})
	tt.Frame()
	if !tt.HasText("发现新端口 :3000 · 项目") {
		t.Fatalf("no new-port toast; texts: %v", tt.Texts())
	}
	if err := tt.Click("查看端口"); err != nil {
		t.Fatalf("no view-ports action: %v", err)
	}
	tt.Frame()
	if frontTitle(t, s, v) != "端口" {
		t.Fatalf("查看端口 did not open the tab; front = %q", frontTitle(t, s, v))
	}
	if s.ports.toast != nil {
		t.Fatal("the toast stayed after 查看端口")
	}

	mu.Lock()
	unavailable = "无法读取进程信息"
	mu.Unlock()
	s.portScanNow()
	until(t, tt, s, func() bool { return !s.ports.scanning && s.ports.unavailable != "" })
	tt.Frame()
	if !tt.HasText("端口扫描暂时不可用：无法读取进程信息") {
		t.Fatalf("no unavailable note; texts: %v", tt.Texts())
	}
	if !tt.HasText(":3000") {
		t.Fatalf("the last good ports disappeared while unavailable; texts: %v", tt.Texts())
	}
}

func TestPortsTerminalURLsAndTargets(t *testing.T) {
	s, _ := newShell(t)
	defer s.ClosePreviewServer()
	v := taskPage(t, s, t.TempDir())
	openPage(s, v, "chat-term")

	s.mu.Lock()
	s.portBindTerminal("w1", "chat-term", "pty-test")
	s.mu.Unlock()
	s.portNoteTerminalPID("w1", "chat-term", "pty-test", 12345)
	s.mu.Lock()
	targets := s.portTargetsLocked()
	s.mu.Unlock()

	foundTask := false
	for _, target := range targets {
		if target.TaskID == "chat-term" {
			foundTask = true
			if len(target.TerminalPIDs) != 1 || target.TerminalPIDs[0] != 12345 {
				t.Fatalf("task target terminal pids = %v", target.TerminalPIDs)
			}
		}
	}
	if !foundTask {
		t.Fatalf("task target missing: %+v", targets)
	}

	s.mu.Lock()
	output := s.portTerminalOutput("pty-test")
	s.mu.Unlock()
	output([]byte("ready at http://localhost:5173\n"))
	s.mu.Lock()
	watcher := s.ports.watcher
	s.mu.Unlock()
	if watcher == nil {
		t.Fatal("terminal output did not create the URL watcher")
	}
	adv := watcher.Lookup("w1", 5173, 0)
	if adv == nil || adv.Origin != "http://localhost:5173" {
		t.Fatalf("advertised URL = %+v, want http://localhost:5173", adv)
	}

	s.mu.Lock()
	s.portReleaseTerminal("w1", "chat-term", "pty-test")
	remaining := len(s.ports.terminalPID)
	s.mu.Unlock()
	if remaining != 0 {
		t.Fatalf("release left %d terminal pids", remaining)
	}
}
