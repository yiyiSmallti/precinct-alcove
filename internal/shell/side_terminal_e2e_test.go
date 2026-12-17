//go:build e2e && !windows

package shell

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	vterm "github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/tasks"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/worktree"
	"github.com/yiyiSmallti/precinct-alcove/internal/termsess"
)

// Start from the actual + menu. Type into MyGo, not Terminal.Send, so
// the test covers the focus target, PTY and the host input relay.
func TestSideTerminalInput(t *testing.T) {
	// Resolve MyGo's cached library before isolating the login shell's home.
	if err := vterm.Load(); err != nil {
		t.Fatal(err)
	}
	for _, resident := range []bool{false, true} {
		name := "local"
		if resident {
			name = "resident"
		}
		t.Run(name, func(t *testing.T) {
			t.Setenv("HOME", t.TempDir())
			t.Setenv("SHELL", "/bin/sh")
			dir := t.TempDir()
			var s *Shell
			var tt *ui.Tester
			var wsID string
			if resident {
				s, tt, wsID = sideTerminalHost(t, dir)
			} else {
				s, tt = newShell(t)
				t.Cleanup(s.HangUpTerminals)
				ws, err := s.App.Workspaces.Create("本机项目", dir)
				if err != nil {
					t.Fatal(err)
				}
				wsID = ws.ID
				s.reload()
			}
			tt.SetSize(1440, 900)
			s.mu.Lock()
			v := s.view(wsID)
			s.focus(wsID)
			s.mu.Unlock()
			railOpen(t, tt, "新终端")
			var tk *taskView
			until(t, tt, s, func() bool {
				tab := v.homeSide.front()
				if tab == nil {
					return false
				}
				tk = v.tasks[tab.task]
				return tk != nil && (tk.term != nil && !tk.term.launching || tk.hostScreen != nil && (tk.hostScreen.watch != 0 || tk.hostScreen.err != ""))
			})
			s.mu.Lock()
			current, program := v.current, tk.meta.Terminal.Program
			s.mu.Unlock()
			if current != "" || program != termsess.Shell {
				t.Fatalf("current=%q program=%q", current, program)
			}
			typeCommand := func(file string) {
				t.Helper()
				tt.Frame()
				grid, ok := tt.Find("Terminal")
				if !ok {
					t.Fatalf("no terminal: %v", tt.Texts())
				}
				// The host grid can be wider than the visible part of the pane.
				tt.ClickAt(grid.X+12, grid.Y+12)
				prefix := ""
				if resident {
					prefix = strings.Repeat("x", 36)
				}
				tt.Type("echo side-input > " + file + "; echo " + prefix + file + "-$((21*2))")
				tt.Key(0, ui.KeyEnter)
				for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
					tt.Frame()
					s.mu.Lock()
					var screen string
					if tk.term != nil && tk.term.term != nil {
						screen = tk.term.term.Text()
					} else if tk.hostScreen != nil && tk.hostScreen.term != nil {
						screen = tk.hostScreen.term.Text()
					}
					s.mu.Unlock()
					if strings.Contains(screen, prefix+file+"-42") {
						raw, err := os.ReadFile(filepath.Join(dir, file))
						if err != nil || strings.TrimSpace(string(raw)) != "side-input" {
							t.Fatalf("shell file %q: %v", raw, err)
						}
						return
					}
				}
				t.Fatalf("missing output for %s: %v", file, tt.Texts())
			}
			typeCommand("from-side")
			s.mu.Lock()
			s.openTask(v, tk.meta.ID)
			title := taskTitle(tk)
			s.mu.Unlock()
			tt.Frame()
			railOpen(t, tt, "终端 · "+title)
			if !tt.HasText("将终端移回主区域") {
				t.Fatalf("duplicate or missing view: %v", tt.Texts())
			}
			typeCommand("same-session")
			shot(t, tt, "side-terminal-"+name)
			if err := tt.Click("将终端移回主区域"); err != nil {
				t.Fatal(err)
			}
			tt.Frame()
			typeCommand("from-main")
		})
	}
}

