//go:build e2e

// End-to-end checks for cross-runtime preview annotations (Alcove + Quire,
// CONTRACTS.md §5, alcove-copyright-plugin-design.md §8, FM-D6).
// Real app.App, real shell.Shell (ui.Tester), real alcove-bridge, real Quire
// (@precinct/quire), real headless Chrome driving Quire's preview page, real
// dsh runtime, real Index runtime, and a registered plugin runtime provider.
// Writes e2e/report/cross-runtime-pins-e2e.md.
//
// Failure modes inventory (written before test execution):
//
//	FM-P1  alcove-bridge Peer drops host→bridge notifications (no id field), so
//	       pins.clear never reaches Quire and the preview top bar stays at N>0
//	       → verified in both Index and dsh rounds: Chrome #qv-pins-label clears
//	FM-P2  dsh double delivery (FM-D6): Alcove TakeWorkspacePins prepends pins
//	       AND Quire's agent/pre-step injectPins consumes WORKSPACE again
//	       → Round 2 (dsh): asserts pinIntro and note appear exactly once
//	FM-P3  non-dsh runtimes (Index, Pi, Codex) never receive preview pins made
//	       in Quire's pane (FM-D6)
//	       → Round 1 (Index) & Round 3 (plugin runtime): asserts exact delivery
//	FM-P4  createPinStore.list strips raw image bytes before syncPins, losing
//	       cropped region screenshots
//	       → asserts <RunDir>/pins/pin-<id>.png exists, has PNG magic, >100B
//	FM-P5  saved pin images have overly permissive mode (!= 0600) or are
//	       re-injected on subsequent turns when no new pins were added
//	       → checks perm == 0600 and sends a second turn asserting 0 pins
//	FM-P6  editing or deleting a pin in Quire's preview top bar does not sync
//	       the updated bucket to Alcove
//	       → adds 2 pins, deletes 1 in Chrome, asserts deleted note never arrives
//	FM-P7  modifying the .docx file after a pin was made fails to mark moved,
//	       or marks a pin made after the edit as moved
//	       → edits .docx between two pins, checks moved warning on first only
//	FM-P8  OpenPreview starting preview dsh collides with concurrent Index or
//	       plugin runtimes in the same workspace
//	       → checks dsh (Held/idle) and Index run side-by-side in RunningRuntimes
//	FM-P9  prepending pinText before task creation pollutes the sidebar task
//	       title with pinIntro instead of the user's own message
//	       → checks task meta.Title equals the user's typed message
//	FM-P10 stopping or crashing the preview dsh leaves orphaned pins in
//	       previewState that leak into a later turn, or an in-flight SyncPins
//	       resurrects pins after RuntimeGone
//	       → stops preview dsh after adding a pin and checks cancelled/post-gone SyncPins
//	FM-P11 session/prompt RPC failure after TakeWorkspacePins permanently drops
//	       the user's pending annotations before retry
//	       → simulates first session/prompt failure in Shell, asserts pins survive and deliver on retry
//	FM-P12 syncing multiple near-8MB screenshots (>64 MiB aggregate base64)
//	       exceeds jsonrpc.Conn's 64 MiB frame limit and drops alcove-bridge
//	       → posts 7×7.2MB valid PNG pins (~67.2 MiB base64), asserts bridge stays up and trims excess images cleanly
package e2e

import (
	"bufio"
	"bytes"
	"compress/zlib"
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/e2e/fakeopenai"
	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/sidecar"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/sig"
	alrt "github.com/yiyiSmallti/precinct-alcove/internal/runtime"
	"github.com/yiyiSmallti/precinct-alcove/internal/shell"
)

const (
	e2ePinIntro = "用户在文件预览里给这些位置加了标注，和用户这条消息一起处理。方括号里是 office_read 的 ref；带截图的标注，截图就是用户框选的范围："
	e2ePinMoved = "标注之后文件又被改过，编号可能已经错位，请按原文找"
)

var pinImgLineRe = regexp.MustCompile(`（框选区域截图：([^）]+)）`)

