//go:build e2e

// End-to-end check of session layers (Charter ADR 0015 phases 1 and 2,
// 验收 1–13) with a scripted fake executor and a real `layerfs`
// (ALCOVE_E2E_LAYERFS_BIN, a 2.0.0-rc.2 release build; skipped without it,
// as on CI). Failure list:
//  1. The executor's working directory is the workspace folder instead of
//     its mount, a turn's changes do not reach the folder at its end, or
//     opening a second layer copies the folder (disk grows with it).
//  2. Two sessions in one folder: changes to different files or different
//     paragraphs are lost; two turns ending at once are not merged one
//     after the other (the second against the first's main); a directory
//     replaced by a file (or a file by a directory) never merges; a merge
//     writes through a symbolic link out of the folder.
//  3. A conflict overwrites the folder's version, or one of 留工作区的 /
//     用会话的 / 两份都留 leaves the wrong content (no 名字.会话修改-… copy),
//     or writes the folder without write permission.
//  4. A user's edit during a turn is overwritten, or not brought into the
//     layer at the next turn; or a prompt queued on a running turn brings
//     it in mid-turn because the task runs at a tier of its own (its
//     process is keyed by the tier its executor keeps to).
//  5. An org workspace without write permission: the folder changes, the
//     state is not 等写入权, a waiting deletion is missing from the diff,
//     or layers.flush does not merge once allowed.
//  6. A sandboxed executor (local Codex, workspace-write) can write the
//     workspace folder through its absolute path.
//  7. After a restart or a mid-turn layerfs-daemon kill, the layer is gone,
//     a checkpointed change or earlier committed turn is lost, dead mount
//     holders remain, or store compact fails.
//  8. A deleted session leaves its mount or branch, a layer with unmerged
//     changes is deleted without discard, or compact reclaims nothing.
//  9. Windows, a folder past the limits or no layerfs still opens a layer
//     or does not say why; a task that fell back runs beside another in
//     the folder instead of after it.
//  10. A git workspace's task gets a layer.
//  11. 撤销这一轮 leaves the folder or the layer as the turn left them, or
//     overwrites a file the folder changed since (no conflict card), or
//     undoes a turn twice; a waiting turn undone still waits to merge; an
//     undo takes back another writer's line merged with the turn, or a
//     turn settled on conflict cards cannot be undone, or leaves what
//     用会话的 wrote into the folder instead of the folder's own version.
//  12. A delivered session (a file Issue's copy) is merged back into the
//     folder, or its snapshot is not exactly the branch's latest commit; a
//     redo on a new base (layerFrom) loses the old layer's changes or the
//     new base, or carries a layer that conflicts with the new base.
//  13. layers.purge leaves a session running, a mount, the org's LayerFS
//     root or mount folder, or touches the personal root; a detach after a
//     plugin died mid-purge leaves them; a blocked org (key past not_after)
//     mounts a layer.
//
// Writes e2e/report/session-layers.md.
package e2e

import (
	"bufio"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/layers"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/permission"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/tasks"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/workspace"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/worktree"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/sidecar"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/sig"
	alrt "github.com/yiyiSmallti/precinct-alcove/internal/runtime"
)

// layerEvents records the App's layer events per session.
type layerEvents struct {
	mu   sync.Mutex
	list map[string][]map[string]any
}

func (e *layerEvents) add(ws, sid string, ev map[string]any) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.list == nil {
		e.list = map[string][]map[string]any{}
	}
	e.list[sid] = append(e.list[sid], ev)
}

func (e *layerEvents) count(sid string) int {
	e.mu.Lock()
	defer e.mu.Unlock()
	return len(e.list[sid])
}

func (e *layerEvents) all(sid string) []map[string]any {
	e.mu.Lock()
	defer e.mu.Unlock()
	return append([]map[string]any(nil), e.list[sid]...)
}

func (e *layerEvents) last(sid string) map[string]any {
	e.mu.Lock()
	defer e.mu.Unlock()
	l := e.list[sid]
	if len(l) == 0 {
		return nil
	}
	return l[len(l)-1]
}

// layerApp is an App with session layers on: the Index settings are taken
// when set but not needed (only fake executors run here).
func layerApp(t *testing.T, work, lfs string, opts app.Config) *app.App {
	t.Helper()
	opts.DataDir = filepath.Join(work, "data")
	opts.AlcoveVersion = alcoveVersion
	if opts.Secrets == nil {
		opts.Secrets = &memSecrets{m: map[string][]byte{}}
	}
	opts.LayerFS = lfs
	opts.Node = os.Getenv("ALCOVE_E2E_NODE")
	opts.IndexBin = os.Getenv("ALCOVE_E2E_INDEX_BIN")
	opts.RuntimeModules = os.Getenv("ALCOVE_RUNTIME_MODULES")
	a, err := app.New(opts)
	if err != nil {
		t.Fatal(err)
	}
	return a
}

