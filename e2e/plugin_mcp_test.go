//go:build e2e

package e2e

// TestPluginMCP checks ADR 0009 phase 3 in Alcove: plugin MCP servers
// (alcove.mcp → ALCOVE_MCP_CONFIG), Node sidecars, and the workspace host
// calls on the sidecar API and on alcove-plugin/1 (Charter protocols,
// "插件 MCP 与宿主调用"), with a signed fixture plugin, real Node and, for
// part B, the real Index.
//
// Ways it can fail, each a step below:
//   - A malformed alcove.mcp (bad name, reserved env, absolute command, no
//     command for this OS) or a node sidecar mixed with per-OS ones installs.
//   - A node sidecar does not start on Alcove's Node, or its handshake fails.
//   - A preview page a sidecar registered is not used, or a click on the
//     file starts the workspace's runtime although the page needs none.
//   - Sidecar host calls: pane.open accepts a non-loopback page; file.open
//     leaves the workspace; preview.register accepts an extension the
//     plugin did not declare; a call without workspaceId is not -32602.
//   - The runtime gets no ALCOVE_MCP_CONFIG, or the file is readable by
//     others, ${package} is not expanded, the command is not Alcove's Node,
//     cwd is not the workspace, or ALCOVE_WORKSPACE_ID/_DIR, the host
//     channel pair or the plugin's own env is missing.
//   - The MCP server cannot reach the host channel, a second process with
//     the same token is refused, file.preview does not open the sidecar's
//     page, or pins.sync from the server is not staged with the next
//     message and pins.clear does not come back to it.
//   - Sidecar pins.sync is not staged, or onClearPins does not reach it.
//   - Index does not run the plugin's tool for the model (end to end).
//   - An unchanged plugin set restarts the runtime.
//   - After uninstall the token still works, or the next runtime still gets
//     ALCOVE_MCP_CONFIG.

import (
	"archive/tar"
	"bufio"
	"compress/gzip"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/e2e/fakeopenai"
	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/sidecar"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/sig"
	alrt "github.com/yiyiSmallti/precinct-alcove/internal/runtime"
)

const mcpPlugin = "@precinct/alcove-e2e-mcp"

// mcpSidecarJS is the fixture's node sidecar: it answers hello, serves a
// preview page, registers it, and forwards POST /do {method, params} to the
// host so the test can drive its host calls. It logs to MCPE2E_SIDECAR_LOG.
const mcpSidecarJS = `import http from 'node:http'
import fs from 'node:fs'
import readline from 'node:readline'
const logFile = process.env.MCPE2E_SIDECAR_LOG
const log = (o) => fs.appendFileSync(logFile, JSON.stringify(o) + '\n')
let next = 0
const pending = new Map()
const send = (m) => process.stdout.write(JSON.stringify({ jsonrpc: '2.0', ...m }) + '\n')
const call = (method, params) => new Promise((resolve) => {
  const id = 'sc-' + (++next)
  pending.set(id, resolve)
  send({ id, method, params })
})
const server = http.createServer((req, res) => {
  if (req.method === 'GET') {
    res.writeHead(200, { 'content-type': 'text/html' })
    res.end('<p>FIXTURE PREVIEW ' + req.url + '</p>')
    return
  }
  let body = ''
  req.on('data', (c) => { body += c })
  req.on('end', async () => {
    const { method, params } = JSON.parse(body)
    const reply = await call(method, params)
    res.writeHead(200, { 'content-type': 'application/json' })
    res.end(JSON.stringify(reply))
  })
})
server.listen(0, '127.0.0.1', () => log({ port: server.address().port }))
const rl = readline.createInterface({ input: process.stdin })
rl.on('line', async (line) => {
  const m = JSON.parse(line)
  if (m.method === undefined && pending.has(m.id)) {
    const resolve = pending.get(m.id)
    pending.delete(m.id)
    resolve(m.error ? { error: m.error } : { result: m.result })
    return
  }
  if (m.method === 'launchHook') {
    send({ id: m.id, result: JSON.parse(fs.readFileSync(process.env.MCPE2E_LAUNCH_HOOK, 'utf8')) })
    return
  }
  if (m.method === 'hello') {
    send({ id: m.id, result: { name: '@precinct/alcove-e2e-mcp', version: '1.0.0', uiContributions: [] } })
    while (!server.address()) await new Promise((r) => setTimeout(r, 10))
    const url = 'http://127.0.0.1:' + server.address().port + '/p?file={path}&ws={workspace}'
    log({ registered: await call('preview.register', { extensions: ['.docx'], url }) })
    return
  }
  if (m.method === 'shutdown') { send({ id: m.id, result: {} }); process.exit(0) }
  if (m.id === undefined) { log({ notification: m.method, params: m.params }); return }
  send({ id: m.id, error: { code: -32601, message: 'unknown ' + m.method } })
})
`

