package ports

import (
	"context"
	"testing"
)

func TestScanAttributesEnrichesAndReconciles(t *testing.T) {
	origPlatform := platformScanFn
	t.Cleanup(func() { platformScanFn = origPlatform })
	targets := []Target{
		{WorkspaceID: "ws1", WorkspaceName: "alpha", DisplayName: "alpha", Path: "/work/alpha"},
	}
	watcher := NewURLWatcher(nil)
	watcher.BindPTY("pty1", "ws1")
	watcher.Ingest("pty1", "http://localhost:3000\n")

	platformScanFn = func(ctx context.Context, req ScanRequest) platformListeningScan {
		return platformListeningScan{
			raw: []RawPort{
				{Host: "127.0.0.1", Port: 3000, PID: 200, Cwd: "/work/alpha"},
				{Host: "127.0.0.1", Port: 4000, PID: 300, Cwd: "/tmp", ProcessName: "node"},
			},
			procs: map[int]Process{
				200: {PID: 200, PPID: 1, Name: "node", CommandLine: "node server.js"},
				300: {PID: 300, PPID: 1, Name: "node", CommandLine: "node other.js"},
			},
			metadataAvailable: true,
		}
	}
	result := Scan(context.Background(), ScanRequest{Targets: targets, Advertised: watcher})
	if result.UnavailableReason != "" {
		t.Fatalf("unavailable: %s", result.UnavailableReason)
	}
	if len(result.Ports) != 2 {
		t.Fatalf("ports = %+v", result.Ports)
	}
	var workspacePort Port
	for _, p := range result.Ports {
		if p.Port == 3000 {
			workspacePort = p
		}
	}
	if workspacePort.Kind != KindWorkspace || workspacePort.Owner == nil || workspacePort.Owner.WorkspaceID != "ws1" {
		t.Fatalf("attribution failed: %+v", workspacePort)
	}
	if workspacePort.AdvertisedURL != "http://localhost:3000" || workspacePort.Protocol != ProtocolHTTP {
		t.Fatalf("advertised enrichment failed: %+v", workspacePort)
	}

	platformScanFn = func(ctx context.Context, req ScanRequest) platformListeningScan {
		return platformListeningScan{
			raw:               []RawPort{{Host: "127.0.0.1", Port: 4000, PID: 300, Cwd: "/tmp", ProcessName: "node"}},
			procs:             map[int]Process{300: {PID: 300, PPID: 1, Name: "node"}},
			metadataAvailable: true,
		}
	}
	result = Scan(context.Background(), ScanRequest{Targets: targets, Advertised: watcher})
	if len(result.Ports) != 1 || result.Ports[0].Port != 4000 {
		t.Fatalf("second scan ports = %+v", result.Ports)
	}
	if watcher.Lookup("ws1", 3000, 0) != nil {
		t.Fatal("disappeared listener's advertised URL was not evicted")
	}
}

func TestScanSkipsReconcileWhenMetadataUnavailable(t *testing.T) {
	origPlatform := platformScanFn
	t.Cleanup(func() { platformScanFn = origPlatform })
	watcher := NewURLWatcher(nil)
	watcher.BindPTY("pty1", "ws1")
	watcher.Ingest("pty1", "http://localhost:3000\n")
	platformScanFn = func(ctx context.Context, req ScanRequest) platformListeningScan {
		return platformListeningScan{raw: nil, metadataAvailable: false}
	}
	Scan(context.Background(), ScanRequest{Targets: []Target{{WorkspaceID: "ws1", Path: "/work/a"}}, Advertised: watcher})
	if watcher.Lookup("ws1", 3000, 0) == nil {
		t.Fatal("incomplete scan evicted an advertised URL")
	}
}

func TestScanMaxPortsAndUnavailable(t *testing.T) {
	origPlatform := platformScanFn
	t.Cleanup(func() { platformScanFn = origPlatform })
	platformScanFn = func(ctx context.Context, req ScanRequest) platformListeningScan {
		return platformListeningScan{
			raw: []RawPort{
				{Host: "127.0.0.1", Port: 5001, PID: 1},
				{Host: "127.0.0.1", Port: 5002, PID: 2},
				{Host: "127.0.0.1", Port: 5003, PID: 3},
			},
		}
	}
	result := Scan(context.Background(), ScanRequest{MaxPorts: 2})
	if len(result.Ports) != 2 {
		t.Fatalf("max ports not applied: %+v", result.Ports)
	}
	platformScanFn = func(ctx context.Context, req ScanRequest) platformListeningScan {
		return platformListeningScan{unavailable: "当前系统不支持扫描端口"}
	}
	result = Scan(context.Background(), ScanRequest{})
	if result.UnavailableReason == "" || len(result.Ports) != 0 {
		t.Fatalf("unavailable result = %+v", result)
	}
}