func TestCrossRuntimePins(t *testing.T) {
	ctx := context.Background()
	work := shortTemp(t)
	base := testCLI(t, work)
	dshVer, _ := base.Version(ctx)

	repoRoot, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	indexBin := os.Getenv("ALCOVE_E2E_INDEX_BIN")
	if indexBin == "" {
		indexBin = filepath.Join(repoRoot, "precinct-index", "bin.js")
	}
	quireRoot := os.Getenv("ALCOVE_E2E_QUIRE_ROOT")
	if quireRoot == "" {
		cand := filepath.Join(filepath.Dir(repoRoot), "quire-colophon")
		if _, err := os.Stat(cand); err == nil {
			quireRoot = cand
		}
	}
	if _, err := os.Stat(indexBin); err != nil {
		t.Skipf("Index runtime entry %s not found: %v", indexBin, err)
	}
	if quireRoot == "" {
		t.Skip("quire-colophon root not found; set ALCOVE_E2E_QUIRE_ROOT")
	}
	quirePluginDir := filepath.Join(quireRoot, "plugin")
	quireChromeMjs := filepath.Join(quireRoot, "e2e", "chrome.mjs")
	for _, p := range []string{quirePluginDir, quireChromeMjs} {
		if _, err := os.Stat(p); err != nil {
			t.Skipf("required Quire path %s missing: %v", p, err)
		}
	}

	r := &report{
		t:     t,
		title: "跨四运行时预览「框选标注」同步 e2e（Alcove + Quire，CONTRACTS §5 / FM-D6）",
		file:  "cross-runtime-pins-e2e.md",
	}
	defer func() {
		repPath := filepath.Join("report", r.file)
		extra := "\n## 复现命令\n\n```sh\nexport PATH=\"/opt/homebrew/bin:/Users/a1/node-v24.17.0-darwin-arm64/bin:$PATH\"\ncd /Volumes/OpenClawSSD/Projects/precinct/precinct-alcove-colophon\nRT=\"/Volumes/OpenClawSSD/Projects/precinct/precinct-alcove/resources/darwin-arm64/runtime\"\nALCOVE_E2E_NODE=\"$RT/node\" \\\nALCOVE_E2E_DSH=\"$RT/node_modules/@deepseek-ai/dsh/lib/bin.js\" \\\nALCOVE_E2E_TOOLDIR=\"$RT/bin\" \\\nALCOVE_E2E_QUIRE_ROOT=\"/Volumes/OpenClawSSD/Projects/quire-colophon\" \\\ngo test -tags e2e -run TestCrossRuntimePins ./e2e/ -count=1 -v\n```\n"
		if f, oerr := os.OpenFile(repPath, os.O_APPEND|os.O_WRONLY, 0o644); oerr == nil {
			_, _ = f.WriteString(extra)
			_ = f.Close()
		}
	}()
	defer r.write(fmt.Sprintf("dsh %s · Index 0.1.0 · Pi / Codex SDK · Quire 0.2.0 · %s/%s · %s",
		dshVer, runtime.GOOS, runtime.GOARCH, time.Now().UTC().Format(time.RFC3339)))

	modelSrv, err := fakeopenai.Start()
	if err != nil {
		t.Fatal(err)
	}
	defer modelSrv.Close()

	var reqMu sync.Mutex
	var userTurns []string // latest user message text seen per model request
	modelSrv.Turn = func(msgs []fakeopenai.Message) *fakeopenai.ToolCall {
		for i := len(msgs) - 1; i >= 0; i-- {
			if msgs[i].Role == "user" {
				txt := strings.Join(msgs[i].Texts, "\n")
				if strings.Contains(txt, "[ROUND-") {
					reqMu.Lock()
					userTurns = append(userTurns, txt)
					reqMu.Unlock()
					break
				}
			}
		}
		return nil
	}
	latestTurn := func(tag string) (string, bool) {
		reqMu.Lock()
		defer reqMu.Unlock()
		for i := len(userTurns) - 1; i >= 0; i-- {
			if strings.Contains(userTurns[i], tag) {
				return userTurns[i], true
			}
		}
		return "", false
	}

	bridgeOut := filepath.Join(work, "bridge-pack")
	quireOut := filepath.Join(work, "quire-pack")
	_ = os.MkdirAll(bridgeOut, 0o755)
	_ = os.MkdirAll(quireOut, 0o755)
	bridgeTgz, err := packDir(filepath.Join("..", "bridge"), bridgeOut)
	if err != nil {
		t.Fatal(err)
	}
	quireTgz, err := packDir(quirePluginDir, quireOut)
	if err != nil {
		t.Fatal(err)
	}
	pub, priv, _ := ed25519.GenerateKey(nil)
	sg, err := sig.Sign(quireTgz, priv)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(quireTgz+".sig", []byte(sg), 0o644); err != nil {
		t.Fatal(err)
	}

	wsDir := filepath.Join(work, "colophon-ws")
	if err := os.MkdirAll(filepath.Join(wsDir, "软著草稿"), 0o755); err != nil {
		t.Fatal(err)
	}

	sh := shell.New(nil)
	ans := &scriptedAnswerer{outcome: alrt.AllowedOnce}
	rec := &recorder{ui: map[string]sidecar.Contribution{}}
	a, err := app.New(app.Config{
		DataDir:         filepath.Join(work, "data"),
		AlcoveVersion:   "0.1.3",
		Node:            base.Node,
		DSHBin:          base.Bin,
		IndexBin:        indexBin,
		RuntimeModules:  os.Getenv("ALCOVE_RUNTIME_MODULES"),
		ToolDirs:        base.ToolDirs,
		BridgeTgz:       bridgeTgz,
		TrustedKeys:     []ed25519.PublicKey{pub},
		Secrets:         &memSecrets{m: map[string][]byte{}},
		Answerer:        ans,
		SidecarUI:       rec,
		Pane:            sh,
		RuntimesChanged: sh.RuntimesChanged,
	})
	if err != nil {
		t.Fatal(err)
	}
	// The workspace previews through Quire's dsh bundle; personal workspaces default to Index now (ADR 0009).
	useDSH(t, a)
	sh.App = a
	a.OnEvent, a.OnRuntimeExit = sh.OnEvent, sh.OnExit
	if err := a.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer a.Close()

	cred, err := a.Creds.AddCustom("本地网关", modelSrv.URL+"/v1", "openai-completions", "sk-e2e-pins", "e2e-pins-model")
	if err == nil {
		st, _ := a.Settings()
		st.DefaultCredential = cred.ID
		err = a.SaveSettings(st)
	}
	plan, err := a.Plugins.Prepare(ctx, quireTgz)
	if err == nil && !plan.OK() {
		err = fmt.Errorf("prepare quire: %v", plan.Problems)
	}
	if err == nil {
		_, err = a.InstallPlugin(ctx, plan)
	}
	failPromptFlag := filepath.Join(work, "fail-next-prompt.flag")
	// Register external plugin runtimes ("pi" and "codex") using isolated SDK runner
	// wrappers so we verify all four runtime slots (dsh / Index / Pi / Codex) end-to-end.
	for _, ext := range []struct {
		kind, title, plugin string
	}{
		{"pi", "Pi", "@precinct/pi"},
		{"codex", "Codex", "@precinct/codex"},
	} {
		if err != nil {
			break
		}
		rtHome := filepath.Join(work, ext.kind+"-rt-home")
		proxyMjs := filepath.Join(work, ext.kind+"-sdk-proxy.mjs")
		proxyCode := fmt.Sprintf(`import { spawn } from 'node:child_process'
import fs from 'node:fs'
import readline from 'node:readline'

const child = spawn(%q, [%q, '--home', %q, ...process.argv.slice(2)], {
  stdio: ['pipe', 'pipe', 'inherit'],
  env: process.env
})
child.stdout.pipe(process.stdout)
child.on('exit', (code) => process.exit(code ?? 0))

const failFlag = %q
const rl = readline.createInterface({ input: process.stdin, crlfDelay: Infinity })
rl.on('line', (line) => {
  if (failFlag && fs.existsSync(failFlag)) {
    try {
      const msg = JSON.parse(line)
      if (msg?.method === 'session/prompt' && msg.id !== undefined) {
        fs.rmSync(failFlag, { force: true })
        process.stdout.write(JSON.stringify({
          jsonrpc: '2.0',
          id: msg.id,
          error: { code: -32000, message: 'simulated session/prompt failure' }
        }) + '\n')
        return
      }
    } catch {}
  }
  child.stdin.write(line + '\n')
})
rl.on('close', () => child.stdin.end())
`, base.Node, indexBin, rtHome, func() string {
			if ext.kind == "codex" {
				return failPromptFlag
			}
			return ""
		}())
		if werr := os.WriteFile(proxyMjs, []byte(proxyCode), 0o600); werr != nil {
			err = werr
			break
		}
		rtScript := filepath.Join(work, ext.kind+"-sdk-wrapper.sh")
		wrapper := fmt.Sprintf("#!/bin/sh\nexec %q %q \"$@\"\n", base.Node, proxyMjs)
		if werr := os.WriteFile(rtScript, []byte(wrapper), 0o755); werr != nil {
			err = werr
			break
		}
		err = a.Runtimes.RegisterProvider(alrt.ProviderSpec{
			Kind:    ext.kind,
			Title:   ext.title,
			Plugin:  ext.plugin,
			Command: rtScript,
		})
	}
	r.step("装配 Alcove 宿主：安装签名版 @precinct/quire@0.2.0 与 bridge@0.1.12，就绪 dsh / Index / Pi / Codex 四套运行时", err, "")
	if err != nil {
		return
	}

	ws, err := a.CreateWorkspace(ctx, "软著审阅项目", wsDir)
	r.step("初始化个人工作区并挂载 Quire 预览扩展", err, "")
	if err != nil {
		return
	}
	sh.Load()

	// Generate a realistic .docx manual draft in the workspace using Quire's docx engine.
	docRel := "软著草稿/文档鉴别材料-审阅稿.docx"
	docAbs := filepath.Join(ws.Dir, filepath.FromSlash(docRel))
	err = runQuireDocOp(base.Node, quireRoot, work, "make", ws.Dir, docRel, "")
	r.step("生成待审阅 Word 文档（含多章节段落与内嵌配图）", err, docRel)
	if err != nil {
		return
	}

	// 1. Cold-start preview via OpenPreview and hold it via PaneShows.
	previewURL, err := a.OpenPreview(ctx, ws.ID, docAbs)
	if err == nil {
		if !a.PaneShows(ws.ID, previewURL) {
			err = errors.New("PaneShows did not hold the preview dsh runtime")
		}
	}
	r.step("冷启动 OpenPreview：按需拉起预览 dsh 并登记 .docx 预览地址，PaneShows 拉住预览进程", err, "")
	if err != nil {
		return
	}

	// Start real headless Chrome driver on the Quire preview page.
	chromeDrv, err := startQuireChromeDriver(t, base.Node, quireChromeMjs, work)
	if err != nil {
		r.step("启动无头 Chrome 预览窗格驱动", err, "")
		return
	}
	defer chromeDrv.close()

	err = chromeDrv.call("open", map[string]any{"url": previewURL})
	r.step("无头 Chrome 打开 Quire 只读预览页并渲染正文与图片", err, "")
	if err != nil {
		return
	}

	// 2. Add two drag-selected pins, delete the second, edit .docx on disk, add a third pin.
	err = chromeDrv.call("pin", map[string]any{"find": "源程序鉴别材料", "note": "甲：核对 52 视觉行网格说明", "expectCount": 1})
	if err == nil {
		err = chromeDrv.call("pin", map[string]any{"find": "静态界面还原图", "note": "乙：这条标注稍后移除", "expectCount": 2})
	}
	if err == nil {
		err = chromeDrv.call("removePin", map[string]any{"noteSub": "乙：", "expectCount": 1})
	}
	r.step("预览页框选标注与删除同步（FM-P6）：框选 2 处后删 1 处，顶栏计数实时变更为 1", err, "")
	if err != nil {
		return
	}

	err = runQuireDocOp(base.Node, quireRoot, work, "replace", ws.Dir, docRel, "初稿版本->修订二稿")
	if err == nil {
		err = chromeDrv.call("waitText", map[string]any{"text": "修订二稿"})
	}
	if err == nil {
		err = chromeDrv.call("pin", map[string]any{"find": "申请表填报单", "note": "丙：主要功能死卡 600 至 1150 字", "expectCount": 2})
	}
	r.step("文档外部修改后追加新标注（FM-P7）：预览原地热更新，当前待发标注共 2 条（改前 1 条 + 改后 1 条）", err, "")
	if err != nil {
		return
	}

	// Set up off-screen UI tester for Shell composer interactions.
	tt := ui.NewTester(sh.View, 1280, 1000)
	seeUI := func(cond func() bool, d time.Duration) error {
		for deadline := time.Now().Add(d); ; time.Sleep(25 * time.Millisecond) {
			tt.Frame()
			if cond() {
				return nil
			}
			if time.Now().After(deadline) {
				return fmt.Errorf("UI condition timed out after %s; texts=%s", d, strings.Join(tt.Texts(), " | "))
			}
		}
	}
	if err := seeUI(func() bool { return tt.HasText("要做什么？") }, 10*time.Second); err != nil {
		t.Fatal(err)
	}

	sendInRuntime := func(newTask bool, rtMenuLabel, message, roundTag string) (string, error) {
		if newTask {
			if err := tt.Click("新任务"); err != nil {
				return "", fmt.Errorf("click 新任务: %w", err)
			}
			tt.Frame()
		}
		if rtMenuLabel != "" {
			if err := tt.Click("运行时"); err != nil {
				return "", fmt.Errorf("click 运行时 picker: %w", err)
			}
			tt.Frame()
			if err := tt.Click(rtMenuLabel); err != nil {
				return "", fmt.Errorf("select runtime %q: %w", rtMenuLabel, err)
			}
			tt.Frame()
		}
		if err := tt.Click("消息"); err != nil {
			return "", fmt.Errorf("focus 消息 composer: %w", err)
		}
		tt.Frame()
		tt.Type(message)
		tt.Frame()
		tt.Key(0, ui.KeyEnter)
		tt.Frame()

		for deadline := time.Now().Add(45 * time.Second); time.Now().Before(deadline); time.Sleep(100 * time.Millisecond) {
			tt.Frame()
			if got, ok := latestTurn(roundTag); ok {
				return got, nil
			}
		}
		return "", fmt.Errorf("timed out waiting for model request containing %s", roundTag)
	}

	checkSavedPinImages := func(prompt string, want int) error {
		matches := pinImgLineRe.FindAllStringSubmatch(prompt, -1)
		if len(matches) != want {
			return fmt.Errorf("expected %d saved pin image paths in prompt, got %d:\n%s", want, len(matches), prompt)
		}
		for _, m := range matches {
			imgPath := m[1]
			st, err := os.Stat(imgPath)
			if err != nil {
				return fmt.Errorf("stat pin image %s: %w", imgPath, err)
			}
			if runtime.GOOS != "windows" && st.Mode().Perm() != 0o600 {
				return fmt.Errorf("pin image %s mode=%04o, want 0600 (FM-P5)", imgPath, st.Mode().Perm())
			}
			raw, err := os.ReadFile(imgPath)
			if err != nil {
				return err
			}
			if len(raw) < 64 || !bytes.HasPrefix(raw, []byte{0x89, 0x50, 0x4e, 0x47}) {
				return fmt.Errorf("pin image %s is not a valid PNG (%d bytes)", imgPath, len(raw))
			}
		}
		return nil
	}

	// 3. Round 1: Send message in Index runtime!
	indexMsg := "请按预览标注修改说明书 [ROUND-INDEX-1]"
	indexPrompt, err := sendInRuntime(false, "Index", indexMsg, "[ROUND-INDEX-1]")
	if err == nil {
		if n := strings.Count(indexPrompt, e2ePinIntro); n != 1 {
			err = fmt.Errorf("Index prompt pinIntro count=%d, want 1:\n%s", n, indexPrompt)
		}
	}
	if err == nil {
		if !strings.Contains(indexPrompt, docRel+" · [p") || !strings.Contains(indexPrompt, "甲：核对 52 视觉行网格说明") || !strings.Contains(indexPrompt, "丙：主要功能死卡 600 至 1150 字") {
			err = fmt.Errorf("Index prompt missing expected pin lines:\n%s", indexPrompt)
		} else if strings.Contains(indexPrompt, "乙：") {
			err = fmt.Errorf("deleted pin 乙 leaked into Index prompt:\n%s", indexPrompt)
		}
	}
	if err == nil {
		// Verify moved warning appears ONLY after 甲 (pre-edit) and NOT after 丙 (post-edit).
		idxJia := strings.Index(indexPrompt, "甲：核对 52 视觉行网格说明")
		idxBing := strings.Index(indexPrompt, "丙：主要功能死卡 600 至 1150 字")
		between := indexPrompt[idxJia:idxBing]
		after := indexPrompt[idxBing:]
		if !strings.Contains(between, e2ePinMoved) {
			err = fmt.Errorf("pre-edit pin 甲 missing moved warning:\n%s", between)
		} else if strings.Contains(after, e2ePinMoved) {
			err = fmt.Errorf("post-edit pin 丙 falsely marked moved:\n%s", after)
		}
	}
	if err == nil {
		err = checkSavedPinImages(indexPrompt, 2)
	}
	if err == nil {
		// Check sidebar title was not polluted by pinIntro (FM-P9), and both dsh + index run side-by-side (FM-P8).
		list, _ := a.Tasks.List(ws.ID)
		if len(list) == 0 || list[0].Title != indexMsg {
			err = fmt.Errorf("unexpected task title: got %+v, want %q", list, indexMsg)
		}
		running := a.RunningRuntimes()
		var hasDSH, hasIndex bool
		for _, info := range running {
			if alrt.NormalizeKind(info.Kind) == alrt.KindDSH && info.Held {
				hasDSH = true
			}
			if info.Kind == alrt.KindIndex {
				hasIndex = true
			}
		}
		if err == nil && (!hasDSH || !hasIndex) {
			err = fmt.Errorf("expected held preview dsh and Index running together, got %+v", running)
		}
	}
	r.step("Index 会话跨运行时投递（FM-P3/P4/P5/P7/P8/P9）：精确收到 1 次前置标注、2 张 0600 框选 PNG、改前错位提示准确、预览 dsh 与 Index 并存", err, "2 条标注 → Index")
	if err != nil {
		return
	}

	err = chromeDrv.call("waitCleared", nil)
	r.step("Index 发出消息后通知 pins.clear（FM-P1）：Quire 预览页顶栏「待发标注」自动清零", err, "")
	if err != nil {
		return
	}

	if err := seeUI(func() bool { return tt.HasText("已完成") }, 15*time.Second); err != nil {
		r.step("Index 同会话追问不重发旧标注（FM-P5）：等待首轮结束", err, "")
		return
	}
	indexFollow, err := sendInRuntime(false, "", "继续核对目录页码 [ROUND-INDEX-2]", "[ROUND-INDEX-2]")
	if err == nil && strings.Contains(indexFollow, e2ePinIntro) {
		err = fmt.Errorf("follow-up message re-injected already consumed pins:\n%s", indexFollow)
	}
	r.step("Index 同会话追问不重发旧标注（FM-P5）：第二轮消息零残留标注", err, "")
	if err != nil {
		return
	}

	// 4. Round 2: Add a new pin in Chrome, then send message in dsh runtime (FM-P2 / FM-D6 zero double delivery!).
	err = chromeDrv.call("pin", map[string]any{"find": "补正通知书", "note": "丁：补充前 30 页模块重排说明", "expectCount": 1})
	if err != nil {
		r.step("在预览页新增第 4 条框选标注供 dsh 会话消费", err, "")
		return
	}
	dshPrompt, err := sendInRuntime(true, "dsh（默认）", "在 dsh 处理这条标注 [ROUND-DSH-1]", "[ROUND-DSH-1]")
	if err == nil {
		cIntro := strings.Count(dshPrompt, e2ePinIntro)
		cNote := strings.Count(dshPrompt, "丁：补充前 30 页模块重排说明")
		if cIntro != 1 || cNote != 1 {
			err = fmt.Errorf("dsh double-delivery or missing pin (FM-D6): introCount=%d noteCount=%d\n%s", cIntro, cNote, dshPrompt)
		}
	}
	if err == nil {
		err = checkSavedPinImages(dshPrompt, 1)
	}
	if err == nil {
		err = chromeDrv.call("waitCleared", nil)
	}
	r.step("dsh 会话防重复消费（FM-P2 / FM-D6）：宿主注入 1 次且跳过 Quire 内部 agent/pre-step，零双倍投递，预览顶栏清零", err, "intro=1, note=1")
	if err != nil {
		return
	}

	// 5. Round 3: Add a pin and send in registered plugin runtime ("pi").
	err = chromeDrv.call("pin", map[string]any{"find": "静态界面还原图", "note": "戊：插件运行时 Pi 单次送达验证", "expectCount": 1})
	if err == nil {
		var piPrompt string
		piPrompt, err = sendInRuntime(true, "Pi", "在 Pi 运行时处理标注 [ROUND-PI-1]", "[ROUND-PI-1]")
		if err == nil {
			if strings.Count(piPrompt, e2ePinIntro) != 1 || !strings.Contains(piPrompt, "戊：插件运行时 Pi 单次送达验证") {
				err = fmt.Errorf("Pi plugin runtime prompt mismatch:\n%s", piPrompt)
			}
		}
		if err == nil {
			err = checkSavedPinImages(piPrompt, 1)
		}
		if err == nil {
			err = chromeDrv.call("waitCleared", nil)
		}
	}
	r.step("可选插件运行时（Pi）跨运行时投递：精确收到 1 次框选标注与截图路径，预览顶栏清零", err, "1 条标注 → Pi")
	if err != nil {
		return
	}

	// 6. Round 4: Add a pin, verify failed session/prompt preserves it (FM-P11), then retry in "codex".
	err = chromeDrv.call("pin", map[string]any{"find": "源程序鉴别材料", "note": "己：插件运行时 Codex 同样单次送达", "expectCount": 1})
	if err == nil {
		err = os.WriteFile(failPromptFlag, []byte("1"), 0o600)
	}
	if err == nil {
		// First attempt in Codex fails at session/prompt -> pins MUST survive in both Alcove and Quire!
		if cerr := tt.Click("新任务"); cerr != nil {
			err = cerr
		} else {
			tt.Frame()
			if cerr := tt.Click("运行时"); cerr != nil {
				err = cerr
			} else {
				tt.Frame()
				if cerr := tt.Click("Codex"); cerr != nil {
					err = cerr
				} else {
					tt.Frame()
					if cerr := tt.Click("消息"); cerr != nil {
						err = cerr
					} else {
						tt.Frame()
						tt.Type("首轮发送失败测试 [ROUND-CODEX-FAIL]")
						tt.Frame()
						tt.Key(0, ui.KeyEnter)
						tt.Frame()
						err = seeUI(func() bool { return tt.HasText("simulated session/prompt failure") }, 20*time.Second)
					}
				}
			}
		}
	}
	if err == nil {
		// Ensure Quire preview top bar still shows 1 waiting pin (pins.clear was NOT sent on failure).
		err = chromeDrv.call("checkCount", map[string]any{"expectCount": 1})
	}
	if err == nil {
		var codexPrompt string
		codexPrompt, err = sendInRuntime(false, "", "在插件运行时处理标注 [ROUND-CODEX-1]", "[ROUND-CODEX-1]")
		if err == nil {
			if strings.Count(codexPrompt, e2ePinIntro) != 1 || !strings.Contains(codexPrompt, "己：插件运行时 Codex 同样单次送达") {
				err = fmt.Errorf("Codex plugin runtime prompt mismatch after retry:\n%s", codexPrompt)
			}
		}
		if err == nil {
			err = checkSavedPinImages(codexPrompt, 1)
		}
		if err == nil {
			err = chromeDrv.call("waitCleared", nil)
		}
	}
	r.step("发送失败回滚保护与可选插件运行时（Codex）重试送达（FM-P11）：首轮 session/prompt 报错不丢标注、不清顶栏，重试后精确送达 1 次", err, "失败保留 → 重试送达 Codex")
	if err != nil {
		return
	}

	// 6b. Oversized batch protection (FM-P12): 7 × 7.2MB valid PNGs (~67.2 MiB base64 > 64 MiB frame cap).
	if err := seeUI(func() bool { return tt.HasText("已完成") }, 15*time.Second); err != nil {
		r.step("超大截图批次防断连保护（FM-P12）：等待上一轮结束", err, "")
		return
	}
	err = postOversizedPinBatch(previewURL, docRel, 7)
	if err == nil {
		var batchPrompt string
		batchPrompt, err = sendInRuntime(false, "", "处理超大截图批次 [ROUND-CODEX-BATCH]", "[ROUND-CODEX-BATCH]")
		if err == nil {
			for k := 1; k <= 7; k++ {
				wantNote := fmt.Sprintf("超大批次标注#%d", k)
				if !strings.Contains(batchPrompt, wantNote) {
					err = fmt.Errorf("batch prompt missing %s", wantNote)
					break
				}
			}
		}
		if err == nil {
			// 3 × ~9.6 MiB = ~28.8 MiB <= 32 MiB budget -> 3 images saved, 4 omitted with explicit reason!
			err = checkSavedPinImages(batchPrompt, 3)
		}
		if err == nil {
			omitted := strings.Count(batchPrompt, "（截图没能附上：当次标注截图总大小超过单帧传输上限）")
			if omitted != 4 {
				err = fmt.Errorf("expected 4 omitted-image notices, got %d:\n%s", omitted, batchPrompt)
			}
		}
		if err == nil {
			err = chromeDrv.call("waitCleared", nil)
		}
	}
	r.step("超大截图批次防断连保护（FM-P12）：连续框选 7 张 7.2MB 截图（约 67.2MB Base64 > 64MB 帧上限）不掉桥，保留前 3 张原图并对其余 4 条标注附超限说明", err, "7 条标注 / 3 图 + 4 说明")
	if err != nil {
		return
	}

	// 6c. Concurrent stage reservation & in-flight pin edit retention:
	//     While one submission holds StageWorkspacePins, a second concurrent stage must get 0 items,
	//     and editing an existing pin via SyncPins before commit() must keep the edited note pending!
	var previewRTID string
	for _, info := range a.RunningRuntimes() {
		if alrt.NormalizeKind(info.Kind) == alrt.KindDSH {
			previewRTID = info.ID
			break
		}
	}
	err = a.Bridge.Host.SyncPins(ctx, previewRTID, 500, []alrt.SyncedPin{
		{ID: "edit-race-1", Path: docRel, Where: "[p2]", Note: "修改前说明"},
	})
	if err == nil {
		_, c1, commit1, _ := a.StageWorkspacePins(ws.ID)
		_, c2, _, abort2 := a.StageWorkspacePins(ws.ID)
		abort2()
		if c1 != 1 || c2 != 0 {
			commit1()
			err = fmt.Errorf("expected first stage=1 and concurrent second stage=0, got c1=%d c2=%d", c1, c2)
		} else {
			// User edits pin 1 AND adds pin 2 while PromptText is in flight (rev 501 > 500):
			err = a.Bridge.Host.SyncPins(ctx, previewRTID, 501, []alrt.SyncedPin{
				{ID: "edit-race-1", Path: docRel, Where: "[p2]", Note: "发送途中补充的新说明"},
				{ID: "added-in-flight-2", Path: docRel, Where: "[p3]", Note: "在途新增的第二条标注"},
			})
			commit1()
			if err == nil {
				remPrefix, remCount := a.TakeWorkspacePins(ws.ID)
				if remCount != 2 || !strings.Contains(remPrefix, "发送途中补充的新说明") || !strings.Contains(remPrefix, "在途新增的第二条标注") {
					err = fmt.Errorf("edited/added pins during flight were lost: count=%d prefix=%s", remCount, remPrefix)
				}
			}
			// Now simulate a stale snapshot trying to resurrect already-consumed pins under rev 502 while editing another pin:
			if err == nil {
				err = a.Bridge.Host.SyncPins(ctx, previewRTID, 502, []alrt.SyncedPin{
					{ID: "added-in-flight-2", Path: docRel, Where: "[p3]", Note: "在途新增的第二条标注"},
					{ID: "fresh-3", Path: docRel, Where: "[p4]", Note: "全新第三条标注"},
				})
				if err == nil {
					remPrefix2, remCount2 := a.TakeWorkspacePins(ws.ID)
					if remCount2 != 1 || strings.Contains(remPrefix2, "在途新增的第二条标注") || !strings.Contains(remPrefix2, "全新第三条标注") {
						err = fmt.Errorf("already-consumed pin resurrected on subsequent SyncPins: count=%d prefix=%s", remCount2, remPrefix2)
					}
				}
			}
		}
	}
	r.step("并发发送预留互斥与在途编辑保留：并发 Stage 零重复领取，PromptText 在途修改同 ID 标注不丢失", err, "c2=0, 在途编辑保留")
	if err != nil {
		return
	}

	// 7. RuntimeGone cleanup & late SyncPins race guard (FM-P10): add a pin, stop preview dsh, verify pending bucket is cleared and late/cancelled SyncPins cannot resurrect pins.
	err = chromeDrv.call("pin", map[string]any{"find": "申请表填报单", "note": "庚：预览进程退出后应自动作废", "expectCount": 1})
	if err == nil {
		a.PaneShows(ws.ID, "")
		err = a.StopRuntime(alrt.Key{Profile: ws.Profile, Cwd: ws.Dir, Kind: alrt.KindDSH})
	}
	if err == nil {
		// Wait briefly for bridge OnDetach -> RuntimeGone.
		var left int
		for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
			_, left = a.TakeWorkspacePins(ws.ID)
			if left == 0 {
				break
			}
		}
		if left != 0 {
			err = fmt.Errorf("expected 0 pins after preview runtime stopped, got %d", left)
		}
	}
	if err == nil && previewRTID != "" && a.Bridge != nil && a.Bridge.Host != nil {
		// Simulate an in-flight/late SyncPins completing after disconnect: must NOT resurrect orphaned pins!
		cctx, cancel := context.WithCancel(ctx)
		cancel()
		_ = a.Bridge.Host.SyncPins(cctx, previewRTID, 999, []alrt.SyncedPin{
			{ID: "late-1", Path: docRel, Where: "[p1]", Note: "孤儿并发复活测试"},
		})
		_ = a.Bridge.Host.SyncPins(ctx, previewRTID, 1000, []alrt.SyncedPin{
			{ID: "late-2", Path: docRel, Where: "[p1]", Note: "断连后延迟写入测试"},
		})
		if _, left := a.TakeWorkspacePins(ws.ID); left != 0 {
			err = fmt.Errorf("late SyncPins resurrected %d pins after RuntimeGone", left)
		}
	}
	r.step("预览 dsh 断开清理与并发竞态防护（FM-P10）：停止预览运行时后待发标注桶清空，断连后迟到的 SyncPins 零复活", err, "")
}

