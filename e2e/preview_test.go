//go:build e2e

// End-to-end click checks for preview startup and fallback on Index. The
// window can start a runtime for an undeclared file, omit the progress
// message, or fail to open the default application after a preview times out.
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
	"os"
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

// packPreviewPlugin writes the fake previewing plugin as an npm tarball.
func packPreviewPlugin(t *testing.T, work, version, bundle string, edit func(pj map[string]any)) string {
	pj := map[string]any{
		"name": previewPlugin, "version": version,
		"description": "Alcove e2e previewing plugin",
		"alcove": map[string]any{
			"protocol": 1, "host": ">=0.1.0", "capabilities": []any{}, "profiles": []any{"personal"},
			"previews": []any{".docx"},
		},
	}
	if bundle != "" {
		pj["type"], pj["main"] = "module", "lib/index.js"
		pj["exports"] = map[string]string{".": "./lib/index.js", "./cordis.patch.yml": "./cordis.patch.yml", "./package.json": "./package.json"}
		pj["engines"] = map[string]string{"dsh": ">=0.2.1-rc.5 <0.3.0"}
		pj["dsh"] = map[string]any{"bundle": map[string]string{"patch": "./cordis.patch.yml"}}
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
	if bundle != "" {
		add("cordis.patch.yml", []byte("- insert:\n    - id: alcove-e2e-preview\n      name: '"+previewPlugin+"'\n"))
		add("lib/index.js", []byte(bundle))
	}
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

func samePath(a, b string) bool {
	ra, err1 := filepath.EvalSymlinks(a)
	rb, err2 := filepath.EvalSymlinks(b)
	return err1 == nil && err2 == nil && ra == rb
}

// TestPreviewClick clicks files in the window's files card, with the real
// window code drawn off screen (ui.Tester), the real app and Index,
// and a plugin that declares previews without registering one: the click on a .docx
// shows the pane starting the preview, starts the runtime, and after the
// wait falls back to the default application, saying why.
func TestPreviewClick(t *testing.T) {
	ctx := context.Background()
	work := shortTemp(t)
	r := &report{t: t, title: "插件预览 e2e：在窗口里点文件", file: "preview-click.md"}
	defer r.write(fmt.Sprintf("Index · %s/%s · %s", runtime.GOOS, runtime.GOARCH, time.Now().UTC().Format(time.RFC3339)))

	pub, priv, _ := ed25519.GenerateKey(nil)
	// The folder of tasks outside a project is the workspace the window
	// opens on; its files card lists these.
	dir := filepath.Join(work, "scratch")
	doc, txt := filepath.Join(dir, "a.docx"), filepath.Join(dir, "notes.txt")
	os.MkdirAll(dir, 0o755)
	for _, f := range []string{doc, txt} {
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
	a := testApp(t, work, app.Config{
		TrustedKeys: []ed25519.PublicKey{pub}, Secrets: &memSecrets{m: map[string][]byte{}},
		Answerer: s, SidecarUI: s, Inbox: s.Inbox, Browser: s, Pane: s,
		ScratchDir: dir, PreviewWait: wait,
	})
	s.App = a
	a.OnEvent, a.OnRuntimeExit = s.OnEvent, s.OnExit
	a.OnSidecarState = s.OnSidecarState
	if err := a.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	model, err := fakemodel.Start(1)
	if err != nil {
		t.Fatal(err)
	}
	defer model.Close()
	if _, err := a.Creds.Add("假模型", "deepseek-official", model.URL, "sk-e2e-preview", ""); err != nil {
		t.Fatal(err)
	}
	tgz := packPreviewPlugin(t, work, "1.0.0", "", nil)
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
	s.Load() // adds the workspace for the scratch folder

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
	// The right column is folded away while it has nothing in it: the title
	// bar's switch opens it on its tree.
	if err = tt.Click("文件"); err != nil {
		err = tt.Click("显示右栏")
	}
	if err == nil {
		err = see(func() bool { return tt.HasText("a.docx") && tt.HasText("notes.txt") }, 30*time.Second)
	}
	r.step("窗口打开在默认文件夹，页头的右栏开关打开文件树，树里列出两个文件", err, "")
	if err != nil {
		return
	}

	err = tt.Click("notes.txt")
	if err == nil {
		err = see(func() bool { return shows("关闭预览") && shows("用默认程序打开") }, 5*time.Second)
	}
	if err == nil && len(a.RunningRuntimes()) != 0 {
		err = errors.New("a runtime was started")
	}
	if err == nil && shows("正在启动预览") {
		err = errors.New("plugin preview startup state appeared for built-in preview")
	}
	if err == nil {
		err = tt.Click("用默认程序打开")
	}
	if err == nil {
		err = see(func() bool { return wasOpened(txt) }, 5*time.Second)
	}
	if err == nil {
		// The tree stays beside the preview now, so a.docx is still listed.
		err = see(func() bool { return tt.HasText("a.docx") && tt.HasText("notes.txt") }, 5*time.Second)
	}
	r.step("点无插件预览的文件：右侧内置预览打开、不拉运行时，可切用默认程序，树与预览同屏（B1）", err, "")

	t0 := time.Now()
	err = tt.Click("a.docx")
	if err == nil {
		err = see(func() bool { return shows("正在启动预览") }, 5*time.Second)
	}
	if err == nil {
		err = see(func() bool {
			infos := a.RunningRuntimes()
			return len(infos) == 1 && infos[0].Kind == alrt.KindIndex
		}, 30*time.Second)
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