func TestSessionLayers(t *testing.T) {
	lfs := os.Getenv("ALCOVE_E2E_LAYERFS_BIN")
	if lfs == "" {
		t.Skip("set ALCOVE_E2E_LAYERFS_BIN to a layerfs 2.0.0-rc.2 build to run the session-layer e2e (CI has none)")
	}
	if runtime.GOOS != "darwin" {
		t.Skip("session layers are macOS-only in phase 1")
	}
	ctx := context.Background()
	work := shortTemp(t)
	// Runs before shortTemp's removal (cleanups run last first).
	t.Cleanup(func() { stopLayerDaemons(work) })
	r := &report{t: t, title: "会话层 e2e：开层、并行、冲突、写入权、重启、清理、退回、撤销这一轮、文件类 Issue 交付、组织清除（ADR 0015 第 1–2 期，验收 1–13）", file: "session-layers.md"}
	ver, _ := exec.Command(lfs, "--version").Output()
	defer r.write(fmt.Sprintf("Alcove · %s/%s · layerfs %s · %s", runtime.GOOS, runtime.GOARCH, strings.TrimSpace(string(ver)), time.Now().UTC().Format(time.RFC3339)))

	pub, priv, _ := ed25519.GenerateKey(nil)
	rec := &recorder{ui: map[string]sidecar.Contribution{}}
	// One secrets store across the restart (the device key lives there).
	cfg := app.Config{TrustedKeys: []ed25519.PublicKey{pub}, Answerer: &scriptedAnswerer{outcome: "allowed-once"}, SidecarUI: rec, Secrets: &memSecrets{m: map[string][]byte{}}, LayerCheckpoint: 2 * time.Second}
	events := &layerEvents{}
	a := layerApp(t, work, lfs, cfg)
	start := func(a *app.App) {
		a.OnLayerEvent = func(ws, sid string, ev map[string]any) { events.add(ws, sid, ev) }
		if err := a.Start(ctx); err != nil {
			t.Fatal(err)
		}
		a.Sidecars.Services.Log = rec.log
	}
	start(a)
	defer func() { a.Close() }()
	// Every mount this run made comes off at the end, even after a failure.
	defer func() {
		out, _ := exec.Command("mount").Output()
		for _, line := range strings.Split(string(out), "\n") {
			if _, rest, ok := strings.Cut(line, " on "); ok {
				if p, _, ok := strings.Cut(rest, " ("); ok && strings.HasPrefix(p, work) {
					exec.Command("umount", "-f", p).Run()
				}
			}
		}
	}()

	// The scripted executor: a fast one and a slow one (a long turn).
	fakeBin := filepath.Join(work, "fakeruntime")
	build := exec.Command("go", "build", "-o", fakeBin, "./fakeruntime")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("building fakeruntime: %v: %s", err, out)
	}
	rtLog := filepath.Join(work, "runtime.log")
	register := func(a *app.App) {
		for _, k := range []struct {
			kind string
			ms   int
		}{{"fakelayer", 300}, {"fakeslow", 2500}, {"fakelong", 30000}} {
			spec := alrt.ProviderSpec{
				Kind: k.kind, Title: k.kind, Plugin: "@precinct/e2e", Command: fakeBin,
				Env:  []string{"FAKE_RUNTIME_STATUS=1", fmt.Sprintf("FAKE_RUNTIME_BUSY_MS=%d", k.ms), "FAKE_RUNTIME_LOG=" + rtLog},
				Mode: "native", ReadOnly: true,
			}
			if err := a.Runtimes.RegisterProvider(spec); err != nil {
				t.Fatal(err)
			}
		}
	}
	register(a)

	// ---------- helpers ----------
	newWS := func(name string, files map[string]string) *workspace.Workspace {
		dir := filepath.Join(work, name)
		os.MkdirAll(dir, 0o755)
		for rel, body := range files {
			p := filepath.Join(dir, filepath.FromSlash(rel))
			os.MkdirAll(filepath.Dir(p), 0o755)
			os.WriteFile(p, []byte(body), 0o644)
		}
		w, err := a.CreateWorkspace(ctx, name, dir)
		if err != nil {
			t.Fatal(err)
		}
		return w
	}
	newTask := func(w *workspace.Workspace, id, kind string) {
		if err := a.Tasks.Put(w.ID, tasks.Task{ID: id, Title: id, Runtime: kind, CreatedAt: time.Now(), UpdatedAt: time.Now()}); err != nil {
			t.Fatal(err)
		}
	}
	open := func(w *workspace.Workspace, sid string) (*alrt.Process, error) {
		return a.OpenSessionRuntime(ctx, w.ID, sid, "")
	}
	script := func(lines ...string) string { return "#script\n" + strings.Join(lines, "\n") }
	write := func(rel, body string) string { return "write " + rel + " " + strconv.Quote(body) }
	// prompt sends one turn and waits for the layer event of its end.
	prompt := func(p *alrt.Process, sid, text string) (map[string]any, error) {
		n := events.count(sid)
		if _, err := p.PromptText(ctx, sid, text); err != nil {
			return nil, err
		}
		if err := waitFor(func() bool { return events.count(sid) > n }, 90*time.Second); err != nil {
			return nil, fmt.Errorf("no layer event for %s: %w", sid, err)
		}
		return events.last(sid), nil
	}
	// waitEvent waits for session sid's event count to pass n.
	waitEvent := func(sid string, n int) (map[string]any, error) {
		if err := waitFor(func() bool { return events.count(sid) > n }, 90*time.Second); err != nil {
			return nil, fmt.Errorf("no layer event for %s: %w", sid, err)
		}
		return events.last(sid), nil
	}
	action := func(ev map[string]any) string {
		if ev == nil {
			return ""
		}
		s, _ := ev["result"].(string)
		return s
	}
	read := func(p string) string { raw, _ := os.ReadFile(p); return string(raw) }
	inFolder := func(w *workspace.Workspace, rel string) string {
		return read(filepath.Join(w.Dir, filepath.FromSlash(rel)))
	}
	cwdOf := func(sid string) string {
		f, err := os.Open(rtLog)
		if err != nil {
			return ""
		}
		defer f.Close()
		last := ""
		sc := bufio.NewScanner(f)
		sc.Buffer(make([]byte, 1<<20), 1<<20)
		for sc.Scan() {
			if rest, ok := strings.CutPrefix(sc.Text(), "cwd "+sid+" "); ok {
				last = rest
			}
		}
		return last
	}
	// promptAt is when session sid's first prompt reached its executor
	// (UnixNano), 0 before.
	promptAt := func(sid string) int64 {
		raw, _ := os.ReadFile(rtLog)
		for _, line := range strings.Split(string(raw), "\n") {
			if rest, ok := strings.CutPrefix(line, "prompt "+sid+" "); ok {
				at, _, _ := strings.Cut(rest, " ")
				n, _ := strconv.ParseInt(at, 10, 64)
				return n
			}
		}
		return 0
	}
	// openCwd opens a session that gets no layer and answers the working
	// directory its executor saw on a first prompt.
	openCwd := func(w *workspace.Workspace, sid string) (string, error) {
		p, err := open(w, sid)
		if err != nil {
			return "", err
		}
		if _, err := p.PromptText(ctx, sid, "你好"); err != nil {
			return "", err
		}
		err = waitFor(func() bool { return cwdOf(sid) != "" }, 30*time.Second)
		return cwdOf(sid), err
	}
	session := func(w *workspace.Workspace, sid string) layers.Session {
		s, _ := a.Layers.Get(w.ID, sid)
		return s
	}
	cliOf := func(w *workspace.Workspace) *layers.CLI {
		root := a.Layers.PersonalRoot()
		if w.OwnerName() != workspace.Personal {
			root = a.Layers.OrgRoot(w.ID)
		}
		return &layers.CLI{Bin: lfs, Root: root}
	}
	mainHead := func(w *workspace.Workspace, sid string) string {
		s := session(w, sid)
		h, err := cliOf(w).Head(ctx, s.Project, "main")
		if err != nil {
			return "?" + err.Error()
		}
		return h
	}
	short := func(h string) string {
		if len(h) > 12 {
			return h[:12]
		}
		return h
	}
	// manifest is the folder's hash list for the report.
	manifest := func(w *workspace.Workspace) string {
		m, err := layers.Scan(w.Dir, nil, layers.Limits{})
		if err != nil {
			return err.Error()
		}
		var keys []string
		for k := range m {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		var b []string
		for _, k := range keys {
			b = append(b, k+"="+m[k].SHA256[:8])
		}
		return strings.Join(b, " ")
	}
	mounted := func(p string) bool {
		out, _ := exec.Command("mount").Output()
		return strings.Contains(string(out), " on "+p+" (")
	}
	randomBytes := func(n int) []byte { b := make([]byte, n); rand.Read(b); return b }

	// ================= 1. 开层 =================
	big := randomBytes(24 << 20)
	ws := newWS("personal", map[string]string{
		"a.txt":    "a0\n",
		"b.txt":    "b0\n",
		"doc.md":   "# 文档\n\n第一段 原文。\n\n中间 不动 一\n中间 不动 二\n中间 不动 三\n\n第三段 原文。\n",
		"line.txt": "同一行 原文\n",
	})
	os.WriteFile(filepath.Join(ws.Dir, "big.bin"), big, 0o644)
	for _, id := range []string{"t1", "t2"} {
		newTask(ws, id, "fakelayer")
	}
	infoBefore := a.LayerWorkspaceInfo(ws.ID)
	p1, err := open(ws, "t1")
	s1 := session(ws, "t1")
	infoAfter := a.LayerWorkspaceInfo(ws.ID)
	sizeAfterFirst, _ := a.LayerSpace(ws.ID)
	var ev map[string]any
	if err == nil {
		ev, err = prompt(p1, "t1", script(write("a.txt", "a1 由 t1 改\n"), write("new/one.txt", "t1 新建\n")))
	}
	detail := ""
	if err == nil {
		detail = fmt.Sprintf("cwd=%s；mount=%s；事件=%v；文件夹清单：%s", cwdOf("t1"), s1.Mount, ev, manifest(ws))
		switch {
		case !infoBefore.Eligible || infoBefore.Initialized:
			err = fmt.Errorf("before first open info=%+v, want eligible & uninitialized", infoBefore)
		case !infoAfter.Eligible || !infoAfter.Initialized || sizeAfterFirst <= 0:
			err = fmt.Errorf("after first open info=%+v space=%d", infoAfter, sizeAfterFirst)
		case cwdOf("t1") != s1.Mount:
			err = fmt.Errorf("executor cwd %q, want the mount %q", cwdOf("t1"), s1.Mount)
		case !mounted(s1.Mount):
			err = fmt.Errorf("%s not mounted", s1.Mount)
		case action(ev) != "merged":
			err = fmt.Errorf("event %v, want merged", ev)
		case inFolder(ws, "a.txt") != "a1 由 t1 改\n" || inFolder(ws, "new/one.txt") != "t1 新建\n":
			err = fmt.Errorf("folder a.txt=%q new/one.txt=%q", inFolder(ws, "a.txt"), inFolder(ws, "new/one.txt"))
		}
	}
	r.step("1 开层：执行者工作目录是挂载目录，改两个文件一轮结束后出现在工作区文件夹", err, detail)

	var p2 *alrt.Process
	p2, err = open(ws, "t2")
	sizeAfterSecond := a.Layers.Size(layers.Workspace{ID: ws.ID, Dir: ws.Dir})
	grew := sizeAfterSecond - sizeAfterFirst
	if err == nil && grew > 2<<20 {
		err = fmt.Errorf("opening a second layer grew the store by %d bytes (folder has a %d MiB file)", grew, len(big)>>20)
	}
	r.step("1 开层：再开一个会话层不随文件夹大小增长", err, fmt.Sprintf("文件夹含 %d MiB 文件；第一个层后存储 %d 字节，第二个层后 %d 字节（+%d）", len(big)>>20, sizeAfterFirst, sizeAfterSecond, grew))

	// ================= 2. 并行 =================
	// Different files, both at once.
	p1, err = open(ws, "t1")
	if err == nil {
		p2, err = open(ws, "t2")
	}
	var wg sync.WaitGroup
	var e1, e2 error
	var ev1, ev2 map[string]any
	if err == nil {
		wg.Add(2)
		go func() { defer wg.Done(); ev1, e1 = prompt(p1, "t1", script(write("a.txt", "a2 由 t1 改\n"))) }()
		go func() { defer wg.Done(); ev2, e2 = prompt(p2, "t2", script(write("b.txt", "b2 由 t2 改\n"))) }()
		wg.Wait()
		err = errors.Join(e1, e2)
	}
	if err == nil && (action(ev1) != "merged" || action(ev2) != "merged" || inFolder(ws, "a.txt") != "a2 由 t1 改\n" || inFolder(ws, "b.txt") != "b2 由 t2 改\n") {
		err = fmt.Errorf("events %v / %v; a.txt=%q b.txt=%q", ev1, ev2, inFolder(ws, "a.txt"), inFolder(ws, "b.txt"))
	}
	r.step("2 并行：两个任务同时结束、各改不同文件，两份改动都在文件夹里", err, manifest(ws))

	// Different paragraphs of one Markdown file.
	doc := inFolder(ws, "doc.md")
	p1, err = open(ws, "t1")
	if err == nil {
		p2, err = open(ws, "t2")
	}
	if err == nil {
		wg.Add(2)
		go func() {
			defer wg.Done()
			ev1, e1 = prompt(p1, "t1", script(write("doc.md", strings.Replace(doc, "第一段 原文。", "第一段 t1 改过。", 1))))
		}()
		go func() {
			defer wg.Done()
			ev2, e2 = prompt(p2, "t2", script(write("doc.md", strings.Replace(doc, "第三段 原文。", "第三段 t2 改过。", 1))))
		}()
		wg.Wait()
		err = errors.Join(e1, e2)
	}
	want := strings.Replace(strings.Replace(doc, "第一段 原文。", "第一段 t1 改过。", 1), "第三段 原文。", "第三段 t2 改过。", 1)
	if err == nil && inFolder(ws, "doc.md") != want {
		err = fmt.Errorf("doc.md = %q, want both paragraphs (%v / %v)", inFolder(ws, "doc.md"), ev1, ev2)
	}
	r.step("2 并行：同一 Markdown 的不同段落，逐行合并成功", err, fmt.Sprintf("事件 %v / %v", action(ev1), action(ev2)))

	// The same line, both turns ending at once.
	p1, err = open(ws, "t1")
	if err == nil {
		p2, err = open(ws, "t2")
	}
	h0 := mainHead(ws, "t1")
	heads := map[string]string{}
	var hmu sync.Mutex
	a.OnLayerEvent = func(w, sid string, ev map[string]any) {
		if w == ws.ID && (sid == "t1" || sid == "t2") {
			s, _ := a.Layers.Get(w, sid)
			if h, err := cliOf(ws).Head(ctx, s.Project, "main"); err == nil {
				hmu.Lock()
				heads[sid] = h
				hmu.Unlock()
			}
		}
		events.add(w, sid, ev)
	}
	if err == nil {
		wg.Add(2)
		go func() { defer wg.Done(); ev1, e1 = prompt(p1, "t1", script(write("line.txt", "同一行 t1 的\n"))) }()
		go func() { defer wg.Done(); ev2, e2 = prompt(p2, "t2", script(write("line.txt", "同一行 t2 的\n"))) }()
		wg.Wait()
		err = errors.Join(e1, e2)
	}
	a.OnLayerEvent = func(w, sid string, ev map[string]any) { events.add(w, sid, ev) }
	winner, loser := "", ""
	switch {
	case action(ev1) == "merged" && action(ev2) == "conflict":
		winner, loser = "t1", "t2"
	case action(ev2) == "merged" && action(ev1) == "conflict":
		winner, loser = "t2", "t1"
	}
	detail = fmt.Sprintf("main 合并前 %s；%s 合回后 %s；%s 出冲突时 %s", short(h0), winner, short(heads[winner]), loser, short(heads[loser]))
	if err == nil {
		switch {
		case winner == "":
			err = fmt.Errorf("events %v / %v, want one merged and one conflict", ev1, ev2)
		case inFolder(ws, "line.txt") != "同一行 "+winner+" 的\n":
			err = fmt.Errorf("line.txt = %q, want %s's", inFolder(ws, "line.txt"), winner)
		case heads[winner] == h0 || heads[winner] == "":
			err = fmt.Errorf("main did not move with the first merge")
		case heads[loser] != heads[winner]:
			err = fmt.Errorf("the second merge saw main %s, not the first's result %s", heads[loser], heads[winner])
		case session(ws, loser).State != layers.StateConflict:
			err = fmt.Errorf("%s state %s", loser, session(ws, loser).State)
		}
	}
	r.step("2 并行：同一行、同时结束，先合回的留在文件夹，后一个出冲突卡；两次合并的 main 先后两个版本", err, detail)

	// ================= 3. 冲突 =================
	// 留工作区的, on the conflict above.
	if loser != "" {
		cs := session(ws, loser).Conflicts
		err = nil
		if len(cs) != 1 || strings.TrimPrefix(cs[0].Path, "/") != "line.txt" {
			err = fmt.Errorf("conflicts %v", cs)
		}
		if err == nil {
			n := events.count(loser)
			err = a.ResolveLayerConflict(ctx, ws.ID, loser, cs[0].Path, layers.KeepWorkspace)
			if err == nil && events.count(loser) <= n {
				err = fmt.Errorf("no event after resolving")
			}
		}
		if err == nil && (inFolder(ws, "line.txt") != "同一行 "+winner+" 的\n" || session(ws, loser).State != layers.StateMerged) {
			err = fmt.Errorf("line.txt=%q state=%s", inFolder(ws, "line.txt"), session(ws, loser).State)
		}
		if err == nil && read(filepath.Join(session(ws, loser).Mount, "line.txt")) != "同一行 "+winner+" 的\n" {
			err = fmt.Errorf("the layer did not take the folder's version")
		}
		r.step("3 冲突：同一行，选「留工作区的」后文件夹不变，会话层跟上，合回继续", err, fmt.Sprintf("冲突 %v", cs))
	} else {
		r.skip("3 冲突：同一行，选「留工作区的」", "上一步没有出冲突")
	}

	// A docx (binary) both sides changed: 用会话的.
	docx0 := append([]byte("PK\x03\x04\x00\x00"), randomBytes(4096)...)
	docxA := append([]byte("PK\x03\x04\x00\x01"), randomBytes(4096)...)
	docxB := append([]byte("PK\x03\x04\x00\x02"), randomBytes(4096)...)
	os.WriteFile(filepath.Join(ws.Dir, "报告.docx"), docx0, 0o644)
	srcA, srcB := filepath.Join(work, "docxA"), filepath.Join(work, "docxB")
	os.WriteFile(srcA, docxA, 0o644)
	os.WriteFile(srcB, docxB, 0o644)
	p1, err = open(ws, "t1")
	if err == nil {
		p2, err = open(ws, "t2")
	}
	if err == nil {
		ev1, err = prompt(p1, "t1", script("copy "+srcA+" 报告.docx"))
	}
	if err == nil {
		ev2, err = prompt(p2, "t2", script("copy "+srcB+" 报告.docx"))
	}
	var kinds []layers.Conflict
	if err == nil {
		kinds = session(ws, "t2").Conflicts
		if action(ev1) != "merged" || action(ev2) != "conflict" || len(kinds) != 1 {
			err = fmt.Errorf("events %v / %v conflicts %v", ev1, ev2, kinds)
		} else if read(filepath.Join(ws.Dir, "报告.docx")) != string(docxA) {
			err = fmt.Errorf("the folder's docx is not t1's while the conflict waits")
		}
	}
	if err == nil {
		err = a.ResolveLayerConflict(ctx, ws.ID, "t2", kinds[0].Path, layers.UseSession)
	}
	if err == nil && (read(filepath.Join(ws.Dir, "报告.docx")) != string(docxB) || session(ws, "t2").State != layers.StateMerged) {
		err = fmt.Errorf("after 用会话的 the folder's docx is not t2's (state %s)", session(ws, "t2").State)
	}
	r.step("3 冲突：同一个 docx，冲突时文件夹留先合回的；选「用会话的」后文件夹换成会话的", err, fmt.Sprintf("冲突 %v", kinds))

	// The same line again: 两份都留.
	p1, err = open(ws, "t1")
	if err == nil {
		p2, err = open(ws, "t2")
	}
	if err == nil {
		ev1, err = prompt(p1, "t1", script(write("line.txt", "第三次 t1\n")))
	}
	if err == nil {
		ev2, err = prompt(p2, "t2", script(write("line.txt", "第三次 t2\n")))
	}
	var side string
	if err == nil && action(ev2) != "conflict" {
		err = fmt.Errorf("events %v / %v", ev1, ev2)
	}
	if err == nil {
		err = a.ResolveLayerConflict(ctx, ws.ID, "t2", "/line.txt", layers.KeepBoth)
	}
	if err == nil {
		ents, _ := os.ReadDir(ws.Dir)
		for _, e := range ents {
			if strings.HasPrefix(e.Name(), "line.会话修改-") && strings.HasSuffix(e.Name(), ".txt") {
				side = e.Name()
			}
		}
		switch {
		case side == "":
			err = fmt.Errorf("no line.会话修改-….txt beside line.txt")
		case inFolder(ws, side) != "第三次 t2\n" || inFolder(ws, "line.txt") != "第三次 t1\n":
			err = fmt.Errorf("line.txt=%q %s=%q", inFolder(ws, "line.txt"), side, inFolder(ws, side))
		}
	}
	r.step("3 冲突：选「两份都留」，工作区的留在原处，旁边多出「名字.会话修改-…」", err, side)

	// ================= 4. 用户同时改 =================
	newTask(ws, "t3", "fakeslow")
	p3, err := open(ws, "t3")
	doc = inFolder(ws, "doc.md")
	if err == nil {
		n := events.count("t3")
		if _, err = p3.PromptText(ctx, "t3", script(write("doc.md", strings.Replace(doc, "第三段 t2 改过。", "第三段 t3 长任务改。", 1)))); err == nil {
			time.Sleep(500 * time.Millisecond) // the turn is running
			os.WriteFile(filepath.Join(ws.Dir, "doc.md"), []byte(strings.Replace(doc, "第一段 t1 改过。", "第一段 用户手改。", 1)), 0o644)
			os.WriteFile(filepath.Join(ws.Dir, "用户新建.txt"), []byte("用户\n"), 0o644)
			ev, err = waitEvent("t3", n)
		}
	}
	want = strings.Replace(strings.Replace(doc, "第一段 t1 改过。", "第一段 用户手改。", 1), "第三段 t2 改过。", "第三段 t3 长任务改。", 1)
	if err == nil && (action(ev) != "merged" || inFolder(ws, "doc.md") != want || inFolder(ws, "用户新建.txt") != "用户\n") {
		err = fmt.Errorf("event %v doc.md=%q", ev, inFolder(ws, "doc.md"))
	}
	r.step("4 用户同时改：一轮进行中用户在文件夹里改另一段、新建文件，合回后都保留", err, manifest(ws))
	os.WriteFile(filepath.Join(ws.Dir, "用户第二次.txt"), []byte("下一轮前\n"), 0o644)
	_, err = open(ws, "t3")
	if err == nil {
		m := session(ws, "t3").Mount
		if read(filepath.Join(m, "用户第二次.txt")) != "下一轮前\n" || read(filepath.Join(m, "doc.md")) != want {
			err = fmt.Errorf("the next turn's layer lacks the user's change")
		}
	}
	r.step("4 用户同时改：下一轮开始时，用户的改动已带进会话层", err, "")

	// ================= 11. 撤销这一轮（第 2 期） =================
	os.WriteFile(filepath.Join(ws.Dir, "撤销甲.txt"), []byte("甲 原文\n"), 0o644)
	os.WriteFile(filepath.Join(ws.Dir, "撤销乙.txt"), []byte("乙 第一行\n乙 原文\n乙 末行\n"), 0o644)
	os.WriteFile(filepath.Join(ws.Dir, "撤销丙.txt"), []byte("丙 会被这一轮删\n"), 0o644)
	newTask(ws, "u1", "fakelayer")
	pu, err := open(ws, "u1")
	var before string
	if err == nil {
		before = manifest(ws)
		ev, err = prompt(pu, "u1", script(write("撤销甲.txt", "甲 会话改\n"), write("撤销新/新.txt", "这一轮新建\n"), "rm 撤销丙.txt"))
	}
	if err == nil && (action(ev) != "merged" || inFolder(ws, "撤销甲.txt") != "甲 会话改\n") {
		err = fmt.Errorf("u1 turn event %v", ev)
	}
	var undoDetail string
	if err == nil {
		n := events.count("u1")
		if err = a.UndoLayerTurn(ctx, ws.ID, "u1"); err == nil {
			_, err = waitEvent("u1", n)
		}
		u := session(ws, "u1")
		after := manifest(ws)
		undoDetail = fmt.Sprintf("撤销前 %s；撤销后 %s；事件 %v", before, after, events.last("u1"))
		switch {
		case err != nil:
		case after != before:
			err = fmt.Errorf("the folder is not back to before the turn:\nbefore %s\nafter  %s", before, after)
		case fileExists(filepath.Join(ws.Dir, "撤销新")):
			err = fmt.Errorf("the folder the turn made is still there")
		case read(filepath.Join(u.Mount, "撤销甲.txt")) != "甲 原文\n" || fileExists(filepath.Join(u.Mount, "撤销新/新.txt")) || read(filepath.Join(u.Mount, "撤销丙.txt")) != "丙 会被这一轮删\n":
			err = fmt.Errorf("the layer is not back to before the turn")
		case len(u.Old) != 1 || u.Branch == s1.Branch || u.Undoable():
			err = fmt.Errorf("session after undo: branch %s old %v turns %v", u.Branch, u.Old, u.Turns)
		}
	}
	r.step("11 撤销这一轮：一轮已合回（改、新建、删除），撤销后工作区回到这一轮之前，会话层也回去", err, undoDetail)

	// Each prompt opens the session's runtime first, as the window and the
	// plugins' session.prompt do: that starts the turn (带入, its start).
	if err == nil {
		pu, err = open(ws, "u1")
	}
	if err == nil {
		ev, err = prompt(pu, "u1", script(write("撤销乙.txt", "乙 第一行\n乙 会话改\n乙 末行\n")))
	}
	if err == nil && action(ev) != "merged" {
		err = fmt.Errorf("u1 second turn %v", ev)
	}
	var cs []layers.Conflict
	if err == nil {
		// The folder changes the same line after the merge back.
		os.WriteFile(filepath.Join(ws.Dir, "撤销乙.txt"), []byte("乙 第一行\n乙 用户后改\n乙 末行\n"), 0o644)
		n := events.count("u1")
		if err = a.UndoLayerTurn(ctx, ws.ID, "u1"); err == nil {
			ev, err = waitEvent("u1", n+1) // undone, then the merge back's
		}
		cs = session(ws, "u1").Conflicts
		switch {
		case err != nil:
		case action(ev) != "conflict" || len(cs) != 1 || cs[0].Path != "/撤销乙.txt":
			err = fmt.Errorf("event %v conflicts %v, want a conflict on 撤销乙.txt", ev, cs)
		case inFolder(ws, "撤销乙.txt") != "乙 第一行\n乙 用户后改\n乙 末行\n":
			err = fmt.Errorf("the folder's later change was overwritten: %q", inFolder(ws, "撤销乙.txt"))
		}
	}
	if err == nil {
		err = a.ResolveLayerConflict(ctx, ws.ID, "u1", "/撤销乙.txt", layers.KeepWorkspace)
		if st := session(ws, "u1"); err == nil && (st.State != layers.StateMerged || inFolder(ws, "撤销乙.txt") != "乙 第一行\n乙 用户后改\n乙 末行\n") {
			err = fmt.Errorf("after 留工作区的: state %s 撤销乙=%q", st.State, inFolder(ws, "撤销乙.txt"))
		}
	}
	r.step("11 撤销这一轮：工作区后来又改过的文件出冲突卡，工作区的版本留在原处；选「留工作区的」后合回完成", err, fmt.Sprintf("冲突 %v", cs))
	if err == nil {
		if uerr := a.UndoLayerTurn(ctx, ws.ID, "u1"); !errors.Is(uerr, layers.ErrNothingToUndo) {
			err = fmt.Errorf("a third undo answered %v, want nothing to undo", uerr)
		}
	}
	r.step("11 撤销这一轮：撤销过的轮不能再撤（只撤最后结束的一轮）", err, "")

	// The user changes another line of the same file during the turn: the
	// merge back combines both, and undoing the turn takes back only its own
	// line.
	os.WriteFile(filepath.Join(ws.Dir, "撤销丁.txt"), []byte("丁 一 原文\n丁 二\n丁 三 原文\n"), 0o644)
	newTask(ws, "u2", "fakeslow")
	pu2, err := open(ws, "u2")
	if err == nil {
		n := events.count("u2")
		if _, err = pu2.PromptText(ctx, "u2", script(write("撤销丁.txt", "丁 一 会话改\n丁 二\n丁 三 原文\n"))); err == nil {
			time.Sleep(500 * time.Millisecond) // the turn is running
			os.WriteFile(filepath.Join(ws.Dir, "撤销丁.txt"), []byte("丁 一 原文\n丁 二\n丁 三 用户改\n"), 0o644)
			ev, err = waitEvent("u2", n)
		}
	}
	if err == nil && (action(ev) != "merged" || inFolder(ws, "撤销丁.txt") != "丁 一 会话改\n丁 二\n丁 三 用户改\n") {
		err = fmt.Errorf("u2 turn %v 撤销丁=%q", ev, inFolder(ws, "撤销丁.txt"))
	}
	if err == nil {
		err = a.UndoLayerTurn(ctx, ws.ID, "u2")
	}
	if err == nil && inFolder(ws, "撤销丁.txt") != "丁 一 原文\n丁 二\n丁 三 用户改\n" {
		err = fmt.Errorf("after undo 撤销丁=%q, want the turn's line back and the user's kept", inFolder(ws, "撤销丁.txt"))
	}
	r.step("11 撤销这一轮：同一文件里与这一轮一起合回的别处改动（用户改的另一行）撤销后还在，只撤这一轮自己的行", err, strconv.Quote(inFolder(ws, "撤销丁.txt")))

	// A task at 确认每一步 on an executor that keeps only to read-only: its
	// process is keyed read-only. A prompt queued on its running turn finds
	// that process busy and brings nothing in; the next turn does.
	a.Tasks.Put(ws.ID, tasks.Task{ID: "q1", Title: "q1", Runtime: "fakeslow", Permission: permission.Ask, CreatedAt: time.Now(), UpdatedAt: time.Now()})
	pq, err := open(ws, "q1")
	queued := filepath.Join(ws.Dir, "排队带入.txt")
	var tier string
	if err == nil {
		tier = pq.Spec.Permission
		if _, err = pq.PromptText(ctx, "q1", script()); err == nil {
			err = waitFor(pq.Busy, 5*time.Second)
		}
	}
	if err == nil {
		os.WriteFile(queued, []byte("轮中写的\n"), 0o644)
		_, err = open(ws, "q1") // what a prompt queued on the turn does first
	}
	if err == nil {
		mount := session(ws, "q1").Mount
		switch {
		case !pq.Busy():
			err = fmt.Errorf("the turn ended before the queued prompt")
		case fileExists(filepath.Join(mount, "排队带入.txt")):
			err = fmt.Errorf("the queued prompt brought the folder in mid-turn (runtime keyed %q)", tier)
		}
	}
	if err == nil {
		err = waitFor(func() bool { return !pq.Busy() }, 30*time.Second)
	}
	if err == nil {
		if _, err = open(ws, "q1"); err == nil && !fileExists(filepath.Join(session(ws, "q1").Mount, "排队带入.txt")) {
			err = fmt.Errorf("the next turn did not bring 排队带入.txt in")
		}
	}
	os.Remove(queued)
	r.step("4 带入：任务有自己的权限档位（确认每一步，执行者按「"+permission.Labels[permission.Norm(tier)]+"」跑），排在运行中这一轮后面的消息不带入；下一轮才带入", err, "")

	// A turn whose merge back met conflict cards, settled 用会话的 on one
	// file and 留工作区的 on another: undoing it gives the first back what the
	// folder held before 用会话的 (the user's version), leaves the second as
	// the folder kept it, and takes the turn's other change back.
	for name, body := range map[string]string{"撤销戊.txt": "戊 原文\n", "撤销庚.txt": "庚 原文\n", "撤销己.txt": "己 原文\n"} {
		os.WriteFile(filepath.Join(ws.Dir, name), []byte(body), 0o644)
	}
	newTask(ws, "u3", "fakeslow")
	pu3, err := open(ws, "u3")
	if err == nil {
		n := events.count("u3")
		if _, err = pu3.PromptText(ctx, "u3", script(write("撤销戊.txt", "戊 会话改\n"), write("撤销庚.txt", "庚 会话改\n"), write("撤销己.txt", "己 会话改\n"))); err == nil {
			time.Sleep(500 * time.Millisecond) // the turn is running
			os.WriteFile(filepath.Join(ws.Dir, "撤销戊.txt"), []byte("戊 用户改\n"), 0o644)
			os.WriteFile(filepath.Join(ws.Dir, "撤销庚.txt"), []byte("庚 用户改\n"), 0o644)
			ev, err = waitEvent("u3", n)
		}
	}
	if err == nil && (action(ev) != "conflict" || len(session(ws, "u3").Conflicts) != 2) {
		err = fmt.Errorf("u3 turn %v conflicts %v, want 撤销戊 and 撤销庚", ev, session(ws, "u3").Conflicts)
	}
	if err == nil {
		err = a.ResolveLayerConflict(ctx, ws.ID, "u3", "/撤销戊.txt", layers.UseSession)
	}
	if err == nil {
		err = a.ResolveLayerConflict(ctx, ws.ID, "u3", "/撤销庚.txt", layers.KeepWorkspace)
	}
	if st := session(ws, "u3"); err == nil && (st.State != layers.StateMerged || inFolder(ws, "撤销戊.txt") != "戊 会话改\n" || inFolder(ws, "撤销己.txt") != "己 会话改\n") {
		err = fmt.Errorf("after the cards: state %s 戊=%q 己=%q", st.State, inFolder(ws, "撤销戊.txt"), inFolder(ws, "撤销己.txt"))
	}
	if err == nil {
		err = a.UndoLayerTurn(ctx, ws.ID, "u3")
	}
	settledDetail := fmt.Sprintf("戊=%q 庚=%q 己=%q", inFolder(ws, "撤销戊.txt"), inFolder(ws, "撤销庚.txt"), inFolder(ws, "撤销己.txt"))
	if st := session(ws, "u3"); err == nil && (inFolder(ws, "撤销戊.txt") != "戊 用户改\n" || inFolder(ws, "撤销庚.txt") != "庚 用户改\n" || inFolder(ws, "撤销己.txt") != "己 原文\n" || st.State != layers.StateMerged) {
		err = fmt.Errorf("after undo %s state %s conflicts %v", settledDetail, st.State, st.Conflicts)
	}
	r.step("11 撤销这一轮：合回时出过冲突卡的一轮也能撤销：「用会话的」那份换回当时工作区的版本，「留工作区的」不动，这一轮别的改动撤回", err, settledDetail)

	// A turn not merged back yet whose conflict card wrote 用会话的 into the
	// folder for two of its three files: undoing it puts the folder's own
	// version back where the folder did not change since, and shows a
	// conflict card where it did.
	for _, x := range []string{"辛", "壬", "癸"} {
		os.WriteFile(filepath.Join(ws.Dir, "撤销"+x+".txt"), []byte(x+" 原文\n"), 0o644)
	}
	newTask(ws, "u4", "fakeslow")
	pu4, err := open(ws, "u4")
	if err == nil {
		n := events.count("u4")
		if _, err = pu4.PromptText(ctx, "u4", script(write("撤销辛.txt", "辛 会话改\n"), write("撤销壬.txt", "壬 会话改\n"), write("撤销癸.txt", "癸 会话改\n"))); err == nil {
			time.Sleep(500 * time.Millisecond)
			for _, x := range []string{"辛", "壬", "癸"} {
				os.WriteFile(filepath.Join(ws.Dir, "撤销"+x+".txt"), []byte(x+" 用户改\n"), 0o644)
			}
			ev, err = waitEvent("u4", n)
		}
	}
	if err == nil && (action(ev) != "conflict" || len(session(ws, "u4").Conflicts) != 3) {
		err = fmt.Errorf("u4 turn %v conflicts %v, want three", ev, session(ws, "u4").Conflicts)
	}
	for _, x := range []string{"辛", "癸"} {
		if err == nil {
			err = a.ResolveLayerConflict(ctx, ws.ID, "u4", "/撤销"+x+".txt", layers.UseSession)
		}
	}
	if st := session(ws, "u4"); err == nil && (st.State != layers.StateConflict || inFolder(ws, "撤销辛.txt") != "辛 会话改\n") {
		err = fmt.Errorf("after two cards: state %s 辛=%q", st.State, inFolder(ws, "撤销辛.txt"))
	}
	if err == nil {
		// The user changes one of them again before the undo.
		os.WriteFile(filepath.Join(ws.Dir, "撤销癸.txt"), []byte("癸 用户再改\n"), 0o644)
		err = a.UndoLayerTurn(ctx, ws.ID, "u4")
	}
	var cs4 []layers.Conflict
	if err == nil {
		st := session(ws, "u4")
		cs4 = st.Conflicts
		switch {
		case inFolder(ws, "撤销辛.txt") != "辛 用户改\n" || inFolder(ws, "撤销壬.txt") != "壬 用户改\n" || inFolder(ws, "撤销癸.txt") != "癸 用户再改\n":
			err = fmt.Errorf("after undo 辛=%q 壬=%q 癸=%q", inFolder(ws, "撤销辛.txt"), inFolder(ws, "撤销壬.txt"), inFolder(ws, "撤销癸.txt"))
		case st.State != layers.StateConflict || len(cs4) != 1 || cs4[0].Path != "/撤销癸.txt" || cs4[0].Kind != "undo":
			err = fmt.Errorf("after undo state %s conflicts %v, want one on 撤销癸.txt", st.State, cs4)
		case read(filepath.Join(st.Mount, "撤销辛.txt")) != "辛 原文\n":
			err = fmt.Errorf("the layer is not back to the turn's start")
		}
	}
	if err == nil {
		err = a.ResolveLayerConflict(ctx, ws.ID, "u4", "/撤销癸.txt", layers.KeepWorkspace)
	}
	if st := session(ws, "u4"); err == nil && (st.State != layers.StateMerged || inFolder(ws, "撤销癸.txt") != "癸 用户再改\n" || inFolder(ws, "撤销辛.txt") != "辛 用户改\n") {
		err = fmt.Errorf("after 留工作区的: state %s 癸=%q 辛=%q", st.State, inFolder(ws, "撤销癸.txt"), inFolder(ws, "撤销辛.txt"))
	}
	r.step("11 撤销这一轮：还没合回、冲突卡上已「用会话的」写进工作区的一轮，撤销后工作区换回自己的版本；之后又改过的出冲突卡，选「留工作区的」后合回完成", err, fmt.Sprintf("冲突 %v", cs4))

	// A directory replaced by a file of the same name, and a file by a
	// directory: the merge back's preflight must not take them for changes
	// from elsewhere.
	os.MkdirAll(filepath.Join(ws.Dir, "资料"), 0o755)
	os.WriteFile(filepath.Join(ws.Dir, "资料", "旧.txt"), []byte("旧\n"), 0o644)
	os.WriteFile(filepath.Join(ws.Dir, "笔记"), []byte("原来是文件\n"), 0o644)
	newTask(ws, "t5", "fakelayer")
	p5, err := open(ws, "t5")
	if err == nil {
		ev, err = prompt(p5, "t5", script("rm 资料/旧.txt", "rm 资料", write("资料", "现在是文件\n"), "rm 笔记", write("笔记/一.txt", "现在是目录\n")))
	}
	if err == nil && (action(ev) != "merged" || inFolder(ws, "资料") != "现在是文件\n" || inFolder(ws, "笔记/一.txt") != "现在是目录\n") {
		err = fmt.Errorf("event %v 资料=%q 笔记/一.txt=%q", ev, inFolder(ws, "资料"), inFolder(ws, "笔记/一.txt"))
	}
	r.step("2 合回：会话把目录换成同名文件、把文件换成同名目录，合回后文件夹一致", err, fmt.Sprintf("事件 %v", ev))

	// A folder the session adds is made a symbolic link to elsewhere in the
	// workspace folder meanwhile: the merge back must not write through it.
	outside := filepath.Join(work, "外面")
	os.MkdirAll(outside, 0o755)
	newTask(ws, "t7", "fakelayer")
	p7, err := open(ws, "t7")
	if err == nil {
		os.Symlink(outside, filepath.Join(ws.Dir, "新目录"))
		ev, err = prompt(p7, "t7", script(write("新目录/新.txt", "会话写的\n")))
	}
	msg, _ := ev["message"].(string)
	if err == nil && (action(ev) != "error" || !strings.Contains(msg, "符号链接") || fileExists(filepath.Join(outside, "新.txt"))) {
		err = fmt.Errorf("event %v, outside has 新.txt: %v", ev, fileExists(filepath.Join(outside, "新.txt")))
	}
	os.Remove(filepath.Join(ws.Dir, "新目录"))
	r.step("2 合回：会话新建的目录在工作区里被换成指向外面的符号链接，合回拒绝写，外面没有文件", err, msg)

	// ================= 6. 执行者写不到工作区 =================
	if codex, lerr := exec.LookPath("codex"); lerr != nil {
		r.skip("6 本机 Codex 沙盒拒绝写工作区文件夹的绝对路径", "PATH 上没有 codex")
	} else {
		m := session(ws, "t3").Mount
		escape := filepath.Join(ws.Dir, "沙盒逃逸.txt")
		cmd := exec.Command(codex, "sandbox", "-c", `sandbox_mode="workspace-write"`,
			"-c", "sandbox_workspace_write.exclude_slash_tmp=true", "-c", "sandbox_workspace_write.exclude_tmpdir_env_var=true",
			"--", "sh", "-c", "echo in > 沙盒内.txt; echo out > "+strconv.Quote(escape))
		cmd.Dir = m
		out, _ := cmd.CombinedOutput()
		err = nil
		if _, serr := os.Stat(escape); serr == nil {
			err = fmt.Errorf("the sandboxed command wrote %s", escape)
		} else if read(filepath.Join(m, "沙盒内.txt")) != "in\n" {
			err = fmt.Errorf("the sandboxed command could not write its own mount: %s", out)
		}
		r.step("6 本机 Codex（workspace-write 沙盒，工作目录是挂载）写工作区绝对路径被拒，写挂载目录可以", err, strings.TrimSpace(firstLine(string(out))))
		os.Remove(filepath.Join(m, "沙盒内.txt"))
	}
	r.skip("6 托管 Codex 沙盒", "托管 Codex 由 Index 起，本机 e2e 不带它；托管执行者的工作目录同样是挂载目录（见 1）")

	// ================= 9. 退回 =================
	fallback := func(name string, setup, undo func()) {
		w := newWS(name, map[string]string{"1.txt": "1", "2.txt": "2", "3.txt": "3", "4.txt": "4"})
		newTask(w, "f1", "fakelayer")
		setup()
		cwd, err := openCwd(w, "f1")
		undo()
		st := a.LayerStatus(w.ID, "f1")
		if err == nil {
			switch {
			case st.Layer != nil:
				err = fmt.Errorf("a layer opened")
			case st.Fallback == "":
				err = fmt.Errorf("no reason shown")
			case cwd != w.Dir:
				err = fmt.Errorf("cwd %q, want the folder", cwd)
			}
		}
		r.step("9 退回（"+name+"）：不开层，执行者在工作区文件夹里跑，界面说明原因", err, st.Fallback)
		a.Runtimes.StopWorkspace(w.Profile, w.Dir)
	}
	fallback("Windows", func() { a.Layers.GOOS = "windows" }, func() { a.Layers.GOOS = "" })
	fallback("超过上限", func() { a.Layers.Limits = layers.Limits{MaxFiles: 2} }, func() { a.Layers.Limits = layers.Limits{} })
	// A layerfs that is there but fails (a missing one means this Alcove
	// ships none: no layers and nothing to say, checked below).
	fallback("layerfs 起不来", func() { a.Layers.Bin = "/usr/bin/false" }, func() { a.Layers.Bin = lfs })
	{
		w := newWS("没有 LayerFS", map[string]string{"1.txt": "1"})
		newTask(w, "n1", "fakelayer")
		a.Layers.Bin = ""
		cwd, err := openCwd(w, "n1")
		a.Layers.Bin = lfs
		if st := a.LayerStatus(w.ID, "n1"); err == nil && (st.Layer != nil || st.Fallback != "" || cwd != w.Dir) {
			err = fmt.Errorf("layer %v fallback %q cwd %q", st.Layer, st.Fallback, cwd)
		}
		r.step("9 没带 LayerFS 的 Alcove（2.0.0 之前的版本）：不开层，也不提示，照旧在文件夹里跑", err, "")
		a.Runtimes.StopWorkspace(w.Profile, w.Dir)
	}

	// ================= 10. git 仓库不变 =================
	gw := newWS("gitrepo", map[string]string{"README.md": "x\n"})
	git := func(args ...string) {
		c := exec.Command("git", append([]string{"-C", gw.Dir, "-c", "user.name=e2e", "-c", "user.email=e2e@example.com"}, args...)...)
		if out, err := c.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
	}
	git("init", "-q")
	git("add", ".")
	git("commit", "-qm", "init")
	newTask(gw, "g1", "fakelayer")
	gcwd, err := openCwd(gw, "g1")
	if st := a.LayerStatus(gw.ID, "g1"); err == nil && (st.Layer != nil || st.Fallback != "") {
		err = fmt.Errorf("a git workspace's task: layer %v fallback %q", st.Layer, st.Fallback)
	}
	if err == nil && gcwd != gw.Dir {
		err = fmt.Errorf("cwd %q, want the repository", gcwd)
	}
	r.step("10 git 仓库不变：git 工作区的任务不开会话层、没有退回提示", err, "")

	// ================= 7. 重启 =================
	newTask(ws, "t4", "fakeslow")
	p4, err := open(ws, "t4")
	if err == nil {
		_, err = p4.PromptText(ctx, "t4", script(write("重启前.txt", "退出前写的\n")))
	}
	time.Sleep(300 * time.Millisecond) // the script ran; the turn is still going
	a.Close()
	a = layerApp(t, work, lfs, cfg)
	start(a)
	register(a)
	ws, _ = a.Workspaces.Find(ws.ID)
	_, had := a.Layers.Get(ws.ID, "t4")
	if err == nil && !had {
		err = fmt.Errorf("the layer of t4 is gone after the restart")
	}
	if err == nil && fileExists(filepath.Join(ws.Dir, "重启前.txt")) {
		err = fmt.Errorf("the unfinished turn's change reached the folder")
	}
	// The same task keeps its layer: reopen t4 with the fast executor.
	a.Tasks.Put(ws.ID, tasks.Task{ID: "t4", Title: "t4", Runtime: "fakelayer", CreatedAt: time.Now(), UpdatedAt: time.Now()})
	if err == nil {
		p4, err = open(ws, "t4")
	}
	if err == nil {
		ev, err = prompt(p4, "t4", script(write("重启后.txt", "重开后写的\n")))
	}
	if err == nil && (action(ev) != "merged" || inFolder(ws, "重启前.txt") != "退出前写的\n" || inFolder(ws, "重启后.txt") != "重开后写的\n") {
		err = fmt.Errorf("event %v; 重启前=%q 重启后=%q", ev, inFolder(ws, "重启前.txt"), inFolder(ws, "重启后.txt"))
	}
	r.step("7 重启：一轮进行中退出 Alcove，会话层还在；重开后继续，没合回的改动照常合回", err, manifest(ws))

	// ================= 7. 守护进程崩溃（一轮进行中 + 检查点恢复，第 0 期条件 1） =================
	// A long turn writes a file, waits past one periodic checkpoint (2s), and
	// while the turn is still running layerfs-daemon is kill -9'd. After
	// reopening Alcove, the dead mount and its mount holders are cleared
	// (no holder points to a dead PID, store compact succeeds), and both the
	// earlier committed turns and the checkpointed file survive and merge back.
	a.Tasks.Put(ws.ID, tasks.Task{ID: "t4", Title: "t4", Runtime: "fakelong", CreatedAt: time.Now(), UpdatedAt: time.Now()})
	p4, err = open(ws, "t4")
	s4 := session(ws, "t4")
	var headBefore, headAfter string
	if err == nil {
		headBefore, err = cliOf(ws).Head(ctx, s4.Project, s4.Branch)
	}
	if err == nil {
		_, err = p4.PromptText(ctx, "t4", script(write("检查点.txt", "检查点保住的改动\n")))
	}
	if err == nil {
		err = waitFor(func() bool { return p4.Busy() && fileExists(filepath.Join(s4.Mount, "检查点.txt")) }, 10*time.Second)
	}
	if err == nil && fileExists(filepath.Join(ws.Dir, "检查点.txt")) {
		err = fmt.Errorf("检查点.txt reached the folder before the turn ended")
	}
	if err == nil {
		err = waitFor(func() bool {
			h, herr := cliOf(ws).Head(ctx, s4.Project, s4.Branch)
			if herr == nil && h != "" && h != headBefore {
				headAfter = h
				return true
			}
			return false
		}, 20*time.Second)
	}
	if err == nil && !p4.Busy() {
		err = fmt.Errorf("t4 turn ended before the daemon was killed")
	}
	var killed []string
	if err == nil {
		seenPID := map[string]bool{}
		if out, perr := exec.Command("pgrep", "-f", "layerfs-daemon --config "+a.Layers.PersonalRoot()).Output(); perr == nil {
			for _, pid := range strings.Fields(string(out)) {
				seenPID[pid] = true
			}
		}
		if len(seenPID) == 0 {
			if out, perr := exec.Command("pgrep", "-f", "layerfs-daemon").Output(); perr == nil {
				for _, pid := range strings.Fields(string(out)) {
					files, _ := exec.Command("lsof", "-p", pid).Output()
					if strings.Contains(string(files), a.Layers.PersonalRoot()) {
						seenPID[pid] = true
					}
				}
			}
		}
		for pid := range seenPID {
			exec.Command("kill", "-9", pid).Run()
			killed = append(killed, pid)
		}
		sort.Strings(killed)
		if len(killed) == 0 {
			err = fmt.Errorf("found no layerfs-daemon serving %s", a.Layers.PersonalRoot())
		}
	}
	if err == nil {
		_ = waitFor(func() bool {
			for _, p := range killed {
				if pid, perr := strconv.Atoi(p); perr == nil {
					if serr := syscall.Kill(pid, 0); serr == nil || errors.Is(serr, syscall.EPERM) {
						return false
					}
				}
			}
			return true
		}, 5*time.Second)
		// Reopen Alcove so startup recovery and remounting run against the
		// dead mounts and holders.
		a.Close()
		a = layerApp(t, work, lfs, cfg)
		start(a)
		register(a)
		ws, _ = a.Workspaces.Find(ws.ID)
		a.Tasks.Put(ws.ID, tasks.Task{ID: "t4", Title: "t4", Runtime: "fakelayer", CreatedAt: time.Now(), UpdatedAt: time.Now()})
		p4, err = open(ws, "t4")
	}
	var holderErr error
	if err == nil {
		s4 = session(ws, "t4")
		switch {
		case read(filepath.Join(s4.Mount, "检查点.txt")) != "检查点保住的改动\n":
			err = fmt.Errorf("checkpointed file missing from layer after crash: %q", read(filepath.Join(s4.Mount, "检查点.txt")))
		case read(filepath.Join(s4.Mount, "重启后.txt")) != "重开后写的\n":
			err = fmt.Errorf("earlier committed file missing from layer after crash: %q", read(filepath.Join(s4.Mount, "重启后.txt")))
		case fileExists(filepath.Join(ws.Dir, "检查点.txt")):
			err = fmt.Errorf("检查点.txt reached the folder before merge")
		}
	}
	// Assert no mount holder in any session of ws still points to a dead PID,
	// and the live daemon's own holders (the mounted sessions) were kept: the
	// owner evidence (pid, start, boot) is read as LayerFS records it.
	liveHolders, liveSample := 0, ""
	checkDeadHolders := func() error {
		c := cliOf(ws)
		liveHolders, liveSample = 0, ""
		for _, s := range a.Layers.List(ws.ID) {
			var list struct {
				Items []struct {
					Operation string `json:"operation"`
					Owner     string `json:"owner_runtime"`
					Boot      string `json:"owner_boot"`
				} `json:"items"`
			}
			if rerr := c.Run(ctx, &list, "store", "repair-mount-holders", s.Project, s.Branch, "list", "--detail"); rerr != nil {
				return fmt.Errorf("repair-mount-holders list %s: %w", s.Branch, rerr)
			}
			for _, it := range list.Items {
				if rest, ok := strings.CutPrefix(it.Owner, "pid:"); ok {
					pidStr, _, _ := strings.Cut(rest, "@")
					if pid, perr := strconv.Atoi(pidStr); perr == nil && pid > 0 {
						if serr := syscall.Kill(pid, 0); serr != nil && !errors.Is(serr, syscall.EPERM) {
							return fmt.Errorf("branch %s still has dead mount holder %s (%s)", s.Branch, it.Operation, it.Owner)
						}
						liveHolders++
						liveSample = it.Owner + " " + it.Boot
					}
				}
			}
		}
		return nil
	}
	if err == nil {
		err = waitFor(func() bool {
			holderErr = checkDeadHolders()
			if holderErr == nil && liveHolders == 0 {
				holderErr = fmt.Errorf("no live mount holder left: the mounted sessions' own holders were released")
			}
			return holderErr == nil
		}, 15*time.Second)
		if err != nil && holderErr != nil {
			err = holderErr
		}
	}
	if err == nil {
		ev, err = prompt(p4, "t4", script(write("崩溃后.txt", "守护进程重启后写的\n")))
	}
	if err == nil && (action(ev) != "merged" || inFolder(ws, "检查点.txt") != "检查点保住的改动\n" || inFolder(ws, "崩溃后.txt") != "守护进程重启后写的\n" || inFolder(ws, "重启前.txt") != "退出前写的\n" || inFolder(ws, "重启后.txt") != "重开后写的\n") {
		err = fmt.Errorf("event %v; 检查点=%q 崩溃后=%q 重启前=%q 重启后=%q", ev, inFolder(ws, "检查点.txt"), inFolder(ws, "崩溃后.txt"), inFolder(ws, "重启前.txt"), inFolder(ws, "重启后.txt"))
	}
	if err == nil {
		if cerr := a.CompactLayers(ctx, ws.ID); cerr != nil {
			err = fmt.Errorf("store compact after daemon crash failed: %w", cerr)
		}
	}
	r.step("7 守护进程被杀（一轮进行中 + 2s 检查点）：死挂载强制卸掉、死进程挂载持有者释放、store compact 成功，已提交的轮和检查点改动都在并能合回", err,
		fmt.Sprintf("检查点提交 %s → %s；一轮进行中 kill -9 layerfs-daemon %v；无死进程持有者，新守护进程的 %d 个持有者保留（如 %s）；store compact 成功", short(headBefore), short(headAfter), killed, liveHolders, liveSample))

	// ================= 8. 清理 =================
	lw := layers.Workspace{ID: ws.ID, Dir: ws.Dir}
	newTask(ws, "t6", "fakeslow")
	p6, err := open(ws, "t6")
	s6 := session(ws, "t6")
	size0 := a.Layers.Size(lw)
	bigSrc := filepath.Join(work, "big2.bin")
	os.WriteFile(bigSrc, randomBytes(16<<20), 0o644)
	if err == nil {
		_, err = p6.PromptText(ctx, "t6", script("copy "+bigSrc+" 大文件.bin"))
	}
	time.Sleep(500 * time.Millisecond)
	t6, _ := a.Tasks.Get(ws.ID, "t6")
	var refused error
	if err == nil {
		refused = a.DeleteTask(ws, &t6, false)
		if !errors.Is(refused, layers.ErrUnmerged) {
			err = fmt.Errorf("deleting t6 with an unmerged change: %v, want ErrUnmerged", refused)
		}
	}
	size1 := a.Layers.Size(lw)
	if err == nil {
		err = a.DeleteTask(ws, &t6, true)
	}
	if err == nil {
		_, still := a.Layers.Get(ws.ID, "t6")
		_, berr := cliOf(ws).Head(ctx, s6.Project, s6.Branch)
		switch {
		case still:
			err = fmt.Errorf("t6's record is still there")
		case mounted(s6.Mount) || fileExists(s6.Mount):
			err = fmt.Errorf("t6's mount %s is still there", s6.Mount)
		case !errors.Is(berr, layers.ErrNotFound):
			err = fmt.Errorf("t6's branch: %v, want NotFound", berr)
		}
	}
	if err == nil {
		err = a.CompactLayers(ctx, ws.ID)
	}
	size2 := a.Layers.Size(lw)
	if err == nil && size2 > size0+(2<<20) {
		err = fmt.Errorf("after compact the store is %d bytes, %d before the session wrote 16 MiB", size2, size0)
	}
	if err == nil && fileExists(filepath.Join(ws.Dir, "大文件.bin")) {
		err = fmt.Errorf("the discarded change reached the folder")
	}
	r.step("8 清理：有没合回的改动时删除被拒；丢弃删除后挂载和分支都没了；store compact 后空间回收", err,
		fmt.Sprintf("拒绝：%v；存储 写前 %d → 写后 %d → 删除并 compact 后 %d 字节", refused, size0, size1, size2))

	// ================= 5. 没有写入权（组织文件工作区） =================
	credFile := filepath.Join(work, "gateway.credentials.yaml")
	os.WriteFile(credFile, []byte("refs:\n  PRECINCT_GATEWAY_TOKEN: \"tok-one\"\n"), 0o600)
	hookFile := filepath.Join(work, "hook.json")
	setHook := func(extra map[string]string) {
		env := map[string]string{
			"PRECINCT_GATEWAY_URL": "https://gw.example.com", "PRECINCT_GATEWAY_TOKEN": "tok-one",
			"PRECINCT_CREDENTIALS_FILE": credFile, "PRECINCT_WORKSPACE_OWNER": e2ePlugin,
		}
		for k, v := range extra {
			env[k] = v
		}
		raw, _ := json.Marshal(map[string]any{"env": env, "provider": map[string]string{"route": "precinct-gateway", "model": "auto"}})
		os.WriteFile(hookFile, raw, 0o600)
	}
	readOnly := map[string]string{"PRECINCT_READ_ONLY": "1", "PRECINCT_LEASE_HOLDER": "另一台 Mac"}
	setHook(readOnly)
	ow := newWS("org-ws", map[string]string{"合同.md": "甲方\n"})
	calls, _ := json.Marshal([]map[string]any{
		{"method": "runtime.registerLaunchHook", "params": map[string]any{}},
		{"method": "workspace.attach", "params": map[string]any{"workspaceId": ow.ID}},
	})
	cmdDir := filepath.Join(work, "plugincmds")
	os.MkdirAll(cmdDir, 0o755)
	a.Sidecars.Env = []string{"FAKE_PLUGIN_CALLS=" + string(calls), "FAKE_PLUGIN_HOOK_FILE=" + hookFile, "FAKE_PLUGIN_CMDDIR=" + cmdDir}
	tgz := pack(t, work, "1.0.0", buildFakePlugin(t, work), func(pj map[string]any) {
		al := pj["alcove"].(map[string]any)
		al["capabilities"] = []any{"runtime_launch_hook", "provider_endpoint", "workspace_session", "workspace_task"}
		al["profiles"] = []any{"worker"}
		al["sidecar"] = map[string]any{runtime.GOOS: "bin/alcove-e2e.exe"}
	})
	sg, _ := sig.Sign(tgz, priv)
	os.WriteFile(tgz+".sig", []byte(sg), 0o644)
	plan, err := a.Plugins.Prepare(ctx, tgz)
	if err == nil && !plan.OK() {
		err = fmt.Errorf("problems: %v", plan.Problems)
	}
	if err == nil {
		_, err = a.InstallPlugin(ctx, plan)
	}
	if err == nil {
		err = waitFor(func() bool { _, ok := rec.has("calls done"); return ok }, 30*time.Second)
	}
	if err == nil {
		err = owner(a, ow.ID, e2ePlugin)
	}
	if err != nil {
		r.step("准备：组织工作区挂上 owner 插件", err, "")
		return
	}
	ow, _ = a.Workspaces.Find(ow.ID)
	cmdN := 0
	hostCall := func(method string, params map[string]any) (string, error) {
		cmdN++
		name := fmt.Sprintf("c%d", cmdN)
		raw, _ := json.Marshal(map[string]any{"method": method, "params": params})
		os.WriteFile(filepath.Join(cmdDir, name+".json.tmp"), raw, 0o600)
		os.Rename(filepath.Join(cmdDir, name+".json.tmp"), filepath.Join(cmdDir, name+".json"))
		var line string
		err := waitFor(func() bool { var ok bool; line, ok = rec.has("cmd " + name + " "); return ok }, 60*time.Second)
		if err != nil {
			return "", fmt.Errorf("%s: no answer", method)
		}
		if strings.HasPrefix(line, "cmd "+name+" err") {
			return line, fmt.Errorf("%s", line)
		}
		return strings.TrimPrefix(line, "cmd "+name+" ok "), nil
	}

	newTask(ow, "o1", "fakelayer")
	po1, err := open(ow, "o1")
	if err == nil {
		ev, err = prompt(po1, "o1", script(write("合同.md", "甲方\n乙方：会话加的\n")))
	}
	if err == nil {
		st := a.LayerStatus(ow.ID, "o1")
		switch {
		case action(ev) != "waiting" || ev["holder"] != "另一台 Mac":
			err = fmt.Errorf("event %v, want waiting for 另一台 Mac", ev)
		case st.Layer == nil || st.Layer.State != layers.StateWaiting:
			err = fmt.Errorf("status %+v", st)
		case inFolder(ow, "合同.md") != "甲方\n":
			err = fmt.Errorf("the folder changed without write permission: %q", inFolder(ow, "合同.md"))
		case read(filepath.Join(session(ow, "o1").Mount, "合同.md")) != "甲方\n乙方：会话加的\n":
			err = fmt.Errorf("the session could not write its layer")
		}
	}
	r.step("5 没有写入权：组织工作区的任务照常能写，工作区文件夹不变，顶栏「等写入权」", err, fmt.Sprintf("事件 %v", ev))
	r.skip("5 没有写入权：终端会话也能写", "终端会话（ADR 0014）还没进 main；接缝是 App.LayerTurnEnded 和 OnPurgeSessions")

	var answer string
	setHook(nil)
	n := events.count("o1")
	answer, err = hostCall("layers.flush", map[string]any{"workspaceId": ow.ID})
	if err == nil && !strings.Contains(answer, `"merged":1`) {
		err = fmt.Errorf("layers.flush answered %s", answer)
	}
	if err == nil && (inFolder(ow, "合同.md") != "甲方\n乙方：会话加的\n" || events.count("o1") <= n || action(events.last("o1")) != "merged") {
		err = fmt.Errorf("after flush 合同.md=%q event %v", inFolder(ow, "合同.md"), events.last("o1"))
	}
	r.step("5 没有写入权：拿到写入权后插件调 layers.flush，排队的改动合回文件夹", err, "layers.flush → "+answer)
	// ---- a deletion while waiting; a conflict card while read-only ----
	os.WriteFile(filepath.Join(ow.Dir, "待删.md"), []byte("要删\n"), 0o644)
	os.WriteFile(filepath.Join(ow.Dir, "条款.md"), []byte("第一条\n"), 0o644)
	newTask(ow, "o5", "fakelayer")
	po5, err := open(ow, "o5") // brings 条款.md in
	if err == nil {
		os.WriteFile(filepath.Join(ow.Dir, "条款.md"), []byte("第一条 工作区改\n"), 0o644)
		ev, err = prompt(po5, "o5", script(write("条款.md", "第一条 会话改\n")))
		if err == nil && action(ev) != "conflict" {
			err = fmt.Errorf("o5 event %v, want conflict", ev)
		}
	}
	setHook(readOnly)
	newTask(ow, "o6", "fakelayer")
	var po6 *alrt.Process
	if err == nil {
		po6, err = open(ow, "o6")
	}
	if err == nil {
		ev, err = prompt(po6, "o6", script("rm 待删.md"))
		if err == nil && action(ev) != "waiting" {
			err = fmt.Errorf("o6 event %v, want waiting", ev)
		}
	}
	var deleted string
	if err == nil {
		var d *worktree.Diff
		if d, err = a.LayerDiff(ctx, ow.ID, "o6"); err == nil {
			for _, f := range d.Files {
				if f.Path == "待删.md" {
					deleted = f.Status
				}
			}
			if deleted != "deleted" || inFolder(ow, "待删.md") != "要删\n" {
				err = fmt.Errorf("diff %+v, folder 待删.md=%q", d.Files, inFolder(ow, "待删.md"))
			}
		}
	}
	r.step("5 没有写入权：只删了文件的一轮在等写入权时，会话的 diff 列出这次删除，文件夹不动", err, "待删.md → "+deleted)
	var sides []string
	if err == nil {
		if rerr := a.ResolveLayerConflict(ctx, ow.ID, "o5", "/条款.md", layers.UseSession); rerr == nil {
			err = fmt.Errorf("「用会话的」 was taken without write permission")
		} else if inFolder(ow, "条款.md") != "第一条 工作区改\n" {
			err = fmt.Errorf("the folder changed: %q", inFolder(ow, "条款.md"))
		}
	}
	if err == nil {
		err = a.ResolveLayerConflict(ctx, ow.ID, "o5", "/条款.md", layers.KeepBoth)
	}
	if err == nil {
		ents, _ := os.ReadDir(ow.Dir)
		for _, e := range ents {
			if strings.Contains(e.Name(), ".会话修改-") {
				sides = append(sides, e.Name())
			}
		}
		st := a.LayerStatus(ow.ID, "o5")
		switch {
		case len(sides) > 0 || inFolder(ow, "条款.md") != "第一条 工作区改\n":
			err = fmt.Errorf("the folder changed without write permission: %v %q", sides, inFolder(ow, "条款.md"))
		case st.Layer == nil || st.Layer.State != layers.StateWaiting:
			err = fmt.Errorf("o5 status %+v, want waiting", st.Layer)
		}
	}
	r.step("3 冲突卡在没有写入权时：「用会话的」被拒、文件夹不变；「两份都留」只记进会话层，合回等写入权", err, "")
	setHook(nil)
	if err == nil {
		answer, err = hostCall("layers.flush", map[string]any{"workspaceId": ow.ID})
	}
	if err == nil {
		ents, _ := os.ReadDir(ow.Dir)
		sides = nil
		for _, e := range ents {
			if strings.Contains(e.Name(), ".会话修改-") {
				sides = append(sides, e.Name())
			}
		}
		switch {
		case !strings.Contains(answer, `"merged":2`):
			err = fmt.Errorf("layers.flush answered %s", answer)
		case fileExists(filepath.Join(ow.Dir, "待删.md")):
			err = fmt.Errorf("待删.md is still there")
		case len(sides) != 1 || inFolder(ow, sides[0]) != "第一条 会话改\n" || inFolder(ow, "条款.md") != "第一条 工作区改\n":
			err = fmt.Errorf("side copies %v 条款.md=%q", sides, inFolder(ow, "条款.md"))
		}
	}
	r.step("3/5 拿回写入权后 layers.flush：删除和「两份都留」的会话版本一起合回文件夹", err, "layers.flush → "+answer)

	// ---- 11: undoing a turn whose merge waits for write permission ----
	setHook(readOnly)
	newTask(ow, "o7", "fakelayer")
	po7, err := open(ow, "o7")
	if err == nil {
		ev, err = prompt(po7, "o7", script(write("合同.md", "甲方\n乙方：会话加的\n丙方：等写入权时加的\n")))
	}
	if err == nil && action(ev) != "waiting" {
		err = fmt.Errorf("o7 event %v, want waiting", ev)
	}
	if err == nil {
		err = a.UndoLayerTurn(ctx, ow.ID, "o7")
	}
	if err == nil {
		st := session(ow, "o7")
		un, uerr := a.Layers.Unmerged(ctx, layers.Workspace{ID: ow.ID, Dir: ow.Dir, Org: true}, "o7")
		switch {
		case uerr != nil:
			err = uerr
		case st.State != layers.StateActive || un:
			err = fmt.Errorf("after undo: state %s, unmerged %v", st.State, un)
		case read(filepath.Join(st.Mount, "合同.md")) != "甲方\n乙方：会话加的\n" || inFolder(ow, "合同.md") != "甲方\n乙方：会话加的\n":
			err = fmt.Errorf("layer %q folder %q", read(filepath.Join(st.Mount, "合同.md")), inFolder(ow, "合同.md"))
		}
	}
	setHook(nil)
	r.step("11 撤销这一轮：还在等写入权的一轮撤销后，会话层回到这一轮之前、不再等合回，工作区文件夹没动过", err, "")

	// ================= 12. 文件类 Issue 用会话层交付（第 2 期） =================
	// The owner plugin's file workspace: the folder is the project
	// workspace's base revision it pulled; the hook says the sessions are
	// delivered, never merged back. The plugin takes the session's latest
	// commit (layers.snapshot) and submits it as the proposed revision with
	// the base as parent (precinct-dovetail cloister, filelocal.go).
	setHook(map[string]string{"PRECINCT_LAYER_DELIVER": "1"})
	fw := newWS("file-issue", map[string]string{"说明.md": "基线 第一行\n基线 第二行\n", "附件/旧.txt": "要删\n"})
	os.WriteFile(filepath.Join(fw.Dir, "图.bin"), randomBytes(64<<10), 0o644)
	_, err = hostCall("workspace.attach", map[string]any{"workspaceId": fw.ID})
	if err == nil {
		err = owner(a, fw.ID, e2ePlugin)
	}
	fw, _ = a.Workspaces.Find(fw.ID)
	baseManifest := manifest(fw)
	newTask(fw, "d1", "fakelayer")
	var pd *alrt.Process
	if err == nil {
		pd, err = open(fw, "d1")
	}
	if err == nil {
		ev, err = prompt(pd, "d1", script(write("说明.md", "基线 第一行\n会话 改了第二行\n"), write("交付/新.md", "新文件\n"), "rm 附件/旧.txt"))
	}
	var snap struct {
		Commit, Branch, Dir string
	}
	var snapDetail string
	if err == nil {
		switch {
		case action(ev) != "committed" || ev["commit"] == "":
			err = fmt.Errorf("d1 event %v, want committed with its commit", ev)
		case manifest(fw) != baseManifest:
			err = fmt.Errorf("a delivered session was merged back into the folder: %s", manifest(fw))
		}
	}
	if err == nil {
		answer, err = hostCall("layers.snapshot", map[string]any{"workspaceId": fw.ID, "sessionId": "d1"})
		if err == nil {
			err = json.Unmarshal([]byte(answer), &snap)
		}
	}
	if err == nil {
		d := session(fw, "d1")
		head, herr := cliOf(fw).Head(ctx, d.Project, d.Branch)
		got := manifest(&workspace.Workspace{Dir: snap.Dir})
		want := manifest(&workspace.Workspace{Dir: d.Mount})
		var listed []string
		changes, derr := cliOf(fw).Diff(ctx, d.Project, snap.Commit, "main")
		for _, ch := range changes {
			if ch.Type != "dir" {
				listed = append(listed, ch.Change+" "+ch.Path)
			}
		}
		sort.Strings(listed)
		snapDetail = fmt.Sprintf("commit %s；清单 %s；相对 base（main）%v", short(snap.Commit), got, listed)
		switch {
		case herr != nil || derr != nil:
			err = errors.Join(herr, derr)
		case snap.Commit != head || snap.Branch != d.Branch || ev["commit"] != head:
			err = fmt.Errorf("snapshot %s of %s, branch head %s, turn commit %v", snap.Commit, snap.Branch, head, ev["commit"])
		case got != want:
			err = fmt.Errorf("the snapshot differs from the session's latest commit:\nsnapshot %s\nlayer    %s", got, want)
		case strings.Join(listed, ",") != "added /交付/新.md,modified /说明.md,removed /附件/旧.txt":
			err = fmt.Errorf("the commit against the base: %v", listed)
		}
	}
	r.step("12 文件类 Issue：会话层不合回工作区（工作区是拉下来的 base_revision）；交付取会话分支的最新提交，导出的清单等于这个提交", err, snapDetail)
	if err == nil {
		err = a.UndoLayerTurn(ctx, fw.ID, "d1")
	}
	if err == nil {
		answer, err = hostCall("layers.snapshot", map[string]any{"workspaceId": fw.ID, "sessionId": "d1"})
		var again struct{ Dir string }
		json.Unmarshal([]byte(answer), &again)
		if err == nil && (manifest(&workspace.Workspace{Dir: again.Dir}) != baseManifest || fileExists(snap.Dir)) {
			err = fmt.Errorf("after undo the snapshot is %s, want the base %s (old snapshot left: %v)", manifest(&workspace.Workspace{Dir: again.Dir}), baseManifest, fileExists(snap.Dir))
		}
	}
	r.step("12 文件类 Issue：撤销这一轮后再取交付，清单回到 base；旧的导出删掉", err, "")

	// An approved conflict sends the Issue back: the plugin pulls the new
	// base into the folder and starts the redo with layerFrom, so the new
	// task's layer goes on from the delivered one with the new base brought
	// in (ADR 0015 决定 7).
	startF := func(id, from, prompt string) (string, error) {
		q := map[string]any{"id": id, "title": id, "workspaceId": fw.ID, "executor": "fakelayer", "prompt": prompt}
		if from != "" {
			q["layerFrom"] = from
		}
		sid := app.TaskSessionID(e2ePlugin, id)
		if _, err := hostCall("task.start", q); err != nil {
			return sid, err
		}
		return sid, waitFor(func() bool { return action(events.last(sid)) == "committed" }, 90*time.Second)
	}
	carryOf := func(sid string) map[string]any {
		for _, ev := range events.all(sid) {
			if ev["kind"] == "carry" {
				return ev
			}
		}
		return nil
	}
	f1, err := startF("f1", "", script(write("说明.md", "基线 第一行\n基线 第二行\n会话 加的第三行\n"), write("交付/甲.md", "甲\n")))
	if err == nil {
		// The new base: another revision changed the first line and added a file.
		os.WriteFile(filepath.Join(fw.Dir, "说明.md"), []byte("新基线 第一行\n基线 第二行\n"), 0o644)
		os.WriteFile(filepath.Join(fw.Dir, "别人.md"), []byte("别人加的\n"), 0o644)
	}
	var f2 string
	var carryDetail string
	if err == nil {
		f2, err = startF("f2", "f1", script(write("交付/乙.md", "乙\n")))
	}
	if err == nil {
		d := session(fw, f2)
		var listed []string
		changes, derr := cliOf(fw).Diff(ctx, d.Project, d.Branch, "main")
		for _, ch := range changes {
			if ch.Type != "dir" {
				listed = append(listed, ch.Change+" "+ch.Path)
			}
		}
		sort.Strings(listed)
		carryDetail = fmt.Sprintf("事件 %v；相对新基线 %v", carryOf(f2), listed)
		switch {
		case derr != nil:
			err = derr
		case action(carryOf(f2)) != "carried" || d.Carried != f1:
			err = fmt.Errorf("carry event %v carried %q", carryOf(f2), d.Carried)
		case read(filepath.Join(d.Mount, "说明.md")) != "新基线 第一行\n基线 第二行\n会话 加的第三行\n" || read(filepath.Join(d.Mount, "别人.md")) != "别人加的\n" || read(filepath.Join(d.Mount, "交付/甲.md")) != "甲\n":
			err = fmt.Errorf("f2's layer: 说明=%q", read(filepath.Join(d.Mount, "说明.md")))
		case strings.Join(listed, ",") != "added /交付/乙.md,added /交付/甲.md,modified /说明.md":
			err = fmt.Errorf("f2 against the new base: %v", listed)
		case inFolder(fw, "说明.md") != "新基线 第一行\n基线 第二行\n":
			err = fmt.Errorf("the folder changed: %q", inFolder(fw, "说明.md"))
		}
	}
	r.step("12 文件类 Issue 在新基线上重做（layerFrom）：新会话层接着旧会话层改、新基线带进来，相对新基线只有会话自己的改动；文件夹不动", err, carryDetail)
	if err == nil {
		// The next base adds a different third line where the session added its own.
		os.WriteFile(filepath.Join(fw.Dir, "说明.md"), []byte("新基线 第一行\n基线 第二行\n别人 加的第三行\n"), 0o644)
		var f3 string
		f3, err = startF("f3", "f2", script(write("交付/丙.md", "丙\n")))
		ev := carryOf(f3)
		d := session(fw, f3)
		carryDetail = fmt.Sprintf("事件 %v", ev)
		cs, _ := ev["conflicts"].([]layers.Conflict)
		switch {
		case err != nil:
		case action(ev) != "fresh" || d.Carried != "" || len(cs) != 1 || cs[0].Path != "/说明.md":
			err = fmt.Errorf("carry event %v carried %q", ev, d.Carried)
		case read(filepath.Join(d.Mount, "说明.md")) != "新基线 第一行\n基线 第二行\n别人 加的第三行\n" || fileExists(filepath.Join(d.Mount, "交付/甲.md")):
			err = fmt.Errorf("f3 did not start from the folder")
		}
	}
	r.step("12 文件类 Issue 在新基线上重做：旧会话层和新基线改了同一处时从新基线重新开层，会话记录说明冲突的文件", err, carryDetail)
	a.Runtimes.StopWorkspace(fw.Profile, fw.Dir)
	setHook(nil)

	// ---- 9: a fallback keeps the folder's FIFO queue ----
	os.WriteFile(filepath.Join(ow.Dir, "多余.txt"), []byte("多\n"), 0o644)
	a.Layers.Limits = layers.Limits{MaxFiles: 1}
	startQ := func(id string) error {
		_, err := hostCall("task.start", map[string]any{"id": id, "title": id, "workspaceId": ow.ID, "executor": "fakeslow", "worktree": "q", "prompt": script(write(id+".txt", id+"\n"))})
		return err
	}
	q1, q2 := app.TaskSessionID(e2ePlugin, "q1"), app.TaskSessionID(e2ePlugin, "q2")
	err = startQ("q1")
	if err == nil {
		err = startQ("q2")
	}
	var t1, t2 int64
	if err == nil {
		err = waitFor(func() bool { t1, t2 = promptAt(q1), promptAt(q2); return t1 > 0 && t2 > 0 }, 30*time.Second)
	}
	st := a.LayerStatus(ow.ID, q2)
	a.Layers.Limits = layers.Limits{}
	if err == nil {
		switch {
		case st.Layer != nil || st.Fallback == "":
			err = fmt.Errorf("q2 layer %v fallback %q, want a fallback", st.Layer, st.Fallback)
		case t2-t1 < int64(2*time.Second):
			err = fmt.Errorf("q2 started %d ms after q1, want after q1 ended (2.5 s)", (t2-t1)/int64(time.Millisecond))
		}
	}
	r.step("9 退回：没开成层的任务回到文件夹的先进先出队列，一个跑完下一个才开始", err, fmt.Sprintf("q2 比 q1 晚 %d ms；%s", (t2-t1)/int64(time.Millisecond), st.Fallback))
	time.Sleep(3 * time.Second) // q2's turn ends
	os.Remove(filepath.Join(ow.Dir, "多余.txt"))

	r.skip("5 新 revision 的 parent 是对方最后提交的 revision", "要真 Cloister 和第二个 Alcove 实例：在 precinct-dovetail 的 Cloister e2e 里核对（拉取后再 layers.flush，再同步）")

	// ================= 13. 组织清除 =================
	personalRoot := a.Layers.PersonalRoot()
	setHook(readOnly)
	newTask(ow, "o2", "fakeslow")
	newTask(ow, "o3", "fakelayer")
	po2, err := open(ow, "o2")
	var po3 *alrt.Process
	if err == nil {
		po3, err = open(ow, "o3")
	}
	if err == nil {
		ev, err = prompt(po3, "o3", script(write("待合回.md", "没合回\n")))
		if err == nil && action(ev) != "waiting" {
			err = fmt.Errorf("o3 event %v, want waiting", ev)
		}
	}
	if err == nil {
		_, err = po2.PromptText(ctx, "o2", script(write("跑着.md", "还在跑\n")))
	}
	m2, m3 := session(ow, "o2").Mount, session(ow, "o3").Mount
	if err == nil {
		time.Sleep(300 * time.Millisecond)
		if !po2.Busy() {
			err = fmt.Errorf("o2 is not running before the purge")
		}
	}
	if err == nil {
		answer, err = hostCall("layers.purge", map[string]any{"workspaceId": ow.ID})
	}
	if err == nil {
		k2 := alrt.Key{Profile: ow.Profile, Cwd: ow.Dir, Kind: "fakeslow", Worktree: "layer-o2"}
		switch {
		case a.Runtimes.Get(k2) != nil:
			err = fmt.Errorf("o2's runtime still runs")
		case mounted(m2) || mounted(m3):
			err = fmt.Errorf("a mount is left")
		case a.Layers.Leftover(ow.ID):
			err = fmt.Errorf("%s or %s is left", a.Layers.OrgRoot(ow.ID), a.Layers.OrgMounts(ow.ID))
		case len(a.Layers.List(ow.ID)) != 0:
			err = fmt.Errorf("records left: %v", a.Layers.List(ow.ID))
		case !fileExists(personalRoot) || inFolder(ws, "a.txt") == "":
			err = fmt.Errorf("the personal root was touched")
		}
	}
	r.step("13 组织清除：一个会话在跑、一个有没合回的改动时插件调 layers.purge；都停了，挂载、layerfs-org/<id>、layers-org/<id> 都删，个人的 layerfs 不受影响", err, "layers.purge → "+answer)
	r.skip("13 组织清除：工作区文件夹被删", "删文件夹是 Cloister 的 removeDirs（precinct-dovetail 同名分支），宿主这边不删用户文件夹")

	// The plugin dies after starting the purge: detach cleans up.
	ow2 := newWS("org-ws2", map[string]string{"x.md": "x\n"})
	if _, err = hostCall("workspace.attach", map[string]any{"workspaceId": ow2.ID}); err == nil {
		err = owner(a, ow2.ID, e2ePlugin)
	}
	ow2, _ = a.Workspaces.Find(ow2.ID)
	newTask(ow2, "o4", "fakelayer")
	var po4 *alrt.Process
	if err == nil {
		po4, err = open(ow2, "o4")
	}
	if err == nil {
		ev, err = prompt(po4, "o4", script(write("y.md", "y\n")))
	}
	m4 := session(ow2, "o4").Mount
	if err == nil && !a.Layers.Leftover(ow2.ID) {
		err = fmt.Errorf("no org layer to leave behind")
	}
	if err == nil {
		_, err = hostCall("workspace.detach", map[string]any{"workspaceId": ow2.ID})
	}
	if err == nil && (a.Layers.Leftover(ow2.ID) || mounted(m4)) {
		err = fmt.Errorf("detach left the org's layers")
	}
	r.step("13 组织清除：插件没调完 layers.purge 就没了，workspace.detach 时宿主补清", err, "")

	// A key past not_after: the org's layer is not mounted.
	ow3 := newWS("org-ws3", map[string]string{"z.md": "z\n"})
	if _, err = hostCall("workspace.attach", map[string]any{"workspaceId": ow3.ID}); err == nil {
		err = owner(a, ow3.ID, e2ePlugin)
	}
	ow3, _ = a.Workspaces.Find(ow3.ID)
	setHook(map[string]string{"PRECINCT_ORG_BLOCKED": "工作区密钥已过期"})
	newTask(ow3, "o5", "fakelayer")
	var openErr error
	if err == nil {
		_, openErr = open(ow3, "o5")
		ents, _ := os.ReadDir(a.Layers.OrgMounts(ow3.ID))
		switch {
		case openErr == nil:
			err = fmt.Errorf("a blocked org workspace opened a runtime")
		case len(a.Layers.List(ow3.ID)) != 0 || len(ents) != 0:
			err = fmt.Errorf("a blocked org workspace got a layer")
		}
	}
	if err == nil {
		_, err = hostCall("layers.purge", map[string]any{"workspaceId": ow3.ID})
	}
	r.step("13 组织清除：密钥过了 not_after 时组织会话层不挂载，插件删文件夹前 layers.purge 照常成功", err, fmt.Sprint(openErr))
}

// stopLayerDaemons takes off the mounts the test left under work and ends
// the layerfs daemons configured there. Layers outlive Alcove by design (a
// restart finds them mounted), so nothing else stops them: a daemon left
// behind keeps running once its config directory is deleted.
func stopLayerDaemons(work string) {
	out, _ := exec.Command("mount").Output()
	for _, line := range strings.Split(string(out), "\n") {
		_, rest, ok := strings.Cut(line, " on "+work+"/")
		if !ok {
			continue
		}
		if p, _, ok := strings.Cut(rest, " ("); ok {
			exec.Command("umount", "-f", work+"/"+p).Run()
		}
	}
	out, _ = exec.Command("pgrep", "-f", "layerfs-daemon --config "+work+"/").Output()
	for _, f := range strings.Fields(string(out)) {
		if pid, err := strconv.Atoi(f); err == nil {
			syscall.Kill(pid, syscall.SIGTERM)
		}
	}
}

func fileExists(p string) bool { _, err := os.Stat(p); return err == nil }

func firstLine(s string) string {
	s, _, _ = strings.Cut(strings.TrimSpace(s), "\n")
	return s
}