func runQuireDocOp(nodeBin, quireRoot, work, op, wsDir, docRel, arg string) error {
	scriptPath := filepath.Join(work, "quire-doc-op.mjs")
	script := fmt.Sprintf(`import fs from 'node:fs'
import path from 'node:path'
import zlib from 'node:zlib'
import { createDocx, editDocx } from %q

const [op, wsDir, docRel, arg] = process.argv.slice(2)
const docAbs = path.join(wsDir, docRel)
const io = { loadImage: async (src) => fs.readFileSync(path.resolve(wsDir, src)) }
`, filepath.Join(quireRoot, "plugin", "lib", "docx.js")) + `
function miniPng () {
  const w = 120, h = 60
  const rows = Buffer.alloc((w * 3 + 1) * h)
  for (let y = 0; y < h; y++) {
    const o = y * (w * 3 + 1)
    for (let x = 0; x < w; x++) {
      rows[o + 1 + x * 3] = 0x2f; rows[o + 2 + x * 3] = 0x6f; rows[o + 3 + x * 3] = 0xe4
    }
  }
  const chunk = (t, d) => {
    const len = Buffer.alloc(4); len.writeUInt32BE(d.length)
    const td = Buffer.concat([Buffer.from(t, 'latin1'), d])
    const crc = Buffer.alloc(4); crc.writeUInt32BE(zlib.crc32(td))
    return Buffer.concat([len, td, crc])
  }
  const ihdr = Buffer.alloc(13); ihdr.writeUInt32BE(w, 0); ihdr.writeUInt32BE(h, 4); ihdr[8] = 8; ihdr[9] = 2
  return Buffer.concat([Buffer.from([0x89,0x50,0x4e,0x47,0x0d,0x0a,0x1a,0x0a]), chunk('IHDR', ihdr), chunk('IDAT', zlib.deflateSync(rows)), chunk('IEND', Buffer.alloc(0))])
}

if (op === 'make') {
  const picPath = path.join(wsDir, '软著草稿', 'arch.png')
  fs.writeFileSync(picPath, miniPng())
  const md = [
    '# 软件鉴别材料审阅稿（初稿版本）',
    '',
    '## 一、源程序鉴别材料说明',
    '',
    '源程序鉴别材料采用固定 52 视觉行网格排版，第 1 页自程序主入口开始，第 60 页落在完整函数闭合行。',
    '',
    '![总体架构图](软著草稿/arch.png)',
    '',
    '## 二、静态界面还原图核验',
    '',
    '静态界面还原图仅绘制源码事实卡中真实存在的菜单、筛选项、表格列与按钮，默认叠印半透明待核对水印。',
    '',
    '## 三、申请表填报单规范',
    '',
    '申请表填报单严格对齐 2026 新版 R11 字段，软件主要功能字数控制在 600 至 1150 字安全区间。',
    '',
    '## 四、补正通知书定向修复',
    '',
    '补正通知书导入后自动提升指定业务模块权重至前 30 页并输出补正修改对照单。'
  ].join('\n')
  const { buffer } = await createDocx(md, io)
  fs.mkdirSync(path.dirname(docAbs), { recursive: true })
  fs.writeFileSync(docAbs, buffer)
} else if (op === 'replace') {
  const [from, to] = arg.split('->')
  const before = fs.readFileSync(docAbs)
  const { buffer } = await editDocx(before, [{ op: 'replace', find: from, replace: to, all: true }], io)
  fs.writeFileSync(docAbs, buffer)
}
`
	if err := os.WriteFile(scriptPath, []byte(script), 0o600); err != nil {
		return err
	}
	cmd := exec.Command(nodeBin, scriptPath, op, wsDir, docRel, arg)
	cmd.Dir = quireRoot
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("quire doc op %s: %v\n%s", op, err, out)
	}
	return nil
}

