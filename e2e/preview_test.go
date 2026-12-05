//go:build e2e

// End-to-end checks for plugin previews: the alcoveHost service the bridge
// gives other dsh plugins (pane.open, file.open, preview.register), the
// alcove.previews declaration, opening a file through the plugin that
// previews it, and the runtime staying up while the pane shows that page.
// Real dsh, the real bridge, app.App, a fake model and a fake previewing
// plugin (a JS dsh plugin written here, standing in for Quire).
// Writes e2e/report/preview.md.
//
// What can go wrong, each with the step that would catch it:
//
// The service and its three messages
//
//	A1  a plugin loaded before the bridge, or after it, never gets alcoveHost
//	    → "加载顺序" steps: both orders register, and the plugin saw each order
//	A2  without a host to connect to the bridge still provides the service
//	    → "没有宿主时不提供服务"
//	A3  pane.open accepts an address that is not http://127.0.0.1:port/…
//	    → "pane.open 拒绝…" (table of addresses; nothing reaches the pane)
//	A4  pane.open lands in another workspace's pane
//	    → "pane.open 开在发起它的工作区"
//	A5  the user holds the pane and the plugin's page replaces theirs anyway,
//	    or the plugin is not told why not
//	    → "窗格不让开时把原因带回插件"
//	A6  file.open opens a file outside the workspace (.., absolute, a symlink
//	    out), a folder, or a file that is not there
//	    → "file.open 拒绝…"
//	A7  file.open resolves a relative path against the wrong folder
//	    → "file.open 相对路径按工作区解析"
//	A8  preview.register accepts another host, an address without {path}, an
//	    extension no installed plugin declares, or a malformed one
//	    → "preview.register 拒绝…"
//	A9  a refused call throws inside the plugin instead of returning
//	    { ok: false, reason }
//	    → every refusal above is read as { ok, reason }; a throw fails the step
//	A10 these calls put an approval card in front of the user
//	    → "三种调用都不弹审批"
//
// The declaration
//
//	A11 a malformed alcove.previews installs
//	    → "previews 写错时拒绝安装"
//	A12 previews is not kept with the install record
//	    → "装包时记下 previews"
//
// Opening a file
//
//	A14 a file no plugin previews starts the runtime or waits for a preview
//	    → "没有插件声明的类型照旧"
//	A15 a workspace whose profile lacks the plugin (an organisation's) waits
//	    for a preview that cannot come
//	    → "插件不在这个工作区的 profile 里时照旧"
//	A16 with the runtime down, the click does not start it, or returns before
//	    the plugin registered
//	    → "冷启动：拉起运行时，等登记，给出地址"
//	A17 {path} is filled in wrongly: Chinese, spaces, +, #, % or ? unescaped,
//	    or an absolute path
//	    → same step: the plugin's server reads back the relative path
//	A18 a plugin that never registers is waited for forever, the wait counts
//	    from the click instead of from the runtime being ready, or the
//	    fallback gives no reason
//	    → "运行时就绪后限时内没登记就退回" and "运行时早已就绪时立刻退回"
//	A19 the runtime exits during the wait and the click keeps waiting
//	    → "等待中运行时退出：立刻退回"
//	A20 a registration outlives its runtime, and the next click opens a dead
//	    address
//	    → "登记只管到运行时退出"
//	A21 one workspace's registration answers another workspace's click
//	    → the timeout step runs while the first workspace is registered
//	A29 a registration that arrives during the wait is not noticed
//	    → "等待中登记到了：立刻给出地址"
//
// Staying up while the pane shows the preview
//
//	A22 the runtime exits idle although the pane shows the preview
//	    → "窗格显示预览页时不因空闲退出"
//	A23 the hold shares the user's pin: unpinning releases it, or releasing
//	    it unpins
//	    → "和用户的钉住互不影响"
//	A24 the hold is never released after the pane closes or goes elsewhere
//	    → "换到别的页面后照常空闲退出" and "关掉窗格即放开"
//	A25 another workspace's pane, or another 127.0.0.1 page, holds the runtime
//	    → "别的本机页面、别的工作区的窗格不拉住"
//	A26 a page of the runtime before a restart holds the new runtime
//	    → "重启后旧页面不拉住新运行时"
//	A27 switching the model restarts a held runtime (the preview breaks), or
//	    never restarts it once released
//	    → "换模型：拉住时不重启，放开后重启"
//
// The click, in the window (TestPreviewClick drives the real window code
// without a screen; it has no web view, so the page itself never loads)
//
//	B1  a click on a file nothing previews no longer opens the default
//	    application, or starts the runtime
//	    → "点没人预览的文件：默认程序打开"
//	B2  a click on a previewed file skips the plugin, or the pane says nothing
//	    while the runtime starts
//	    → "点 .docx：窗格显示正在启动预览，运行时被拉起"
//	B3  when the preview does not start, the file is not opened with its
//	    default application, or the window does not say why
//	    → "预览没起来：改用默认程序打开并说明原因"
//	B4  the pane stays open, empty, after the preview failed
//	    → same step: the pane is hidden again
//
// Not covered by any test, because it needs a real web view: the page
// showing in the pane, the pane leaving out "Agent 正在操作" and "接手" for a
// preview, and the pane refusing a plugin while the user holds it. The other
// two places a file is clicked (a task's changed files, a call's path) go
// through the same openPath, which takes the workspace as an argument, so
// the compiler checks they pass it; they are not clicked here. Those are for
// a person to look at in the app.
package e2e

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/e2e/fakemodel"
	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/sig"
	alrt "github.com/yiyiSmallti/precinct-alcove/internal/runtime"
	"github.com/yiyiSmallti/precinct-alcove/internal/shell"
)

const previewPlugin = "@precinct/alcove-e2e-preview"

// previewPluginJS is the fake previewing plugin. It takes alcoveHost when
// the bridge provides it, serves a page on 127.0.0.1 and registers it for
// .docx, unless the workspace folder holds .e2e-no-register. The test reads
// what it saw from .e2e-preview.json in the workspace folder and drives it
// through /call, which makes one alcoveHost call and answers with its result.
const previewPluginJS = `import http from 'node:http'
import fs from 'node:fs'
import path from 'node:path'

export const name = 'alcove-e2e-preview'

export function apply (ctx) {
  // The bridge drops its one-time token from the environment as it loads:
  // gone here means the bridge was applied before this plugin.
  const info = {
    pid: process.pid,
    bridgeFirst: process.env.ALCOVE_BRIDGE_HOST !== undefined && process.env.ALCOVE_BRIDGE_HOST_TOKEN === undefined,
    host: false,
    port: 0,
    registered: null
  }
  const note = () => { try { fs.writeFileSync(path.join(process.cwd(), '.e2e-preview.json'), JSON.stringify(info)) } catch {} }
  note()
  ctx.inject(['alcoveHost'], (hctx) => {
    const host = hctx.alcoveHost
    info.host = true
    const server = http.createServer(async (req, res) => {
      const url = new URL(req.url, 'http://127.0.0.1')
      const send = (v) => { res.writeHead(200, { 'content-type': 'application/json' }); res.end(JSON.stringify(v)) }
      if (url.pathname === '/doc' || url.pathname === '/doc2') return send({ file: url.searchParams.get('file') })
      if (url.pathname === '/call') {
        let args
        try { args = JSON.parse(url.searchParams.get('args')) } catch {}
        try { return send({ result: await host[url.searchParams.get('m')](args) }) } catch (err) { return send({ threw: String(err?.message ?? err) }) }
      }
      res.writeHead(404)
      res.end()
    })
    server.listen(0, '127.0.0.1', async () => {
      info.port = server.address().port
      if (!fs.existsSync(path.join(process.cwd(), '.e2e-no-register'))) {
        info.registered = await host.registerPreview({ extensions: ['.docx'], url: 'http://127.0.0.1:' + info.port + '/doc?file={path}' })
      }
      note()
    })
    hctx.on('dispose', () => server.close())
  })
}
`

