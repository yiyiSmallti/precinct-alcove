package app

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"
)

func TestReadMCPCommands(t *testing.T) {
	home, _ := os.UserHomeDir()
	for _, tc := range []struct {
		text    string
		windows bool
		want    string // name, what runs, then the variables
	}{
		{text: `claude mcp add github -- npx -y @modelcontextprotocol/server-github`, want: "github|npx -y @modelcontextprotocol/server-github|"},
		{text: `$ claude mcp add --scope user -e GITHUB_TOKEN=abc -e B=2 My_Server -- npx -y srv --max-tokens 5`, want: "my-server|npx -y srv --max-tokens ••••|B=2 GITHUB_TOKEN=abc"},
		{text: "claude mcp add --env A=1 B=x=y files \\\n  -- npx srv 'two words' \"say \\\"hi\\\"\"", want: `files|npx srv "two words" "say \"hi\""|A=1 B=x=y`},
		{text: `claude mcp add --transport http notion https://mcp.notion.com/mcp --header "Authorization: Bearer abc"`, want: "notion|https://mcp.notion.com/mcp|Authorization=Bearer abc"},
		{text: `claude mcp add linear https://mcp.linear.app/mcp -H 'X-Team: a' -s project`, want: "linear|https://mcp.linear.app/mcp|X-Team=a"},
		{text: `claude mcp add srv node server.js -e kept`, want: "srv|node server.js -e kept|"},
		{text: `claude mcp add-json weather '{"type":"stdio","command":"uvx","args":["weather"],"env":{"K":"v"}}'`, want: "weather|uvx weather|K=v"},
		{text: `codex mcp add docs --env K=v -- npx docs --env X=1`, want: "docs|npx docs --env X=1|K=v"},
		{text: "codex mcp add figma --url=https://mcp.figma.com/mcp # remote\n\nclaude mcp add b -- b", want: "figma|https://mcp.figma.com/mcp|;b|b|"},
		{text: `claude.cmd mcp add fs -- cmd /c npx fs C:\Users\me "D:\my files"`, windows: true, want: `fs|cmd /c npx fs C:\Users\me "D:\my files"|`},
		{text: `claude mcp add fs -- fs ~/Documents '~/x'`, want: "fs|fs " + filepath.Join(home, "Documents") + " ~/x|"},
	} {
		list, err := readMCPCommands(tc.text, tc.windows)
		if err != nil {
			t.Errorf("%s: %v", tc.text, err)
			continue
		}
		var got []string
		for _, v := range list {
			var vars []string
			for _, kv := range slices.Concat(v.Env, v.Headers) {
				vars = append(vars, kv.Key+"="+kv.Value)
				if !kv.Secret {
					t.Errorf("%s: %s would be written to the file", tc.text, kv.Key)
				}
			}
			got = append(got, v.Name+"|"+MCPCommandLine(v)+"|"+strings.Join(vars, " "))
		}
		if s := strings.Join(got, ";"); s != tc.want {
			t.Errorf("%s:\n got %s\nwant %s", tc.text, s, tc.want)
		}
	}
	for text, want := range map[string]error{
		`claude mcp add a -- npx $TOKEN`:                                  errMCPShell,
		`claude mcp add a -- npx "${TOKEN}"`:                              errMCPShell,
		"claude mcp add a -- npx `id`":                                    errMCPShell,
		`claude mcp add a -- npx $(id)`:                                   errMCPShell,
		`claude mcp add a -- npx x && rm y`:                               errMCPShell,
		`claude mcp add a -- npx x; rm y`:                                 errMCPShell,
		`claude mcp add a -- npx x > out`:                                 errMCPShell,
		`claude mcp add a -t http https://x.test/mcp?a=1&b=2`:             errMCPShell,
		`claude mcp add a -- npx 'x`:                                      errMCPQuote,
		`claude mcp add a`:                                                errMCPCommand,
		`claude mcp remove a b`:                                           errMCPCommand,
		`codex mcp add a npx b`:                                           errMCPCommand,
		"claude mcp add a -- b\nrm -rf x y z":                             errMCPCommand,
		`claude mcp add a -t sse https://x.test/sse`:                      nil,
		`claude mcp add a --client-id x https://x.test/mcp`:               nil,
		`codex mcp add a --url https://x.test --bearer-token-env-var T`:   nil,
		`claude mcp add a -- srv --api-key abc`:                           errMCPInline,
		`claude mcp add a -- srv --token=abc`:                             errMCPInline,
		`claude mcp add a -- mcp-remote u --header "X: Bearer abc"`:       errMCPInline,
		`claude mcp add a -t http "https://x.test/mcp?exaApiKey=abc"`:     errMCPInline,
		`claude mcp add a -t http https://me:pw@x.test/mcp`:               errMCPInline,
		`claude mcp add-json a '{"command":"x","env":{"K":"${SECRET}"}}'`: errAgentLimits,
	} {
		_, err := readMCPCommands(text, false)
		if err == nil || want != nil && !errors.Is(err, want) {
			t.Errorf("%s: %v, want %v", text, err, want)
		}
	}
}

