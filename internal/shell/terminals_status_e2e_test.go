//go:build e2e && !windows

package shell

// ADR 0017 验收 4: a program in a terminal session's login shell asks
// whether the terminal speaks OSC 7501, gets the answer, then reports
// working, blocked and done; the session shows running, waiting on the
// user (with the program's message) and idle. A fake login shell
// (e2e/progstatusfake) is the program.
//
// Failure modes: no answer to the query, or a reply the program cannot
// read (wrong terminator); a report split across reads lost; working not
// shown as running; blocked not counted as waiting on the user or its
// message dropped; done leaving the session waiting.

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/progstatus"
	"github.com/yiyiSmallti/precinct-alcove/internal/termsess"
)

func TestTerminalProgramStatus(t *testing.T) {
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	work := t.TempDir()
	report := os.Getenv("ALCOVE_TERMINAL_REPORT")
	if report == "" {
		report = filepath.Join(work, "report")
	}
	must(os.RemoveAll(report))
	must(os.MkdirAll(report, 0o755))
	r := &termReport{t: t, dir: report, title: "终端会话的程序状态 e2e（ADR 0017 验收 4，OSC 7501）",
		intro: "假登录 shell（e2e/progstatusfake）在终端会话里发查询与状态上报。"}
	defer r.write()

	bin := filepath.Join(work, "bin")
	must(os.MkdirAll(bin, 0o755))
	build := exec.Command("go", "build", "-o", filepath.Join(bin, "fakesh"), "./e2e/progstatusfake")
	build.Dir = filepath.Join("..", "..")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build progstatusfake: %v\n%s", err, out)
	}
	fake := filepath.Join(work, "fake")
	must(os.MkdirAll(fake, 0o755))
	t.Setenv("PATH", bin+":/usr/bin:/bin")
	t.Setenv("SHELL", filepath.Join(bin, "fakesh"))
	t.Setenv("FAKE_TERM_DIR", fake)
	wsDir := filepath.Join(work, "项目")
	must(os.MkdirAll(wsDir, 0o755))

	index := filepath.Join(work, "index.js")
	must(os.WriteFile(index, nil, 0o600))
	a, err := app.New(app.Config{DataDir: filepath.Join(work, "data"), AlcoveVersion: "0.1.0", IndexBin: index, Node: "node", Secrets: &memSecrets{m: map[string][]byte{}}})
	must(err)
	s := New(a)
	s.Load()
	tt := ui.NewTester(s.View, 1280, 860)
	ws, err := a.Workspaces.Create("项目", wsDir)
	must(err)
	s.reload()
	s.mu.Lock()
	v := s.view(ws.ID)
	s.focus(ws.ID)
	tk := s.newTerminal(v, termsess.Shell, false, "")
	s.mu.Unlock()
	wait := func(what string, cond func() bool) error {
		t.Helper()
		for deadline := time.Now().Add(20 * time.Second); ; {
			s.mu.Lock()
			ok := cond()
			s.mu.Unlock()
			tt.Frame()
			if ok {
				return nil
			}
			if time.Now().After(deadline) {
				return fmt.Errorf("timed out waiting for %s", what)
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
	waitFile := func(name string) ([]byte, error) {
		for deadline := time.Now().Add(20 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
			if b, err := os.ReadFile(filepath.Join(fake, name)); err == nil {
				return b, nil
			}
		}
		return nil, fmt.Errorf("no %s", name)
	}
	step := func(state string) { must(os.WriteFile(filepath.Join(fake, "go-"+state), nil, 0o644)) }

	answer, err := waitFile("answer")
	if err == nil && !bytes.Equal(answer, []byte("\x1b]7501;"+progstatus.QueryReply+"\x1b\\")) {
		err = fmt.Errorf("answer %q", answer)
	}
	r.step("4", "程序发 OSC 7501 查询，收到带同一结束符的应答", err)

	step("working")
	r.step("4", "上报 working：会话为运行中", wait("running", func() bool { return tk.term.status == progstatus.Working && tk.session.Status == "running" }))
	step("blocked")
	err = wait("waiting", func() bool {
		return tk.term.needsTerminal && tk.term.why == "Apply 3 to add?" && s.waitingSummary("").n >= 1
	})
	r.step("4", "上报 blocked（kind=permission，msg 为 base64）：等你操作，说明是程序的原话", err)
	step("done")
	r.step("4", "上报 done：空闲，不再等你", wait("idle", func() bool { return tk.session.Status == "idle" && !tk.term.needsTerminal }))

	s.mu.Lock()
	running := tk.term.term != nil
	s.mu.Unlock()
	s.HangUpTerminals()
	a.Close()
	if !running {
		r.step("4", "程序在整个过程中一直在跑", fmt.Errorf("the program ended"))
	}
}
