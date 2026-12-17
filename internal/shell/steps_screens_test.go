package shell

import (
	"context"
	"fmt"
	"image/png"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/board"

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
		screenBots(t, s, tt)
		suffix := map[bool]string{false: "light", true: "dark"}[dark]
		shot := func(name string) {
			// The pointer leaves the window: a shot shows no hover or
			// tooltip left over from the last click.
			tt.Move(-10, -10)
			tt.Frame()
			tt.Advance(time.Second)
			tt.Frame()
			screenWords(t, name, tt)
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
		shot("steps-fold")
		// A run that worked, opened: the ordinary look of a turn's steps.
		ok := &ev{sid: "chat-steps-ok"}
		ok.status(s, "running")
		ok.user(s, "把 README 里的版本号改成 0.2.0，然后跑一遍测试")
		ok.say(s, 1, 1, "先看版本号写在哪，改完再跑测试。")
		ok.tool(s, "o1", "bash", `{"command":"rg -n 'version' README.md package.json"}`, "README.md:7:当前版本 0.1.0\npackage.json:3:  \"version\": \"0.1.0\",", true)
		ok.tool(s, "o2", "edit", `{"file_path":"README.md","old_string":"当前版本 0.1.0","new_string":"当前版本 0.2.0"}`, "Edited README.md", true)
		ok.tool(s, "o3", "bash", `{"command":"go test ./internal/shell/"}`, "ok  \tinternal/shell\t12.418s", true)
		ok.say(s, 1, 2, "版本号改成 0.2.0 了，测试全过：`ok internal/shell 12.4s`。")
		// The turn answered, so the runtime went idle: the foot goes back
		// to sending, and the group's line says what it did.
		ok.status(s, "idle")
		s.mu.Lock()
		v.current = "chat-steps-ok"
		okt := v.tasks["chat-steps-ok"]
		s.mu.Unlock()
		if okt == nil {
			t.Fatal("no chat-steps-ok task")
		}
		s.mu.Lock()
		for _, e := range okt.session.Entries {
			okt.open["fold:"+e.Key] = true
		}
		// One step open in the middle of a run that worked: a command and
		// what it printed, with no failure in sight.
		for _, e := range okt.session.Entries {
			if e.ToolName != "" {
				okt.open["step:"+e.Key] = true
			}
		}
		s.mu.Unlock()
		shot("steps-open")
		s.mu.Lock()
		for _, e := range okt.session.Entries {
			okt.open["step:"+e.Key] = true
		}
		s.mu.Unlock()
		shot("steps-open-all")
		// The run with a failure in it the work got past: the failed step
		// open, red on its own row, its group neutral.
		s.mu.Lock()
		v.current = "chat-steps"
		for _, e := range tk.session.Entries {
			tk.open["fold:"+e.Key] = true
		}
		s.mu.Unlock()
		shot("steps-open-error")
		s.mu.Lock()
		tk.open = map[string]bool{}
		okt.open = map[string]bool{}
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

		// The bots' faces in each mood, on Loom's page (its face in the
		// sidebar, its head and its intro): at rest it blinks, at work it
		// reads across, waiting on the user it hops, failed it frowns and
		// offline it sleeps, both still. Each comes of Loom's real state,
		// its card on the board and its status; the faces' clock is pinned
		// at each frame's moment, from just before the face moves.
		home := s.App.Identity.ID
		s.mu.Lock()
		back := s.page
		for _, ct := range s.bots.contacts {
			if ct.ID == "maker" {
				s.page = botPage(ct.Home, ct.ID)
			}
		}
		s.mu.Unlock()
		loom := func() app.Contact {
			for _, ct := range s.bots.contacts {
				if ct.ID == "maker" {
					return ct
				}
			}
			t.Fatal("no Loom")
			return app.Contact{}
		}
		seed := faceSeed("maker")
		faceFrames := func(name string, m faceMood, n int, dt float64) {
			until(t, tt, s, func() bool { return !s.bots.loading && s.botMood(loom()) == m })
			t0 := 0.0
			for ; t0 < 30; t0 += .01 {
				if _, hold, _ := facePose(m, seed, t0, false); hold == 0 {
					break
				}
			}
			for i := 0; i < n; i++ {
				s.mu.Lock()
				s.faces = faceUI{clock: faceClock{pinned: true, t: t0 + float64(i-1)*dt}}
				s.mu.Unlock()
				tt.Move(-10, -10)
				tt.Frame()
				f, err := os.Create(filepath.Join(dir, fmt.Sprintf("%s-f%d-%s.png", name, i, suffix)))
				if err != nil {
					t.Fatal(err)
				}
				png.Encode(f, tt.Image())
				f.Close()
			}
		}
		card := func(state string) {
			if _, err := s.App.Board.Put(board.Card{ID: "faces-1", Title: "整理 12 月的周报素材", Assignee: "maker", Home: home, Origin: "me", State: state}); err != nil {
				t.Fatal(err)
			}
			s.mu.Lock()
			s.loadContacts()
			s.mu.Unlock()
		}
		faceFrames("faces-idle", faceIdle, 8, .03)
		card(board.Running)
		faceFrames("faces-working", faceWork, 8, .05)
		card(board.Waiting)
		faceFrames("faces-waiting", faceWait, 8, .1)
		card(board.Failed)
		faceFrames("faces-error", faceFail, 2, 1)
		until(t, tt, s, func() bool { return !s.bots.loading })
		s.mu.Lock()
		for i := range s.bots.contacts {
			if s.bots.contacts[i].ID == "maker" {
				s.bots.contacts[i].Status = "offline"
			}
		}
		s.mu.Unlock()
		faceFrames("faces-offline", faceAsleep, 2, 1)
		s.mu.Lock()
		s.faces = faceUI{still: true}
		s.page = back
		s.mu.Unlock()
		if err := s.App.Board.Delete("faces-1"); err != nil {
			t.Fatal(err)
		}
		s.mu.Lock()
		s.loadContacts()
		s.mu.Unlock()
		until(t, tt, s, func() bool { return !s.bots.loading })
		// Reduced motion: the same, still.
		tt.SetPreferences(ui.Preferences{ReduceMotion: true})
		s.mu.Lock()
		v.current = "task-c"
		s.mu.Unlock()
		shot("index-think-still")
	}
}
