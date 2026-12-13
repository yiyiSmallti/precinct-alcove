package app

// The skills and MCP management, at the app's own seams: what a runtime is
// handed (RuntimeCommands, pluginMCPConfig) after a change made on the
// pages. The window's own end of it is skills_mcp_e2e_test.go in shell.

import (
	"archive/zip"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yiyiSmallti/precinct-alcove/internal/runtime"
	"github.com/yiyiSmallti/precinct-alcove/internal/termsess"
)

// newSkillsApp is an App whose deletions go to its own folder, so a test
// never touches the user's trash.
func newSkillsApp(t *testing.T) *App {
	t.Helper()
	old := systemTrashRoots
	systemTrashRoots = func() []string { return nil }
	t.Cleanup(func() { systemTrashRoots = old })
	a, err := New(Config{DataDir: t.TempDir(), Secrets: &memSecrets{m: map[string][]byte{}}, MeshListenAddr: "-"})
	if err != nil {
		t.Fatal(err)
	}
	return a
}

// commandNames are the skill commands a runtime of wsID is given.
func commandNames(a *App, wsID string) []string {
	var out []string
	for _, c := range a.RuntimeCommands(wsID, "", runtime.KindIndex) {
		out = append(out, c.Name)
	}
	return out
}

func containsName(names []string, name string) bool {
	for _, n := range names {
		if n == name {
			return true
		}
	}
	return false
}