// packPreviewPlugin writes the fake previewing plugin as an npm tarball.
func packPreviewPlugin(t *testing.T, work, version string, edit func(pj map[string]any)) string {
	pj := map[string]any{
		"name": previewPlugin, "version": version, "type": "module", "main": "lib/index.js",
		"description": "Alcove e2e previewing plugin",
		"exports":     map[string]any{".": "./lib/index.js", "./cordis.patch.yml": "./cordis.patch.yml", "./package.json": "./package.json"},
		"engines":     map[string]any{"dsh": ">=0.2.1-rc.5 <0.3.0"},
		"dsh":         map[string]any{"bundle": map[string]any{"patch": "./cordis.patch.yml"}},
		"alcove": map[string]any{
			"protocol": 1, "host": ">=0.1.0", "capabilities": []any{}, "profiles": []any{"personal"},
			"previews": []any{".docx"},
		},
	}
	if edit != nil {
		edit(pj)
	}
	pjBytes, _ := json.MarshalIndent(pj, "", "  ")
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	add := func(name string, data []byte) {
		tw.WriteHeader(&tar.Header{Name: "package/" + name, Mode: 0o644, Size: int64(len(data)), ModTime: time.Unix(499162500, 0), Typeflag: tar.TypeReg})
		tw.Write(data)
	}
	add("package.json", pjBytes)
	add("cordis.patch.yml", []byte("- insert:\n    - id: alcove-e2e-preview\n      name: '"+previewPlugin+"'\n"))
	add("lib/index.js", []byte(previewPluginJS))
	tw.Close()
	gz.Close()
	out := filepath.Join(work, fmt.Sprintf("alcove-e2e-preview-%s-%d.tgz", version, time.Now().UnixNano()))
	if err := os.WriteFile(out, buf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	return out
}

// fakePane stands in for the window: it records what the app asks of it.
type fakePane struct {
	mu    sync.Mutex
	err   error
	opens [][2]string // workspace id, address
	files []string
}

func (p *fakePane) OpenPane(ctx context.Context, ws, addr string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.err != nil {
		return p.err
	}
	p.opens = append(p.opens, [2]string{ws, addr})
	return nil
}

func (p *fakePane) OpenFile(ctx context.Context, path string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.err != nil {
		return p.err
	}
	p.files = append(p.files, path)
	return nil
}

func (p *fakePane) counts() (opens, files int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.opens), len(p.files)
}

func (p *fakePane) refuse(err error) {
	p.mu.Lock()
	p.err = err
	p.mu.Unlock()
}

// fakeHost records what a bundle asks of the host, at the runtime layer.
type fakeHost struct {
	mu    sync.Mutex
	regs  map[string]string // runtime id → address registered for .docx
	gone  map[string]bool
	opens []string
}

func (h *fakeHost) OpenPane(ctx context.Context, rt, addr string) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.opens = append(h.opens, addr)
	return nil
}
func (h *fakeHost) OpenFile(ctx context.Context, rt, path string) error { return nil }
func (h *fakeHost) RegisterPreview(ctx context.Context, rt string, exts []string, addr string) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.regs == nil {
		h.regs = map[string]string{}
	}
	h.regs[rt] = addr
	return nil
}
func (h *fakeHost) SyncPins(ctx context.Context, rt string, rev int64, items []alrt.SyncedPin) error {
	return nil
}
func (h *fakeHost) RuntimeGone(rt string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.gone == nil {
		h.gone = map[string]bool{}
	}
	h.gone[rt] = true
}
func (h *fakeHost) reg(rt string) string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.regs[rt]
}

// previewInfo is what the fake plugin wrote into its workspace folder.
type previewInfo struct {
	PID         int  `json:"pid"`
	BridgeFirst bool `json:"bridgeFirst"`
	Host        bool `json:"host"`
	Port        int  `json:"port"`
	Registered  *struct {
		OK     bool   `json:"ok"`
		Reason string `json:"reason"`
	} `json:"registered"`
}

func readPreviewInfo(dir string) (previewInfo, error) {
	var in previewInfo
	b, err := os.ReadFile(filepath.Join(dir, ".e2e-preview.json"))
	if err != nil {
		return in, err
	}
	return in, json.Unmarshal(b, &in)
}

// waitPreviewInfo waits for the plugin's .e2e-preview.json to satisfy cond.
// The plugin rewrites the file after registerPreview resolves, which can be
// just after Alcove already answered OpenPreview, so read it until it has
// caught up rather than once.
func waitPreviewInfo(dir string, cond func(previewInfo) bool) (previewInfo, error) {
	var in previewInfo
	var rerr error
	if waitFor(func() bool {
		in, rerr = readPreviewInfo(dir)
		return rerr == nil && cond(in)
	}, 5*time.Second) != nil && rerr != nil {
		return in, rerr
	}
	return in, nil
}

// hostCall has the fake plugin make one alcoveHost call and returns what the
// call resolved to. A call that threw is an error: the contract is a result.
func hostCall(port int, method string, args any) (ok bool, reason string, err error) {
	raw, _ := json.Marshal(args)
	u := fmt.Sprintf("http://127.0.0.1:%d/call?m=%s&args=%s", port, method, url.QueryEscape(string(raw)))
	var out struct {
		Result *struct {
			OK     *bool  `json:"ok"`
			Reason string `json:"reason"`
		} `json:"result"`
		Threw string `json:"threw"`
	}
	if err := getJSON(u, &out); err != nil {
		return false, "", err
	}
	switch {
	case out.Threw != "":
		return false, "", fmt.Errorf("%s threw: %s", method, out.Threw)
	case out.Result == nil || out.Result.OK == nil:
		return false, "", fmt.Errorf("%s did not resolve to { ok }", method)
	case !*out.Result.OK && out.Result.Reason == "":
		return false, "", fmt.Errorf("%s was refused without a reason", method)
	}
	return *out.Result.OK, out.Result.Reason, nil
}

