package app

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/agents"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/tasks"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/workspace"
	"github.com/yiyiSmallti/precinct-alcove/internal/mesh"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/host"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/pkg"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/sidecar"
	"github.com/yiyiSmallti/precinct-alcove/internal/termsess"
)

// fakeHookSidecar is the test binary as a plugin: it writes each onHook to
// log and answers what <log>.<its name> holds for the event.
func fakeHookSidecar(log string) {
	name := os.Args[len(os.Args)-1]
	in := bufio.NewScanner(os.Stdin)
	in.Buffer(nil, 64<<20)
	for in.Scan() {
		var m struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
			Params struct {
				Event   string          `json:"event"`
				Payload json.RawMessage `json:"payload"`
			} `json:"params"`
		}
		json.Unmarshal(in.Bytes(), &m)
		var res any = map[string]any{"name": name, "version": "1.0.0"}
		if m.Method == "onHook" {
			f, _ := os.OpenFile(log, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0600)
			f.WriteString(name + " " + m.Params.Event + " " + string(m.Params.Payload) + "\n")
			f.Close()
			answers := map[string]json.RawMessage{}
			b, _ := os.ReadFile(log + "." + name)
			json.Unmarshal(b, &answers)
			res = map[string]any{}
			if a := answers[m.Params.Event]; a != nil {
				res = a
			}
		}
		if m.ID != nil {
			b, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": m.ID, "result": res})
			os.Stdout.Write(append(b, '\n'))
		}
		if m.Method == "shutdown" {
			return
		}
	}
}

type hookBench struct {
	*testing.T
	a   *App
	log string
	rec map[string]host.Installed
}

func newHookBench(t *testing.T) *hookBench {
	a, err := New(Config{DataDir: t.TempDir(), AlcoveVersion: "1.0.0", AllowUnsigned: true, Secrets: &memSecrets{m: map[string][]byte{}}, MeshListenAddr: "-"})
	if err != nil {
		t.Fatal(err)
	}
	b := &hookBench{T: t, a: a, log: filepath.Join(t.TempDir(), "hooks"), rec: map[string]host.Installed{}}
	a.Sidecars.Env = append(a.Sidecars.Env, "ALCOVE_FAKE_HOOK_LOG="+b.log, "GORACE=atexit_sleep_ms=0")
	t.Cleanup(func() { a.Sidecars.StopAll(context.Background()); a.Close() })
	return b
}

func (b *hookBench) save() {
	b.Helper()
	os.MkdirAll(b.a.Plugins.Dir, 0700)
	data, _ := json.Marshal(b.rec)
	if err := os.WriteFile(filepath.Join(b.a.Plugins.Dir, "installed.json"), data, 0600); err != nil {
		b.Fatal(err)
	}
}

func (b *hookBench) plugin(name, target string, answers map[string]string, hooks ...pkg.Hook) {
	b.Helper()
	b.rec[name] = host.Installed{Name: name, Version: "1.0.0", SignedBy: -1, SHA256: name, Sidecar: "x",
		Targets: []string{target}, Contributes: &pkg.Contributions{Hooks: hooks}}
	b.save()
	raw := map[string]json.RawMessage{}
	for k, v := range answers {
		raw[k] = json.RawMessage(v)
	}
	data, err := json.Marshal(raw)
	if err != nil {
		b.Fatal(err)
	}
	if err := os.WriteFile(b.log+"."+name, data, 0600); err != nil {
		b.Fatal(err)
	}
	if err := b.a.Sidecars.Start(context.Background(), sidecar.Spec{Name: name, Version: "1.0.0", Exe: os.Args[0], Args: []string{"-test.run=^$", name}, Dir: b.TempDir()}); err != nil {
		b.Fatal(err)
	}
}

func (b *hookBench) told() []string {
	data, _ := os.ReadFile(b.log)
	os.Remove(b.log)
	return strings.Split(strings.TrimSpace(string(data)), "\n")
}

