//go:build e2e && !windows

package shell

// Between a turn's steps, while the model works out the next one, the live
// line under the conversation says 正在思考 with the thinking orb in its
// mark's place (2026-12-21), end to end with a real Index and a scripted
// model: the task runs a command, then the model's next answer is held, so
// the turn is at work with nothing running.
//
// Ways this could pass while the window is wrong, each checked:
//   - The line is there with the old spinner: the ink beside 正在思考 is
//     measured, and must spread wider than the 12 DIP mark the spinner
//     fits in.
//   - The orb is drawn once and stands: two frames half a second apart
//     must differ.
//   - With less motion asked for it still moves: then two frames a second
//     apart must be the same, and still inked.
//   - Every wait shows the same orb, or a running step still has the
//     spinner: the command while it runs and the thinking after
//     each of two steps are held, and their still frames must be
//     orb-wide and all different.
//   - It stays on a turn that is over: once the held answer comes and the
//     turn ends, 正在思考 and its ink are gone.
//
// Needs ALCOVE_E2E_NODE, ALCOVE_E2E_INDEX_BIN and ALCOVE_RUNTIME_MODULES
// (absolute paths). Writes e2e/report/thinking-orb.md; with ALCOVE_SCREENS
// set, screenshots there too.

import (
	"context"
	"fmt"
	"image"
	"image/png"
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
)

const orbPrompt = "看看目录里有什么，再想想怎么整理"