// mcpServerJS is the fixture's MCP server: fixture_env reports what it was
// started with; fixture_host makes one host call on alcove-plugin/1 over a
// connection it keeps, logging notifications to MCPE2E_LOG.
const mcpServerJS = `import net from 'node:net'
import fs from 'node:fs'
import readline from 'node:readline'
const logFile = process.env.MCPE2E_LOG
const log = (o) => fs.appendFileSync(logFile, JSON.stringify(o) + '\n')
const send = (m) => process.stdout.write(JSON.stringify({ jsonrpc: '2.0', ...m }) + '\n')
let host
function connect () {
  if (host) return host
  host = new Promise((resolve, reject) => {
    const sock = net.connect(process.env.ALCOVE_PLUGIN_HOST)
    let buf = ''
    let next = 0
    const pending = new Map()
    const request = (method, params) => new Promise((res) => {
      const id = ++next
      pending.set(id, res)
      sock.write(JSON.stringify({ jsonrpc: '2.0', id, method, params }) + '\n')
    })
    sock.setEncoding('utf8')
    sock.on('data', (chunk) => {
      buf += chunk
      let i
      while ((i = buf.indexOf('\n')) >= 0) {
        const m = JSON.parse(buf.slice(0, i))
        buf = buf.slice(i + 1)
        if (m.method !== undefined) { log({ notification: m.method, params: m.params }); continue }
        const res = pending.get(m.id)
        pending.delete(m.id)
        res(m.error ? { error: m.error } : { result: m.result })
      }
    })
    sock.on('close', () => { log({ closed: true }); for (const res of pending.values()) res({ error: { message: 'closed' } }) })
    sock.on('error', reject)
    sock.on('connect', async () => {
      const hello = await request('host.hello', { protocol: 'alcove-plugin/1', token: process.env.ALCOVE_PLUGIN_HOST_TOKEN, pid: process.pid })
      if (hello.error) { resolve({ request: async () => hello }); return }
      resolve({ request })
    })
  })
  return host
}
const tools = [
  { name: 'fixture_env', description: 'Report the fixture server environment', inputSchema: { type: 'object', properties: {} }, annotations: { readOnlyHint: true } },
  { name: 'fixture_host', description: 'Make one host call', inputSchema: { type: 'object', properties: { method: { type: 'string' }, params: { type: 'object' } }, required: ['method'] } }
]
const rl = readline.createInterface({ input: process.stdin })
rl.on('line', async (line) => {
  const m = JSON.parse(line)
  if (m.id === undefined) return
  if (m.method === 'initialize') return send({ id: m.id, result: { protocolVersion: '2025-06-18', capabilities: { tools: {} }, serverInfo: { name: 'fixture', version: '1.0.0' } } })
  if (m.method === 'tools/list') return send({ id: m.id, result: { tools } })
  if (m.method === 'tools/call' && m.params.name === 'fixture_env') {
    const pick = {}
    for (const k of ['ALCOVE_WORKSPACE_ID', 'ALCOVE_WORKSPACE_DIR', 'ALCOVE_READ_ONLY', 'FIXTURE_ROOT', 'MCPE2E_LOG']) pick[k] = process.env[k] || ''
    pick.hasHost = Boolean(process.env.ALCOVE_PLUGIN_HOST && process.env.ALCOVE_PLUGIN_HOST_TOKEN)
    pick.cwd = process.cwd()
    return send({ id: m.id, result: { content: [{ type: 'text', text: 'FIXTURE-ENV ' + JSON.stringify(pick) }] } })
  }
  if (m.method === 'tools/call' && m.params.name === 'fixture_host') {
    let reply
    try {
      reply = await (await connect()).request(m.params.arguments.method, m.params.arguments.params || {})
    } catch (err) {
      reply = { error: { message: String(err) } }
    }
    return send({ id: m.id, result: { content: [{ type: 'text', text: JSON.stringify(reply) }] } })
  }
  send({ id: m.id, error: { code: -32601, message: 'unknown ' + m.method } })
})
`