// A skill made on the page is a `/name` of the next turn, and one turned off
// is not.
func TestSkillCreateAndTurnOff(t *testing.T) {
	a := newSkillsApp(t)
	dir := t.TempDir()
	w, err := a.Workspaces.Create("项目", dir)
	if err != nil {
		t.Fatal(err)
	}
	skillDir, err := a.CreateSkill(SkillWorkspace, w.ID, "quarter-report", "把 data/ 下的报表汇总成季度报告")
	if err != nil {
		t.Fatal(err)
	}
	if want := realPath(t, filepath.Join(dir, ".agents", "skills", "quarter-report")); realPath(t, skillDir) != want {
		t.Fatalf("skill at %q, want %q", skillDir, want)
	}
	if !fileExists(filepath.Join(skillDir, "SKILL.md")) {
		t.Fatal("no SKILL.md written")
	}
	list, err := a.Skills(w.ID)
	if err != nil {
		t.Fatal(err)
	}
	var found *Skill
	for i := range list {
		if list[i].Name == "quarter-report" {
			found = &list[i]
		}
	}
	if found == nil {
		t.Fatalf("not listed: %+v", list)
	}
	if !found.Enabled || found.Scope != SkillWorkspace || found.Description == "" {
		t.Fatalf("listed as %+v", *found)
	}
	if len(found.Problems) > 0 {
		t.Errorf("a new skill has problems: %v", found.Problems)
	}
	if !containsName(commandNames(a, w.ID), "quarter-report") {
		t.Fatalf("not in the runtime's skills: %v", commandNames(a, w.ID))
	}

	// Turned off: out of the runtime's skill roots, still listed.
	if err := a.SetSkillEnabled(SkillWorkspace, "", skillDir, "quarter-report", false); err != nil {
		t.Fatal(err)
	}
	if containsName(commandNames(a, w.ID), "quarter-report") {
		t.Fatalf("a skill turned off is still a runtime skill: %v", commandNames(a, w.ID))
	}
	if !dirExists(filepath.Join(dir, ".agents", "skills", disabledDir, "quarter-report")) {
		t.Fatal("the folder did not move into .disabled")
	}
	list, err = a.Skills(w.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, sk := range list {
		if sk.Name == "quarter-report" && sk.Enabled {
			t.Fatal("turned off, but listed as on")
		}
	}

	// Back on: a runtime skill again.
	if err := a.SetSkillEnabled(SkillWorkspace, "", filepath.Join(dir, ".agents", "skills", disabledDir, "quarter-report"), "quarter-report", true); err != nil {
		t.Fatal(err)
	}
	if !containsName(commandNames(a, w.ID), "quarter-report") {
		t.Fatal("not back after turning it on")
	}

	// Deleted: gone from the list and from its root.
	if err := a.DeleteSkill(SkillWorkspace, "", skillDir); err != nil {
		t.Fatal(err)
	}
	if containsName(commandNames(a, w.ID), "quarter-report") {
		t.Fatal("deleted, but still a runtime skill")
	}
	if _, err := os.Stat(skillDir); !os.IsNotExist(err) {
		t.Fatalf("the folder is still there: %v", err)
	}
}

// A personal skill is the personal context's, and only a personal
// workspace's runtimes get it.
func TestSkillPersonal(t *testing.T) {
	a := newSkillsApp(t)
	personal, err := a.CreateSkill(SkillPersonal, "", "weekly-review", "每周复盘")
	if err != nil {
		t.Fatal(err)
	}
	if want := realPath(t, filepath.Join(a.Layout.PersonalHome(), "skills", "weekly-review")); realPath(t, personal) != want {
		t.Fatalf("skill at %q, want %q", personal, want)
	}
	own := t.TempDir()
	w, err := a.Workspaces.Create("个人项目", own)
	if err != nil {
		t.Fatal(err)
	}
	if !containsName(commandNames(a, w.ID), "weekly-review") {
		t.Fatalf("a personal workspace's runtime has no personal skill: %v", commandNames(a, w.ID))
	}
	list, err := a.Skills(w.ID)
	if err != nil {
		t.Fatal(err)
	}
	scopes := map[string]bool{}
	for _, sk := range list {
		scopes[sk.Scope] = true
	}
	if !scopes[SkillPersonal] {
		t.Fatalf("personal skills not listed: %+v", list)
	}
}

// Importing a folder or a .zip takes the skill's own name, and a name taken
// is refused rather than overwritten.
func TestSkillImport(t *testing.T) {
	a := newSkillsApp(t)
	dir := t.TempDir()
	w, err := a.Workspaces.Create("项目", dir)
	if err != nil {
		t.Fatal(err)
	}
	src := filepath.Join(t.TempDir(), "some-folder")
	if err := os.MkdirAll(filepath.Join(src, "scripts"), 0o755); err != nil {
		t.Fatal(err)
	}
	body := "---\nname: summarize-invoices\ndescription: 把发票整理成表\n---\n\n# 发票\n"
	if err := os.WriteFile(filepath.Join(src, "SKILL.md"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, "scripts", "run.sh"), []byte("echo hi\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	got, err := a.ImportSkill(SkillWorkspace, w.ID, src)
	if err != nil {
		t.Fatal(err)
	}
	if want := realPath(t, filepath.Join(dir, ".agents", "skills", "summarize-invoices")); realPath(t, got) != want {
		t.Fatalf("imported to %q, want %q", got, want)
	}
	if !fileExists(filepath.Join(got, "scripts", "run.sh")) {
		t.Fatal("the skill's files did not come along")
	}
	if _, err := a.ImportSkill(SkillWorkspace, w.ID, src); err != ErrSkillTaken {
		t.Fatalf("importing the same skill again: %v", err)
	}

	// A .zip of a folder with a SKILL.md inside.
	tgz := filepath.Join(t.TempDir(), "skill.zip")
	f, err := os.Create(tgz)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(f)
	wIn, err := zw.Create("notes-zip/SKILL.md")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := wIn.Write([]byte("---\nname: notes\ndescription: 记笔记\n---\n\n# 记笔记\n")); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	got, err = a.ImportSkill(SkillWorkspace, w.ID, tgz)
	if err != nil {
		t.Fatal(err)
	}
	if want := realPath(t, filepath.Join(dir, ".agents", "skills", "notes")); realPath(t, got) != want {
		t.Fatalf("zip imported to %q, want %q", got, want)
	}
	if !containsName(commandNames(a, w.ID), "notes") {
		t.Fatalf("an imported skill is not a runtime skill: %v", commandNames(a, w.ID))
	}
}

// A skill whose frontmatter is wrong is listed, with what is wrong.
func TestSkillProblems(t *testing.T) {
	a := newSkillsApp(t)
	dir := t.TempDir()
	w, err := a.Workspaces.Create("项目", dir)
	if err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(dir, ".agents", "skills")
	if err := os.MkdirAll(filepath.Join(root, "Bad_Name"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "Bad_Name", "SKILL.md"), []byte("---\nname: other\n---\n\n# x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	list, err := a.Skills(w.ID)
	if err != nil {
		t.Fatal(err)
	}
	var bad *Skill
	for i := range list {
		if list[i].Name == "Bad_Name" {
			bad = &list[i]
		}
	}
	if bad == nil {
		t.Fatalf("not listed: %+v", list)
	}
	all := strings.Join(bad.Problems, "\n")
	for _, want := range []string{"description", "name"} {
		if !strings.Contains(all, want) {
			t.Errorf("problems do not mention %s: %v", want, bad.Problems)
		}
	}
	if !containsName(commandNames(a, w.ID), "Bad_Name") == false {
		// A name a `/name` cannot hold is not one of the runtime's skills.
		t.Errorf("an unusable name is a runtime skill")
	}
}

// A plugin's skill can be turned off (its package is not ours to change) and
// not deleted: the runtime gets a root that leaves it out.
func TestPluginSkillTurnOff(t *testing.T) {
	a := newSkillsApp(t)
	pkg := filepath.Join(t.TempDir(), "pkg")
	skills := filepath.Join(pkg, "skills")
	for _, name := range []string{"keep-me", "turn-me-off"} {
		if err := os.MkdirAll(filepath.Join(skills, name), 0o755); err != nil {
			t.Fatal(err)
		}
		body := "---\nname: " + name + "\ndescription: 插件带来的\n---\n\n# " + name + "\n"
		if err := os.WriteFile(filepath.Join(skills, name, "SKILL.md"), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	writeInstalled(t, a, map[string]any{
		"@acme/skills": map[string]any{
			"name": "@acme/skills", "version": "1.0.0", "sha256": strings.Repeat("a", 64),
			"targets": []string{"personal"}, "storeDir": pkg, "skillDirs": []string{"skills"},
			"signedBy": -1, "installedAt": "2026-01-01T00:00:00Z",
		},
	})
	off := filepath.Join(skills, "turn-me-off")
	if err := a.SetSkillEnabled(SkillPlugin, "@acme/skills", off, "turn-me-off", false); err != nil {
		t.Fatal(err)
	}
	if err := a.DeleteSkill(SkillPlugin, "@acme/skills", off); err != ErrSkillRead {
		t.Fatalf("deleting a plugin's skill: %v", err)
	}
	dirs, err := a.pluginSkillDirList("personal", false, false)
	if err != nil {
		t.Fatal(err)
	}
	var roots []string
	roots = append(roots, dirs...)
	names := map[string]bool{}
	for _, c := range termsess.RuntimeSkills(roots...) {
		names[c.Name] = true
	}
	if names["turn-me-off"] {
		t.Fatalf("a plugin skill turned off is still in the roots: %+v", names)
	}
	if !names["keep-me"] {
		t.Fatalf("the other skill of the plugin went too: %+v", names)
	}
	if !fileExists(filepath.Join(off, "SKILL.md")) {
		t.Fatal("the plugin's package was changed")
	}
}

// realPath is p with its links resolved: a temporary folder is
// /private/var/... on macOS, and a test's own path is not.
func realPath(t *testing.T, p string) string {
	t.Helper()
	if r, err := filepath.EvalSymlinks(p); err == nil {
		return r
	}
	return p
}

// writeInstalled writes the plugin store's installed.json and the current
// markers its loader needs for a record that has a package directory.
func writeInstalled(t *testing.T, a *App, recs map[string]any) {
	t.Helper()
	b, err := json.Marshal(recs)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(a.Plugins.Dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(a.Plugins.Dir, "installed.json"), b, 0o600); err != nil {
		t.Fatal(err)
	}
	for _, rec := range recs {
		m, _ := rec.(map[string]any)
		name, _ := m["name"].(string)
		if name == "" {
			continue
		}
		dir := filepath.Join(a.Plugins.Dir, filepath.FromSlash(name))
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		raw, err := json.Marshal(m)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "current"), raw, 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

// A server added on the page is in the runtime's configuration, with its
// secret value; the file on disk has no secret, and the page sees a mark.
func TestMCPServerSavedAndMerged(t *testing.T) {
	sec := &memSecrets{m: map[string][]byte{}}
	a, err := New(Config{DataDir: t.TempDir(), Secrets: sec, MeshListenAddr: "-"})
	if err != nil {
		t.Fatal(err)
	}
	w, err := a.Workspaces.Create("项目", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	err = a.SaveMCPServer(MCPServer{
		Name: "github", Type: MCPStdio, Command: "npx",
		Args: []string{"-y", "@modelcontextprotocol/server-github"},
		Env:  []MCPVar{{Key: "GITHUB_PERSONAL_ACCESS_TOKEN", Value: "ghp_secret_value"}, {Key: "LOG_LEVEL", Value: "info"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	// The file keeps the names and what is a secret, never the secret.
	raw, err := os.ReadFile(a.mcpPath())
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "ghp_secret_value") {
		t.Fatalf("the secret is in mcp.json:\n%s", raw)
	}
	if !strings.Contains(string(raw), "GITHUB_PERSONAL_ACCESS_TOKEN") {
		t.Fatalf("the variable's name is not kept:\n%s", raw)
	}
	if got := string(sec.m[mcpSecretKey("", "github", "env", "GITHUB_PERSONAL_ACCESS_TOKEN")]); got != "ghp_secret_value" {
		t.Fatalf("keychain has %q", got)
	}

	// The runtime's configuration has the server and its value.
	path, err := a.pluginMCPConfig(w.Profile, w.Dir, false)
	if err != nil {
		t.Fatal(err)
	}
	if path == "" {
		t.Fatal("no MCP configuration written")
	}
	cfg, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		MCPServers map[string]mcpConfigServer `json:"mcpServers"`
	}
	if err := json.Unmarshal(cfg, &doc); err != nil {
		t.Fatal(err)
	}
	srv, ok := doc.MCPServers["github"]
	if !ok {
		t.Fatalf("not in the configuration: %+v", doc.MCPServers)
	}
	if srv.Command != "npx" || len(srv.Args) != 2 {
		t.Fatalf("configured as %+v", srv)
	}
	if srv.Env["GITHUB_PERSONAL_ACCESS_TOKEN"] != "ghp_secret_value" {
		t.Fatalf("the runtime did not get the secret: %+v", srv.Env)
	}
	if srv.Env["LOG_LEVEL"] != "info" {
		t.Fatalf("a plain value went missing: %+v", srv.Env)
	}

	// The page reads it back masked.
	list, err := a.MCPServers(w.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 || !list[0].Enabled || list[0].Type != MCPStdio {
		t.Fatalf("listed as %+v", list)
	}
	for _, kv := range list[0].Env {
		if kv.Key == "GITHUB_PERSONAL_ACCESS_TOKEN" && (!kv.Secret || kv.Value != "") {
			t.Fatalf("read back as %+v", kv)
		}
	}

	// Turned off for the workspace: out of the configuration, still there.
	if err := a.SetMCPServerEnabled("", "github", w.ID, false); err != nil {
		t.Fatal(err)
	}
	path, err = a.pluginMCPConfig(w.Profile, w.Dir, false)
	if err != nil {
		t.Fatal(err)
	}
	if path != "" {
		cfg, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(cfg), `"github"`) {
			t.Fatalf("a server turned off is still configured:\n%s", cfg)
		}
	}
	list, err = a.MCPServers(w.ID)
	if err != nil {
		t.Fatal(err)
	}
	if list[0].Enabled {
		t.Fatal("turned off, but listed as on")
	}

	// Deleted: gone with its secret.
	if err := a.DeleteMCPServer("github"); err != nil {
		t.Fatal(err)
	}
	if _, err := a.cfg.Secrets.Get(mcpSecretKey("", "github", "env", "GITHUB_PERSONAL_ACCESS_TOKEN")); err == nil {
		t.Fatal("the secret is still in the keychain")
	}
	list, err = a.MCPServers(w.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 0 {
		t.Fatalf("still listed: %+v", list)
	}
}

// An mcpServers document, as another client writes it, goes in as servers.
func TestMCPImportJSON(t *testing.T) {
	a, err := New(Config{DataDir: t.TempDir(), Secrets: &memSecrets{m: map[string][]byte{}}, MeshListenAddr: "-"})
	if err != nil {
		t.Fatal(err)
	}
	doc := `{"mcpServers":{
		"files":{"command":"uvx","args":["mcp-server-filesystem","/tmp"],"env":{"API_TOKEN":"tok_123"}},
		"remote":{"type":"http","url":"https://example.com/mcp","headers":{"Authorization":"Bearer abc"}}
	}}`
	added, err := a.ImportMCPServers(doc)
	if err != nil {
		t.Fatal(err)
	}
	if len(added) != 2 || added[0] != "files" || added[1] != "remote" {
		t.Fatalf("imported %v", added)
	}
	list, err := a.MCPServers("")
	if err != nil {
		t.Fatal(err)
	}
	byName := map[string]MCPServer{}
	for _, v := range list {
		byName[v.Name] = v
	}
	if v := byName["files"]; v.Command != "uvx" || len(v.Args) != 2 {
		t.Fatalf("stdio server as %+v", v)
	}
	if v := byName["remote"]; v.Type != MCPHTTP || v.URL != "https://example.com/mcp" {
		t.Fatalf("http server as %+v", v)
	}
	raw, err := os.ReadFile(a.mcpPath())
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{"tok_123", "Bearer abc"} {
		if strings.Contains(string(raw), secret) {
			t.Fatalf("%q is in mcp.json:\n%s", secret, raw)
		}
	}
}

// A server added on the page is tested by starting it: the tools it lists
// come back, and a server that cannot start says why.
func TestMCPTestConnection(t *testing.T) {
	a, err := New(Config{DataDir: t.TempDir(), Secrets: &memSecrets{m: map[string][]byte{}}, MeshListenAddr: "-"})
	if err != nil {
		t.Fatal(err)
	}
	if err := a.SaveMCPServer(MCPServer{Name: "echo", Type: MCPStdio, Command: os.Args[0],
		Args: []string{"-test.run=TestMCPEchoServerHelper"}, Env: []MCPVar{{Key: "ALCOVE_TEST_MCP_ECHO", Value: "1"}}}); err != nil {
		t.Fatal(err)
	}
	res := a.TestMCPServer(context.Background(), "", "", "echo")
	if !res.OK {
		t.Fatalf("test failed: %+v", res)
	}
	if len(res.Tools) != 2 || res.Tools[0] != "echo" || res.Tools[1] != "shout" {
		t.Fatalf("tools: %v", res.Tools)
	}

	if err := a.SaveMCPServer(MCPServer{Name: "nope", Type: MCPStdio, Command: "alcove-no-such-command-xyz"}); err != nil {
		t.Fatal(err)
	}
	res = a.TestMCPServer(context.Background(), "", "", "nope")
	if res.OK {
		t.Fatal("a missing command tested as working")
	}
	if !strings.Contains(res.Reason, "找不到") {
		t.Fatalf("reason: %q", res.Reason)
	}
}

// TestMCPEchoServerHelper is a minimal MCP server on stdio, run as a child
// process by TestMCPTestConnection: it answers initialize and tools/list and
// then waits to be killed like any server would.
func TestMCPEchoServerHelper(t *testing.T) {
	if os.Getenv("ALCOVE_TEST_MCP_ECHO") != "1" {
		t.Skip("not the helper process")
	}
	serveMCPEcho(os.Stdin, os.Stdout)
	os.Exit(0)
}

func serveMCPEcho(in *os.File, out *os.File) {
	dec := json.NewDecoder(in)
	enc := json.NewEncoder(out)
	for {
		var msg struct {
			ID     *json.RawMessage `json:"id"`
			Method string           `json:"method"`
		}
		if err := dec.Decode(&msg); err != nil {
			return
		}
		if msg.ID == nil {
			continue // a notification
		}
		var result any
		switch msg.Method {
		case "initialize":
			result = map[string]any{"protocolVersion": mcpProtocol, "capabilities": map[string]any{},
				"serverInfo": map[string]string{"name": "echo", "version": "1"}}
		case "tools/list":
			result = map[string]any{"tools": []map[string]any{
				{"name": "echo", "description": "say it back", "inputSchema": map[string]any{"type": "object"}},
				{"name": "shout", "description": "say it loud", "inputSchema": map[string]any{"type": "object"}},
			}}
		default:
			_ = enc.Encode(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": map[string]any{}})
			continue
		}
		if err := enc.Encode(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": result}); err != nil {
			return
		}
	}
}

// A plugin's per-workspace switch applies before building the launch file,
// even when the user has never added a server of their own.
func TestMCPPluginWorkspaceSwitch(t *testing.T) {
	a := newSkillsApp(t)
	a.cfg.Node = "/opt/alcove/node"
	mcpServersOf(t, a) // two plugins, each with a server named "tools"
	first, err := a.Workspaces.Create("first", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	second, err := a.Workspaces.Create("second", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	check := func(profile, dir string, wantPlain bool) {
		t.Helper()
		path, err := a.MCPConfigFor(profile, dir)
		if err != nil {
			t.Fatal(err)
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		var config struct{ MCPServers map[string]mcpConfigServer }
		if err := json.Unmarshal(raw, &config); err != nil {
			t.Fatal(err)
		}
		seen := map[string]bool{}
		for _, srv := range config.MCPServers {
			seen[srv.Plugin] = true
		}
		if seen["@acme/plain"] != wantPlain || !seen["@acme/own"] {
			t.Fatalf("unexpected plugins for %s: %v", profile, seen)
		}
	}
	for _, on := range []bool{false, true} {
		if err := a.SetMCPServerEnabled("@acme/plain", "tools", first.ID, on); err != nil {
			t.Fatal(err)
		}
		check(first.Profile, first.Dir, on)
		check(second.Profile, second.Dir, true)
	}
}