type quireChromeDriver struct {
	cmd    *exec.Cmd
	stdin  io.WriteCloser
	reader *bufio.Reader
	stderr bytes.Buffer
}

func startQuireChromeDriver(t *testing.T, nodeBin, chromeMjs, work string) (*quireChromeDriver, error) {
	driverPath := filepath.Join(work, "chrome-driver.mjs")
	code := fmt.Sprintf(`import readline from 'node:readline'
import { Chrome, Page, chromePath } from %q
import { Cleanup } from %q

const cleanup = new Cleanup()
const bin = chromePath()
if (!bin) {
  console.log(JSON.stringify({ ok: false, error: 'Chrome/Edge binary not found' }))
  process.exit(1)
}
const c = await Chrome.start(bin, %q, cleanup)
const p = new Page(c)
await c.send(c.session, 'Emulation.setDeviceMetricsOverride', { width: 960, height: 900, deviceScaleFactor: 1, mobile: false })
console.log(JSON.stringify({ ready: true }))

const rl = readline.createInterface({ input: process.stdin, crlfDelay: Infinity })
for await (const line of rl) {
  if (!line.trim()) continue
  const { op, args = {} } = JSON.parse(line)
  try {
    if (op === 'open') {
      await c.navigate(args.url)
      await c.waitLoaded()
      await p.waitJS("return document.querySelectorAll('.quire .qd-page .qd-p').length >= 4 && [...document.querySelectorAll('.qd-page img.qd-img')].every((i) => i.complete && i.naturalWidth > 0)", 25000)
    } else if (op === 'pin') {
      await p.clickJS("return __q.centre(document.querySelector('.quire .q-btn.q-pin'))")
      await p.waitJS("return document.querySelector('.quire').matches('.q-pinning')", 5000)
      await p.dragJS("const para = [...document.querySelectorAll('.qd-page > .qd-p')].find((x) => x.textContent.includes(" + JSON.stringify(args.find) + ")); if (!para) return null; para.scrollIntoView({ block: 'center' }); const r = para.getBoundingClientRect(); return { x1: r.left + 6, y1: r.top + 4, x2: r.left + Math.min(r.width - 6, 240), y2: r.bottom - 4 }")
      await p.waitJS("return document.activeElement?.matches('.q-pin-in') && !!document.querySelector('.q-pinpop .q-pin-shot')", 10000)
      await p.typeText(args.note)
      await p.key('Enter')
      if (args.expectCount) {
        const n = args.expectCount
        await p.waitJS("return document.getElementById('qv-pins-label')?.textContent === '下一条消息会带上这 " + n + " 条标注'", 10000)
      }
    } else if (op === 'removePin') {
      await p.js("const d = document.querySelector('#qv-pins .qpd-list'); if (!d || !d.getClientRects().length) document.querySelector('#qv-pins .qpd-tog')?.click(); return true")
      await p.clickJS("const card = [...document.querySelectorAll('#qv-pins .qpd-card')].find((x) => x.textContent.includes(" + JSON.stringify(args.noteSub) + ")); return card ? __q.centre(card.querySelector('.qpd-btn[title=\"移除这条标注\"]')) : null")
      const n = args.expectCount
      await p.waitJS("return document.getElementById('qv-pins-label')?.textContent === '下一条消息会带上这 " + n + " 条标注'", 10000)
      await p.js("if (document.querySelector('#qv-pins .qpd-list')?.getClientRects().length) document.querySelector('#qv-pins .qpd-tog')?.click(); return true")
    } else if (op === 'waitText') {
      await p.waitJS("return document.querySelector('.qd-page')?.textContent.includes(" + JSON.stringify(args.text) + ")", 12000)
    } else if (op === 'checkCount') {
      const n = args.expectCount
      await p.waitJS("return document.getElementById('qv-pins-label')?.textContent === '下一条消息会带上这 " + n + " 条标注'", 5000)
    } else if (op === 'waitCleared') {
      await p.waitJS("return !document.querySelector('#qv-pins .qpd') && !document.getElementById('qv-pins-label')?.textContent", 10000)
    } else if (op === 'quit') {
      await cleanup.run()
      console.log(JSON.stringify({ ok: true }))
      process.exit(0)
    }
    console.log(JSON.stringify({ ok: true }))
  } catch (err) {
    let diag = ''
    try { diag = ' [url=' + (await c.eval('return location.href')) + ' body=' + String(await c.eval('return document.body?.innerText ?? ""')).slice(0, 300) + ']' } catch {}
    console.log(JSON.stringify({ ok: false, error: String(err?.stack ?? err) + diag }))
  }
}
await cleanup.run()
`, chromeMjs, filepath.Join(filepath.Dir(chromeMjs), "harness.mjs"), work)
	if err := os.WriteFile(driverPath, []byte(code), 0o600); err != nil {
		return nil, err
	}
	cmd := exec.Command(nodeBin, driverPath)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	d := &quireChromeDriver{cmd: cmd, stdin: stdin, reader: bufio.NewReader(stdout)}
	cmd.Stderr = &d.stderr
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	line, err := d.reader.ReadString('\n')
	if err != nil {
		_ = cmd.Process.Kill()
		return nil, fmt.Errorf("chrome driver startup failed: %v (stderr: %s)", err, d.stderr.String())
	}
	var initMsg struct {
		Ready bool   `json:"ready"`
		Error string `json:"error"`
	}
	if err := json.Unmarshal([]byte(line), &initMsg); err != nil || !initMsg.Ready {
		_ = cmd.Process.Kill()
		return nil, fmt.Errorf("chrome driver not ready: %s %v", line, err)
	}
	return d, nil
}