func sideTerminalHost(t *testing.T, dir string, initial ...tasks.Task) (*Shell, *ui.Tester, string) {
	t.Helper()
	ctx := t.Context()
	data := t.TempDir()
	start := func(path string) *app.App {
		a, err := app.New(app.Config{DataDir: path, Secrets: &memSecrets{m: map[string][]byte{}}})
		if err != nil {
			t.Fatal(err)
		}
		if err := a.Start(ctx); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { a.Close() })
		return a
	}
	host := start(data)
	terms := app.NewHostTerminals(host)
	host.Terminals = terms
	t.Cleanup(terms.HangUp)
	if err := host.ServeWindows(ctx); err != nil {
		t.Fatal(err)
	}
	ws, err := host.Workspaces.Create("宿主项目", dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, task := range initial {
		if err := host.Tasks.Put(ws.ID, task); err != nil {
			t.Fatal(err)
		}
	}
	win := start(filepath.Join(data, "host", "window"))
	s := New(win)
	s.Load()
	t.Cleanup(s.inboxSaves.Wait)
	t.Cleanup(s.saves.pending.Wait)
	if err := s.UseHost(func(ctx context.Context) (string, error) { return win.AttachHost(ctx, data) }); err != nil {
		t.Fatal(err)
	}
	tt := ui.NewTester(s.View, 1440, 900)
	until(t, tt, s, func() bool { return s.showsHost() && s.views[ws.ID] != nil })
	return s, tt, ws.ID
}

func TestSideTerminalHostWorktree(t *testing.T) {
	if err := vterm.Load(); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", t.TempDir())
	t.Setenv("SHELL", "/bin/sh")
	root := t.TempDir()
	wt := &worktree.Info{Path: t.TempDir(), Rel: "sub"}
	if err := os.Mkdir(wt.Dir(), 0700); err != nil {
		t.Fatal(err)
	}
	parent := tasks.Task{ID: "chat-parent", Title: "独立副本", Worktree: wt, CreatedAt: time.Now(), UpdatedAt: time.Now()}
	s, tt, ws := sideTerminalHost(t, root, parent)
	s.mu.Lock()
	v := s.view(ws)
	s.openTask(v, parent.ID)
	s.mu.Unlock()
	railOpen(t, tt, "新终端")
	var tk *taskView
	until(t, tt, s, func() bool {
		tab := v.tasks[parent.ID].side.front()
		if tab == nil {
			return false
		}
		tk = v.tasks[tab.task]
		return tk != nil && tk.hostScreen != nil && tk.hostScreen.watch != 0
	})
	s.mu.Lock()
	got := tk.meta.Worktree
	s.mu.Unlock()
	if got == nil || got.Dir() != wt.Dir() {
		t.Fatalf("worktree=%+v", got)
	}
	grid, ok := tt.Find("Terminal")
	if !ok {
		t.Fatal(tt.Texts())
	}
	tt.ClickAt(grid.X+12, grid.Y+12)
	tt.Type("pwd > current-dir")
	tt.Key(0, ui.KeyEnter)
	until(t, tt, s, func() bool {
		data, _ := os.ReadFile(filepath.Join(wt.Dir(), "current-dir"))
		return strings.TrimSpace(string(data)) != ""
	})
	if _, err := os.Stat(filepath.Join(root, "current-dir")); !os.IsNotExist(err) {
		t.Fatal("shell wrote to workspace")
	}
}

func TestSideTerminalClosesReplay(t *testing.T) {
	if err := vterm.Load(); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", t.TempDir())
	t.Setenv("SHELL", "/bin/sh")
	s, tt := newShell(t)
	t.Cleanup(s.HangUpTerminals)
	ws, err := s.App.Workspaces.Create("本机项目", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	s.reload()
	tt.SetSize(1440, 900)
	s.mu.Lock()
	v := s.view(ws.ID)
	s.focus(ws.ID)
	s.mu.Unlock()
	railOpen(t, tt, "新终端")
	var tk *taskView
	until(t, tt, s, func() bool {
		tk = v.tasks[v.homeSide.front().task]
		return tk != nil && tk.term != nil && tk.term.term != nil
	})
	for range 2 {
		grid, ok := tt.Find("Terminal")
		if !ok {
			t.Fatal(tt.Texts())
		}
		tt.ClickAt(grid.X+12, grid.Y+12)
		tt.Type("echo history; exit")
		tt.Key(0, ui.KeyEnter)
		var hist *vterm.Terminal
		until(t, tt, s, func() bool {
			hist = tk.term.hist
			return hist != nil && strings.Contains(hist.Text(), "history")
		})
		if err := tt.Click("继续"); err != nil {
			t.Fatal(err)
		}
		until(t, tt, s, func() bool { return tk.term.term != nil })
		select {
		case <-hist.Done():
		case <-time.After(3 * time.Second):
			t.Fatal("old history reader survived resume")
		}
	}
}
