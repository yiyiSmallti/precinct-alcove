//go:build e2e

// Where a task's 「/」 menu reads its skills: the device the task is on, in
// the folder its runtime runs in. Driven through the shell off screen.
// Writes e2e/report/slash-remote.md and e2e/report/slash-layer.md, with
// their pictures under e2e/report/slash/.
//
// Ways this could pass while the product is wrong, and what rules each out:
//   - a window mirroring another device lists its own skills, or none: the
//     controller and the controlled device each have a project skill and
//     a personal one under different names, and the menu must show the
//     controlled device's and neither of the controller's, both for a
//     task not started yet and for one saved there;
//   - a task in a session layer lists the workspace folder's skills: a
//     skill is written into the layer's mount only (what the session made
//     and has not merged back), and the menu must show it beside the
//     folder's; the folder must not have it, or the check proves nothing.
//
// TestSlashMenuRemote needs ALCOVE_E2E_NODE, ALCOVE_E2E_INDEX_BIN and
// ALCOVE_RUNTIME_MODULES; TestSlashMenuLayer also ALCOVE_E2E_LAYERFS_BIN
// (a layerfs 2.0.0 build; skipped without it, as on CI) and macOS.
package e2e

import (
	"context"
	"crypto/ed25519"
	"fmt"
	"image/png"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/personal"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/tasks"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/sidecar"
	alrt "github.com/yiyiSmallti/precinct-alcove/internal/runtime"
	"github.com/yiyiSmallti/precinct-alcove/internal/shell"
)

// slashUI drives a shell's 「/」 menus off screen.
type slashUI struct {
	t     *testing.T
	tt    *ui.Tester
	shots string
}

func newSlashUI(t *testing.T, sh *shell.Shell) *slashUI {
	shots := filepath.Join(reportDir(), "slash")
	if err := os.MkdirAll(shots, 0o755); err != nil {
		t.Fatal(err)
	}
	return &slashUI{t: t, tt: ui.NewTester(sh.View, 1280, 1000), shots: shots}
}

func (u *slashUI) see(cond func() bool, d time.Duration) error {
	for deadline := time.Now().Add(d); ; time.Sleep(20 * time.Millisecond) {
		u.tt.Advance(50 * time.Millisecond)
		u.tt.Frame()
		if cond() {
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("not seen in %s; on screen: %s", d, strings.Join(u.tt.Texts(), " | "))
		}
	}
}

func (u *slashUI) shot(name string) string {
	u.t.Helper()
	u.tt.Frame()
	u.tt.Advance(600 * time.Millisecond)
	u.tt.Frame()
	f, err := os.Create(filepath.Join(u.shots, name+".png"))
	if err != nil {
		u.t.Fatal(err)
	}
	defer f.Close()
	if err := png.Encode(f, u.tt.Image()); err != nil {
		u.t.Fatal(err)
	}
	return "slash/" + name + ".png"
}

// menu types 「/」 into the composer, waits for first, and checks the menu
// shows every want and none of absent.
func (u *slashUI) menu(first string, want, absent []string) error {
	if err := u.tt.Click("消息"); err != nil {
		return err
	}
	u.tt.Type("/")
	if err := u.see(func() bool { return u.tt.HasText(first) }, 15*time.Second); err != nil {
		return err
	}
	for _, w := range want {
		if !u.tt.HasText(w) {
			return fmt.Errorf("the menu lacks %q: %s", w, strings.Join(u.tt.Texts(), " | "))
		}
	}
	for _, x := range absent {
		if u.tt.HasText(x) {
			return fmt.Errorf("the menu shows %q: %s", x, strings.Join(u.tt.Texts(), " | "))
		}
	}
	return nil
}

// clear empties the composer the menu was typed into.
func (u *slashUI) clear() {
	u.tt.Key(0, ui.KeyBackspace)
	u.tt.Frame()
}