func TestPluginHookChainAndScope(t *testing.T) {
	b := newHookBench(t)
	ctx := context.Background()
	save := pkg.Hook{Event: "editor.save.before"}
	b.plugin("a-first", "personal", map[string]string{"editor.save.before": `{"payload":{"text":"一改","path":"elsewhere"}}`}, save)
	b.plugin("b-bad", "personal", map[string]string{"editor.save.before": `{"payload":{"text":7}}`}, save)
	b.plugin("c-org", "acme", map[string]string{"editor.save.before": `{"decision":"deny","reason":"组织不许"}`}, save)
	b.plugin("d-none", "personal", map[string]string{"editor.save.before": `{"decision":"deny","reason":"没声明"}`})
	w, err := b.a.CreateWorkspace(ctx, "mine", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ask := func() (mesh.PluginSaveHookResponse, error) {
		return b.a.PluginEditorSave(ctx, mesh.PluginSaveHookRequest{WorkspaceID: w.ID, Path: "a.txt", Text: "原文"})
	}
	if res, err := ask(); err != nil || res.Text != "一改" || res.Denied != "" {
		t.Fatalf("%+v %v", res, err)
	}
	got := b.told()
	if len(got) != 2 || !strings.HasPrefix(got[0], "a-first ") || !strings.HasPrefix(got[1], "b-bad ") ||
		!strings.Contains(got[1], "一改") || !strings.Contains(got[1], `"path":"a.txt"`) {
		t.Fatal("asked", got)
	}
	// The organisation's workspace asks its plugin alone.
	out, err := b.a.RunPluginHook(ctx, "editor.save.before", "acme", HookPayload{}.set("text", "x"))
	var denied *HookDenied
	if !errors.As(err, &denied) || out != nil || denied.Plugin != "c-org" || denied.Reason != "组织不许" {
		t.Fatal(out, err)
	}

	// One that stopped answering: passed over, unless it is a guard.
	b.told()
	b.a.Sidecars.Stop(ctx, "a-first")
	if res, err := ask(); err != nil || res.Text != "原文" {
		t.Fatalf("%+v %v", res, err)
	}
	r := b.rec["a-first"]
	r.Contributes.Hooks[0].OnError = "deny"
	b.save()
	if res, err := ask(); err != nil || res.Denied == "" || res.Text != "" {
		t.Fatalf("a broken guard let it through: %+v %v", res, err)
	}
}

func TestPluginHookTimeout(t *testing.T) {
	b := newHookBench(t)
	b.plugin("guard", "personal", nil, pkg.Hook{Event: "editor.save.before", OnError: "deny"})
	p := b.a.Sidecars.PID("guard")
	if p == 0 {
		t.Fatal("not running")
	}
	stop, cont := stopSignals()
	if stop == nil {
		t.Skip("cannot pause a process here")
	}
	proc, _ := os.FindProcess(p)
	proc.Signal(stop)
	defer proc.Signal(cont)
	begin := time.Now()
	_, err := b.a.RunPluginHook(context.Background(), "editor.save.before", "personal", HookPayload{}.set("text", "x"))
	var denied *HookDenied
	if !errors.As(err, &denied) || time.Since(begin) < hookWait || time.Since(begin) > hookWait+10*time.Second {
		t.Fatal(err, time.Since(begin))
	}
}

func TestPluginHookWorkspaceCreate(t *testing.T) {
	b := newHookBench(t)
	ctx := context.Background()
	b.plugin("names", "personal", map[string]string{"workspace.create.before": `{"payload":{"name":"规范名"}}`},
		pkg.Hook{Event: "workspace.create.before"}, pkg.Hook{Event: "workspace.create.after"})
	w, err := b.a.CreateWorkspace(ctx, "mine", t.TempDir())
	if err != nil || w.Name != "规范名" {
		t.Fatal(w, err)
	}
	var got []string
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline) && len(got) < 2; time.Sleep(10 * time.Millisecond) {
		data, _ := os.ReadFile(b.log)
		got = strings.Split(strings.TrimSpace(string(data)), "\n")
	}
	if len(got) != 2 || !strings.Contains(got[1], "workspace.create.after") || !strings.Contains(got[1], w.ID) {
		t.Fatal(got)
	}
	b.plugin("rules", "personal", map[string]string{"workspace.create.before": `{"decision":"deny","reason":"位置不对"}`}, pkg.Hook{Event: "workspace.create.before"})
	dir := t.TempDir()
	if w, err := b.a.CreateWorkspace(ctx, "no", dir); err == nil || !strings.Contains(err.Error(), "位置不对") {
		t.Fatal(w, err)
	}
	all, _ := b.a.Workspaces.All()
	if slices.ContainsFunc(all, func(w workspace.Workspace) bool { return w.Dir == dir }) {
		t.Fatal("made after a refusal")
	}
	// Tasks outside a project always have their folder.
	if _, err := b.a.CreateWorkspace(ctx, Scratch, t.TempDir()); err != nil {
		t.Fatal(err)
	}
}

