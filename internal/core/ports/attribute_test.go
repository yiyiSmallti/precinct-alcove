package ports

import (
	"testing"
	"unicode/utf16"
)

func TestAttribute(t *testing.T) {
	targets := []Target{
		{WorkspaceID: "ws1", WorkspaceName: "alpha", DisplayName: "alpha", Path: "/work/alpha"},
		{WorkspaceID: "ws1", WorkspaceName: "alpha", TaskID: "t1", TaskName: "fix login", DisplayName: "fix login", Path: "/work/alpha/.wt/t1", TerminalPIDs: []int{100}},
	}
	procs := map[int]Process{
		100: {PID: 100, PPID: 1, Name: "zsh", CommandLine: "/bin/zsh -l"},
		150: {PID: 150, PPID: 100, Name: "npm", CommandLine: "npm run dev"},
		200: {PID: 200, PPID: 150, Name: "node", CommandLine: "node server.js"},
	}
	raw := []RawPort{
		{Host: "127.0.0.1", Port: 3000, PID: 1, Cwd: "/work/alpha/.wt/t1/src"},
		{Host: "127.0.0.1", Port: 3001, PID: 2, Cwd: "/work/alpha/server"},
		{Host: "127.0.0.1", Port: 3002, PID: 3, Cwd: "/tmp", CommandLine: "/usr/bin/node /work/alpha/tools/x.js"},
		{Host: "127.0.0.1", Port: 3003, PID: 200, Cwd: "/usr/local"},
		{Host: "127.0.0.1", Port: 3004, PID: 9, Cwd: "/tmp", ProcessName: "com.docker.backend"},
		{Host: "127.0.0.1", Port: 3005, PID: 10, Cwd: "/work/alphabet"},
		{Host: "127.0.0.1", Port: 8443, PID: 11, Cwd: "/work/alpha"},
	}
	ports := Attribute(raw, procs, targets)
	byPort := map[int]Port{}
	for _, p := range ports {
		byPort[p.Port] = p
	}
	if p := byPort[3000]; p.Kind != KindWorkspace || p.Owner == nil || p.Owner.TaskID != "t1" || p.Owner.Confidence != ConfidenceCwd || p.Protocol != ProtocolHTTP {
		t.Errorf("worktree cwd port = %+v owner %+v", p, p.Owner)
	}
	if p := byPort[3001]; p.Owner == nil || p.Owner.WorkspaceID != "ws1" || p.Owner.TaskID != "" || p.Owner.Confidence != ConfidenceCwd {
		t.Errorf("workspace cwd port = %+v owner %+v", p, p.Owner)
	}
	if p := byPort[3002]; p.Owner == nil || p.Owner.WorkspaceID != "ws1" || p.Owner.Confidence != ConfidenceCommand {
		t.Errorf("command line port = %+v owner %+v", p, p.Owner)
	}
	if p := byPort[3003]; p.Owner == nil || p.Owner.TaskID != "t1" || p.Owner.Confidence != ConfidenceProcess || p.ProcessName != "node" {
		t.Errorf("terminal descendant port = %+v owner %+v", p, p.Owner)
	}
	if p := byPort[3004]; p.Kind != KindContainer || p.Owner != nil {
		t.Errorf("container port = %+v", p)
	}
	if p := byPort[3000]; p.Owner == nil || p.Owner.DisplayName != "fix login" {
		t.Errorf("display name = %+v", p.Owner)
	}
	if p := byPort[3005]; p.Kind != KindExternal {
		t.Errorf("path prefix without boundary matched: %+v", p)
	}
	if p := byPort[8443]; p.Protocol != ProtocolHTTPS {
		t.Errorf("8443 protocol = %q", p.Protocol)
	}
	ordered := make([]int, 0, len(ports))
	for _, p := range ports {
		ordered = append(ordered, p.Port)
	}
	wantOrder := []int{3000, 3001, 3002, 3003, 8443, 3004, 3005}
	if len(ordered) != len(wantOrder) {
		t.Fatalf("order = %v", ordered)
	}
	for i := range wantOrder {
		if ordered[i] != wantOrder[i] {
			t.Fatalf("order = %v, want %v", ordered, wantOrder)
		}
	}
}

func TestContainerProcessDetection(t *testing.T) {
	if !IsContainerProcess("com.docker.backend", "") {
		t.Error("docker backend not detected")
	}
	if !IsContainerProcess("", "containerd --config x") {
		t.Error("containerd not detected")
	}
	if IsContainerProcess("node", "node server.js") {
		t.Error("node flagged as container")
	}
}

func TestAttributeByTerminalSession(t *testing.T) {
	targets := []Target{
		{WorkspaceID: "ws1", WorkspaceName: "alpha", DisplayName: "alpha", Path: "/work/alpha"},
		{WorkspaceID: "ws1", WorkspaceName: "alpha", TaskID: "term-1", TaskName: "shell", DisplayName: "shell", Path: "/work/alpha"},
	}
	got := Attribute([]RawPort{
		{Host: "127.0.0.1", Port: 3000, PID: 10, CommandLine: "node server.js", Cwd: "/work/alpha", Session: "term-1"},
		{Host: "127.0.0.1", Port: 4000, PID: 11, CommandLine: "python -m http.server", Cwd: "/elsewhere", Session: "term-1"},
		{Host: "127.0.0.1", Port: 5000, PID: 12, CommandLine: "node x.js", Cwd: "/elsewhere", Session: "another-alcove"},
	}, nil, targets)
	byPort := map[int]Port{}
	for _, p := range got {
		byPort[p.Port] = p
	}
	if o := byPort[3000].Owner; o == nil || o.TaskID != "term-1" || o.Confidence != ConfidenceCwd {
		t.Errorf("in the workspace: %+v", o)
	}
	if o := byPort[4000].Owner; o == nil || o.TaskID != "term-1" || o.Confidence != ConfidenceProcess {
		t.Errorf("outside the workspace: %+v", o)
	}
	if p := byPort[5000]; p.Kind != KindExternal {
		t.Errorf("an unknown session was claimed: %+v", p)
	}
}

func TestSessionFromEnvironment(t *testing.T) {
	block := func(entries ...string) []uint16 {
		var out []uint16
		for _, e := range entries {
			out = append(append(out, utf16.Encode([]rune(e))...), 0)
		}
		return append(out, 0)
	}
	if got := sessionFromEnvironment(append(block(`=C:=C:\项目`, "PATH=x", sessionEnv+"=term-9"), 'j', 'u', 'n', 'k')); got != "term-9" {
		t.Errorf("got %q", got)
	}
	if got := sessionFromEnvironment(block("PATH=x")); got != "" {
		t.Errorf("without one: %q", got)
	}
	if got := sessionFromEnvironment(append(block("A=1"), utf16.Encode([]rune(sessionEnv+"=stale"))...)); got != "" {
		t.Errorf("read past the end: %q", got)
	}
}