type mcpArchive struct {
	alcove map[string]any // merged over the defaults; a nil value deletes
}

func mcpPack(t *testing.T, work string, key ed25519.PrivateKey, logPath string, opts mcpArchive) string {
	t.Helper()
	alcove := map[string]any{
		"protocol": 1, "host": ">=0.1.0", "title": "MCP E2E", "capabilities": []string{},
		"profiles": []string{"personal"}, "previews": []string{".docx"},
		"sidecar": map[string]string{"node": "lib/sidecar.mjs"},
		"mcp": map[string]any{"tools": map[string]any{
			"command": "node", "args": []string{"${package}/lib/mcp.mjs"},
			"env": map[string]string{"FIXTURE_ROOT": "${package}", "MCPE2E_LOG": logPath},
		}},
	}
	for k, v := range opts.alcove {
		if v == nil {
			delete(alcove, k)
		} else {
			alcove[k] = v
		}
	}
	manifest, err := json.Marshal(map[string]any{"name": mcpPlugin, "version": "1.0.0", "alcove": alcove})
	standaloneStoreMust(t, err)
	f, err := os.CreateTemp(work, "mcp-*.tgz")
	standaloneStoreMust(t, err)
	gz := gzip.NewWriter(f)
	tw := tar.NewWriter(gz)
	for _, file := range []struct {
		name string
		body string
	}{{"package.json", string(manifest)}, {"lib/sidecar.mjs", mcpSidecarJS}, {"lib/mcp.mjs", mcpServerJS}} {
		standaloneStoreMust(t, tw.WriteHeader(&tar.Header{Name: "package/" + file.name, Mode: 0o644, Size: int64(len(file.body)), Typeflag: tar.TypeReg}))
		_, err := io.WriteString(tw, file.body)
		standaloneStoreMust(t, err)
	}
	standaloneStoreMust(t, tw.Close())
	standaloneStoreMust(t, gz.Close())
	standaloneStoreMust(t, f.Close())
	signature, err := sig.Sign(f.Name(), key)
	standaloneStoreMust(t, err)
	standaloneStoreMust(t, os.WriteFile(f.Name()+".sig", []byte(signature), 0o600))
	return f.Name()
}

// mcpClient drives one MCP server process the way a runtime would.
type mcpClient struct {
	cmd  *exec.Cmd
	in   io.WriteCloser
	out  *bufio.Scanner
	next int
}

func startMCP(t *testing.T, srv map[string]any) *mcpClient {
	t.Helper()
	var args []string
	for _, a := range srv["args"].([]any) {
		args = append(args, a.(string))
	}
	cmd := exec.Command(srv["command"].(string), args...)
	cmd.Dir = srv["cwd"].(string)
	cmd.Env = os.Environ()
	for k, v := range srv["env"].(map[string]any) {
		cmd.Env = append(cmd.Env, k+"="+v.(string))
	}
	in, err := cmd.StdinPipe()
	standaloneStoreMust(t, err)
	out, err := cmd.StdoutPipe()
	standaloneStoreMust(t, err)
	cmd.Stderr = os.Stderr
	standaloneStoreMust(t, cmd.Start())
	c := &mcpClient{cmd: cmd, in: in, out: bufio.NewScanner(out)}
	c.out.Buffer(make([]byte, 1<<20), 1<<20)
	t.Cleanup(c.close)
	if _, err := c.call("initialize", map[string]any{"protocolVersion": "2025-06-18", "capabilities": map[string]any{}, "clientInfo": map[string]any{"name": "e2e", "version": "1"}}); err != nil {
		t.Fatalf("initialize: %v", err)
	}
	return c
}

func (c *mcpClient) close() {
	c.in.Close()
	c.cmd.Process.Kill()
	c.cmd.Wait()
}

