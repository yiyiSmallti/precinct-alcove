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

func sideTerminalHost(t *testing.T, dir string) (*Shell, *ui.Tester, string) {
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