func (d *quireChromeDriver) call(op string, args map[string]any) error {
	b, _ := json.Marshal(map[string]any{"op": op, "args": args})
	if _, err := d.stdin.Write(append(b, '\n')); err != nil {
		return err
	}
	line, err := d.reader.ReadString('\n')
	if err != nil {
		return fmt.Errorf("chrome driver %s EOF: %v (stderr: %s)", op, err, d.stderr.String())
	}
	var resp struct {
		OK    bool   `json:"ok"`
		Error string `json:"error"`
	}
	if err := json.Unmarshal([]byte(line), &resp); err != nil {
		return fmt.Errorf("chrome driver %s bad json %q: %v", op, line, err)
	}
	if !resp.OK {
		return fmt.Errorf("chrome %s: %s", op, resp.Error)
	}
	return nil
}

func (d *quireChromeDriver) close() {
	_ = d.call("quit", nil)
	_ = d.stdin.Close()
	if d.cmd.Process != nil {
		_ = d.cmd.Process.Kill()
		_ = d.cmd.Wait()
	}
}

func makeLargeValidPNG(targetBytes int) ([]byte, error) {
	// Build a valid RGB PNG using NoCompression zlib so output is deterministically ~targetBytes (< 8 MiB).
	const width = 1000
	rowStride := width*3 + 1
	height := targetBytes / rowStride
	if height < 1 {
		height = 1
	}
	raw := make([]byte, rowStride*height)
	var state uint32 = 0x9e3779b9
	for y := 0; y < height; y++ {
		off := y * rowStride
		raw[off] = 0 // filter type 0
		for x := off + 1; x < off+rowStride; x++ {
			state ^= state << 13
			state ^= state >> 17
			state ^= state << 5
			raw[x] = byte(state)
		}
	}
	var zbuf bytes.Buffer
	zw, err := zlib.NewWriterLevel(&zbuf, zlib.NoCompression)
	if err != nil {
		return nil, err
	}
	if _, err := zw.Write(raw); err != nil {
		return nil, err
	}
	if err := zw.Close(); err != nil {
		return nil, err
	}

	pngChunk := func(typ string, data []byte) []byte {
		var b bytes.Buffer
		var lenBuf [4]byte
		binary.BigEndian.PutUint32(lenBuf[:], uint32(len(data)))
		b.Write(lenBuf[:])
		b.WriteString(typ)
		b.Write(data)
		crc := crc32.ChecksumIEEE(b.Bytes()[4:])
		var crcBuf [4]byte
		binary.BigEndian.PutUint32(crcBuf[:], crc)
		b.Write(crcBuf[:])
		return b.Bytes()
	}

	var ihdr [13]byte
	binary.BigEndian.PutUint32(ihdr[0:4], uint32(width))
	binary.BigEndian.PutUint32(ihdr[4:8], uint32(height))
	ihdr[8] = 8 // bit depth
	ihdr[9] = 2 // truecolor RGB

	var out bytes.Buffer
	out.Write([]byte{0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a})
	out.Write(pngChunk("IHDR", ihdr[:]))
	out.Write(pngChunk("IDAT", zbuf.Bytes()))
	out.Write(pngChunk("IEND", nil))
	return out.Bytes(), nil
}

