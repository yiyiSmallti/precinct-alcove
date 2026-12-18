package termsess

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/yiyiSmallti/precinct-alcove/internal/progstatus"
)

func statusHome(t *testing.T) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("APPDATA", filepath.Join(home, "AppData"))
	for _, env := range []string{"XDG_CONFIG_HOME", "FACTORY_HOME_OVERRIDE", "ZCODE_CLI_SETTINGS_FILE"} {
		t.Setenv(env, "")
	}
	for _, p := range statusPrograms {
		if p.env != "" {
			t.Setenv(p.env, "")
		}
	}
}

func put(t *testing.T, path, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

func read(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// Every program's hooks go in once however often they are installed, also
// after Alcove's Node moved, and come out again.
func TestStatusHooksEveryProgram(t *testing.T) {
	statusHome(t)
	put(t, filepath.Join(statusDir("kimi"), "config.toml"), "model = \"k3\"\n")
	for program, p := range statusPrograms {
		path := StatusPath(program)
		for _, node := range []string{"/old/node", "/new/node", "/new/node"} {
			if err := ChangeStatusHooks(program, node, "/a b/hook.cjs", true); err != nil {
				t.Fatal(program, err)
			}
		}
		text := read(t, path)
		if p.shape != plugged {
			if strings.Contains(text, "/old/node") {
				t.Error(program, "留下了旧的命令", text)
			}
			for _, ev := range p.events {
				if n := strings.Count(text, " status-"+ev+`"`) + strings.Count(text, " status-"+ev+" quiet"); n != 1 {
					t.Error(program, ev, n, text)
				}
			}
		}
		if p.shape != plugged && p.shape != toml && !json.Valid([]byte(text)) {
			t.Error(program, text)
		}
		for _, ev := range p.events {
			if _, ok := StatusReport(program, "status-"+ev); !ok {
				t.Error(program, ev, "没有对应的状态")
			}
		}
		if err := ChangeStatusHooks(program, "/new/node", "/a b/hook.cjs", false); err != nil {
			t.Fatal(program, err)
		}
		b, err := os.ReadFile(path)
		if p.own != os.IsNotExist(err) || strings.Contains(string(b), "hook.cjs") {
			t.Error(program, "没有移除干净", err, string(b))
		}
	}
}

// What the user wrote stays, and a file Alcove cannot change safely is left
// as it was.
func TestStatusHooksKeepTheUsers(t *testing.T) {
	statusHome(t)
	change := func(program string, on bool) error { return ChangeStatusHooks(program, "node", "hook.cjs", on) }

	cursor := StatusPath("cursor-agent")
	put(t, cursor, `{"version":1,"hooks":{"stop":[{"command":"mine"}]}}`)
	for _, on := range []bool{true, false} {
		if err := change("cursor-agent", on); err != nil || !strings.Contains(read(t, cursor), "mine") {
			t.Fatal(err, read(t, cursor))
		}
	}

	kimi := StatusPath("kimi")
	mine := "model = \"k3\" # 我的\n\n[[hooks]]\nevent = \"Stop\"\ncommand = \"mine\"\n"
	if change("kimi", true) == nil {
		t.Fatal("没有 Kimi Code 也说装好了")
	}
	put(t, kimi, mine)
	if err := change("kimi", true); err != nil || !strings.HasPrefix(read(t, kimi), mine) {
		t.Fatal(err, read(t, kimi))
	}
	put(t, kimi, read(t, kimi)+"\n[other]\nx = 1\n")
	if err := change("kimi", false); err != nil || !strings.HasPrefix(read(t, kimi), mine) || !strings.HasSuffix(read(t, kimi), "[other]\nx = 1\n") {
		t.Fatal(err, read(t, kimi))
	}
	put(t, kimi, "hooks = []\n")
	if change("kimi", true) == nil || read(t, kimi) != "hooks = []\n" {
		t.Fatal("写坏了 Kimi 的配置")
	}

	devin := StatusPath("devin")
	put(t, devin, "{\n// 注释\n}")
	if change("devin", true) == nil || read(t, devin) != "{\n// 注释\n}" {
		t.Fatal("改了带注释的配置")
	}

	// Droid: the hooks file hides the settings' events it names.
	extra := filepath.Join(statusDir("droid"), "hooks.json")
	put(t, extra, `{"Stop":[]}`)
	if err := change("droid", true); err != nil {
		t.Fatal(err)
	}
	if got := read(t, extra); !strings.Contains(got, "status-Stop quiet") || strings.Contains(got, "status-PreToolUse") {
		t.Fatal(got)
	}
	if err := change("droid", false); err != nil || strings.Join(strings.Fields(read(t, extra)), "") != `{"Stop":[]}` {
		t.Fatal(err, read(t, extra))
	}

	// ZCode runs no hooks until they are enabled.
	if err := change("zcode", true); err != nil || !strings.Contains(read(t, StatusPath("zcode")), `"enabled": true`) {
		t.Fatal(err)
	}

	// Someone else's file under Alcove's name.
	for program, text := range map[string]string{
		"copilot": `{"version":1,"hooks":{"Stop":[{"bash":"mine"}]}}`, "kiro": `{"version":"v1","hooks":[]}`, "grok": `{"mine":1}`, "amp": "export default 1\n",
	} {
		path := StatusPath(program)
		put(t, path, text)
		if change(program, true) == nil || change(program, false) == nil || read(t, path) != text {
			t.Error(program, "动了别人的文件")
		}
	}
}

func TestHookReport(t *testing.T) {
	for _, c := range []struct {
		program, event, payload string
		state                   string
	}{
		{"cursor-agent", "beforeShellExecution", `{}`, progstatus.Working},
		{"cursor-agent", "stop", `{}`, progstatus.Done},
		{"copilot", "PermissionRequest", `{"tool_name":"shell"}`, progstatus.Working},
		{"copilot", "PermissionRequest", `{"tool_name":"ask_user"}`, progstatus.Blocked},
		{"copilot", "Notification", `{"notification_type":"permission_prompt"}`, progstatus.Blocked},
		{"copilot", "Notification", `{"notification_type":"agent_idle"}`, ""},
		{"copilot", "ErrorOccurred", `{"recoverable":true}`, progstatus.Working},
		{"copilot", "ErrorOccurred", `{}`, progstatus.Error},
		{"droid", "PreToolUse", `{"tool_name":"AskUser"}`, progstatus.Blocked},
		{"droid", "PreToolUse", `{"tool_name":"Execute","riskLevel":"high"}`, progstatus.Blocked},
		{"droid", "PreToolUse", `{"tool_name":"Execute","riskLevel":"low"}`, progstatus.Working},
		{"droid", "Notification", `{"message":"Droid needs your approval"}`, progstatus.Blocked},
		{"droid", "Notification", `{"message":"Droid is waiting for your input"}`, progstatus.Done},
		{"grok", "Stop", `{"subagentType":"explore"}`, ""},
		{"grok", "StopCancelled", `{}`, progstatus.Done},
		{"kimi", "Interrupt", `{}`, progstatus.Done},
		{"qwen", "Notification", `{"notification_type":"idle_prompt"}`, ""},
		{"qwen", "Notification", `{}`, progstatus.Blocked},
		{"qwen", "Unknown", `{}`, ""},
		{"gemini", "Notification", `{"notification_type":"ToolPermission"}`, progstatus.Blocked},
		{"qwen", "StopFailure", `{}`, progstatus.Error},
	} {
		r, ours := HookReport(c.program, &Hook{Event: "status-" + c.event, Payload: json.RawMessage(c.payload)})
		if !ours || (r == nil) != (c.state == "") || r != nil && r.State != c.state {
			t.Errorf("%s %s %s: %+v", c.program, c.event, c.payload, r)
		}
	}
	if _, ours := HookReport("claude", &Hook{Event: "Stop"}); ours {
		t.Error("接管了 Claude Code 自己的钩子")
	}
}

// The script and Amp's plugin tell Alcove the state and no more, and print
// what each program takes.
func TestStatusHookScripts(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node unavailable")
	}
	dir, err := os.MkdirTemp("", "alcst")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	got := make(chan *Hook, 8)
	srv, err := Listen(dir, func(h *Hook) { h.Abstain(); got <- h })
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	script := filepath.Join(dir, "hook.cjs")
	put(t, script, HookScript)
	run := func(stdin string, args ...string) string {
		c := exec.Command(node, args...)
		c.Env = append(os.Environ(), "ALCOVE_TERMINAL_SOCKET="+srv.Addr)
		c.Stdin = strings.NewReader(stdin)
		out, err := c.CombinedOutput()
		if err != nil {
			t.Fatal(err, string(out))
		}
		return strings.TrimSpace(string(out))
	}
	in := `{"tool_name":"Execute","tool_input":{"riskLevel":"high","command":"秘密"},"prompt":"秘密"}`
	for _, c := range []struct{ event, quiet, out string }{
		{"status-PreToolUse", "quiet", ""}, {"status-PreToolUse", "", "{}"}, {"status-beforeSubmitPrompt", "", `{"continue":true}`},
	} {
		if out := run(in, script, c.event, c.quiet); out != c.out {
			t.Error(c, out)
		}
		h := <-got
		if h.Event != c.event || h.Field("riskLevel") != "high" || strings.Contains(string(h.Payload), "秘密") {
			t.Error(h.Event, string(h.Payload))
		}
	}
	if runtime.GOOS == "windows" {
		return
	}
	// The plugin with its types taken off, as Amp's runtime does.
	plugin := strings.NewReplacer(": Promise<void>", "", ": string", "", ": void", "", ": any", "", "socket as string", "socket").Replace(ampPlugin)
	put(t, filepath.Join(dir, "amp.mjs"), plugin+`
const on = {}
`)
	put(t, filepath.Join(dir, "main.mjs"), `import plugin from './amp.mjs'
const on = {}
plugin({ on: (name, f) => { on[name] = f } })
on['agent.start']({})
console.log(JSON.stringify(on['tool.call']({})))
on['agent.end']({})
`)
	if out := run("", filepath.Join(dir, "main.mjs")); out != `{"action":"allow"}` {
		t.Error(out)
	}
	for _, want := range []string{"status-AgentStart", "status-ToolCall", "status-AgentEnd"} {
		if h := <-got; h.Event != want {
			t.Error(h.Event, want)
		}
	}
}
