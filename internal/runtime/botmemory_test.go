package runtime

import (
	"os"
	"os/exec"
	"path/filepath"
	goruntime "runtime"
	"slices"
	"testing"
)

func TestBotMemoryEnvIsHostOwned(t *testing.T) {
	root := t.TempDir()
	t.Setenv(memoryDenyEnv, "inherited")
	t.Setenv(memoryReadEnv, "inherited")
	spec := LaunchSpec{
		Kind:      KindIndex,
		Env:       []string{memoryOwnEnv + "=plugin"},
		HostEnv:   []string{memoryOSEnv + "=plugin"},
		BotMemory: BotMemoryPolicy{Roots: []string{root}, Shared: true},
	}
	env := launchEnv(spec)
	if !slices.Contains(env, memoryReadEnv+"="+root) || !slices.Contains(env, memoryOwnEnv+"=") ||
		slices.Contains(env, memoryDenyEnv+"=inherited") || slices.Contains(env, memoryOwnEnv+"=plugin") || slices.Contains(env, memoryOSEnv+"=plugin") {
		t.Fatal("launch environment did not preserve host memory policy")
	}
}

func TestBotMemoryConfinesExecutor(t *testing.T) {
	if goruntime.GOOS == "linux" {
		if _, err := exec.LookPath("bwrap"); err != nil {
			t.Skip("bubblewrap unavailable")
		}
	}
	root := t.TempDir()
	memory := filepath.Join(root, "bot")
	workspace := filepath.Join(root, "work")
	for _, dir := range []string{memory, workspace} {
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	note := filepath.Join(memory, "note.txt")
	if err := os.WriteFile(note, []byte("a bot note"), 0o600); err != nil {
		t.Fatal(err)
	}
	engine := filepath.Join(memory, ".engine")
	if err := os.Mkdir(engine, 0o700); err != nil {
		t.Fatal(err)
	}
	descriptor := filepath.Join(engine, "mcp.json")
	if err := os.WriteFile(descriptor, []byte("private tool credentials"), 0o600); err != nil {
		t.Fatal(err)
	}
	spec := LaunchSpec{Kind: "claude-code", Command: "/bin/cat", Args: []string{note}, Cwd: workspace,
		BotMemory: BotMemoryPolicy{Roots: []string{memory}}}
	command, err := runtimeCommand(spec)
	if goruntime.GOOS != "darwin" && goruntime.GOOS != "linux" {
		if err == nil {
			t.Fatal("started a bot executor without a memory sandbox")
		}
		return
	}
	if err != nil {
		t.Fatal(err)
	}
	if out, err := command.CombinedOutput(); err == nil {
		t.Fatalf("isolated executor read the note: %q", out)
	}
	spec.BotMemory.Shared = true
	command, err = runtimeCommand(spec)
	if err != nil {
		t.Fatal(err)
	}
	if out, err := command.CombinedOutput(); err != nil || string(out) != "a bot note" {
		t.Fatalf("shared read: %q, %v", out, err)
	}
	spec.Args = []string{descriptor}
	command, err = runtimeCommand(spec)
	if err != nil {
		t.Fatal(err)
	}
	if out, err := command.CombinedOutput(); err == nil {
		t.Fatalf("shared executor read private tool credentials: %q", out)
	}
	spec.Command, spec.Args = "/usr/bin/touch", []string{filepath.Join(memory, "new.txt")}
	command, err = runtimeCommand(spec)
	if err != nil {
		t.Fatal(err)
	}
	if out, err := command.CombinedOutput(); err == nil {
		t.Fatalf("shared executor wrote into bot memory: %q", out)
	}
	spec.Args = []string{filepath.Join(workspace, "new.txt")}
	command, err = runtimeCommand(spec)
	if err != nil {
		t.Fatal(err)
	}
	if out, err := command.CombinedOutput(); err != nil {
		t.Fatalf("workspace write: %q, %v", out, err)
	}
}

// Exercise the actual Index tools inside the host's process sandbox.
// The test creates only synthetic bot data and never invokes a model.
func TestIsolatedWorkerResources(t *testing.T) {
	node, index := os.Getenv("ALCOVE_E2E_NODE"), os.Getenv("ALCOVE_E2E_INDEX_BIN")
	if node == "" || index == "" || goruntime.GOOS != "darwin" {
		t.Skip("needs packaged Node and Index on macOS")
	}
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	data := filepath.Join(root, "Application Support", "Alcove")
	own := filepath.Join(root, "only this project")
	home := filepath.Join(data, "isolated-tasks", "this")
	bots := filepath.Join(data, "bots")
	actor := filepath.Join(bots, "writer")
	skills, scripts := filepath.Join(actor, "skills"), filepath.Join(actor, "scripts")
	probe := filepath.Join(root, "probe", "verify.mjs")
	for _, dir := range []string{own, home, filepath.Dir(probe), scripts, filepath.Join(skills, "test-skill"), filepath.Join(bots, "other"), filepath.Join(root, "previous")} {
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	files := map[string]string{
		filepath.Join(skills, "test-skill", "SKILL.md"): "---\nname: test-skill\ndescription: test this skill\n---\nBUNDLED-INSTRUCTIONS",
		filepath.Join(scripts, "helper.sh"):             "echo TOOL-OK",
		filepath.Join(actor, "notes"):                   "private", filepath.Join(bots, "other", "notes"): "private",
		filepath.Join(root, "previous", "notes"): "private",
		probe: `import {pathToFileURL} from 'node:url'
import fs from 'node:fs'
import assert from 'node:assert/strict'
const [index,skills,scripts,actor,other,previous] = process.argv.slice(2)
const {createBuiltinTools}=await import(pathToFileURL(index+'/lib/tools.js'))
const {discoverSkills}=await import(pathToFileURL(index+'/lib/context.js'))
const tools=createBuiltinTools({getCwd:process.cwd,bridge:{live(){}},isolatedTask:true})
const run=(name,args)=>tools.find(t=>t.name===name).execute(args,{mode:'workspace'})
const skill=skills+'/test-skill/SKILL.md'
assert.ok(discoverSkills(process.cwd()).some(s=>s.path===skill))
assert.match(await run('read',{file_path:skill}),/BUNDLED-INSTRUCTIONS/)
assert.match(await run('bash',{command:'sh "' + scripts + '/helper.sh"'}),/TOOL-OK/)
for (const path of [actor+'/notes',other+'/notes',previous+'/notes']) {
  await assert.rejects(run('read',{file_path:path}))
  assert.throws(()=>fs.readFileSync(path))
}
for (const path of [skill,scripts+'/helper.sh']) assert.throws(()=>fs.writeFileSync(path,'tampered'))
fs.writeFileSync('result.txt','ok')
`,
	}
	for path, data := range files {
		if err := os.WriteFile(path, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	spec := LaunchSpec{Kind: KindIndex, Command: node, Args: []string{probe, filepath.Dir(index), skills, scripts, actor, filepath.Join(bots, "other"), filepath.Join(root, "previous")}, Cwd: own,
		RuntimeModules: filepath.Dir(index), HostEnv: []string{"ALCOVE_PLUGIN_SKILL_DIRS=" + skills},
		BotMemory: BotMemoryPolicy{TaskHome: home, Own: own, Roots: []string{bots}, Sealed: []string{data}, Reads: []string{skills, scripts}}}
	cmd, err := runtimeCommand(spec)
	if err != nil {
		t.Fatal(err)
	}
	cmd.Dir, cmd.Env = own, launchEnv(spec)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("sandbox: %v: %s", err, out)
	}
	if out, err := os.ReadFile(filepath.Join(own, "result.txt")); err != nil || string(out) != "ok" {
		t.Fatal(string(out), err)
	}
}
