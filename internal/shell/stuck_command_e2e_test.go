//go:build e2e && darwin

package shell

// A message put into a running turn while its command hangs, end to end with
// a real Index and a scripted model: the command passes its timeout, but a
// process it started, in a session of its own, keeps its output open.
//
// Failure modes, each checked below:
//  1. The row over the box says only 即将插入, not what the message waits for.
//  2. The timed-out command never ends: the message stays 即将插入 and the
//     model never sees it.
//  3. Stopping such a turn does not end it.
//
// Needs ALCOVE_E2E_NODE, ALCOVE_E2E_INDEX_BIN and ALCOVE_RUNTIME_MODULES
// (absolute paths). With ALCOVE_SCREENS set, screenshots go there.

import (
	"context"
	"fmt"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/e2e/fakemodel"
	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	alrt "github.com/yiyiSmallti/precinct-alcove/internal/runtime"
)

func TestStuckCommandEndToEnd(t *testing.T) {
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

	model, err := fakemodel.Start(0)
	if err != nil {
		t.Fatal(err)
	}
	defer model.Close()
	// The process left behind outlives every wait below.
	stuck := func(timeout time.Duration) *fakemodel.ToolCall {
		return &fakemodel.ToolCall{Name: "bash", Input: map[string]any{
			"description": "跑 internal/shell 全包测试",
			"command":     fmt.Sprintf(`'%s' -e 'require("node:child_process").spawn("/bin/sleep", ["60"], { detached: true, stdio: "inherit" }).unref()'; sleep 60`, cfg.Node),
			"timeout_ms":  timeout.Milliseconds(),
		}}
	}
	var saw atomic.Bool
	model.Respond = func(body []byte) (*fakemodel.ToolCall, string) {
		switch text := string(body); {
		case strings.Contains(text, "再跑一遍"):
			return stuck(10 * time.Minute), ""
		case strings.Contains(text, "咋样了"):
			saw.Store(strings.Contains(text, "timed out after 8000 ms"))
			return nil, "测试超时了，正在查是哪一条卡住。"
		case strings.Contains(text, "跑全包回归"):
			return stuck(8 * time.Second), ""
		}
		return nil, "好"
	}

	s := New(nil)
	cfg.Answerer = s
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
	ws, err := a.Workspaces.Create("回归", dir)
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
	wait := func(what string, limit time.Duration, cond func() bool) {
		t.Helper()
		for deadline := time.Now().Add(limit); ; time.Sleep(20 * time.Millisecond) {
			tt.Advance(50 * time.Millisecond)
			tt.Frame()
			if cond() {
				return
			}
			if time.Now().After(deadline) {
				shot("failed")
				t.Fatalf("等「%s」超时；界面：%v", what, tt.Texts())
			}
		}
	}
	send := func(text string, mod ui.Modifiers) {
		t.Helper()
		if err := tt.Click("消息"); err != nil {
			t.Fatal(err)
		}
		tt.Type(text)
		tt.Frame()
		tt.Key(mod, ui.KeyEnter)
		tt.Frame()
	}
	task := func() *taskView {
		v := s.views[ws.ID]
		if v == nil {
			return nil
		}
		return v.tasks[v.current]
	}
	running := func() bool {
		s.mu.Lock()
		defer s.mu.Unlock()
		tk := task()
		return tk != nil && tk.session.Running()
	}

	s.mu.Lock()
	s.newTask(ws.ID)
	s.mu.Unlock()
	tt.Frame()
	send("跑全包回归", 0)
	wait("命令开始跑", 60*time.Second, func() bool { return running() && tt.HasText("跑 internal/shell 全包测试") })
	s.mu.Lock()
	kind := task().meta.RuntimeKind()
	s.mu.Unlock()
	if kind != alrt.KindIndex {
		t.Fatalf("the task runs on %q, want Index", kind)
	}

	send("咋样了", ui.Cmd)
	wait("插入的消息写明在等什么", 5*time.Second, func() bool {
		return tt.HasText("即将插入") && tt.HasText("咋样了") && tt.HasText("当前步骤结束后送达")
	})
	shot("1-waiting")

	wait("命令超时后消息送达并得到回答", 25*time.Second, func() bool {
		return tt.HasText("测试超时了，正在查是哪一条卡住。") && !tt.HasText("即将插入") && !running()
	})
	if !saw.Load() {
		t.Fatal("the model got the message without the timed-out command's result")
	}
	shot("2-answered")

	send("再跑一遍", 0)
	wait("第二条命令开始跑", 20*time.Second, func() bool {
		s.mu.Lock()
		defer s.mu.Unlock()
		es := task().session.Entries
		return task().session.Running() && len(es) > 0 && es[len(es)-1].Kind != "user" && strings.Contains(strings.Join(tt.Texts(), "\n"), "跑 internal/shell 全包测试")
	})
	time.Sleep(time.Second) // the shell itself starts
	if err := tt.Click("停止"); err != nil {
		t.Fatalf("%v；界面：%v", err, tt.Texts())
	}
	wait("停止后回合结束", 15*time.Second, func() bool { return !running() })
	shot("3-stopped")
}