func TestThinkingOrbEndToEnd(t *testing.T) {
	cfg := app.Config{AlcoveVersion: "0.1.0", MeshListenAddr: "-", Secrets: &memSecrets{m: map[string][]byte{}}}
	for _, setting := range []struct {
		env  string
		path *string
	}{{"ALCOVE_E2E_NODE", &cfg.Node}, {"ALCOVE_E2E_INDEX_BIN", &cfg.IndexBin}, {"ALCOVE_RUNTIME_MODULES", &cfg.RuntimeModules}} {
		*setting.path = os.Getenv(setting.env)
		if *setting.path == "" {
			t.Skipf("set %s to run Index e2e", setting.env)
		}
		if !filepath.IsAbs(*setting.path) {
			t.Fatalf("%s must be an absolute path", setting.env)
		}
	}
	work := t.TempDir()
	cfg.DataDir = filepath.Join(work, "data")
	cfg.ScratchDir = filepath.Join(work, "scratch")

	rep := &orbReport{t: t}
	defer rep.write()

	model, err := fakemodel.Start(0)
	if err != nil {
		t.Fatal(err)
	}
	defer model.Close()
	// The first answer runs a command that waits for a file. The second and
	// third wait for the test, so the turn sits between its steps: the
	// second then runs another command, the third ends the turn.
	var mu sync.Mutex
	calls := 0
	held, next, held2, release := make(chan struct{}), make(chan struct{}), make(chan struct{}), make(chan struct{})
	var begin sync.Once
	defer begin.Do(func() { close(next) })
	var once sync.Once
	defer once.Do(func() { close(release) })
	model.Respond = func(body []byte) (*fakemodel.ToolCall, string) {
		if !strings.Contains(string(body), orbPrompt) {
			return nil, "好。"
		}
		mu.Lock()
		calls++
		n := calls
		mu.Unlock()
		switch n {
		case 1:
			return &fakemodel.ToolCall{Name: "bash", Input: map[string]any{"command": "until [ -f go.txt ]; do sleep 0.1; done; ls -la", "description": "列出文件"}}, ""
		case 2:
			close(held)
			<-next
			return &fakemodel.ToolCall{Name: "bash", Input: map[string]any{"command": "ls", "description": "再看一眼"}}, ""
		case 3:
			close(held2)
			<-release
		}
		return nil, "目录里只有一个说明文件，按用途分两个子目录就好。"
	}

	s := New(nil)
	cfg.TaskChanged = s.TaskChanged
	a, err := app.New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	s.App = a
	a.OnEvent, a.OnRuntimeExit = s.OnEvent, s.OnExit
	t.Cleanup(a.Close)
	t.Cleanup(s.inboxSaves.Wait)
	t.Cleanup(s.saves.pending.Wait)
	if err := a.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	cred, err := a.Creds.Add("假模型", "deepseek-official", model.URL, "sk-e2e", "deepseek-v4-flash")
	if err != nil {
		t.Fatal(err)
	}
	st, _ := a.Settings()
	st.DefaultCredential = cred.ID
	if err := a.SaveSettings(st); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(work, "proj")
	os.MkdirAll(dir, 0o755)
	os.WriteFile(filepath.Join(dir, "README.md"), []byte("# 示例\n"), 0o644)
	ws, err := a.Workspaces.Create("思考球", dir)
	if err != nil {
		t.Fatal(err)
	}
	s.Load()
	tt := ui.NewTester(s.View, 1280, 900)
	shot := func(name string) {
		tt.Frame()
		if d := os.Getenv("ALCOVE_SCREENS"); d != "" {
			os.MkdirAll(d, 0o755)
			if f, err := os.Create(filepath.Join(d, name+".png")); err == nil {
				png.Encode(f, tt.Image())
				f.Close()
			}
		}
	}
	wait := func(what string, cond func() bool) error {
		deadline := time.Now().Add(90 * time.Second)
		for {
			s.mu.Lock()
			ok := cond()
			s.mu.Unlock()
			tt.Advance(50 * time.Millisecond)
			tt.Frame()
			if ok {
				return nil
			}
			if time.Now().After(deadline) {
				return fmt.Errorf("等「%s」超时；界面：%v", what, tt.Texts())
			}
			time.Sleep(20 * time.Millisecond)
		}
	}
	fatal := func(name string, err error, detail string) {
		t.Helper()
		rep.step(name, err, detail)
		if err != nil {
			t.FailNow()
		}
	}

	ink := func(words string) (image.Rectangle, []byte) {
		tt.Frame()
		r, ok := tt.Find(words)
		if !ok {
			return image.Rectangle{}, nil
		}
		return orbInkAt(tt.Image(), r)
	}
	// 1. The task sent and its command running; then it ends and the next
	// answer is held.
	s.mu.Lock()
	s.newTask(ws.ID)
	s.mu.Unlock()
	tt.Frame()
	fatal("点输入框", tt.Click("消息"), "")
	tt.Type(orbPrompt)
	tt.Key(0, ui.KeyEnter)
	const step = "列出文件"
	err = wait("命令在跑", func() bool { return hasExact(tt, step) && !hasExact(tt, wordThinking) })
	fatal("命令在跑，步骤行写「"+step+"」", err, "")
	// The row at work is found by its label, so only its height is read off
	// it: its words start where the live line's do.
	stepAt, ok := tt.Find(step)
	tt.SetPreferences(ui.Preferences{ReduceMotion: true})
	shot("00-orb-command")
	stepImg := tt.Image()
	tt.SetPreferences(ui.Preferences{})
	if !ok {
		t.Fatal("找不到步骤行")
	}
	if err := os.WriteFile(filepath.Join(dir, "go.txt"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	err = func() error {
		select {
		case <-held:
		case <-time.After(90 * time.Second):
			return fmt.Errorf("模型没收到第二次请求；界面：%v", tt.Texts())
		}
		return wait("两步之间的「"+wordThinking+"」", func() bool { return hasExact(tt, wordThinking) })
	}()
	shot("01-orb-between-steps")
	fatal("命令跑完、等模型下一步时，对话底下一行写「"+wordThinking+"」", err, "")

	// 2. The orb in the mark's place: wider than a mark, moving.
	box1, px1 := ink(wordThinking)
	tt.Advance(500 * time.Millisecond)
	box2, px2 := ink(wordThinking)
	shot("02-orb-moving")
	switch {
	case box1.Empty() || box2.Empty():
		err = fmt.Errorf("「%s」左边没有墨迹：%v、%v", wordThinking, box1, box2)
	case box1.Dx() <= int(slotW)+1 && box2.Dx() <= int(slotW)+1:
		err = fmt.Errorf("左边的墨迹只有 %d、%d 像素宽，还是 12 像素的转圈", box1.Dx(), box2.Dx())
	case string(px1) == string(px2):
		err = fmt.Errorf("隔半秒两帧一样：思考球没在动")
	}
	fatal("「"+wordThinking+"」左边是思考球：墨迹宽过 12 像素的印记位，半秒后换了样子", err,
		fmt.Sprintf("墨迹范围 %v → %v", box1, box2))

	// 3. Less motion: one frame that stays.
	tt.SetPreferences(ui.Preferences{ReduceMotion: true})
	box3, px3 := ink(wordThinking)
	tt.Advance(time.Second)
	box4, px4 := ink(wordThinking)
	shot("03-orb-still")
	tt.SetPreferences(ui.Preferences{})
	err = nil
	switch {
	case box3.Empty():
		err = fmt.Errorf("少动画时左边没有墨迹")
	case string(px3) != string(px4) || box3 != box4:
		err = fmt.Errorf("少动画时隔一秒两帧不一样：%v → %v", box3, box4)
	}
	fatal("系统要少动画时思考球停在一帧", err, fmt.Sprintf("墨迹范围 %v", box3))

	words, _ := tt.Find(wordThinking)
	stepAt.X = words.X
	boxA, pxA := orbInkAt(stepImg, stepAt)
	begin.Do(func() { close(next) })
	select {
	case <-held2:
		err = wait("第二步之后的「"+wordThinking+"」", func() bool { return hasExact(tt, wordThinking) })
	case <-time.After(90 * time.Second):
		err = fmt.Errorf("模型没收到第三次请求；界面：%v", tt.Texts())
	}
	fatal("又跑完一步，再次写「"+wordThinking+"」", err, "")
	tt.Advance(time.Second)
	tt.SetPreferences(ui.Preferences{ReduceMotion: true})
	boxB, pxB := ink(wordThinking)
	shot("03b-orb-next-thinking")
	tt.SetPreferences(ui.Preferences{})
	err = nil
	switch wide := int(slotW) + 1; {
	case boxA.Dx() <= wide || boxB.Dx() <= wide:
		err = fmt.Errorf("墨迹只有 %d、%d 像素宽，不是思考球", boxA.Dx(), boxB.Dx())
	case string(pxA) == string(pxB) || string(pxB) == string(px3) || string(pxA) == string(px3):
		err = fmt.Errorf("三处的思考球有两处一样")
	}
	fatal("命令在跑、第一次思考、第二次思考，三处的思考球样式各不相同", err, fmt.Sprintf("墨迹范围 %v、%v、%v", boxA, box3, boxB))

	// 4. The answer comes and the turn ends: the line and its orb go.
	once.Do(func() { close(release) })
	err = wait("回复写完", func() bool {
		return !hasExact(tt, wordThinking) && tt.HasText("按用途分两个子目录")
	})
	shot("04-orb-gone")
	fatal("回复来了、这一轮结束，「"+wordThinking+"」那一行和思考球一起没了", err, "")
}

// orbInkAt is the ink in the mark's place of the timeline row whose words
// are at r: the box of pixels unlike the row's ground within the orb's
// reach around the mark slot, and those pixels in order, to tell frames
// apart.
func orbInkAt(img *image.RGBA, r ui.Rect) (image.Rectangle, []byte) {
	s := float32(img.Bounds().Dx()) / 1280
	px := func(v float32) int { return int(v * s) }
	cx, cy := r.X-slotGap-slotW/2, r.Y+r.H/2
	reach := orbSide/2 + 2
	area := image.Rect(px(cx-reach), px(cy-reach), px(cx+reach), px(cy+reach))
	// The ground beside the slot, between it and the words.
	ground := img.RGBAAt(px(r.X-2), px(cy))
	var box image.Rectangle
	var pix []byte
	for y := area.Min.Y; y < area.Max.Y; y++ {
		for x := area.Min.X; x < area.Max.X; x++ {
			c := img.RGBAAt(x, y)
			pix = append(pix, c.R, c.G, c.B)
			d := func(a, b uint8) int { return max(int(a), int(b)) - min(int(a), int(b)) }
			if d(c.R, ground.R)+d(c.G, ground.G)+d(c.B, ground.B) > 24 {
				box = box.Union(image.Rect(x, y, x+1, y+1))
			}
		}
	}
	return box, pix
}

type orbReport struct {
	t     *testing.T
	lines []string
}

func (r *orbReport) step(name string, err error, detail string) {
	r.t.Helper()
	status := "PASS"
	if err != nil {
		status = "FAIL"
		detail = strings.TrimSpace(detail + " " + err.Error())
		r.t.Errorf("%s: %v", name, err)
	}
	r.lines = append(r.lines, fmt.Sprintf("| %s | %s | %s |", name, status, strings.ReplaceAll(detail, "|", "/")))
}

func (r *orbReport) write() {
	dir := os.Getenv("ALCOVE_E2E_REPORT_DIR")
	if dir == "" {
		dir = filepath.Join("..", "..", "e2e", "report")
	}
	env := fmt.Sprintf("%s/%s · %s\n\n复现：`ALCOVE_E2E_NODE=… ALCOVE_E2E_INDEX_BIN=… ALCOVE_RUNTIME_MODULES=… go test -tags e2e ./internal/shell -run '^TestThinkingOrbEndToEnd$' -count=1 -v`（三个路径写绝对路径）。真实 Index 运行时，模型是脚本作答的假模型，第二次作答由测试扣住；窗口由 ui.Tester 驱动，思考球从画面像素读出。", runtime.GOOS, runtime.GOARCH, time.Now().UTC().Format(time.RFC3339))
	body := "# 思考球的端到端验证\n\n" + env + "\n\n| 步骤 | 结果 | 说明 |\n| --- | --- | --- |\n" + strings.Join(r.lines, "\n") + "\n"
	if err := os.WriteFile(filepath.Join(dir, "thinking-orb.md"), []byte(body), 0o644); err != nil {
		r.t.Log(err)
	}
}