func (c *mcpClient) call(method string, params any) (json.RawMessage, error) {
	c.next++
	frame, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": c.next, "method": method, "params": params})
	if _, err := c.in.Write(append(frame, '\n')); err != nil {
		return nil, err
	}
	for c.out.Scan() {
		var m struct {
			ID     int             `json:"id"`
			Result json.RawMessage `json:"result"`
			Error  *struct{ Message string }
		}
		if json.Unmarshal(c.out.Bytes(), &m) != nil || m.ID != c.next {
			continue
		}
		if m.Error != nil {
			return nil, errors.New(m.Error.Message)
		}
		return m.Result, nil
	}
	return nil, fmt.Errorf("server closed: %v", c.out.Err())
}

// tool calls a tool and returns its text.
func (c *mcpClient) tool(name string, args any) (string, error) {
	raw, err := c.call("tools/call", map[string]any{"name": name, "arguments": args})
	if err != nil {
		return "", err
	}
	var r struct {
		Content []struct{ Text string }
	}
	json.Unmarshal(raw, &r)
	if len(r.Content) == 0 {
		return "", errors.New("empty tool result")
	}
	return r.Content[0].Text, nil
}

// hostCall makes one host call through the server's fixture_host tool.
func (c *mcpClient) hostCall(method string, params any) (map[string]any, error) {
	text, err := c.tool("fixture_host", map[string]any{"method": method, "params": params})
	if err != nil {
		return nil, err
	}
	var reply struct {
		Result map[string]any
		Error  *struct {
			Code    int
			Message string
		}
	}
	if err := json.Unmarshal([]byte(text), &reply); err != nil {
		return nil, fmt.Errorf("%s: %w", text, err)
	}
	if reply.Error != nil {
		return nil, fmt.Errorf("host error %d: %s", reply.Error.Code, reply.Error.Message)
	}
	return reply.Result, nil
}

func readLog(path string) []map[string]any {
	raw, _ := os.ReadFile(path)
	var out []map[string]any
	for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		var m map[string]any
		if json.Unmarshal([]byte(line), &m) == nil {
			out = append(out, m)
		}
	}
	return out
}

func waitLog(path string, match func(map[string]any) bool) (map[string]any, error) {
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		for _, m := range readLog(path) {
			if match(m) {
				return m, nil
			}
		}
		time.Sleep(50 * time.Millisecond)
	}
	return nil, fmt.Errorf("no matching line in %s: %v", filepath.Base(path), readLog(path))
}

func okResult(m map[string]any, err error) error {
	if err != nil {
		return err
	}
	if m["ok"] != true {
		return fmt.Errorf("not ok: %v", m)
	}
	return nil
}

func notOK(m map[string]any, err error) error {
	if err != nil {
		return err
	}
	if m["ok"] != false || m["reason"] == "" {
		return fmt.Errorf("expected ok:false with a reason, got %v", m)
	}
	return nil
}

func mcpHostCall(sidecarURL, method string, params map[string]any) (map[string]any, error) {
	body, _ := json.Marshal(map[string]any{"method": method, "params": params})
	resp, err := http.Post(sidecarURL+"/do", "application/json", strings.NewReader(string(body)))
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	var reply struct {
		Result map[string]any
		Error  *struct {
			Code    int
			Message string
		}
	}
	if err := json.NewDecoder(resp.Body).Decode(&reply); err != nil {
		return nil, err
	}
	if reply.Error != nil {
		return nil, fmt.Errorf("host error %d: %s", reply.Error.Code, reply.Error.Message)
	}
	return reply.Result, nil
}