func putSkill(t *testing.T, root, name, desc string) {
	t.Helper()
	dir := filepath.Join(root, name)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	body := "---\nname: " + name + "\ndescription: " + desc + "\n---\n\n" + name + " 的正文\n"
	if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestSlashMenuRemote(t *testing.T) {
	ctx := context.Background()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	r := &report{t: t, title: "遥控另一台设备时任务输入框的「/」菜单 e2e", file: "slash-remote.md"}
	defer r.write(fmt.Sprintf("Index · %s/%s · %s", runtime.GOOS, runtime.GOARCH, time.Now().UTC().Format(time.RFC3339)))

	// Two Alcoves on loopback: the controller and the one it controls.
	ctl, _ := newMeshTestApp(t, "主控机", "127.0.0.1:0", "")
	far, _ := newMeshTestApp(t, "被控机", "127.0.0.1:0", "")
	mine := filepath.Join(t.TempDir(), "mine")
	theirs := filepath.Join(t.TempDir(), "theirs")
	putSkill(t, filepath.Join(mine, ".agents", "skills"), "ctl-skill", "主控机的项目技能 CTL-DESC")
	putSkill(t, filepath.Join(theirs, ".agents", "skills"), "far-skill", "被控机的项目技能 FAR-DESC")
	must(ctl.Personal.PutSkill(personal.Skill{Name: "ctl-habit", Description: "主控机的个人技能", Body: "CTL"}))
	must(far.Personal.PutSkill(personal.Skill{Name: "far-habit", Description: "被控机的个人技能", Body: "FAR"}))
	_, err := ctl.CreateWorkspace(ctx, "主控机项目", mine)
	must(err)
	w, err := far.CreateWorkspace(ctx, "被控机项目", theirs)
	must(err)
	// A task saved there (not run: the menu needs none).
	must(far.Tasks.Put(w.ID, tasks.Task{ID: "chat-remote1", Title: "被控机上的任务", Runtime: alrt.KindIndex, CreatedAt: time.Now(), UpdatedAt: time.Now()}))
	code, _, err := far.Mesh.GeneratePairingCode(5 * time.Minute)
	must(err)
	_, err = ctl.Mesh.PairWithCode(ctx, code)
	must(err)

	sh := shell.New(ctl)
	sh.Load()
	u := newSlashUI(t, sh)
	sh.SwitchToDevice(far.Identity.ID)
	err = u.see(func() bool { return sh.ActiveDeviceID() == far.Identity.ID && u.tt.HasText("被控机项目") }, 15*time.Second)
	if err == nil {
		err = u.tt.Click("被控机项目")
	}
	if err == nil {
		err = u.see(func() bool { return u.tt.HasText("要做什么？") }, 10*time.Second)
	}
	r.step("主控机连上被控机、切过去，打开被控机的工作区", err, "")

	theirsWant := []string{"/compact", "/far-skill", "被控机的项目技能 FAR-DESC", "/far-habit"}
	mineAbsent := []string{"/ctl-skill", "CTL-DESC", "/ctl-habit"}
	if err == nil {
		err = u.menu("/far-skill", theirsWant, mineAbsent)
	}
	r.step("被控机上的新任务输入「/」：列被控机的项目技能和个人技能，主控机的一个都不在", err, u.shot("09-remote-draft"))
	u.clear()

	u.tt.Key(ui.Cmd, ui.Key2)
	u.tt.Frame()
	err = u.tt.Click("被控机上的任务")
	if err == nil {
		u.tt.Frame()
		err = u.tt.Click("打开")
	}
	if err == nil {
		err = u.menu("/far-skill", theirsWant, mineAbsent)
	}
	r.step("被控机上存着的任务输入「/」：同样是被控机的技能", err, u.shot("10-remote-task"))
	u.clear()
}

func TestSlashMenuLayer(t *testing.T) {
	lfs := os.Getenv("ALCOVE_E2E_LAYERFS_BIN")
	if lfs == "" {
		t.Skip("set ALCOVE_E2E_LAYERFS_BIN to a layerfs 2.0.0 build to run the session-layer 「/」 menu e2e (CI has none)")
	}
	if runtime.GOOS != "darwin" {
		t.Skip("session layers are macOS-only in phase 1")
	}
	ctx := context.Background()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	work := shortTemp(t)
	t.Cleanup(func() { stopLayerDaemons(work) })
	r := &report{t: t, title: "会话层里的任务输入框「/」菜单 e2e", file: "slash-layer.md"}
	ver, _ := exec.Command(lfs, "--version").Output()
	defer r.write(fmt.Sprintf("Alcove · %s/%s · layerfs %s · %s", runtime.GOOS, runtime.GOARCH, strings.TrimSpace(string(ver)), time.Now().UTC().Format(time.RFC3339)))

	pub, _, _ := ed25519.GenerateKey(nil)
	sh := shell.New(nil)
	a := layerApp(t, work, lfs, app.Config{
		TrustedKeys: []ed25519.PublicKey{pub},
		Answerer:    &scriptedAnswerer{outcome: alrt.AllowedOnce}, SidecarUI: &recorder{ui: map[string]sidecar.Contribution{}},
		Pane: sh, RuntimesChanged: sh.RuntimesChanged,
	})
	sh.App = a
	a.OnEvent, a.OnRuntimeExit = sh.OnEvent, sh.OnExit
	must(a.Start(ctx))
	defer a.Close()

	fakeBin := filepath.Join(work, "fakeruntime")
	if out, err := exec.Command("go", "build", "-o", fakeBin, "./fakeruntime").CombinedOutput(); err != nil {
		t.Fatalf("building fakeruntime: %v: %s", err, out)
	}
	must(a.Runtimes.RegisterProvider(alrt.ProviderSpec{
		Kind: "fakelayer", Title: "假执行者", Plugin: "@precinct/e2e", Command: fakeBin,
		Env: []string{"FAKE_RUNTIME_STATUS=1"}, Mode: "native", ReadOnly: true,
	}))

	dir := filepath.Join(work, "plain")
	putSkill(t, filepath.Join(dir, ".agents", "skills"), "folder-skill", "文件夹里的技能 FOLDER-DESC")
	w, err := a.CreateWorkspace(ctx, "会话层", dir)
	must(err)
	if !a.UsesLayers(w.ID) {
		t.Fatalf("workspace %s gets no session layers", dir)
	}
	const sid = "chat-layer1"
	must(a.Tasks.Put(w.ID, tasks.Task{ID: sid, Title: "层里的任务", Runtime: "fakelayer", CreatedAt: time.Now(), UpdatedAt: time.Now()}))
	_, err = a.OpenSessionRuntime(ctx, w.ID, sid, "")
	must(err)
	s, ok := a.Layers.Get(w.ID, sid)
	if !ok || s.Mount == "" {
		t.Fatalf("session %s has no layer: %+v", sid, s)
	}
	putSkill(t, filepath.Join(s.Mount, ".agents", "skills"), "layer-skill", "层里新写的技能 LAYER-DESC")
	if fileExists(filepath.Join(dir, ".agents", "skills", "layer-skill", "SKILL.md")) {
		t.Fatalf("the folder has the layer's skill: nothing to tell apart")
	}
	r.step("不是 git 仓库的文件夹开了会话层；技能 layer-skill 只写进层的挂载点，文件夹里没有", nil, "")

	sh.Load()
	u := newSlashUI(t, sh)
	err = u.see(func() bool { return u.tt.HasText("层里的任务") }, 10*time.Second)
	if err == nil {
		err = u.tt.Click("层里的任务")
	}
	if err == nil {
		u.tt.Frame()
		err = u.tt.Click("打开")
	}
	if err == nil {
		err = u.menu("/layer-skill", []string{"/folder-skill", "文件夹里的技能 FOLDER-DESC", "层里新写的技能 LAYER-DESC"}, []string{"/compact"})
	}
	r.step("层里的任务输入「/」：列层里的 layer-skill 和文件夹带进来的 folder-skill（本机执行者，没有 Index 的命令）", err, u.shot("11-layer-task"))
	u.clear()
}
