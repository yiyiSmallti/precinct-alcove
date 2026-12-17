//go:build e2e

// A terminal session started while mirroring another device runs on that
// device (alcove#110). Failure modes:
//   - 新终端 in a remote workspace records the task in this device's task
//     store, or launches a local process;
//   - the session does not start on the other device;
//   - back on this device, the entries are missing.
//
// Writes e2e/report/remote-terminal.md.
package e2e

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/tasks"
	"github.com/yiyiSmallti/precinct-alcove/internal/shell"
)

func TestRemoteViewTerminal(t *testing.T) {
	ctx := context.Background()
	r := &report{t: t, title: "远程控制时终端会话开在对方设备上（alcove#110）", file: "remote-terminal.md"}
	defer r.write(fmt.Sprintf("%s/%s · %s\n\n复现：`go test -tags e2e ./e2e -run '^TestRemoteViewTerminal$' -count=1 -v`。两个真实 `app.App` 经一次性配对码直连；A 上的 `shell.New` 切到 B，在 B 的工作区上点「新建」里的终端。",
		runtime.GOOS, runtime.GOARCH, time.Now().UTC().Format(time.RFC3339)))
	check := func(name string, ok bool, detail string) {
		t.Helper()
		var err error
		if !ok {
			err = fmt.Errorf("assertion failed")
		}
		r.step(name, err, detail)
	}

	// Plain apps, no Index: only the mesh and the window are exercised.
	boot := func(name string) *app.App {
		a, err := app.New(app.Config{DataDir: filepath.Join(shortTemp(t), "data"), AlcoveVersion: alcoveVersion,
			Secrets: newMemSecrets(), MeshListenAddr: "127.0.0.1:0"})
		if err != nil {
			t.Fatal(err)
		}
		a.Identity.Device = name
		if err := a.Mesh.Start(ctx); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { a.Close() })
		return a
	}
	devA, devB := boot("Desk-A"), boot("Desk-B")
	wsDir := filepath.Join(shortTemp(t), "remote-proj")
	os.MkdirAll(wsDir, 0o755)
	ws, err := devB.Workspaces.Create("远端项目", wsDir)
	if err != nil {
		t.Fatal(err)
	}
	code, _, err := devB.Mesh.GeneratePairingCode(5 * time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := devA.Mesh.PairWithCode(ctx, code); err != nil {
		t.Fatal(err)
	}

	// B's own window starts what is asked of it.
	shB := shell.New(devB)
	shB.Load()
	t.Cleanup(shB.HangUpTerminals)
	ttB := ui.NewTester(shB.View, 1280, 900)
	ttB.Frame()

	sh := shell.New(devA)
	sh.Load()
	tt := ui.NewTester(sh.View, 1280, 900)
	tt.Frame()
	sh.SwitchToDevice(devB.Identity.ID)
	for end := time.Now().Add(10 * time.Second); time.Now().Before(end) && !tt.HasText("远端项目"); time.Sleep(30 * time.Millisecond) {
		tt.Frame()
	}
	if sh.ActiveDeviceID() != devB.Identity.ID || !tt.HasText("远端项目") {
		check("切到 B、侧栏出现 B 的工作区", false, fmt.Sprintf("active=%q", sh.ActiveDeviceID()))
		return
	}
	check("切到 B、侧栏出现 B 的工作区", true, "远程控制「Desk-B」")

	// The sidebar lists no workspaces (IA v2): 新任务 and 新终端 start from
	// 任务, on the workspace new tasks go to.
	tt.Key(ui.Cmd, ui.Key2)
	tt.Frame()
	clickErr := tt.Click("新建")
	tt.Frame()
	hasTask, hasSession := tt.HasText("新任务"), tt.HasText("新终端")
	check("远程视图里「+」有新任务和新终端", clickErr == nil && hasTask && hasSession,
		fmt.Sprintf("点「新建」：%v；新任务=%v，新终端=%v", clickErr, hasTask, hasSession))
	startErr := tt.Click("新终端任务 · 终端")
	var onB []tasks.Task
	for end := time.Now().Add(10 * time.Second); time.Now().Before(end) && len(onB) == 0; time.Sleep(30 * time.Millisecond) {
		tt.Frame()
		ttB.Frame()
		onB, _ = devB.Tasks.List(ws.ID)
	}
	check("终端会话开在 B 上", startErr == nil && len(onB) == 1, fmt.Sprintf("点「终端」：%v；B 上的任务数 %d", startErr, len(onB)))

	localTasks, _ := devA.Tasks.List(ws.ID)
	check("A 的任务库里没有记下 B 工作区的终端会话", len(localTasks) == 0, fmt.Sprintf("A 上 %s 的任务数 %d", ws.ID, len(localTasks)))

	sh.SwitchToDevice("")
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end) && sh.ActiveDeviceID() != ""; time.Sleep(30 * time.Millisecond) {
		tt.Frame()
	}
	// Back home: a local workspace offers 新终端 again.
	localDir := filepath.Join(shortTemp(t), "local-proj")
	os.MkdirAll(localDir, 0o755)
	if _, err := devA.Workspaces.Create("本机项目", localDir); err != nil {
		t.Fatal(err)
	}
	sh.Load()
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end) && !tt.HasText("本机项目"); time.Sleep(30 * time.Millisecond) {
		tt.Frame()
	}
	tt.Key(ui.Cmd, ui.Key2)
	tt.Frame()
	clickErr = tt.Click("新建")
	tt.Frame()
	check("切回本机后「+」照常有新终端", clickErr == nil && tt.HasText("新终端"), fmt.Sprintf("点「新建」：%v", clickErr))
}