func TestPluginMCP(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the fixture uses Unix sockets through Node; Windows named pipes are covered by hostipc")
	}
	node := os.Getenv("ALCOVE_E2E_NODE")
	if node == "" {
		t.Skip("set ALCOVE_E2E_NODE (and ALCOVE_E2E_INDEX_BIN, ALCOVE_RUNTIME_MODULES for part B)")
	}
	r := &report{t: t, title: "插件 MCP 与宿主调用（ADR 0009 第 3 期）", file: "plugin-mcp.md"}
	defer r.write(fmt.Sprintf("%s/%s · %s\n\n复现：设置 ALCOVE_E2E_NODE（B 部分另需 ALCOVE_E2E_INDEX_BIN、ALCOVE_RUNTIME_MODULES），运行 `go test -tags e2e ./e2e -run '^TestPluginMCP$' -count=1 -v`。", runtime.GOOS, runtime.GOARCH, time.Now().UTC().Format(time.RFC3339)))

	pub, key, _ := ed25519.GenerateKey(nil)
	ctx := standaloneStoreContext(t)
	work := shortTemp(t)
	cfg, _ := standaloneStoreConfig(t, work, pub)
	cfg.Node = node
	pane := &fakePane{}
	cfg.Pane = pane
	cfg.PreviewWait = 10 * time.Second
	sidecarLog, mcpLog := filepath.Join(work, "sidecar.log"), filepath.Join(work, "mcp.log")
	t.Setenv("MCPE2E_SIDECAR_LOG", sidecarLog)
	index, modules := os.Getenv("ALCOVE_E2E_INDEX_BIN"), os.Getenv("ALCOVE_RUNTIME_MODULES")
	cfg.IndexBin, cfg.RuntimeModules = index, modules
	a, _ := standaloneStoreStart(t, ctx, cfg)

	// ---------- A: manifest, node sidecar, sidecar host calls ----------
	var err error
	for _, bad := range []struct {
		name string
		mod  map[string]any
	}{
		{"server name", map[string]any{"mcp": map[string]any{"Tools!": map[string]any{"command": "node"}}}},
		{"reserved env", map[string]any{"mcp": map[string]any{"tools": map[string]any{"command": "node", "env": map[string]string{"ALCOVE_READ_ONLY": "0"}}}}},
		{"absolute command", map[string]any{"mcp": map[string]any{"tools": map[string]any{"command": "/usr/bin/env"}}}},
		{"no command for this OS", map[string]any{"mcp": map[string]any{"tools": map[string]any{"command": map[string]string{"plan9": "bin/x"}}}}},
		{"node sidecar mixed with per-OS", map[string]any{"sidecar": map[string]string{"node": "lib/sidecar.mjs", runtime.GOOS: "bin/x"}}},
	} {
		plan, perr := a.PreparePlugin(ctx, mcpPack(t, work, key, mcpLog, mcpArchive{alcove: bad.mod}))
		if perr == nil && plan.OK() {
			err = errors.Join(err, fmt.Errorf("%s accepted", bad.name))
		}
	}
	r.step("不合格的 alcove.mcp 与混用的 node 边车在安装前被拒", err, "")

	plan, err := a.PreparePlugin(ctx, mcpPack(t, work, key, mcpLog, mcpArchive{}))
	standaloneStoreMust(t, err)
	if !plan.OK() {
		t.Fatalf("fixture rejected: %+v", plan.Problems)
	}
	rec, err := a.InstallPlugin(ctx, plan)
	standaloneStoreMust(t, err)
	_, err = waitLog(sidecarLog, func(m map[string]any) bool {
		reg, _ := m["registered"].(map[string]any)
		res, _ := reg["result"].(map[string]any)
		return res["ok"] == true
	})
	if st, _ := a.Sidecars.Status(mcpPlugin); err == nil && st.State != sidecar.Running {
		err = fmt.Errorf("sidecar %s", st.State)
	}
	r.step("node 边车用 Alcove 的 Node 跑起来，握手后登记 .docx 预览", err, "")
	if err != nil {
		t.FailNow()
	}
	portLine, err := waitLog(sidecarLog, func(m map[string]any) bool { return m["port"] != nil })
	standaloneStoreMust(t, err)
	sidecarURL := fmt.Sprintf("http://127.0.0.1:%v", portLine["port"])
	do := func(method string, params map[string]any) (map[string]any, error) {
		return mcpHostCall(sidecarURL, method, params)
	}

	wsDir := filepath.Join(work, "workspace")
	standaloneStoreMust(t, os.MkdirAll(filepath.Join(wsDir, "docs"), 0o700))
	standaloneStoreMust(t, os.WriteFile(filepath.Join(wsDir, "docs", "a.docx"), []byte("docx"), 0o600))
	standaloneStoreMust(t, os.WriteFile(filepath.Join(wsDir, "notes.txt"), []byte("notes"), 0o600))
	ws, err := a.CreateWorkspace(ctx, "MCP E2E", wsDir)
	standaloneStoreMust(t, err)

	addr, err := a.OpenPreview(ctx, ws.ID, filepath.Join(wsDir, "docs", "a.docx"))
	if err == nil && (!strings.HasPrefix(addr, sidecarURL+"/p?file=") || !strings.Contains(addr, "a.docx") || !strings.HasSuffix(addr, "&ws="+ws.ID)) {
		err = fmt.Errorf("address %s", addr)
	}
	if err == nil && len(a.Runtimes.Keys()) != 0 {
		err = fmt.Errorf("a runtime started: %v", a.Runtimes.Keys())
	}
	r.step("点开 .docx 直接用边车登记的预览页（{path} 与 {workspace} 已填），不拉起工作区运行时", err, addr)

	err = errors.Join(
		okResult(do("pane.open", map[string]any{"workspaceId": ws.ID, "url": sidecarURL + "/p?file=x"})),
		notOK(do("pane.open", map[string]any{"workspaceId": ws.ID, "url": "https://example.com/"})),
		okResult(do("file.open", map[string]any{"workspaceId": ws.ID, "path": "notes.txt"})),
		notOK(do("file.open", map[string]any{"workspaceId": ws.ID, "path": "../sidecar.log"})),
		notOK(do("preview.register", map[string]any{"extensions": []string{".xlsx"}, "url": sidecarURL + "/p?file={path}"})),
	)
	if _, derr := do("pane.open", map[string]any{"url": sidecarURL}); derr == nil || !strings.Contains(derr.Error(), "-32602") {
		err = errors.Join(err, fmt.Errorf("pane.open without workspaceId: %v", derr))
	}
	pane.mu.Lock()
	if len(pane.opens) != 1 || pane.opens[0][0] != ws.ID || len(pane.files) != 1 || !strings.HasSuffix(pane.files[0], "notes.txt") {
		err = errors.Join(err, fmt.Errorf("pane saw opens %v files %v", pane.opens, pane.files))
	}
	pane.mu.Unlock()
	r.step("边车宿主调用：pane.open 只收本机页面，file.open 不出工作区，preview.register 只收本插件声明的扩展名，缺 workspaceId 回 -32602", err, "")

	err = okResult(do("pins.sync", map[string]any{"workspaceId": ws.ID, "rev": 1, "items": []map[string]any{{"id": "p1", "path": filepath.Join(wsDir, "docs", "a.docx"), "where": "[p3]", "quote": "SIDECAR-PIN"}}}))
	if err == nil {
		prefix, n, commit, _ := a.StageWorkspacePins(ws.ID)
		if n != 1 || !strings.Contains(prefix, "SIDECAR-PIN") {
			err = fmt.Errorf("staged %d: %s", n, prefix)
		} else {
			commit()
			_, err = waitLog(sidecarLog, func(m map[string]any) bool { return m["notification"] == "onClearPins" })
		}
	}
	r.step("边车 pins.sync 的标注随下一条消息发出，onClearPins 回到边车", err, "")

	// The preview changes v1 to v2 during the first prompt, then back to v1
	// during the second. Only a successful second prompt supersedes v1.
	rev := 1
	checkRevert := func(id string, send bool) error {
		syncPin := func(note string) error {
			rev++
			items := []map[string]string{{"id": id, "path": "docs/a.docx", "where": "[p3]", "note": note}}
			return okResult(do("pins.sync", map[string]any{"workspaceId": ws.ID, "rev": rev, "items": items}))
		}
		if err := syncPin("v1"); err != nil {
			return err
		}
		for _, edit := range []struct {
			from, to string
			deliver  bool
		}{{"v1", "v2", true}, {"v2", "v1", send}} {
			prefix, n, commit, abort := a.StageWorkspacePins(ws.ID)
			if n != 1 || !strings.Contains(prefix, edit.from) {
				abort()
				return fmt.Errorf("want %s, staged %d: %s", edit.from, n, prefix)
			}
			if err := syncPin(edit.to); err != nil {
				abort()
				return err
			}
			if edit.deliver {
				commit()
			} else {
				abort()
			}
		}
		if send {
			if prefix, n := a.TakeWorkspacePins(ws.ID); n != 1 || !strings.Contains(prefix, "v1") {
				return fmt.Errorf("want reverted v1, staged %d: %s", n, prefix)
			}
		}
		if prefix, n := a.TakeWorkspacePins(ws.ID); n != 0 {
			return fmt.Errorf("unexpected duplicate: %s", prefix)
		}
		return nil
	}
	r.step("发送时改回原批注，第二次发送成功后原文随下一条消息发出一次", checkRevert("p2", true), "")
	r.step("发送时改回原批注，第二次发送失败后不重复投递原文", checkRevert("p3", false), "")

	// ---------- B: ALCOVE_MCP_CONFIG and alcove-plugin/1, with Index ----------
	if index == "" || modules == "" {
		r.skip("B 部分（运行时配置、宿主通道、Index 调插件工具、卸载）", "set ALCOVE_E2E_INDEX_BIN and ALCOVE_RUNTIME_MODULES")
		return
	}
	model, err := fakeopenai.Start()
	standaloneStoreMust(t, err)
	defer model.Close()
	model.Turn = func(msgs []fakeopenai.Message) *fakeopenai.ToolCall {
		// Call the tool once after the prompt; answer in text once its
		// result is in. A runtime may add reminder messages of its own.
		asked := false
		for _, m := range msgs {
			switch {
			case m.Role == "user" && slices.ContainsFunc(m.Texts, func(s string) bool { return strings.Contains(s, "MCP-CHAIN") }):
				asked = true
			case m.Role == "tool" && asked:
				return nil
			}
		}
		if asked {
			return &fakeopenai.ToolCall{Name: "fixture_env", Args: map[string]any{}}
		}
		return nil
	}
	cred, err := a.Creds.AddCustom("mcp fixture", model.URL+"/v1", "openai-completions", "e2e-local-fixture", "e2e-chat-model")
	standaloneStoreMust(t, err)
	settings, err := a.Settings()
	if !errors.Is(err, os.ErrNotExist) {
		standaloneStoreMust(t, err)
	}
	settings.DefaultCredential = cred.ID
	standaloneStoreMust(t, a.SaveSettings(settings))

	proc, err := a.OpenWorkspaceRuntime(ctx, ws.ID, alrt.KindIndex)
	standaloneStoreMust(t, err)
	var cfgPath string
	for _, kv := range proc.Spec.Env {
		if v, ok := strings.CutPrefix(kv, app.MCPConfigEnv+"="); ok {
			cfgPath = v
		}
	}
	var server map[string]any
	err = func() error {
		if cfgPath == "" {
			return errors.New("no ALCOVE_MCP_CONFIG in the runtime's environment")
		}
		fi, err := os.Stat(cfgPath)
		if err != nil {
			return err
		}
		if fi.Mode().Perm() != 0o600 {
			return fmt.Errorf("mode %v", fi.Mode().Perm())
		}
		raw, err := os.ReadFile(cfgPath)
		if err != nil {
			return err
		}
		var file struct{ McpServers map[string]map[string]any }
		if err := json.Unmarshal(raw, &file); err != nil {
			return err
		}
		server = file.McpServers["alcove-e2e-mcp-tools"]
		if server == nil {
			return fmt.Errorf("no server alcove-e2e-mcp-tools in %s", raw)
		}
		env, _ := server["env"].(map[string]any)
		args, _ := server["args"].([]any)
		switch {
		case server["plugin"] != mcpPlugin, server["command"] != node, server["cwd"] != wsDir:
			return fmt.Errorf("server %v", server)
		case len(args) != 1 || args[0] != filepath.Join(rec.StoreDir, "lib", "mcp.mjs"):
			return fmt.Errorf("args %v (store %s)", args, rec.StoreDir)
		case env["FIXTURE_ROOT"] != rec.StoreDir, env["MCPE2E_LOG"] != mcpLog:
			return fmt.Errorf("plugin env %v", env)
		case env["ALCOVE_WORKSPACE_ID"] != ws.ID, env["ALCOVE_WORKSPACE_DIR"] != wsDir, env["ALCOVE_NODE"] != node:
			return fmt.Errorf("workspace env %v", env)
		case env["ALCOVE_PLUGIN_HOST"] == nil || env["ALCOVE_PLUGIN_HOST_TOKEN"] == nil || env["ALCOVE_READ_ONLY"] != nil:
			return fmt.Errorf("host channel env %v", env)
		}
		return nil
	}()
	r.step("运行时拿到 ALCOVE_MCP_CONFIG：0600，${package} 已展开，命令是 Alcove 的 Node，cwd 与工作区变量、宿主通道、插件自己的 env 都在", err, cfgPath)
	if err != nil {
		t.FailNow()
	}

	first, second := startMCP(t, server), startMCP(t, server)
	pane.mu.Lock()
	opensBefore := len(pane.opens)
	pane.mu.Unlock()
	err = errors.Join(
		okResult(first.hostCall("file.preview", map[string]any{"path": "docs/a.docx"})),
		okResult(second.hostCall("file.open", map[string]any{"path": "notes.txt"})),
		notOK(first.hostCall("file.preview", map[string]any{"path": "notes.txt"})),
	)
	pane.mu.Lock()
	if len(pane.opens) != opensBefore+1 || !strings.HasPrefix(pane.opens[len(pane.opens)-1][1], sidecarURL+"/p?file=") {
		err = errors.Join(err, fmt.Errorf("pane opens %v", pane.opens))
	}
	pane.mu.Unlock()
	r.step("两个 MCP 服务器进程用同一令牌连上 alcove-plugin/1；file.preview 在窗格打开边车的预览页，没有预览的文件回 ok:false", err, "")

	err = okResult(first.hostCall("pins.sync", map[string]any{"rev": 1, "items": []map[string]any{{"id": "m1", "path": "docs/a.docx", "where": "[t1]", "quote": "MCP-PIN"}}}))
	if err == nil {
		prefix, n, commit, _ := a.StageWorkspacePins(ws.ID)
		if n != 1 || !strings.Contains(prefix, "MCP-PIN") {
			err = fmt.Errorf("staged %d: %s", n, prefix)
		} else {
			commit()
			_, err = waitLog(mcpLog, func(m map[string]any) bool { return m["notification"] == "pins.clear" })
		}
	}
	r.step("MCP 服务器经宿主通道 pins.sync，标注随下一条消息发出，pins.clear 回到它的连接", err, "")

	const session = "chat-mcp"
	_, err = proc.PromptText(ctx, session, "MCP-CHAIN please")
	if err == nil {
		err = proc.Wait(ctx, session)
	}
	if err == nil {
		bodies := model.Bodies()
		found := false
		for _, b := range bodies {
			if strings.Contains(b, "FIXTURE-ENV") && strings.Contains(b, ws.ID) && strings.Contains(b, "fixture_host") {
				found = true
			}
		}
		if !found {
			err = fmt.Errorf("the model never saw the tool's result (%d requests, tool offered: %v): %s", len(bodies), strings.Contains(bodies[0], "fixture_env"), bodies[len(bodies)-1][max(0, len(bodies[len(bodies)-1])-1500):])
		}
	}
	r.step("Index 把插件的 MCP 工具交给模型，模型调用后工具结果回到下一次请求", err, "")

	again, err := a.OpenWorkspaceRuntime(ctx, ws.ID, alrt.KindIndex)
	if err == nil && again.ID != proc.ID {
		err = fmt.Errorf("runtime restarted although the plugins did not change")
	}
	r.step("插件不变时再开工作区沿用原运行时", err, "")

	standaloneStoreMust(t, a.UninstallPlugin(ctx, mcpPlugin))
	_, err = waitLog(mcpLog, func(m map[string]any) bool { return m["closed"] == true })
	if err == nil {
		third := startMCP(t, server)
		if _, herr := third.hostCall("file.open", map[string]any{"path": "notes.txt"}); herr == nil || !strings.Contains(herr.Error(), "-32012") {
			err = fmt.Errorf("token after uninstall: %v", herr)
		}
	}
	if err == nil {
		proc.Stop(0)
		next, lerr := a.OpenWorkspaceRuntime(ctx, ws.ID, alrt.KindIndex)
		if lerr != nil {
			err = lerr
		} else {
			for _, kv := range next.Spec.Env {
				cfgPath, ok := strings.CutPrefix(kv, app.MCPConfigEnv+"=")
				if !ok {
					continue
				}
				raw, rerr := os.ReadFile(cfgPath)
				if rerr != nil {
					err = rerr
					break
				}
				var file struct{ McpServers map[string]map[string]any }
				if jerr := json.Unmarshal(raw, &file); jerr != nil {
					err = jerr
					break
				}
				for name, srv := range file.McpServers {
					if name == "alcove-e2e-mcp-tools" || srv["plugin"] == mcpPlugin {
						err = fmt.Errorf("the runtime after uninstall still gets the plugin's MCP server %s", name)
					}
				}
			}
		}
	}
	r.step("卸载后宿主通道断开、令牌作废，下一个运行时不再拿到已卸载插件的 MCP 服务", err, "")
}