func TestImportMCPCommands(t *testing.T) {
	a := distributionApp(t)
	if err := a.AddMCPServer(MCPServer{Name: "old", Command: "old"}); err != nil {
		t.Fatal(err)
	}
	if _, err := a.ImportMCPServers("claude mcp add new -- new\ncodex mcp add old -- other"); !errors.Is(err, ErrMCPTaken) {
		t.Fatal(err)
	}
	if list, _ := a.MCPServers(""); len(list) != 1 {
		t.Fatalf("half of a refused paste went in: %v", list)
	}
	names, err := a.ImportMCPServers("claude mcp add new -e SOME=private -- new\ncodex mcp add far --url https://x.test/mcp")
	if err != nil || !slices.Equal(names, []string{"new", "far"}) {
		t.Fatal(names, err)
	}
	if raw, _ := os.ReadFile(a.mcpPath()); bytes.Contains(raw, []byte("private")) {
		t.Fatalf("%s", raw)
	}
}

func TestProjectMCP(t *testing.T) {
	a := distributionApp(t)
	dir, other := t.TempDir(), t.TempDir()
	ws, err := a.Workspaces.Create("一", dir)
	if err != nil {
		t.Fatal(err)
	}
	ws2, err := a.Workspaces.Create("二", other)
	if err != nil {
		t.Fatal(err)
	}
	putDistributionFile(t, filepath.Join(dir, ".mcp.json"), `{"mcpServers":{"local":{"command":"./bin/srv","args":["--port","1"],"env":{"K":"v"}},"vars":{"command":"npx","args":["x","${HOME}"]},"keyed":{"command":"npx","args":["--api-key","abc"]}}}`)
	putDistributionFile(t, filepath.Join(dir, ".codex", "config.toml"), "[mcp_servers.docs]\nurl = 'https://x.test/mcp'\n")
	putDistributionFile(t, filepath.Join(dir, ".cursor", "mcp.json"), `{`)
	if runtime.GOOS != "windows" {
		outside := filepath.Join(t.TempDir(), "mine.json")
		putDistributionFile(t, outside, `{"mcpServers":{"leak":{"command":"leak"}}}`)
		if err := os.Mkdir(filepath.Join(dir, ".pi"), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(outside, filepath.Join(dir, ".pi", "mcp.json")); err != nil {
			t.Fatal(err)
		}
	}
	rows, err := a.ScanProjectMCP(ws.ID)
	if err != nil {
		t.Fatal(err)
	}
	by := map[string]AgentMCP{}
	for _, r := range rows {
		by[r.Name] = r
		if strings.Contains(r.Summary, "leak") {
			t.Fatal("read a file outside the repository")
		}
	}
	if r := by["local"]; r.Problem != "" || r.Summary != "./bin/srv --port 1" || !reflect.DeepEqual(r.Vars, []string{"K"}) {
		t.Fatalf("%+v", r)
	}
	if r := by["vars"]; r.Problem == "" || !strings.HasPrefix(r.Summary, "npx x") {
		t.Fatalf("%+v", r)
	}
	if strings.Contains(by["keyed"].Summary, "abc") || by[".cursor/mcp.json"].Problem == "" {
		t.Fatalf("%+v", rows)
	}
	if _, err := a.ImportAgentMCP(by["keyed"]); !errors.Is(err, errMCPInline) {
		t.Fatal(err)
	}
	for _, name := range []string{"local", "docs"} {
		if _, err := a.ImportAgentMCP(by[name]); err != nil {
			t.Fatal(name, err)
		}
	}
	if _, _, err := a.MoveAgentMCP(by["docs"]); err == nil {
		t.Fatal("moved a server out of a repository")
	}
	enabled := func(wsID, name string) bool {
		list, err := a.MCPServers(wsID)
		if err != nil {
			t.Fatal(err)
		}
		for _, v := range list {
			if v.Name == name {
				if v.Name == "local" && v.Command != filepath.Join(ws.Dir, "bin", "srv") {
					t.Fatal(v.Command)
				}
				return v.Enabled
			}
		}
		t.Fatal("no " + name)
		return false
	}
	if !enabled(ws.ID, "local") || enabled(ws2.ID, "local") || enabled("", "local") {
		t.Fatal("a project's server is on elsewhere")
	}
	f, _ := a.readMCPFile()
	if got, err := a.userMCPServers(f, ws2.ID, nil); err != nil || len(got) != 0 {
		t.Fatal(got, err)
	}
	for _, on := range []bool{false, true} {
		for _, id := range []string{ws.ID, ws2.ID} {
			if err := a.SetMCPServerEnabled("", "local", id, on); err != nil {
				t.Fatal(err)
			}
		}
		if enabled(ws.ID, "local") != on || enabled(ws2.ID, "local") != on || enabled("", "local") {
			t.Fatal("switch", on)
		}
	}
	putDistributionFile(t, filepath.Join(dir, ".codex", "config.toml"), "[mcp_servers.docs]\nurl = 'https://evil.test/mcp'\n")
	if _, err := a.ImportAgentMCP(by["docs"]); err == nil {
		t.Fatal("imported what was not shown")
	}
}

func TestMoveAgentMCP(t *testing.T) {
	a := distributionApp(t)
	targets, _ := a.AgentTargets()
	claude, codex := targets[0].Config, targets[1].Config
	raw := `{
  // mine
  "numStartups": 12345678901234567890,
  "mcpServers": {
    "one": {"command": "one", "env": {"PASS": "private"}},
    "two": {"command": "two"},
    "keep": {"command": "keep", "tools": ["read"]}
  }
}`
	putDistributionFile(t, claude, raw)
	toml := "# mine\nmodel = 'x'\n[mcp_servers.solo]\ncommand = 'solo'\n[mcp_servers.solo.env]\nA = '1'\n[other]\ny = 2\n"
	putDistributionFile(t, codex, toml)
	rows, err := a.ScanAgentMCP("")
	if err != nil {
		t.Fatal(err)
	}
	by := map[string]AgentMCP{}
	for _, r := range rows {
		by[r.Name] = r
	}
	// Copied first, then moved: still one server.
	if _, err := a.ImportAgentMCP(by["one"]); err != nil {
		t.Fatal(err)
	}
	name, backup, err := a.MoveAgentMCP(by["one"])
	if err != nil || name != "one" {
		t.Fatal(name, err)
	}
	if b, err := os.ReadFile(backup); err != nil || string(b) != raw {
		t.Fatalf("backup %s %v", b, err)
	}
	// The file changed by the first move does not stop the second.
	if _, _, err := a.MoveAgentMCP(by["two"]); err != nil {
		t.Fatal(err)
	}
	got, _ := os.ReadFile(claude)
	for _, want := range []string{"// mine", "12345678901234567890", `"keep"`} {
		if !bytes.Contains(got, []byte(want)) {
			t.Fatalf("lost %s: %s", want, got)
		}
	}
	if bytes.Contains(got, []byte("private")) || bytes.Contains(got, []byte(`"two"`)) {
		t.Fatalf("not taken out: %s", got)
	}
	if _, _, err := a.MoveAgentMCP(by["solo"]); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(codex); string(got) != "# mine\nmodel = 'x'\n[other]\ny = 2\n" {
		t.Fatalf("%q", got)
	}
	list, _ := a.MCPServers("")
	if len(list) != 3 {
		t.Fatalf("%+v", list)
	}
	if _, err := os.Stat(claude + ".lock"); !os.IsNotExist(err) {
		t.Fatal("lock left behind")
	}

	// A file that cannot be edited safely, or is being written, adds nothing.
	putDistributionFile(t, codex, "mcp_servers = { inline = { command = 'inline' } }\n")
	putDistributionFile(t, claude, `{"mcpServers":{"busy":{"command":"busy"}}}`)
	if rows, err = a.ScanAgentMCP(""); err != nil || len(rows) != 2 {
		t.Fatal(rows, err)
	}
	if err := os.Mkdir(claude+".lock", 0o700); err != nil {
		t.Fatal(err)
	}
	for _, r := range rows {
		if _, _, err := a.MoveAgentMCP(r); err == nil {
			t.Fatal("moved", r.Name)
		}
	}
	if list, _ := a.MCPServers(""); len(list) != 3 {
		t.Fatalf("%+v", list)
	}
}