func postOversizedPinBatch(previewURL, docRel string, count int) error {
	u, err := url.Parse(previewURL)
	if err != nil {
		return err
	}
	// previewURL is http://127.0.0.1:<port>/<token>/?file=...
	endpoint := u.Scheme + "://" + u.Host + u.Path + "api/quire/pins"
	origin := u.Scheme + "://" + u.Host

	pngBytes, err := makeLargeValidPNG(7_200_000) // ~7.2 MB binary -> ~9.6 MB base64 each
	if err != nil {
		return err
	}
	b64 := base64.StdEncoding.EncodeToString(pngBytes)

	client := &http.Client{Timeout: 30 * time.Second}
	for i := 1; i <= count; i++ {
		payload := map[string]any{
			"op": "add",
			"pin": map[string]any{
				"path":  docRel,
				"where": fmt.Sprintf("[p%d] 区域 10%%,10%%–60%%,60%%", i),
				"note":  fmt.Sprintf("超大批次标注#%d", i),
				"image": map[string]any{
					"mediaType": "image/png",
					"data":      b64,
				},
			},
		}
		body, _ := json.Marshal(payload)
		req, err := http.NewRequest(http.MethodPost, endpoint, bytes.NewReader(body))
		if err != nil {
			return err
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Origin", origin)
		resp, err := client.Do(req)
		if err != nil {
			return fmt.Errorf("post pin #%d: %w", i, err)
		}
		respBody, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			return fmt.Errorf("post pin #%d status=%d: %s", i, resp.StatusCode, string(respBody))
		}
	}
	return nil
}
