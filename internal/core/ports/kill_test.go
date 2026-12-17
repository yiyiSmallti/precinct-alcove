package ports

import (
	"context"
	"errors"
	"strings"
	"testing"
)

func TestKillValidationAndAuthorization(t *testing.T) {
	origScan, origTerminate, origSelf := killScan, killTerminate, selfPID
	t.Cleanup(func() {
		killScan, killTerminate, selfPID = origScan, origTerminate, origSelf
	})
	selfPID = func() int { return 9999 }
	var terminated []int
	killTerminate = func(pid int) error {
		terminated = append(terminated, pid)
		return nil
	}
	scanCalls := 0
	killScan = func(ctx context.Context, req ScanRequest) Result {
		scanCalls++
		if !req.RequireMetadata {
			t.Error("kill scan must require metadata")
		}
		return Result{Ports: []Port{
			{Port: 3000, PID: 123, Kind: KindWorkspace, Owner: &Owner{WorkspaceID: "ws1"}},
			{Port: 4000, PID: 456, Kind: KindExternal},
			{Port: 5000, PID: 9999, Kind: KindWorkspace, Owner: &Owner{WorkspaceID: "ws1"}},
		}}
	}
	if err := Kill(KillRequest{PID: 0, Port: 3000}); err == nil || scanCalls != 0 {
		t.Fatalf("invalid pid should fail before scanning: %v", err)
	}
	if err := Kill(KillRequest{PID: 123, Port: 3000}); err != nil {
		t.Fatalf("valid kill failed: %v", err)
	}
	if len(terminated) != 1 || terminated[0] != 123 {
		t.Fatalf("terminated = %v", terminated)
	}
	if err := Kill(KillRequest{PID: 456, Port: 4000}); err == nil || !strings.Contains(err.Error(), "工作区") {
		t.Errorf("external kill error = %v", err)
	}
	if err := Kill(KillRequest{PID: 9999, Port: 5000}); err == nil || !strings.Contains(err.Error(), "Alcove") {
		t.Errorf("self kill error = %v", err)
	}
	if err := Kill(KillRequest{PID: 777, Port: 6000}); err == nil || !strings.Contains(err.Error(), "不再监听") {
		t.Errorf("missing port error = %v", err)
	}
	killTerminate = func(int) error { return errors.New("permission denied") }
	if err := Kill(KillRequest{PID: 123, Port: 3000}); err == nil || !strings.Contains(err.Error(), "结束进程失败") {
		t.Errorf("terminate failure = %v", err)
	}
}

func TestKillUnavailableScan(t *testing.T) {
	origScan := killScan
	t.Cleanup(func() { killScan = origScan })
	killScan = func(context.Context, ScanRequest) Result {
		return Result{UnavailableReason: "无法读取本机监听端口"}
	}
	if err := Kill(KillRequest{PID: 1, Port: 3000}); err == nil || !strings.Contains(err.Error(), "无法确认") {
		t.Errorf("unavailable scan error = %v", err)
	}
}

func TestKillSparesTheResidentHost(t *testing.T) {
	origScan, origTerminate := killScan, killTerminate
	t.Cleanup(func() { killScan, killTerminate = origScan, origTerminate })
	killTerminate = func(pid int) error { t.Errorf("stopped %d", pid); return nil }
	killScan = func(context.Context, ScanRequest) Result {
		return Result{Ports: []Port{{Port: 3000, PID: 123, Kind: KindWorkspace, Owner: &Owner{WorkspaceID: "ws1"}}}}
	}
	if err := Kill(KillRequest{PID: 123, Port: 3000, HostPID: 123}); err == nil || !strings.Contains(err.Error(), "Alcove") {
		t.Errorf("error = %v", err)
	}
}