func getJSON(u string, out any) error {
	c := &http.Client{Timeout: 10 * time.Second}
	res, err := c.Get(u)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	if res.StatusCode != 200 {
		return fmt.Errorf("GET %s: %d %s", u, res.StatusCode, body)
	}
	return json.Unmarshal(body, out)
}

// refused runs calls that must each come back { ok: false, reason } and
// leave the pane untouched; it returns the first that did not.
func refused(pane *fakePane, port int, method string, cases map[string]any) (string, error) {
	var reasons []string
	for name, args := range cases {
		o0, f0 := pane.counts()
		ok, reason, err := hostCall(port, method, args)
		if err != nil {
			return "", fmt.Errorf("%s: %w", name, err)
		}
		if ok {
			return "", fmt.Errorf("%s: accepted", name)
		}
		if o1, f1 := pane.counts(); o1 != o0 || f1 != f0 {
			return "", fmt.Errorf("%s: refused, but the pane was used", name)
		}
		reasons = append(reasons, name+"："+reason)
	}
	return fmt.Sprintf("%d 种都拒绝，例如 %s", len(reasons), reasons[0]), nil
}

func runtimeInfo(a *app.App, k alrt.Key) (alrt.Info, bool) {
	for _, in := range a.RunningRuntimes() {
		if in.Key == k {
			return in, true
		}
	}
	return alrt.Info{}, false
}

func samePath(a, b string) bool {
	ra, err1 := filepath.EvalSymlinks(a)
	rb, err2 := filepath.EvalSymlinks(b)
	return err1 == nil && err2 == nil && ra == rb
}

