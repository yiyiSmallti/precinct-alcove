package app

import (
	"fmt"
	"testing"

	"github.com/yiyiSmallti/precinct-alcove/internal/mesh"
)

func TestHostTermPortsKeepOrigins(t *testing.T) {
	p := newHostTermPorts(nil)
	p.output([]byte("Local: http://localhost:51"))
	if len(p.urls) != 0 {
		t.Fatalf("took an address still being written: %+v", p.urls)
	}
	p.output([]byte("73/\r\nopen https://app.test:8443/login?token=secret\r\n"))
	if len(p.urls) != 2 || p.urls[0].URL != "http://localhost:5173" || p.urls[1].URL != "https://app.test:8443" {
		t.Fatalf("addresses %+v", p.urls)
	}
	last := p.urls[1].Seq
	p.output([]byte("Local: http://localhost:5173/\r\n"))
	if len(p.urls) != 2 || p.urls[1].URL != "http://localhost:5173" || p.urls[1].Seq <= last {
		t.Fatalf("printed again: %+v", p.urls)
	}
	for i := range maxHostTermURLs + 5 {
		p.output(fmt.Appendf(nil, "http://localhost:%d\n", 6000+i))
	}
	if len(p.urls) != maxHostTermURLs || p.urls[len(p.urls)-1].URL != fmt.Sprintf("http://localhost:%d", 6000+maxHostTermURLs+4) {
		t.Fatalf("%d addresses, last %+v", len(p.urls), p.urls[len(p.urls)-1])
	}
}

func TestTerminalPortsTellsRunningSessions(t *testing.T) {
	h := NewHostTerminals(nil)
	p := newHostTermPorts(nil)
	p.pid = func() int { return 77 }
	p.output([]byte("http://localhost:3000\n"))
	h.sessions["term-1"] = &hostTerm{ws: "w", id: "term-1", ports: p}
	h.sessions["term-2"] = &hostTerm{ws: "w", id: "term-2", exited: true, ports: newHostTermPorts(nil)}
	a := &App{Terminals: h}
	got, ok, err := callADE(t, a, mesh.MethodTerminalPorts, struct{}{})
	if !ok || err != nil {
		t.Fatalf("handled=%v err=%v", ok, err)
	}
	out := got.(mesh.TerminalPorts)
	if out.HostPID == 0 || out.Epoch == "" || len(out.Terminals) != 1 {
		t.Fatalf("answer %+v", out)
	}
	if i := out.Terminals[0]; i.SessionID != "term-1" || i.WorkspaceID != "w" || i.PID != 77 || len(i.URLs) != 1 {
		t.Fatalf("session %+v", i)
	}
	if mesh.IsReadOnlyMethod(mesh.MethodTerminalPorts) {
		t.Error("read-only devices may read the host's processes")
	}
}