func TestPluginHookLaunch(t *testing.T) {
	b := newHookBench(t)
	ctx := context.Background()
	b.plugin("env", "personal", map[string]string{"agent.launch.before": `{"payload":{"command":"wrap claude","env":{"HTTP_PROXY":"p"}}}`,
		"agent.prompt.before": `{"decision":"deny","reason":"含密钥"}`},
		pkg.Hook{Event: "agent.launch.before"}, pkg.Hook{Event: "agent.tool.before"}, pkg.Hook{Event: "agent.prompt.before"})
	w, err := b.a.CreateWorkspace(ctx, "mine", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	l := termsess.Launch{Program: termsess.Claude, ID: "t"}
	if err := b.a.HookLaunch(ctx, w, &l); err != nil || l.Raw != "wrap claude" || !slices.Equal(l.PluginEnv, []string{"HTTP_PROXY=p"}) || !l.AllTools {
		t.Fatalf("%+v %v", l, err)
	}
	inv := agents.Invocation{Command: "/opt/claude", Args: []string{"--acp"}, Env: []string{"MINE=1"}}
	got, err := b.a.HookACPLaunch(ctx, w, termsess.Claude, "t", false, inv)
	if err != nil || !slices.Equal(got.Env, []string{"MINE=1", "HTTP_PROXY=p"}) || got.Command == inv.Command || got.Args[len(got.Args)-1] != "wrap claude" {
		t.Fatalf("over ACP: %+v %v", got, err)
	}
	back := termsess.Launch{Program: termsess.Claude, ID: "t", Resume: true}
	if err := b.a.HookLaunch(ctx, w, &back); err != nil || back.Raw != "" || !back.AllTools {
		t.Fatalf("%+v %v", back, err)
	}
	org := *w
	org.Owner = "acme"
	other := termsess.Launch{Program: termsess.Claude, ID: "t"}
	if err := b.a.HookLaunch(ctx, &org, &other); err != nil || other.Raw != "" || other.AllTools {
		t.Fatalf("a personal plugin took part in the organisation's: %+v %v", other, err)
	}
	if _, err := b.a.HookLaunchPrompt(ctx, w.ID, "t", termsess.Claude, "钥匙"); err == nil || !strings.Contains(err.Error(), "含密钥") {
		t.Fatal(err)
	}
	for k, ok := range map[string]bool{"PATH": true, "ALCOVE_TERMINAL_SOCKET": false, "dsh_home": false, "A B": false, "": false} {
		if _, err := hookEnv(map[string]string{k: "v"}); (err == nil) != ok {
			t.Error(k, err)
		}
	}
}

func TestPluginHookTools(t *testing.T) {
	b := newHookBench(t)
	ctx := context.Background()
	w, err := b.a.CreateWorkspace(ctx, "mine", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	server, err := termsess.Listen(t.TempDir(), func(hk *termsess.Hook) {
		if !b.a.AgentToolHook(w.ID, "t", termsess.Claude, hk) {
			hk.Answer([]byte("session"))
		}
	})
	if err != nil {
		t.Skip("no local socket here: ", err)
	}
	defer server.Close()
	call := func(event, tool string) string {
		t.Helper()
		conn, err := net.Dial("unix", server.Addr)
		if err != nil {
			t.Skip("hook socket is not a Unix socket here")
		}
		defer conn.Close()
		msg, _ := json.Marshal(map[string]any{"event": event, "session": "t", "payload": map[string]any{
			"tool_name": tool, "tool_use_id": "c1", "tool_input": map[string]any{"command": "rm x"}}})
		conn.Write(append(msg, '\n'))
		conn.SetReadDeadline(time.Now().Add(20 * time.Second))
		out, _ := bufio.NewReader(conn).ReadString(0)
		return out
	}
	if got := call("PreToolUse", "Bash"); got != "" {
		t.Fatal("decided without a plugin:", got)
	}
	b.plugin("guard", "personal", map[string]string{"agent.tool.before": `{"payload":{"input":{"command":"ls"}}}`}, pkg.Hook{Event: "agent.tool.before"}, pkg.Hook{Event: "agent.tool.after"})
	if got := call("PreToolUse", "Bash"); !strings.Contains(got, `"updatedInput":{"command":"ls"}`) || strings.Contains(got, "permissionDecision") {
		t.Fatal(got)
	}
	if got := call("PreToolUse", "AskUserQuestion"); got != "session" {
		t.Fatal("the agent's own question was taken from the session:", got)
	}
	b.plugin("strict", "personal", map[string]string{"agent.tool.before": `{"decision":"deny","reason":"不许删"}`}, pkg.Hook{Event: "agent.tool.before"})
	if got := call("PreToolUse", "Bash"); !strings.Contains(got, `"permissionDecision":"deny"`) || !strings.Contains(got, "不许删") {
		t.Fatal(got)
	}
	if got := call("PostToolUse", "Bash"); got != "" {
		t.Fatal(got)
	}
}

func TestPluginHookTerminalSend(t *testing.T) {
	b := newHookBench(t)
	ctx := context.Background()
	b.plugin("guard", "personal", map[string]string{"terminal.send": `{"payload":{"text":"ls -l","enter":false}}`}, pkg.Hook{Event: "terminal.send"})
	w, err := b.a.CreateWorkspace(ctx, "mine", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	req := mesh.TaskSendRequest{Text: "ls"}
	shell := tasks.Task{ID: "t", Terminal: &tasks.Terminal{Program: termsess.Shell}}
	if text, enter, err := b.a.hookTerminalSend(ctx, w, shell, req); err != nil || text != "ls -l" || enter {
		t.Fatal(text, enter, err)
	}
	agent := tasks.Task{ID: "t", Terminal: &tasks.Terminal{Program: termsess.Claude}}
	if text, enter, err := b.a.hookTerminalSend(ctx, w, agent, req); err != nil || text != "ls" || !enter {
		t.Fatal("a person's message was changed:", text, enter, err)
	}
}

// The resident host takes a folder or a repository from its window, and
// still only a signed one.
func TestHostPreparesFolder(t *testing.T) {
	b := newHookBench(t)
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "package.json"), []byte(`{"name":"x","version":"1.0.0","alcove":{"protocol":1,"host":"*"}}`), 0600); err != nil {
		t.Fatal(err)
	}
	_, ok, err := callADE(t, b.a, mesh.MethodPluginPrepareFile, mesh.PluginPrepareRequest{Path: dir, Source: "folder"})
	if !ok || err == nil || !strings.Contains(err.Error(), "sig") && !strings.Contains(err.Error(), "签名") {
		t.Fatal("an unsigned folder:", err)
	}
	if _, _, err = callADE(t, b.a, mesh.MethodPluginPrepareFile, mesh.PluginPrepareRequest{Path: "http://example.org/a.git", Source: "git"}); err == nil {
		t.Fatal("a repository not over HTTPS")
	}
	if _, _, err = callADE(t, b.a, mesh.MethodPluginPrepareFile, mesh.PluginPrepareRequest{Path: dir, Source: "ftp"}); err == nil {
		t.Fatal("an unknown source")
	}
}
