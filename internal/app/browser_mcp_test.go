package app

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/browserctl"
	"github.com/yiyiSmallti/precinct-alcove/internal/hostipc"
	"github.com/yiyiSmallti/precinct-alcove/internal/jsonrpc"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/sidecar"
	"github.com/yiyiSmallti/precinct-alcove/internal/termsess"
)

type testBrowserHost struct{ sidecar.Browser }

func (testBrowserHost) ControlBrowser(_ context.Context, ws string, c browserctl.Command) (any, error) {
	switch c.Op {
	case "screenshot":
		return map[string]string{"image": "YWJj", "mimeType": "image/png"}, nil
	case "click":
		return nil, errors.New("taken over")
	default:
		return map[string]string{"ws": ws, "root": c.Root, "task": c.Task, "op": c.Op}, nil
	}
}

func TestBrowserMCP(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node unavailable")
	}
	a, err := New(Config{DataDir: t.TempDir(), MeshListenAddr: "-", Node: node, Browser: testBrowserHost{}})
	if err != nil {
		t.Fatal(err)
	}
	w, err := a.Workspaces.Create("local", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err = a.pluginChan.start(t.Context(), "browser-"+a.Identity.ID[:8]); err != nil {
		t.Fatal(err)
	}
	defer a.pluginChan.close()
	if _, err := a.pluginChan.Request(t.Context(), &hostipc.Attachment{Target: mcpOwner("third-party", w.ID)}, "browser.tools", nil); err == nil {
		t.Fatal("plugin token accepted")
	}
	if path, err := a.runtimeMCPConfig(w.Profile, w.Dir, true, true); err != nil || path != "" {
		t.Fatalf("read only: %s %v", path, err)
	}
	read := func(path string) mcpConfigServer {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		var doc struct{ MCPServers map[string]mcpConfigServer }
		if err = json.Unmarshal(data, &doc); err != nil {
			t.Fatal(err)
		}
		return doc.MCPServers["alcove-browser"]
	}
	path, err := a.runtimeMCPConfig(w.Profile, w.Dir, false, false)
	if err != nil {
		t.Fatal(err)
	}
	managed := read(path)
	if managed.Env["ALCOVE_PLUGIN_HOST_TOKEN"] == "" {
		t.Fatal("no host token")
	}
	check := func(srv mcpConfigServer, task string) {
		t.Helper()
		ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, srv.Command, srv.Args...)
		cmd.Env = os.Environ()
		for k, v := range srv.Env {
			cmd.Env = append(cmd.Env, k+"="+v)
		}
		reader, err := cmd.StdoutPipe()
		if err != nil {
			t.Fatal(err)
		}
		writer, err := cmd.StdinPipe()
		if err != nil {
			t.Fatal(err)
		}
		if err = cmd.Start(); err != nil {
			t.Fatal(err)
		}
		defer cmd.Wait()
		defer writer.Close()
		rpc := jsonrpc.New(reader, writer, nil)
		go rpc.Serve(ctx)
		var init struct{ ProtocolVersion string }
		if err := rpc.Call(ctx, "initialize", map[string]any{}, &init); err != nil || init.ProtocolVersion != "2025-06-18" {
			t.Fatalf("initialize: %v %v", init, err)
		}
		var list struct{ Tools []struct{ Name string } }
		if err := rpc.Call(ctx, "tools/list", map[string]any{}, &list); err != nil || len(list.Tools) != len(browserctl.Tools()) {
			t.Fatalf("tools: %v %v", list, err)
		}
		call := func(name string, args map[string]any, fail bool) string {
			t.Helper()
			var reply struct {
				IsError bool
				Content []struct{ Type, Text, Data string }
			}
			err := rpc.Call(ctx, "tools/call", map[string]any{"name": "browser_" + name, "arguments": args, "_meta": map[string]string{"alcove/sessionId": "managed"}}, &reply)
			if err != nil || reply.IsError != fail || len(reply.Content) != 1 {
				t.Fatalf("%s: %v %v", name, reply, err)
			}
			item := reply.Content[0]
			if item.Type == "image" {
				return item.Data
			}
			return item.Text
		}
		var got map[string]string
		if json.Unmarshal([]byte(call("snapshot", nil, false)), &got) != nil || got["task"] != task || got["root"] != w.Dir || got["ws"] != w.ID || got["op"] != "snapshot" {
			t.Fatalf("scope: %v", got)
		}
		call("snapshot", map[string]any{"workspaceId": "other"}, true)
		if !strings.Contains(call("click", map[string]any{"selector": "button"}, true), "taken over") {
			t.Fatal("lock error lost")
		}
		if call("screenshot", nil, false) != "YWJj" {
			t.Fatal("image lost")
		}
	}
	check(managed, "managed")
	for _, program := range []string{termsess.Claude, termsess.Codex, termsess.Shell} {
		l := termsess.Launch{ID: "terminal", Program: program, Dir: w.Dir, Resume: true, AgentSession: "id"}
		if err := a.BrowserCLI(w.ID, &l); err != nil {
			t.Fatal(err)
		}
		args := l.Args()
		if strings.Contains(strings.Join(args, " "), "TOKEN") {
			t.Fatal("credentials in argv")
		}
		switch program {
		case termsess.Claude:
			if !slices.Contains(args, "--mcp-config") {
				t.Fatal(args)
			}
			check(read(l.BrowserArgs[1]), l.ID)
		case termsess.Codex:
			if len(l.BrowserArgs) != 4 || args[len(args)-2] != "resume" {
				t.Fatal(args)
			}
			var scripts []string
			if err := json.Unmarshal([]byte(strings.TrimPrefix(l.BrowserArgs[3], "mcp_servers.alcove-browser.args=")), &scripts); err != nil {
				t.Fatal(err)
			}
			check(mcpConfigServer{Command: node, Args: scripts}, l.ID)
		default:
			if len(l.BrowserArgs) != 0 {
				t.Fatal("shell received browser")
			}
		}
	}
}
