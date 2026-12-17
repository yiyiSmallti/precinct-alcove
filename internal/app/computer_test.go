package app

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"slices"
	"testing"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/computeruse"
	"github.com/yiyiSmallti/precinct-alcove/internal/hostipc"
	"github.com/yiyiSmallti/precinct-alcove/internal/jsonrpc"
)

type fakeComputer struct{}

func (fakeComputer) Run(_ context.Context, q computeruse.Request) (computeruse.Result, error) {
	return computeruse.Result{Data: json.RawMessage(`{"windowId":5}`), Image: "YWJj"}, nil
}

func TestComputerMCP(t *testing.T) {
	if !computeruse.Supported {
		t.Skip("platform")
	}
	a, err := New(Config{DataDir: t.TempDir(), MeshListenAddr: "-", Node: "node"})
	if err != nil {
		t.Fatal(err)
	}
	w, err := a.Workspaces.Create("demo", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err = a.pluginChan.start(t.Context(), "computer-"+a.Identity.ID[:8]); err != nil {
		t.Fatal(err)
	}
	defer a.pluginChan.close()
	config := func(index, read, want bool) mcpConfigServer {
		t.Helper()
		path, err := a.runtimeMCPConfig(w.Profile, w.Dir, read, index)
		if err != nil {
			t.Fatal(err)
		}
		var doc struct{ MCPServers map[string]mcpConfigServer }
		if path != "" {
			raw, err := os.ReadFile(path)
			if err != nil || json.Unmarshal(raw, &doc) != nil {
				t.Fatal("config", err)
			}
		}
		server, ok := doc.MCPServers["alcove-computer"]
		if ok != want {
			t.Fatalf("index %t read %t want %t", index, read, want)
		}
		return server
	}
	config(true, false, false)
	if a.EnableComputer(w.ID, true) == nil {
		t.Fatal("enable failed")
	}
	g := a.computerGrant(w.ID)
	g.session = computeruse.New(fakeComputer{})
	a.computer.workspaces[w.ID] = g
	config(false, false, false)
	config(true, true, false)
	server := config(true, false, true)
	if _, err := a.pluginChan.Request(t.Context(), &hostipc.Attachment{Target: mcpOwner("other", w.ID)}, "computer.list", nil); err == nil {
		t.Fatal("other plugin")
	}
	if _, err := exec.LookPath("node"); err != nil {
		t.Skip("node absent")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, server.Command, server.Args...)
	cmd.Env = probeEnv(server.Env)
	in, _ := cmd.StdinPipe()
	out, _ := cmd.StdoutPipe()
	if err = cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { in.Close(); cmd.Wait() }()
	conn := jsonrpc.New(out, in, nil)
	go conn.Serve(ctx)
	names, err := mcpHandshake(ctx, conn)
	if err != nil || !slices.Contains(names, "screenshot") || len(names) != len(computeruse.Tools()) {
		t.Fatalf("tools %v: %v", names, err)
	}
	check := func(allowed bool) {
		t.Helper()
		var r struct {
			IsError bool
			Content []struct{ Type, Data string }
		}
		err := conn.Call(ctx, "tools/call", map[string]any{"name": "screenshot", "arguments": map[string]string{"app": "Test"}}, &r)
		if err != nil || r.IsError == allowed || allowed && (len(r.Content) != 2 || r.Content[1].Type != "image" || r.Content[1].Data != "YWJj") {
			t.Fatalf("%+v %v", r, err)
		}
	}
	check(false)
	if err := g.session.Allow(computeruse.Application{Name: "Test", PID: 15, Path: "/test", Start: "1"}, true); err != nil {
		t.Fatal(err)
	}
	check(true)
	a.EnableComputer(w.ID, false)
	config(true, false, false)
	a.EnableComputer(w.ID, true)
	if _, err = a.computerCall(ctx, g.owner, "computer.list", nil); err == nil {
		t.Fatal("old token still accepted")
	}
	check(false)
}
