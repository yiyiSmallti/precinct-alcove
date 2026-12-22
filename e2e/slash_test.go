//go:build e2e

// The 「/」 menu over a task's composer on a managed runtime: typing 「/」
// lists what the task's runtime takes for it, Index's own /compact and
// /forget and the skills a `/name` loads for the turn, and a click puts
// one in. Driven through the shell off screen against the real Index and a
// stand-in model. Writes e2e/report/slash.md and its pictures under
// e2e/report/slash/.
//
// Ways this could pass while the product is wrong, and what rules each out:
//   - skills from the wrong folders, or under the wrong names: the
//     project, the personal context and a plugin each give one; a project
//     skill and a plugin skill share a name and the project's description
//     must show (the runtime loads the project's); a folder whose name a
//     `/name` cannot match and one without SKILL.md stay out;
//   - a picked skill only looks put in: the message sent must reach the
//     model with that skill's body, which only Index's `/name` loading
//     puts there;
//   - /compact is listed but sent as a message: picked and sent, it must
//     start no model turn, and the request of the message after it must
//     not carry it (Index keeps a command out of the conversation; whether
//     there is enough to summarise is Index's own policy, tested there);
//   - a runtime gets commands it does not take: a managed plugin runtime
//     shows the skills but not Index's commands, a native one only the
//     project's skills;
//   - a skill added while Alcove runs is missed: one written after the
//     first menu shows when the menu opens again.
//
// Needs ALCOVE_E2E_NODE, ALCOVE_E2E_INDEX_BIN and ALCOVE_RUNTIME_MODULES.
package e2e

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"crypto/ed25519"
	"encoding/json"
	"fmt"
	"image/png"
	"io"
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
	"github.com/yiyiSmallti/precinct-alcove/internal/core/personal"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/sidecar"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/sig"
	alrt "github.com/yiyiSmallti/precinct-alcove/internal/runtime"
	"github.com/yiyiSmallti/precinct-alcove/internal/shell"
)

const slashPlugin = "@precinct/alcove-e2e-skills"