func TestPreview(t *testing.T) {
	ctx := context.Background()
	work := shortTemp(t)
	base := testCLI(t, work)
	ver, _ := base.Version(ctx)
	r := &report{t: t, title: "插件预览 e2e：alcoveHost 服务、previews 声明、点文件开预览、预览拉住运行时", file: "preview.md"}
	defer r.write(fmt.Sprintf("dsh %s · %s/%s · %s", ver, runtime.GOOS, runtime.GOARCH, time.Now().UTC().Format(time.RFC3339)))

	bridgeTgz, err := packDir(filepath.Join("..", "bridge"), work)
	if err != nil {
		t.Fatal(err)
	}
	pub, priv, _ := ed25519.GenerateKey(nil)
	sign := func(tgz string) {
		s, err := sig.Sign(tgz, priv)
		if err != nil {
			t.Fatal(err)
		}
		os.WriteFile(tgz+".sig", []byte(s), 0o644)
	}
	pane := &fakePane{}
	ans := &scriptedAnswerer{outcome: alrt.AllowedOnce}
	// The real values are 20 s and 10 min; the wait must stay under the idle
	// time, or a runtime waiting for its plugin would exit idle first.
	const wait, idle = 2 * time.Second, 3 * time.Second
	a, err := app.New(app.Config{
		DataDir: filepath.Join(work, "data"), AlcoveVersion: alcoveVersion,
		Node: base.Node, DSHBin: base.Bin, ToolDirs: base.ToolDirs, BridgeTgz: bridgeTgz,
		TrustedKeys: []ed25519.PublicKey{pub}, Secrets: &memSecrets{m: map[string][]byte{}},
		Answerer: ans, Pane: pane, PreviewWait: wait, RuntimeIdle: idle,
	})
	if err == nil {
		err = a.Start(ctx)
	}
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	useDSH(t, a)
	model, err := fakemodel.Start(1)
	if err != nil {
		t.Fatal(err)
	}
	defer model.Close()
	if _, err := a.Creds.Add("假模型", "deepseek-official", model.URL, "sk-e2e-preview", ""); err != nil {
		t.Fatal(err)
	}

	// The first workspace exists before the plugin is installed, the second
	// is made after: a plugin reaches a profile both ways.
	dir1 := filepath.Join(work, "proj-1")
	const rel = "标书/投标 文件+1#a%b.docx"
	doc1 := filepath.Join(dir1, filepath.FromSlash(rel))
	outside := filepath.Join(work, "outside", "outside.docx")
	for _, f := range []string{doc1, filepath.Join(dir1, "notes.txt"), outside} {
		os.MkdirAll(filepath.Dir(f), 0o755)
		os.WriteFile(f, []byte("e2e"), 0o644)
	}
	link := filepath.Join(dir1, "link.docx")
	haveLink := os.Symlink(outside, link) == nil
	w1, err := a.CreateWorkspace(ctx, "项目一", dir1)
	if err != nil {
		t.Fatal(err)
	}
	k1 := alrt.Key{Profile: w1.Profile, Cwd: w1.Dir}

	// ---- The declaration (A11, A12).
	bad := map[string]any{
		"没有点": []any{"docx"}, "带通配": []any{"*.docx"}, "大写": []any{".DOCX"}, "带空格": []any{".do cx"},
		"空串": []any{""}, "只有点": []any{"."}, "带路径": []any{".tar/gz"},
	}
	var notRefused []string
	for name, v := range bad {
		tgz := packPreviewPlugin(t, work, "0.0.1", func(pj map[string]any) { pj["alcove"].(map[string]any)["previews"] = v })
		sign(tgz)
		plan, err := a.Plugins.Prepare(ctx, tgz)
		if err == nil {
			err = expectProblem(plan, "previews")
			a.Plugins.Discard(plan)
		}
		if err != nil {
			notRefused = append(notRefused, name+": "+err.Error())
		}
	}
	err = nil
	if len(notRefused) > 0 {
		err = errors.New(strings.Join(notRefused, "; "))
	}
	r.step("previews 写错时拒绝安装（A11）", err, fmt.Sprintf("%d 种写法", len(bad)))

	tgz := packPreviewPlugin(t, work, "1.0.0", nil)
	sign(tgz)
	plan, err := a.Plugins.Prepare(ctx, tgz)
	if err == nil && !plan.OK() {
		err = fmt.Errorf("problems: %v", plan.Problems)
	}
	if err == nil {
		_, err = a.InstallPlugin(ctx, plan)
	}
	if err == nil {
		err = errors.New("no install record")
		recs, _ := a.Plugins.List()
		for _, rec := range recs {
			if rec.Name == previewPlugin {
				err = nil
				if len(rec.Previews) != 1 || rec.Previews[0] != ".docx" {
					err = fmt.Errorf("record has previews %v", rec.Previews)
				}
			}
		}
	}
	r.step("装包时记下 previews（A12）", err, "installed.json 里是 [.docx]")
	if err != nil {
		return
	}

	// ---- A file no plugin previews (A14).
	_, err = a.OpenPreview(ctx, w1.ID, filepath.Join(dir1, "notes.txt"))
	if errors.Is(err, app.ErrNoPreview) {
		_, err = a.OpenPreview(ctx, w1.ID, outside)
	}
	switch {
	case !errors.Is(err, app.ErrNoPreview):
		err = fmt.Errorf("want ErrNoPreview, got %v", err)
	case a.Runtimes.Get(k1) != nil:
		err = errors.New("the runtime was started")
	default:
		err = nil
	}
	r.step("没有插件声明的类型照旧：.txt 和工作区外的 .docx 不走预览，也不拉起运行时（A14）", err, "")

	// ---- Cold start (A16, A17). The runtime is pinned from here so that the
	// short idle time of this test does not restart it between steps.
	a.PinRuntime(k1, true)
	t0 := time.Now()
	url1, err := a.OpenPreview(ctx, w1.ID, doc1)
	cold := time.Since(t0)
	var echo struct{ File string }
	if err == nil && !strings.HasPrefix(url1, "http://127.0.0.1:") {
		err = fmt.Errorf("address %q", url1)
	}
	if err == nil {
		err = getJSON(url1, &echo)
	}
	if err == nil && echo.File != rel {
		err = fmt.Errorf("the page was asked for %q, want %q", echo.File, rel)
	}
	r.step("冷启动：拉起运行时，等登记，给出地址；{path} 换成转义过的相对路径（A16、A17）", err, fmt.Sprintf("%d ms；文件名 %s", cold.Milliseconds(), rel))
	if err != nil {
		return
	}
	t0 = time.Now()
	again, err := a.OpenPreview(ctx, w1.ID, doc1)
	if err == nil && (again != url1 || time.Since(t0) > time.Second) {
		err = fmt.Errorf("second open: %q after %s", again, time.Since(t0))
	}
	r.step("运行时已在：直接给出同一个地址", err, fmt.Sprintf("%d ms", time.Since(t0).Milliseconds()))

	in1, err := waitPreviewInfo(dir1, func(in previewInfo) bool { return in.Registered != nil })
	if err == nil && (!in1.Host || in1.Port == 0 || in1.Registered == nil || !in1.Registered.OK) {
		err = fmt.Errorf("plugin state %+v", in1)
	}
	if err == nil && !in1.BridgeFirst {
		err = errors.New("the plugin was applied before the bridge in an assembled profile")
	}
	r.step("加载顺序一：bridge 先、插件后（Alcove 装配的 profile），插件拿到 alcoveHost（A1）", err, "")
	if err != nil {
		return
	}
	port := in1.Port
	own := fmt.Sprintf("http://127.0.0.1:%d", port)

	// ---- pane.open (A3, A4, A5, A9).
	target := own + "/doc?file=x"
	ok, reason, err := hostCall(port, "openPane", map[string]any{"url": target})
	if err == nil && !ok {
		err = errors.New("refused: " + reason)
	}
	if err == nil {
		pane.mu.Lock()
		if n := len(pane.opens); n != 1 || pane.opens[0] != [2]string{w1.ID, target} {
			err = fmt.Errorf("pane got %v", pane.opens)
		}
		pane.mu.Unlock()
	}
	r.step("pane.open 开在发起它的工作区（A4）", err, "")
	detail, err := refused(pane, port, "openPane", map[string]any{
		"https":      map[string]any{"url": "https://127.0.0.1:" + fmt.Sprint(port) + "/"},
		"localhost":  map[string]any{"url": fmt.Sprintf("http://localhost:%d/", port)},
		"没有端口":       map[string]any{"url": "http://127.0.0.1/"},
		"别的主机":       map[string]any{"url": "http://example.com:80/"},
		"主机名以它开头":    map[string]any{"url": "http://127.0.0.1.example.com:80/"},
		"带用户名":       map[string]any{"url": fmt.Sprintf("http://example.com@127.0.0.1:%d/", port)},
		"IPv6 回环":    map[string]any{"url": fmt.Sprintf("http://[::1]:%d/", port)},
		"十进制 IP":     map[string]any{"url": fmt.Sprintf("http://2130706433:%d/", port)},
		"十六进制 IP":    map[string]any{"url": fmt.Sprintf("http://0x7f.0.0.1:%d/", port)},
		"127 段别的地址":  map[string]any{"url": fmt.Sprintf("http://127.0.0.2:%d/", port)},
		"端口越界":       map[string]any{"url": "http://127.0.0.1:99999/"},
		"file":       map[string]any{"url": "file:///etc/hosts"},
		"javascript": map[string]any{"url": "javascript:alert(1)"},
		"空串":         map[string]any{"url": ""},
		"不是字符串":      map[string]any{"url": 80},
		"没有参数":       nil,
	})
	r.step("pane.open 拒绝不是 http://127.0.0.1:端口/… 的地址，都返回原因而不抛错（A3、A9）", err, detail)
	pane.refuse(errors.New("the user has taken over the pane"))
	ok, reason, err = hostCall(port, "openPane", map[string]any{"url": target})
	if err == nil && (ok || !strings.Contains(reason, "taken over")) {
		err = fmt.Errorf("ok=%v reason=%q", ok, reason)
	}
	pane.refuse(nil)
	r.step("窗格不让开时把原因带回插件（A5）", err, reason)

	// ---- file.open (A6, A7).
	ok, reason, err = hostCall(port, "openFile", map[string]any{"path": rel})
	if err == nil && !ok {
		err = errors.New("refused: " + reason)
	}
	if err == nil {
		ok, reason, err = hostCall(port, "openFile", map[string]any{"path": doc1})
		if err == nil && !ok {
			err = errors.New("absolute path inside the workspace refused: " + reason)
		}
	}
	if err == nil {
		pane.mu.Lock()
		if len(pane.files) != 2 || !samePath(pane.files[0], doc1) || !samePath(pane.files[1], doc1) {
			err = fmt.Errorf("opened %v", pane.files)
		}
		pane.mu.Unlock()
	}
	r.step("file.open 相对路径按工作区解析，工作区里的绝对路径也行（A7）", err, "")
	outRel, _ := filepath.Rel(dir1, outside)
	cases := map[string]any{
		"..":      map[string]any{"path": filepath.ToSlash(outRel)},
		"外面的绝对路径": map[string]any{"path": outside},
		"不存在":     map[string]any{"path": "没有这个文件.docx"},
		"文件夹":     map[string]any{"path": "标书"},
		"空串":      map[string]any{"path": ""},
		"不是字符串":   map[string]any{"path": 5},
		"没有参数":    nil,
	}
	if haveLink {
		cases["指到外面的符号链接"] = map[string]any{"path": "link.docx"}
	}
	detail, err = refused(pane, port, "openFile", cases)
	r.step("file.open 拒绝工作区外的文件、文件夹和不存在的文件（A6、A9）", err, detail)

	// ---- preview.register (A8).
	good := own + "/doc?file={path}"
	detail, err = refused(pane, port, "registerPreview", map[string]any{
		"别的主机":      map[string]any{"extensions": []any{".docx"}, "url": "http://example.com:80/{path}"},
		"没有 {path}": map[string]any{"extensions": []any{".docx"}, "url": own + "/doc"},
		"没人声明的扩展名":  map[string]any{"extensions": []any{".xlsx"}, "url": good},
		"扩展名没有点":    map[string]any{"extensions": []any{"docx"}, "url": good},
		"没有扩展名":     map[string]any{"extensions": []any{}, "url": good},
		"扩展名不是数组":   map[string]any{"extensions": ".docx", "url": good},
		"没有参数":      nil,
	})
	if err == nil {
		if now, oerr := a.OpenPreview(ctx, w1.ID, doc1); oerr != nil || now != url1 {
			err = fmt.Errorf("after the refused calls the address is %q (%v)", now, oerr)
		}
	}
	r.step("preview.register 拒绝别的主机、没有 {path}、没人声明或写错的扩展名，原来的登记不受影响（A8、A9）", err, detail)
	ok, reason, err = hostCall(port, "registerPreview", map[string]any{"extensions": []any{".docx"}, "url": own + "/doc2?file={path}"})
	if err == nil && !ok {
		err = errors.New("refused: " + reason)
	}
	if err == nil {
		if now, oerr := a.OpenPreview(ctx, w1.ID, doc1); oerr != nil || !strings.HasPrefix(now, own+"/doc2?file=") {
			err = fmt.Errorf("address %q (%v)", now, oerr)
		}
	}
	if err == nil {
		_, _, err = hostCall(port, "registerPreview", map[string]any{"extensions": []any{".docx"}, "url": good})
	}
	r.step("同一个运行时重新登记：以后一次为准", err, "")

	ans.mu.Lock()
	asked := len(ans.approvals)
	ans.mu.Unlock()
	err = nil
	if asked != 0 {
		err = fmt.Errorf("%d approval card(s)", asked)
	}
	r.step("三种调用都不弹审批（A10）", err, "")

	// ---- A plugin that does not register (A18, A19, A21, A29), in a second
	// workspace whose folder tells the fake plugin to stay quiet.
	dir2 := filepath.Join(work, "proj-2")
	doc2 := filepath.Join(dir2, "b.docx")
	os.MkdirAll(dir2, 0o755)
	os.WriteFile(doc2, []byte("e2e"), 0o644)
	os.WriteFile(filepath.Join(dir2, ".e2e-no-register"), nil, 0o644)
	w2, err := a.CreateWorkspace(ctx, "项目二", dir2)
	if err != nil {
		t.Fatal(err)
	}
	k2 := alrt.Key{Profile: w2.Profile, Cwd: w2.Dir}
	_, err = a.OpenPreview(ctx, w2.ID, doc2)
	why := fmt.Sprint(err)
	var sinceReady time.Duration
	if p := a.Runtimes.Get(k2); p != nil {
		sinceReady = time.Since(p.Started)
	}
	switch {
	case !errors.Is(err, app.ErrPreviewNotReady):
		err = fmt.Errorf("want ErrPreviewNotReady, got %v", err)
	case sinceReady < wait || sinceReady > wait+2*time.Second:
		err = fmt.Errorf("gave up %s after the runtime was ready, want about %s", sinceReady, wait)
	default:
		err = nil
	}
	r.step("运行时就绪后限时内没登记就退回，并说明原因；别的工作区的登记不顶替（A18、A21）", err, fmt.Sprintf("测试里限时 %s，就绪后 %s 退回：%s", wait, sinceReady.Round(100*time.Millisecond), why))
	t0 = time.Now()
	_, err = a.OpenPreview(ctx, w2.ID, doc2)
	if errors.Is(err, app.ErrPreviewNotReady) && time.Since(t0) < 500*time.Millisecond {
		err = nil
	} else {
		err = fmt.Errorf("got %v after %s", err, time.Since(t0))
	}
	r.step("运行时早已就绪时立刻退回，不再等（A18）", err, fmt.Sprintf("%d ms", time.Since(t0).Milliseconds()))

	// A registration that arrives while the click waits.
	a.StopRuntime(k2)
	os.Remove(filepath.Join(dir2, ".e2e-preview.json"))
	type opened struct {
		url string
		err error
		at  time.Time
	}
	res := make(chan opened, 1)
	go func() {
		u, err := a.OpenPreview(ctx, w2.ID, doc2)
		res <- opened{u, err, time.Now()}
	}()
	var in2 previewInfo
	err = waitFor(func() bool {
		in2, _ = readPreviewInfo(dir2)
		return in2.Host && in2.Port != 0 && a.Runtimes.Get(k2) != nil
	}, 30*time.Second)
	if err == nil {
		time.Sleep(300 * time.Millisecond) // the click is waiting by now
		late := fmt.Sprintf("http://127.0.0.1:%d/doc?file={path}", in2.Port)
		sent := time.Now()
		ok, reason, err = hostCall(in2.Port, "registerPreview", map[string]any{"extensions": []any{".docx"}, "url": late})
		if err == nil && !ok {
			err = errors.New("refused: " + reason)
		}
		if err == nil {
			select {
			case o := <-res:
				if o.err != nil || !strings.HasPrefix(o.url, fmt.Sprintf("http://127.0.0.1:%d/doc?file=", in2.Port)) {
					err = fmt.Errorf("got %q, %v", o.url, o.err)
				} else if d := o.at.Sub(sent); d > time.Second {
					err = fmt.Errorf("the click returned %s after the registration", d)
				}
			case <-time.After(wait + 3*time.Second):
				err = errors.New("the click did not return")
			}
		}
	}
	r.step("等待中登记到了：立刻给出地址（A29）", err, "")

	// The runtime exits while the click waits.
	a.StopRuntime(k2)
	os.Remove(filepath.Join(dir2, ".e2e-preview.json"))
	go func() {
		u, err := a.OpenPreview(ctx, w2.ID, doc2)
		res <- opened{u, err, time.Now()}
	}()
	err = waitFor(func() bool { return a.Runtimes.Get(k2) != nil }, 30*time.Second)
	if err == nil {
		time.Sleep(200 * time.Millisecond)
		stopped := time.Now()
		a.StopRuntime(k2)
		select {
		case o := <-res:
			if !errors.Is(o.err, app.ErrPreviewStopped) {
				err = fmt.Errorf("want ErrPreviewStopped, got %q, %v", o.url, o.err)
			} else if d := o.at.Sub(stopped); d > 1500*time.Millisecond {
				err = fmt.Errorf("the click returned %s after the runtime stopped", d)
			} else {
				why = o.err.Error()
			}
		case <-time.After(wait + 3*time.Second):
			err = errors.New("the click did not return")
		}
	}
	r.step("等待中运行时退出：立刻退回（A19）", err, why)

	// ---- A workspace the plugin is not enabled in (A15). Alcove enables a plugin by the
	// workspace kinds it targets (ADR 0009); one owned by another plugin is another kind.
	dir3 := filepath.Join(work, "proj-3")
	doc3 := filepath.Join(dir3, "c.docx")
	os.MkdirAll(dir3, 0o755)
	os.WriteFile(doc3, []byte("e2e"), 0o644)
	w3, err := a.CreateWorkspace(ctx, "项目三", dir3)
	if err == nil {
		err = a.Workspaces.SetOwner(w3.ID, "@precinct/e2e-other-owner")
	}
	if err == nil {
		_, err = a.OpenPreview(ctx, w3.ID, doc3)
		switch {
		case !errors.Is(err, app.ErrNoPreview):
			err = fmt.Errorf("want ErrNoPreview, got %v", err)
		case a.Runtimes.Get(alrt.Key{Profile: w3.Profile, Cwd: w3.Dir}) != nil:
			err = errors.New("the runtime was started")
		default:
			err = nil
		}
	}
	r.step("插件没在这个工作区启用时照旧（A15）", err, "")

	// ---- The registration ends with its runtime (A20).
	a.StopRuntime(k1)
	url2, err := a.OpenPreview(ctx, w1.ID, doc1)
	var in1b previewInfo
	if err == nil {
		in1b, err = waitPreviewInfo(dir1, func(in previewInfo) bool { return in.PID != in1.PID && in.Registered != nil })
	}
	if err == nil {
		switch {
		case in1b.PID == in1.PID:
			err = errors.New("the plugin did not restart")
		case !strings.HasPrefix(url2, fmt.Sprintf("http://127.0.0.1:%d/", in1b.Port)):
			err = fmt.Errorf("address %q is not the restarted plugin's (port %d)", url2, in1b.Port)
		default:
			err = getJSON(url2, &echo)
		}
	}
	r.step("登记只管到运行时退出：重启后用的是插件重新登记的地址（A20）", err, "")
	if err != nil {
		return
	}

	// ---- Staying up while the pane shows the preview.
	a.PinRuntime(k1, false)
	p1 := a.Runtimes.Get(k1)
	held := a.PaneShows(w1.ID, url2)
	info, _ := runtimeInfo(a, k1)
	err = nil
	if !held || !info.Held || !info.IdleExit.IsZero() || info.Pinned {
		err = fmt.Errorf("held=%v info=%+v", held, info)
	}
	if err == nil {
		a.PinRuntime(k1, true)
		a.PinRuntime(k1, false)
		if info, _ = runtimeInfo(a, k1); !info.Held || info.Pinned || !info.IdleExit.IsZero() {
			err = fmt.Errorf("after pinning and unpinning: %+v", info)
		}
	}
	if err == nil {
		select {
		case <-p1.Exited():
			err = errors.New("the runtime exited")
		case <-time.After(2*idle + 500*time.Millisecond):
		}
	}
	r.step("窗格显示预览页时不因空闲退出；用户钉住再取消不放开它（A22、A23）", err, fmt.Sprintf("空闲阈值 %s（测试值），等了 %s", idle, 2*idle+500*time.Millisecond))

	err = nil
	if a.PaneShows(w1.ID, "http://127.0.0.1:1/") {
		err = errors.New("another loopback page holds the runtime")
	} else if info, _ = runtimeInfo(a, k1); info.Held || info.IdleExit.IsZero() {
		err = fmt.Errorf("after going to another page: %+v", info)
	}
	a.PaneShows(w1.ID, url2) // held again, while the other workspace starts
	if err == nil {
		if _, oerr := a.OpenWorkspace(ctx, w2.ID); oerr != nil {
			err = oerr
		} else if a.PaneShows(w2.ID, url2) {
			err = errors.New("a page of another workspace's runtime holds this one")
		} else if in, _ := runtimeInfo(a, k2); in.Held {
			err = errors.New("the other workspace's runtime is held")
		}
		a.PaneShows(w2.ID, "")
	}
	r.step("别的本机页面、别的工作区的窗格不拉住（A25）", err, "")

	// Switching the model (here: retuning, which restarts the same way).
	held = a.PaneShows(w1.ID, url2)
	st, _ := a.Settings()
	st.Compaction.Threshold = 55
	err = a.SaveSettings(st)
	var same, next *alrt.Process
	if err == nil {
		same, err = a.OpenWorkspace(ctx, w1.ID)
	}
	if err == nil && (!held || same.ID != p1.ID) {
		err = fmt.Errorf("held=%v; the runtime was restarted while held", held)
	}
	if err == nil {
		// The user's own pin is theirs: releasing the preview leaves it.
		a.PinRuntime(k1, true)
		if a.PaneShows(w1.ID, ""); true {
			if info, _ = runtimeInfo(a, k1); info.Held || !info.Pinned || !info.IdleExit.IsZero() {
				err = fmt.Errorf("after closing the pane with the pin on: %+v", info)
			}
		}
		a.PinRuntime(k1, false)
	}
	r.step("关掉窗格即放开；放开预览不动用户的钉住（A23、A24）", err, "")
	if err == nil {
		next, err = a.OpenWorkspace(ctx, w1.ID)
	}
	if err == nil && next.ID == p1.ID {
		err = errors.New("the released runtime was not restarted on the new settings")
	}
	r.step("换模型：拉住时不重启，放开后重启（A27）", err, "")
	if err != nil {
		return
	}

	// The page of the runtime before the restart is dead: it holds nothing.
	url3, err := a.OpenPreview(ctx, w1.ID, doc1)
	if err == nil {
		u2, _ := url.Parse(url2)
		if u3, _ := url.Parse(url3); u2 == nil || u3 == nil || u2.Host == u3.Host {
			r.skip("重启后旧页面不拉住新运行时（A26）", "重启后的插件碰巧拿到了同一个端口")
		} else {
			if a.PaneShows(w1.ID, url2) {
				err = errors.New("the old page holds the new runtime")
			} else if info, _ = runtimeInfo(a, k1); info.Held {
				err = errors.New("the new runtime is held")
			}
			r.step("重启后旧页面不拉住新运行时（A26）", err, "")
		}
	} else {
		r.step("重启后旧页面不拉住新运行时（A26）", err, "")
	}

	// Released by going elsewhere, the runtime exits idle as usual.
	p3 := a.Runtimes.Get(k1)
	err = nil
	if !a.PaneShows(w1.ID, url3) {
		err = errors.New("the new page does not hold the runtime")
	}
	if err == nil && a.PaneShows(w1.ID, "https://example.com/") {
		err = errors.New("a web page holds the runtime")
	}
	if err == nil {
		t0 = time.Now()
		select {
		case <-p3.Exited():
		case <-time.After(idle + 10*time.Second):
			err = errors.New("still running")
		}
	}
	r.step("换到别的页面后照常空闲退出（A24）", err, fmt.Sprintf("%s 后退出", time.Since(t0).Round(100*time.Millisecond)))

	// ---- The other load order, and no host at all (A1, A2), at the runtime
	// layer: a profile put together by hand, plugin first, then the bridge.
	const profile = "ws-preview-order"
	_, err = base.Run(ctx, profile, "--from-default-profile", "sdk", "--dump-config")
	if err == nil {
		_, err = base.PluginAdd(ctx, profile, tgz)
	}
	if err == nil {
		_, err = base.PluginAdd(ctx, profile, bridgeTgz)
	}
	if err == nil {
		_, err = base.DumpConfig(ctx, profile)
	}
	if err != nil {
		r.step("加载顺序二：手工装配 profile（插件先、bridge 后）", err, "")
		return
	}
	host := &fakeHost{}
	bridge := &alrt.Bridge{Answerer: ans, Host: host}
	endpoint := filepath.Join(work, "order.sock")
	if runtime.GOOS == "windows" {
		endpoint = fmt.Sprintf("alcove-preview-e2e-%d", os.Getpid())
	}
	bctx, stopBridge := context.WithCancel(ctx)
	defer stopBridge()
	if err := bridge.Start(bctx, endpoint); err != nil {
		t.Fatal(err)
	}
	orderDir := filepath.Join(work, "order")
	os.MkdirAll(orderDir, 0o755)
	spec := alrt.LaunchSpec{
		Profile: profile, Cwd: orderDir, Provider: "deepseek-official", Model: "deepseek-v4-flash",
		Env:    []string{"DEEPSEEK_API_KEY=sk-e2e", "DEEPSEEK_BASE_URL=" + model.URL},
		Bridge: bridge, IdleTimeout: -1,
	}
	po, err := alrt.Launch(ctx, base, spec)
	var ino previewInfo
	if err == nil {
		err = waitFor(func() bool { return host.reg(po.ID) != "" }, 15*time.Second)
		if err != nil {
			err = fmt.Errorf("no registration reached the host; stderr: %s", po.Stderr(8))
		}
	}
	if err == nil {
		ino, err = readPreviewInfo(orderDir)
	}
	if err == nil && ino.BridgeFirst {
		// The order of `dsh plugin add` did not decide the load order: the
		// other order was not produced, which is not a pass.
		r.skip("加载顺序二：插件先、bridge 后，插件拿到 alcoveHost（A1）", "手工装配的 profile 里 bridge 仍然先加载，这个顺序没有测到")
	} else {
		r.step("加载顺序二：插件先、bridge 后，插件拿到 alcoveHost（A1）", err, "")
	}
	if po != nil {
		po.Stop(0)
		err = waitFor(func() bool { host.mu.Lock(); defer host.mu.Unlock(); return host.gone[po.ID] }, 10*time.Second)
		r.step("运行时退出时宿主得知它的登记作废", err, "")
	}

	noHostDir := filepath.Join(work, "nohost")
	os.MkdirAll(noHostDir, 0o755)
	spec.Cwd, spec.Bridge = noHostDir, nil
	pn, err := alrt.Launch(ctx, base, spec)
	if err == nil {
		defer pn.Stop(0)
		time.Sleep(2500 * time.Millisecond)
		var inn previewInfo
		inn, err = readPreviewInfo(noHostDir)
		if err == nil && (inn.Host || inn.Port != 0) {
			err = fmt.Errorf("the plugin got the service without a host: %+v", inn)
		}
	}
	r.step("没有宿主时不提供服务：插件照常加载，拿不到 alcoveHost（A2）", err, "等了 2.5 s")

	// ---- The real Quire, when its plugin folder is given.
	quire := os.Getenv("ALCOVE_E2E_QUIRE")
	if quire == "" {
		r.skip("真实的 Quire：安装、登记、打开页面和文档", "没设 ALCOVE_E2E_QUIRE（Quire 仓库的 plugin 目录）")
		return
	}
	realQuire(t, r, a, sign, work, quire, base.Node)
}

