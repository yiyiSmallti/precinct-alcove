package shell

import (
	"context"
	"encoding/json"
	"fmt"
	"image/png"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/credentials"
	alrt "github.com/yiyiSmallti/precinct-alcove/internal/runtime"
)

// TestStepScreens draws a task's thread of steps (a finished run of
// commands folded, then opened, one of them failed and one too long for
// its line) and Index at the foot while she thinks, works and waits on the
// user, into $ALCOVE_SCREENS (PNG, light and dark), for reviewing the look.
func TestStepScreens(t *testing.T) {
	dir := os.Getenv("ALCOVE_SCREENS")
	if dir == "" {
		t.Skip("set ALCOVE_SCREENS to a folder")
	}
	os.MkdirAll(dir, 0o755)
	for _, dark := range []bool{false, true} {
		s, tt := newShell(t)
		tt.SetDark(dark)
		tt.SetScale(2)
		tt.SetSize(1280, 900)
		tt.SetTitleBar(ui.TitleBar{Height: 38, Left: 78})
		v := demo(t, s)
		suffix := map[bool]string{false: "light", true: "dark"}[dark]
		shot := func(name string) {
			tt.Frame()
			tt.Advance(time.Second)
			tt.Frame()
			f, err := os.Create(filepath.Join(dir, name+"-"+suffix+".png"))
			if err != nil {
				t.Fatal(err)
			}
			png.Encode(f, tt.Image())
			f.Close()
		}
		// frames saves n frames dt apart, for the motion of Index's 圆相.
		frames := func(name string, n int, dt time.Duration) {
			for i := 0; i < n; i++ {
				tt.Advance(dt)
				tt.Frame()
				f, err := os.Create(filepath.Join(dir, fmt.Sprintf("%s-f%d-%s.png", name, i, suffix)))
				if err != nil {
					t.Fatal(err)
				}
				png.Encode(f, tt.Image())
				f.Close()
			}
		}

		r := &ev{sid: "chat-steps"}
		r.status(s, "running")
		r.user(s, "看看项目为什么在 CI 上构建失败，修好后跑一遍测试")
		r.say(s, 1, 1, "我先拉代码，看看仓库的状态。")
		r.tool(s, "b1", "bash", `{"command":"pwd && ls -la && rg --files --hidden -g AGENTS.md -g '!**/.git/**' -g '!**/node_modules/**' -g '!**/dist/**' -g '!**/vendor/**' | head -50"}`, "/Users/liuliu/project\ntotal 8\ndrwxr-xr-x  4 liuliu staff 128 Dec  8 10:02 .\n./AGENTS.md", true)
		r.tool(s, "b2", "bash", `{"command":"ls -ld ./project ../project ../Project 2>/dev/null; git --version"}`, "", false)
		r.emit(s, "tool/result", map[string]any{"message": map[string]any{"toolCallId": "b2", "isError": true, "content": []map[string]string{{"type": "text", "text": "ls: ./project: No such file or directory\nexit status 1"}}}})
		r.tool(s, "b3", "bash", `{"command":"ls -la /Users/liuliu/project && ls -ldi /Users/liuliu/project /Users/liuliu/Project"}`, "total 0", true)
		r.tool(s, "b4", "bash", `{"command":"git clone -- https://github.com/example/precinct-alcove /Users/liuliu/project/precinct-alcove"}`, "Cloning into '/Users/liuliu/project/precinct-alcove'...", true)
		r.tool(s, "b5", "bash", `{"command":"git -C /Users/liuliu/project/precinct-alcove remote get-url origin && git -C /Users/liuliu/project/precinct-alcove status -sb"}`, "https://github.com/example/precinct-alcove\n## main...origin/main", true)
		r.say(s, 1, 2, "已经拉到 `precinct-alcove`，在 `main` 上，跟踪 `origin/main`，工作区干净。接下来跑构建。")
		r.tool(s, "b6", "bash", `{"command":"go build ./... && go vet ./internal/shell/"}`, "", false)

		s.mu.Lock()
		s.page, v.current = pageWS+v.ws.ID, "chat-steps"
		tk := v.tasks["chat-steps"]
		s.mu.Unlock()
		if tk == nil {
			t.Fatal("no chat-steps task")
		}
		shot("steps-fold")
		s.mu.Lock()
		for _, e := range tk.session.Entries {
			tk.open["fold:"+e.Key] = true
		}
		s.mu.Unlock()
		shot("steps-open")
		s.mu.Lock()
		for _, e := range tk.session.Entries {
			if e.IsError {
				tk.open[e.Key] = true
			}
		}
		s.mu.Unlock()
		shot("steps-open-error")
		s.mu.Lock()
		tk.open = map[string]bool{}
		s.mu.Unlock()

		// Index at the foot: working on a command (above), thinking, and
		// waiting on the user.
		shot("index-work")
		frames("index-work", 6, 180*time.Millisecond)
		// Each of the ring's figures, then each change into the next.
		at := func(real float64) {
			s.mu.Lock()
			s.ring = ringClock{real: real, motion: real}
			s.mu.Unlock()
		}
		for i, name := range []string{"a", "b", "c", "d"} {
			at(float64(i)*ringDwell + 1.5)
			frames("ring-"+name, 6, 180*time.Millisecond)
			at(float64(i+1)*ringDwell - ringMorph - 0.05)
			frames("ring-morph-"+name, 24, 50*time.Millisecond)
		}
		at(0)
		s.mu.Lock()
		v.current = "task-c"
		s.mu.Unlock()
		shot("index-think")
		frames("index-think", 6, 180*time.Millisecond)
		go s.Approve(context.Background(), "rt1", alrt.ApprovalRequest{RequestID: "r9", SessionID: "chat-steps", ToolName: "bash", CallID: "b6",
			Reason: "write outside", DisplayReason: alrt.LocalText{"zh": "命令要写工作区外的目录"}})
		until(t, tt, s, func() bool { return len(v.approvals) == 2 })
		s.mu.Lock()
		v.current = "chat-steps"
		s.mu.Unlock()
		shot("index-wait")
		// A task whose work Index split among three subagents: the 分工 rail
		// beside its conversation, one card opened. The window knows a model,
		// so its cards name one.
		s.mu.Lock()
		s.creds = []credentials.Credential{{ID: "c1", Label: "DeepSeek", Provider: "deepseek-official", Model: "deepseek-v4-pro"}}
		s.mu.Unlock()
		fg := &ev{sid: "chat-fengong"}
		fg.status(s, "running")
		fg.user(s, "修 build.sh 的路径，Linux 上也要能跑，再写一条更新说明")
		openPage(s, v, "chat-fengong")
		for i, c := range []struct{ child, desc, task string }{
			{"sub-r", "改 build.sh 的路径解析", "把 build.sh 里的路径改成 $(dirname \"$0\")，macOS 和 Linux 都要能跑"},
			{"sub-w", "写更新说明", "为这次路径修复写一条更新说明"},
			{"sub-d", "在 Linux 上验证构建", "在 Linux 容器里跑一遍 ./build.sh，确认能出包"},
		} {
			s.OnEvent("rt1", alrt.Event{Method: "subagent.started", Params: json.RawMessage(
				fmt.Sprintf(`{"parentSessionId":"chat-fengong","childSessionId":%q}`, c.child))})
			args, _ := json.Marshal(map[string]string{"description": c.desc, "prompt": c.task})
			fg.tool(s, fmt.Sprintf("f%d", i+1), "subagent", string(args), "started subagent "+c.child, true)
			(&ev{sid: c.child}).tool(s, "t1", "read", `{"file_path":"build.sh"}`, "ok", true)
			if c.child == "sub-d" {
				s.OnEvent("rt1", alrt.Event{Method: "subagent.finished", Params: json.RawMessage(
					`{"parentSessionId":"chat-fengong","childSessionId":"sub-d","status":"ok","lastAssistantMessage":[{"type":"text","text":"Linux 上构建通过，产物在 dist/。"}]}`)})
			}
		}
		until(t, tt, s, func() bool {
			tk := v.tasks["chat-fengong"]
			return tk != nil && len(subagents(tk)) == 3
		})
		s.mu.Lock()
		v.current = "chat-fengong"
		tk = v.tasks["chat-fengong"]
		if tk.fengong == nil {
			tk.fengong = map[string]bool{}
		}
		tk.fengong[subagents(tk)[0].Key] = true
		s.mu.Unlock()
		shot("fengong")
		// A subagent waiting on the user: its card on the rail, the task's
		// row and count, and the slip naming the subagent it came from.
		go s.Approve(context.Background(), "rt1", alrt.ApprovalRequest{RequestID: "fw1", SessionID: "sub-r", ToolName: "bash", CallID: "f1",
			Reason: "write outside", DisplayReason: alrt.LocalText{"zh": "命令要改工作区外的 build.sh"}})
		until(t, tt, s, func() bool {
			for _, a := range v.approvals {
				if a.req.RequestID == "fw1" {
					return true
				}
			}
			return false
		})
		s.mu.Lock()
		v.current = "chat-fengong"
		s.mu.Unlock()
		shot("fengong-wait")
		// Reduced motion: the same, still.
		tt.SetPreferences(ui.Preferences{ReduceMotion: true})
		s.mu.Lock()
		v.current = "task-c"
		s.mu.Unlock()
		shot("index-think-still")
	}
}
