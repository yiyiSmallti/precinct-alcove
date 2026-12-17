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
	"github.com/yiyiSmallti/precinct-alcove/internal/core/tasks"
	"github.com/yiyiSmallti/precinct-alcove/internal/hostipc"
	alrt "github.com/yiyiSmallti/precinct-alcove/internal/runtime"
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
	config := func(index, read, want bool) string {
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
		_, ok := doc.MCPServers["alcove-computer"]
		if ok != want {
			t.Fatalf("index %t read %t want %t", index, read, want)
		}
		return path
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
	path := config(true, false, true)
	if _, err := a.pluginChan.Request(t.Context(), &hostipc.Attachment{Target: mcpOwner("other", w.ID)}, "computer.list", nil); err == nil {
		t.Fatal("other plugin")
	}
	if _, err := exec.LookPath("node"); err != nil {
		t.Skip("node absent")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	// Mirror Index's stdio launch. A second runtime receives the exact same
	// config and claims the same session, while the real A task is running.
	a.Runtimes = &alrt.Manager{}
	defer a.Runtimes.StopAll()
	start := func(profile, dir, worktree string) *alrt.Process {
		t.Helper()
		p, err := a.Runtimes.Ensure(ctx, alrt.LaunchSpec{Kind: alrt.KindIndex, Profile: profile, Cwd: dir, Worktree: worktree,
			Command: "node", Args: []string{"-e", computerTestIndex}, Env: []string{MCPConfigEnv + "=" + path}})
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	const session = "chat-a"
	if err := a.Tasks.Put(w.ID, tasks.Task{ID: session, Runtime: alrt.KindIndex}); err != nil {
		t.Fatal(err)
	}
	index := start(w.Profile, w.Dir, "")
	call := func(p *alrt.Process, method, claimed string, out any) {
		t.Helper()
		msg, _ := json.Marshal(map[string]any{"method": method, "params": map[string]any{
			"name": "screenshot", "arguments": map[string]string{"app": "Test"}, "_meta": map[string]string{"alcove/sessionId": claimed},
		}})
		response, err := p.PromptText(ctx, session, string(msg))
		if err != nil || json.Unmarshal([]byte(response), out) != nil {
			t.Fatalf("%s: %s %v %s", method, response, err, p.Stderr(5))
		}
	}
	var init struct{ ProtocolVersion string }
	call(index, "initialize", "", &init)
	if init.ProtocolVersion == "" {
		t.Fatal("initialize")
	}
	var list struct{ Tools []struct{ Name string } }
	call(index, "tools/list", "", &list)
	if !slices.ContainsFunc(list.Tools, func(v struct{ Name string }) bool { return v.Name == "screenshot" }) || len(list.Tools) != len(computeruse.Tools()) {
		t.Fatalf("tools %v", list)
	}
	check := func(p *alrt.Process, claimed string, allowed bool) {
		t.Helper()
		var r struct {
			IsError bool
			Content []struct{ Type, Data string }
		}
		call(p, "tools/call", claimed, &r)
		if r.IsError == allowed || allowed && (len(r.Content) != 2 || r.Content[1].Type != "image" || r.Content[1].Data != "YWJj") {
			t.Fatalf("%+v", r)
		}
	}
	check(index, session, false)
	if err := g.session.Allow(computeruse.Application{Name: "Test", PID: 15, Path: "/test", Start: "1"}, true); err != nil {
		t.Fatal(err)
	}
	check(index, session, true)
	check(index, "", false)
	if err := a.Tasks.Put(w.ID, tasks.Task{ID: "chat-not-running", Runtime: alrt.KindIndex}); err != nil {
		t.Fatal(err)
	}
	check(index, "chat-not-running", false)
	for _, task := range []tasks.Task{
		{ID: session, Runtime: alrt.KindIndex, Permission: "read-only"},
		{ID: session, Runtime: alrt.KindIndex, Permission: "plan"},
		{ID: session, Runtime: alrt.KindIndex, Source: "plugin"},
		{ID: session, Runtime: "other"},
	} {
		if err := a.Tasks.Put(w.ID, task); err != nil {
			t.Fatal(err)
		}
		check(index, session, false)
	}
	if err := a.Tasks.Put(w.ID, tasks.Task{ID: session, Runtime: alrt.KindIndex}); err != nil {
		t.Fatal(err)
	}
	other, err := a.Workspaces.Create("other", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	check(start(other.Profile, other.Dir, ""), session, false)
	check(start(w.Profile, w.Dir, layerPrefix+"other"), session, false)
	check(start(w.Profile, w.Dir, layerPrefix+session), session, true)
	check(index, session, true)
	if _, err := a.computerCall(ctx, &hostipc.Attachment{Target: g.owner, Hello: hostipc.Hello{PID: index.Pid()}}, "computer.list", nil); err == nil {
		t.Fatal("trusted caller-reported pid")
	}
	a.EnableComputer(w.ID, false)
	config(true, false, false)
	a.EnableComputer(w.ID, true)
	if _, err = a.computerCall(ctx, &hostipc.Attachment{Target: g.owner}, "computer.list", nil); err == nil {
		t.Fatal("old token still accepted")
	}
	check(index, session, false)
}

const computerTestIndex = `
const lines = input => require('node:readline').createInterface({input})
const send = obj => process.stdout.write(JSON.stringify({jsonrpc:'2.0',...obj})+'\n')
const server = JSON.parse(require('node:fs').readFileSync(process.env.ALCOVE_MCP_CONFIG)).mcpServers['alcove-computer']
const child = require('node:child_process').spawn(server.command,server.args,{env:{...process.env,...server.env}})
child.stderr.pipe(process.stderr)
child.once('exit',()=>process.exit())
lines(child.stdout).on('line',line=>{
  const reply = JSON.parse(line)
  send({id:reply.id,result:{messageId:JSON.stringify(reply.result)}})
})
lines(process.stdin).on('line',line=>{
  const {id,method,params} = JSON.parse(line)
  if(method==='session/prompt'){
    send({method:'session.status',params:{sessionId:params.sessionId,status:'running'}})
    child.stdin.write(JSON.stringify({jsonrpc:'2.0',id,...JSON.parse(params.contentBlocks[0].text)})+'\n')
  } else {
    send({id,result:{}})
    if(method==='shutdown') child.stdin.end()
  }
}).on('close',()=>child.stdin.end())
`