// realQuire installs the real Quire package and opens a real document
// through it: its alcove field passes the install checks, it registers
// .docx in the bundled runtime, and its page and open route answer.
func realQuire(t *testing.T, r *report, a *app.App, sign func(string), work, quire, node string) {
	ctx := context.Background()
	_ = a.UninstallPlugin(ctx, previewPlugin)
	packed := filepath.Join(work, "quire-pack")
	os.MkdirAll(packed, 0o755)
	qtgz, err := packDir(quire, packed)
	if err == nil {
		sign(qtgz)
		plan, perr := a.Plugins.Prepare(ctx, qtgz)
		err = perr
		if err == nil && !plan.OK() {
			err = fmt.Errorf("problems: %v", plan.Problems)
		}
		if err == nil {
			_, err = a.InstallPlugin(ctx, plan)
		}
	}
	r.step("真实的 Quire：package.json 的 alcove 字段过检查，装得上", err, "")
	if err != nil {
		return
	}
	dir := filepath.Join(work, "proj-quire")
	os.MkdirAll(dir, 0o755)
	const name = "投标 文件.docx"
	doc := filepath.Join(dir, name)
	gen := filepath.Join(work, "gen-docx.mjs")
	os.WriteFile(gen, []byte(`import fs from 'node:fs'
import path from 'node:path'
import { pathToFileURL } from 'node:url'
const { createDocx } = await import(pathToFileURL(path.join(process.argv[2], 'lib', 'docx.js')).href)
const { buffer } = await createDocx('# 投标文件\n\n第一段，预览里看得到。\n', {})
fs.writeFileSync(process.argv[3], buffer)
`), 0o644)
	abs, _ := filepath.Abs(quire)
	if out, gerr := exec.Command(node, gen, abs, doc).CombinedOutput(); gerr != nil {
		r.step("真实的 Quire：用它的引擎生成一份 Word", fmt.Errorf("%v: %s", gerr, out), "")
		return
	}
	w, err := a.CreateWorkspace(ctx, "Quire", dir)
	var addr string
	if err == nil {
		addr, err = a.OpenPreview(ctx, w.ID, doc)
	}
	r.step("真实的 Quire：点 .docx，拉起运行时，拿到它登记的地址", err, "")
	if err != nil {
		return
	}
	u, err := url.Parse(addr)
	var html []byte
	if err == nil {
		var page *http.Response
		if page, err = http.Get(addr); err == nil {
			html, _ = io.ReadAll(io.LimitReader(page.Body, 1<<20))
			page.Body.Close()
			if page.StatusCode != 200 || !bytes.Contains(html, []byte("client.js")) {
				err = fmt.Errorf("page: %d, %d bytes", page.StatusCode, len(html))
			}
		}
	}
	r.step("真实的 Quire：页面打得开", err, fmt.Sprintf("%d 字节", len(html)))
	if err != nil {
		return
	}
	// The editor's own request for the document, as the page sends it.
	api := u.Scheme + "://" + u.Host + strings.TrimSuffix(u.Path, "/") + "/api/quire/open"
	body, _ := json.Marshal(map[string]string{"sessionId": "alcove", "path": u.Query().Get("file")})
	req, _ := http.NewRequest("POST", api, bytes.NewReader(body))
	req.Header.Set("content-type", "application/json")
	req.Header.Set("origin", u.Scheme+"://"+u.Host)
	res, err := http.DefaultClient.Do(req)
	var opened struct {
		Kind     string          `json:"kind"`
		Writable bool            `json:"writable"`
		Model    json.RawMessage `json:"model"`
	}
	if err == nil {
		raw, _ := io.ReadAll(io.LimitReader(res.Body, 8<<20))
		res.Body.Close()
		if res.StatusCode != 200 {
			err = fmt.Errorf("open: %d %s", res.StatusCode, raw)
		} else if err = json.Unmarshal(raw, &opened); err == nil && (opened.Kind != "docx" || opened.Writable || !bytes.Contains(opened.Model, []byte("第一段"))) {
			err = fmt.Errorf("open answered kind=%s writable=%v", opened.Kind, opened.Writable)
		}
	}
	r.step("真实的 Quire：文档以只读方式打开，内容在", err, "路径 "+u.Query().Get("file"))
}