func TestSlashMenu(t *testing.T) {
	ctx := context.Background()
	work := shortTemp(t)
	if real, err := filepath.EvalSymlinks(work); err == nil {
		work = real
	}
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	r := &report{t: t, title: "任务输入框的「/」菜单 e2e", file: "slash.md"}
	defer r.write(fmt.Sprintf("Index · %s/%s · %s", runtime.GOOS, runtime.GOARCH, time.Now().UTC().Format(time.RFC3339)))
	shots := filepath.Join(reportDir(), "slash")
	must(os.MkdirAll(shots, 0o755))

	// The model: answers each turn with a line naming what it saw.
	model, err := fakemodel.Start(0)
	must(err)
	defer model.Close()
	var bodiesMu sync.Mutex
	var bodies []string
	model.Respond = func(body []byte) (*fakemodel.ToolCall, string) {
		bodiesMu.Lock()
		bodies = append(bodies, string(body))
		bodiesMu.Unlock()
		if strings.Contains(string(body), "NEXT-MARKER") {
			return nil, "接着说 NEXT-ANSWER"
		}
		if strings.Contains(string(body), "PROJ-BODY-MARKER") {
			return nil, "已按项目技能回答 SKILL-ANSWER"
		}
		return nil, "之前的对话：按项目技能回答过一次。"
	}
	defer func() {
		if t.Failed() {
			bodiesMu.Lock()
			t.Logf("model requests: %v; %d bodies", model.Requests(), len(bodies))
			bodiesMu.Unlock()
		}
	}()
	sawModel := func(match func(string) bool) bool {
		bodiesMu.Lock()
		defer bodiesMu.Unlock()
		for _, b := range bodies {
			if match(b) {
				return true
			}
		}
		return false
	}

	// The project's skills, one under a name `/name` cannot match and a
	// folder without SKILL.md.
	wsDir := filepath.Join(work, "proj")
	skills := filepath.Join(wsDir, ".agents", "skills")
	writeSkill := func(root, name, desc, body string) {
		t.Helper()
		must(os.MkdirAll(filepath.Join(root, name), 0o755))
		must(os.WriteFile(filepath.Join(root, name, "SKILL.md"), []byte("---\nname: "+name+"\ndescription: "+desc+"\n---\n\n"+body+"\n"), 0o644))
	}
	writeSkill(skills, "proj-skill", "项目技能 PROJ-DESC", "按这个技能回答时，先说 PROJ-BODY-MARKER。")
	writeSkill(skills, "shared", "项目版 shared", "PROJ-SHARED-BODY")
	writeSkill(skills, "Bad_Name", "名字打不出来 BAD-DESC", "BAD-BODY")
	must(os.MkdirAll(filepath.Join(skills, "no-skill-md"), 0o755))
	must(os.WriteFile(filepath.Join(skills, "no-skill-md", "README.md"), []byte("NO-SKILL-MD\n"), 0o644))

	pub, priv, _ := ed25519.GenerateKey(nil)
	sh := shell.New(nil)
	cfg := testConfig(t, work, app.Config{
		TrustedKeys: []ed25519.PublicKey{pub},
		Answerer:    &scriptedAnswerer{outcome: alrt.AllowedOnce}, SidecarUI: &recorder{ui: map[string]sidecar.Contribution{}},
		Pane: sh, RuntimesChanged: sh.RuntimesChanged,
	})
	a := testApp(t, work, cfg)
	defer a.Close()
	sh.App = a
	a.OnEvent, a.OnRuntimeExit = sh.OnEvent, sh.OnExit
	must(a.Start(ctx))
	_, err = a.Creds.Add("假模型", "deepseek-official", model.URL, "sk-e2e-slash", "")
	must(err)
	_, err = a.CreateWorkspace(ctx, "斜杠", wsDir)
	must(err)

	// A personal skill, and a plugin with a skill of its own and one the
	// project's shadows.
	must(a.Personal.PutSkill(personal.Skill{Name: "my-habit", Description: "个人技能 MINE-DESC", Body: "MINE-BODY"}))
	plan, err := a.PreparePlugin(ctx, slashPack(t, work, priv))
	must(err)
	if !plan.OK() {
		t.Fatalf("fixture rejected: %+v", plan.Problems)
	}
	_, err = a.InstallPlugin(ctx, plan)
	r.step("准备：项目、个人上下文、插件各有技能，插件技能 shared 与项目同名", err, "")

	// A managed and a native plugin runtime, only to be picked: neither runs.
	for _, p := range []alrt.ProviderSpec{
		{Kind: "fake-managed", Title: "假托管运行时", Plugin: "@precinct/e2e", Command: cfg.Node},
		{Kind: "fake-native", Title: "假本机执行者", Plugin: "@precinct/e2e", Command: cfg.Node, Mode: "native"},
	} {
		must(a.Runtimes.RegisterProvider(p))
	}

	sh.Load()
	tt := ui.NewTester(sh.View, 1280, 1000)
	see := func(cond func() bool, d time.Duration) error {
		for deadline := time.Now().Add(d); ; time.Sleep(20 * time.Millisecond) {
			// Streamed text shows as the clock goes on.
			tt.Advance(50 * time.Millisecond)
			tt.Frame()
			if cond() {
				return nil
			}
			if time.Now().After(deadline) {
				return fmt.Errorf("not seen in %s; on screen: %s", d, strings.Join(tt.Texts(), " | "))
			}
		}
	}
	shot := func(name string) string {
		t.Helper()
		tt.Frame()
		tt.Advance(600 * time.Millisecond)
		tt.Frame()
		f, err := os.Create(filepath.Join(shots, name+".png"))
		must(err)
		must(png.Encode(f, tt.Image()))
		must(f.Close())
		return "slash/" + name + ".png"
	}
	// lists checks the menu shows every want and none of absent.
	lists := func(want, absent []string) error {
		for _, w := range want {
			if !tt.HasText(w) {
				return fmt.Errorf("the menu lacks %q: %s", w, strings.Join(tt.Texts(), " | "))
			}
		}
		for _, x := range absent {
			if tt.HasText(x) {
				return fmt.Errorf("the menu shows %q: %s", x, strings.Join(tt.Texts(), " | "))
			}
		}
		return nil
	}
	erase := func(n int) {
		for i := 0; i < n; i++ {
			tt.Key(0, ui.KeyBackspace)
		}
		tt.Frame()
	}
	pick := func(title string) error {
		if err := tt.Click("运行时"); err != nil {
			return err
		}
		tt.Frame()
		for _, x := range tt.Texts() {
			if strings.Contains(x, title) {
				err := tt.Click(x)
				tt.Frame()
				return err
			}
		}
		return fmt.Errorf("no runtime %q to pick: %s", title, strings.Join(tt.Texts(), " | "))
	}
	if err := see(func() bool { return tt.HasText("要做什么？") }, 10*time.Second); err != nil {
		t.Fatal(err)
	}

	// 1. A new task on Index.
	err = tt.Click("消息")
	tt.Type("/")
	if err == nil {
		err = see(func() bool { return tt.HasText("/proj-skill") }, 10*time.Second)
	}
	if err == nil {
		err = lists([]string{"/compact", "/forget", "/proj-skill", "项目技能 PROJ-DESC", "/my-habit", "个人技能 MINE-DESC", "/plugin-skill", "插件技能 PLUG-DESC", "/shared", "项目版 shared", "技能"},
			[]string{"插件版 shared", "Bad_Name", "BAD-DESC", "no-skill-md"})
	}
	r.step("新任务（Index）输入「/」：/compact、/forget，项目、个人、插件三处的技能（标「技能」）；同名的 shared 是项目的；打不出名字的和没有 SKILL.md 的不在", err, shot("01-index-draft"))

	tt.Type("proj")
	tt.Frame()
	err = lists([]string{"/proj-skill"}, []string{"/compact", "/my-habit"})
	filtered := shot("02-filtered")
	if err == nil {
		err = tt.Click("/proj-skill")
		tt.Frame()
	}
	if err == nil {
		tt.Type("按技能回答")
		tt.Key(0, ui.KeyEnter)
		err = see(func() bool { return tt.HasText("SKILL-ANSWER") }, 90*time.Second)
	}
	if err == nil && !sawModel(func(b string) bool {
		return strings.Contains(b, "/proj-skill 按技能回答") && strings.Contains(b, "PROJ-BODY-MARKER") && strings.Contains(b, `skill_content name=\"proj-skill\"`)
	}) {
		err = fmt.Errorf("no model request carried the skill's body")
	}
	r.step("输入「/proj」只剩 /proj-skill；点它填进输入框，接着写完发出：Index 把这个技能的正文随这条消息交给模型", err, filtered)

	// 2. The started task's composer: a skill added meanwhile, then /compact.
	writeSkill(skills, "late-skill", "后加的技能 LATE-DESC", "LATE-BODY")
	err = tt.Click("消息")
	tt.Type("/")
	if err == nil {
		err = see(func() bool { return tt.HasText("/late-skill") }, 10*time.Second)
	}
	if err == nil {
		err = lists([]string{"/compact", "/forget", "/proj-skill", "/my-habit", "/plugin-skill", "后加的技能 LATE-DESC"}, nil)
	}
	r.step("已开始的任务里输入「/」：同样的命令，加上 Alcove 运行期间新写的 late-skill", err, shot("03-index-task"))

	tt.Type("comp")
	tt.Frame()
	err = tt.Click("/compact")
	tt.Frame()
	bodiesMu.Lock()
	before := len(bodies)
	bodiesMu.Unlock()
	if err == nil {
		tt.Key(0, ui.KeyEnter)
		// Then a message of its own: its request shows what the
		// conversation holds after the command. Enter does nothing while
		// the command's turn starts, so it is pressed until the text goes.
		err = see(func() bool { return tt.HasText("/compact") && !tt.HasText("压缩上下文，可附带") }, 30*time.Second)
		if err == nil {
			tt.Type("继续 NEXT-MARKER")
			err = see(func() bool {
				tt.Key(0, ui.KeyEnter)
				return sawModel(func(b string) bool { return strings.Contains(b, "NEXT-MARKER") })
			}, 60*time.Second)
		}
		if err == nil {
			err = see(func() bool { return tt.HasText("NEXT-ANSWER") }, 60*time.Second)
		}
	}
	bodiesMu.Lock()
	after := len(bodies)
	bodiesMu.Unlock()
	if err == nil && after != before+1 {
		err = fmt.Errorf("%d model requests after /compact and the next message, want 1 (the message's)", after-before)
	}
	if err == nil && sawModel(func(b string) bool { return strings.Contains(b, `"/compact`) }) {
		err = fmt.Errorf("/compact reached the model as a message")
	}
	r.step("选 /compact 发出、再发一条：/compact 由 Index 当命令处理，不起模型回合；下一条的请求里也没有它，只有那条消息", err, shot("04-compact"))

	// 3. The keyboard. exact finds a menu row (the conversation and the
	// title hold the same names inside longer lines); sendUntil presses
	// Enter until the model has marker (Enter does nothing while the turn
	// before starts, and on an empty composer).
	exact := func(s string) bool {
		for _, x := range tt.Texts() {
			if x == s {
				return true
			}
		}
		return false
	}
	sendUntil := func(marker string) error {
		return see(func() bool {
			tt.Key(0, ui.KeyEnter)
			return sawModel(func(b string) bool { return strings.Contains(b, marker) })
		}, 60*time.Second)
	}
	err = tt.Click("消息")
	tt.Type("/")
	if err == nil {
		err = see(func() bool { return exact("/late-skill") }, 10*time.Second)
	}
	if err == nil {
		// The list: /compact /forget /intelligent-ui (Alcove's own)
		// /late-skill /my-habit /plugin-skill /proj-skill /shared. Up from
		// the first wraps to the last, Down from the last back to the
		// first; three more Downs: /late-skill.
		for _, key := range []ui.Key{ui.KeyUp, ui.KeyDown, ui.KeyDown, ui.KeyDown, ui.KeyDown} {
			tt.Key(0, key)
			tt.Frame()
		}
	}
	keyShot := shot("05-keyboard")
	if err == nil {
		tt.Key(0, ui.KeyTab)
		tt.Frame()
		tt.Type("KEY-TAB")
		err = sendUntil("KEY-TAB")
	}
	if err == nil && !sawModel(func(b string) bool {
		return strings.Contains(b, "/late-skill KEY-TAB") && strings.Contains(b, "LATE-BODY")
	}) {
		err = fmt.Errorf("the model did not get /late-skill with its body")
	}
	r.step("键盘：↑ 从第一项绕到最后一项，↓ 再绕回第一项，再按三次 ↓ 选中 /late-skill，Tab 填进输入框，接着写完发出，模型收到这个技能", err, keyShot)

	if err == nil {
		tt.Type("/plug")
		tt.Frame()
		tt.Key(0, ui.KeyEnter)
		tt.Frame()
		tt.Type("KEY-ENTER")
		err = sendUntil("KEY-ENTER")
	}
	if err == nil && !sawModel(func(b string) bool {
		return strings.Contains(b, "/plugin-skill KEY-ENTER") && strings.Contains(b, "PLUG-BODY")
	}) {
		err = fmt.Errorf("Enter did not put /plugin-skill in")
	}
	r.step("键盘：输入「/plug」直接回车，填进 /plugin-skill 而不是把「/plug」发出去", err, "")

	countCompact := func() int {
		n := 0
		for _, x := range tt.Texts() {
			if x == "/compact" {
				n++
			}
		}
		return n
	}
	if err == nil {
		tt.Type("/compact")
		tt.Frame()
		menuShows := tt.HasText("压缩上下文，可附带")
		// Sent: the menu goes with the text, and the conversation holds a
		// second /compact.
		err = see(func() bool {
			tt.Key(0, ui.KeyEnter)
			return !tt.HasText("压缩上下文，可附带") && countCompact() == 2
		}, 30*time.Second)
		if err == nil && !menuShows {
			err = fmt.Errorf("no menu over the typed /compact")
		}
	}
	r.step("键盘：/compact 打全后回车直接发出（不再填一遍），对话里多出一条 /compact", err, "")

	if err == nil {
		tt.Type("/")
		err = see(func() bool { return exact("/proj-skill") }, 10*time.Second)
	}
	if err == nil {
		tt.Key(0, ui.KeyEscape)
		err = see(func() bool { return !exact("/proj-skill") }, 5*time.Second)
	}
	closed := shot("06-escape")
	if err == nil {
		tt.Type("p")
		err = see(func() bool { return exact("/proj-skill") && !exact("/late-skill") }, 10*time.Second)
	}
	r.step("键盘：Esc 关掉菜单；接着打字（「/p」）菜单按新输入再出来", err, closed)
	erase(2)

	// 4. Other runtimes, on new tasks, started from 任务 (the sidebar has
	// no 新任务 of its own since IA v2).
	tt.Key(ui.Cmd, ui.Key2)
	tt.Frame()
	err = tt.Click("新建")
	tt.Frame()
	if err == nil {
		err = tt.Click("新任务")
		tt.Frame()
	}
	if err == nil {
		err = pick("假托管运行时")
	}
	if err == nil {
		err = tt.Click("消息")
		tt.Type("/")
	}
	if err == nil {
		err = see(func() bool { return tt.HasText("/plugin-skill") }, 10*time.Second)
	}
	if err == nil {
		err = lists([]string{"/proj-skill", "/my-habit", "/plugin-skill", "项目版 shared"}, []string{"/compact", "/forget"})
	}
	r.step("托管的插件运行时：三处的技能都有，没有 Index 自己的 /compact、/forget", err, shot("07-managed"))
	erase(1)

	err = pick("假本机执行者")
	if err == nil {
		err = tt.Click("消息")
		tt.Type("/")
	}
	if err == nil {
		err = see(func() bool { return tt.HasText("/proj-skill") }, 10*time.Second)
	}
	if err == nil {
		err = lists([]string{"/proj-skill", "/shared", "/late-skill"}, []string{"/compact", "/my-habit", "/plugin-skill"})
	}
	r.step("本机执行者：只有项目里的技能（它启动时不带个人上下文和插件技能）", err, shot("08-native"))
	erase(1)
}

// reportDir is where reports go: ALCOVE_E2E_REPORT_DIR, else e2e/report.
func reportDir() string {
	if dir := os.Getenv("ALCOVE_E2E_REPORT_DIR"); dir != "" {
		return dir
	}
	return "report"
}

// slashPack builds and signs a plugin whose only contribution is a skill
// folder: plugin-skill, and a shared the project's of that name shadows.
func slashPack(t *testing.T, work string, key ed25519.PrivateKey) string {
	t.Helper()
	manifest, err := json.Marshal(map[string]any{"name": slashPlugin, "version": "1.0.0", "alcove": map[string]any{
		"protocol": 1, "host": ">=0.1.0", "title": "技能 E2E", "capabilities": []string{},
		"profiles": []string{"personal"}, "skillDirs": []string{"skills"},
	}})
	if err != nil {
		t.Fatal(err)
	}
	f, err := os.CreateTemp(work, "skills-*.tgz")
	if err != nil {
		t.Fatal(err)
	}
	gz := gzip.NewWriter(f)
	tw := tar.NewWriter(gz)
	for _, file := range []struct{ name, body string }{
		{"package.json", string(manifest)},
		{"skills/plugin-skill/SKILL.md", "---\nname: plugin-skill\ndescription: 插件技能 PLUG-DESC\n---\n\nPLUG-BODY\n"},
		{"skills/shared/SKILL.md", "---\nname: shared\ndescription: 插件版 shared\n---\n\nPLUG-SHARED-BODY\n"},
	} {
		if err := tw.WriteHeader(&tar.Header{Name: "package/" + file.name, Mode: 0o644, Size: int64(len(file.body)), Typeflag: tar.TypeReg}); err != nil {
			t.Fatal(err)
		}
		if _, err := io.WriteString(tw, file.body); err != nil {
			t.Fatal(err)
		}
	}
	for _, c := range []io.Closer{tw, gz, f} {
		if err := c.Close(); err != nil {
			t.Fatal(err)
		}
	}
	signature, err := sig.Sign(f.Name(), key)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(f.Name()+".sig", []byte(signature), 0o600); err != nil {
		t.Fatal(err)
	}
	return f.Name()
}