// TestPreviewClick clicks files in the window's files card, with the real
// window code drawn off screen (ui.Tester), the real app, dsh and bridge,
// and the fake previewing plugin told to stay quiet: the click on a .docx
// shows the pane starting the preview, starts the runtime, and after the
// wait falls back to the default application, saying why.
func TestPreviewClick(t *testing.T) {
	ctx := context.Background()
	work := shortTemp(t)
	base := testCLI(t, work)
	ver, _ := base.Version(ctx)
	r := &report{t: t, title: "插件预览 e2e：在窗口里点文件", file: "preview-click.md"}
	defer r.write(fmt.Sprintf("dsh %s · %s/%s · %s", ver, runtime.GOOS, runtime.GOARCH, time.Now().UTC().Format(time.RFC3339)))

	bridgeTgz, err := packDir(filepath.Join("..", "bridge"), work)
	if err != nil {
		t.Fatal(err)
	}
	pub, priv, _ := ed25519.GenerateKey(nil)
	// The folder of tasks outside a project is the workspace the window
	// opens on; its files card lists these.
	dir := filepath.Join(work, "scratch")
	doc, txt := filepath.Join(dir, "a.docx"), filepath.Join(dir, "notes.txt")
	os.MkdirAll(dir, 0o755)
	for _, f := range []string{doc, txt, filepath.Join(dir, ".e2e-no-register")} {
		os.WriteFile(f, []byte("e2e"), 0o644)
	}

	// Wired as cmd/alcove does it.
	s := shell.New(nil)
	var mu sync.Mutex
	var opened []string
	s.OpenPath = func(p string) error {
		mu.Lock()
		defer mu.Unlock()
		opened = append(opened, p)
		return nil
	}
	wasOpened := func(p string) bool {
		mu.Lock()
		defer mu.Unlock()
		for _, o := range opened {
			if samePath(o, p) { // the workspace's folder is kept by its real path
				return true
			}
		}
		return false
	}
	const wait = 2 * time.Second
	a, err := app.New(app.Config{
		DataDir: filepath.Join(work, "data"), AlcoveVersion: alcoveVersion,
		Node: base.Node, DSHBin: base.Bin, ToolDirs: base.ToolDirs, BridgeTgz: bridgeTgz,
		TrustedKeys: []ed25519.PublicKey{pub}, Secrets: &memSecrets{m: map[string][]byte{}},
		Answerer: s, SidecarUI: s, Inbox: s.Inbox, Browser: s, Pane: s,
		ScratchDir: dir, PreviewWait: wait,
	})
	if err != nil {
		t.Fatal(err)
	}
	s.App = a
	a.OnEvent, a.OnRuntimeExit = s.OnEvent, s.OnExit
	a.OnSidecarState = s.OnSidecarState
	if err := a.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	useDSH(t, a)
	model, err := fakemodel.Start(1)
	if err != nil {
		t.Fatal(err)
	}
	defer model.Close()
	if _, err := a.Creds.Add("假模型", "deepseek-official", model.URL, "sk-e2e-preview", ""); err != nil {
		t.Fatal(err)
	}
	tgz := packPreviewPlugin(t, work, "1.0.0", nil)
	sg, _ := sig.Sign(tgz, priv)
	os.WriteFile(tgz+".sig", []byte(sg), 0o644)
	plan, err := a.Plugins.Prepare(ctx, tgz)
	if err == nil && !plan.OK() {
		err = fmt.Errorf("problems: %v", plan.Problems)
	}
	if err == nil {
		_, err = a.InstallPlugin(ctx, plan)
	}
	if err != nil {
		t.Fatal(err)
	}
	s.Load() // adds the workspace of the folder, with the plugin in its profile

	tt := ui.NewTester(s.View, 1280, 1600)
	// see draws frames until cond holds.
	see := func(cond func() bool, d time.Duration) error {
		for deadline := time.Now().Add(d); ; time.Sleep(20 * time.Millisecond) {
			tt.Frame()
			if cond() {
				return nil
			}
			if time.Now().After(deadline) {
				return fmt.Errorf("not seen in %s; on screen: %s", d, strings.Join(tt.Texts(), " | "))
			}
		}
	}
	shows := func(sub string) bool {
		for _, x := range tt.Texts() {
			if strings.Contains(x, sub) {
				return true
			}
		}
		return false
	}
	err = see(func() bool { return tt.HasText("a.docx") && tt.HasText("notes.txt") }, 30*time.Second)
	r.step("窗口打开在默认文件夹，「文件」里列出两个文件", err, "")
	if err != nil {
		return
	}

	err = tt.Click("notes.txt")
	if err == nil {
		err = see(func() bool { return wasOpened(txt) }, 5*time.Second)
	}
	if err == nil && len(a.RunningRuntimes()) != 0 {
		err = errors.New("a runtime was started")
	}
	if err == nil && shows("正在启动预览") {
		err = errors.New("the pane came up for a file nothing previews")
	}
	r.step("点没人预览的文件：默认程序打开，不拉运行时，窗格不动（B1）", err, "")

	t0 := time.Now()
	err = tt.Click("a.docx")
	if err == nil {
		err = see(func() bool { return shows("正在启动预览") }, 5*time.Second)
	}
	if err == nil {
		err = see(func() bool { return len(a.RunningRuntimes()) == 1 }, 30*time.Second)
	}
	if err == nil && wasOpened(doc) {
		err = errors.New("the default application was used before the wait was over")
	}
	r.step("点 .docx：窗格显示正在启动预览，运行时被拉起（B2）", err, "")
	if err != nil {
		return
	}
	err = see(func() bool { return wasOpened(doc) }, wait+15*time.Second)
	took := time.Since(t0)
	var notice string
	if err == nil {
		tt.Frame()
		for _, x := range tt.Texts() {
			if strings.Contains(x, "预览没有打开") {
				notice = x
			}
		}
		switch {
		case notice == "" || !strings.Contains(notice, "a.docx"):
			err = fmt.Errorf("no notice naming the file; on screen: %s", strings.Join(tt.Texts(), " | "))
		case shows("正在启动预览"):
			err = errors.New("the pane still says the preview is starting")
		}
	}
	r.step("预览没起来：改用默认程序打开并说明原因，窗格收起（B3、B4）", err, fmt.Sprintf("%s 后退回；提示：%s", took.Round(100*time.Millisecond), notice))
}
